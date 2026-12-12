// Package engine orchestrates one translated Anthropic Messages turn against
// the concrete ChatGPT Codex transport.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/Aotricx/Clodex/internal/anthropic"
	"github.com/Aotricx/Clodex/internal/codexstream"
	"github.com/Aotricx/Clodex/internal/codexwire"
	"github.com/Aotricx/Clodex/internal/failure"
	"github.com/Aotricx/Clodex/internal/ratelimit"
	"github.com/Aotricx/Clodex/internal/redact"
	"github.com/Aotricx/Clodex/internal/reducer"
	"github.com/Aotricx/Clodex/internal/retry"
	"github.com/Aotricx/Clodex/internal/status"
	"github.com/Aotricx/Clodex/internal/upstream"
)

const (
	DefaultEmptyRetries     = 10
	DefaultTransientRetries = 3
	terminalDrainTimeout    = 250 * time.Millisecond
)

type RetryReason string

const (
	RetryEmptyCompletion RetryReason = "empty_completion"
	RetryNetwork         RetryReason = "network_failure"
	RetryHTTP            RetryReason = "http_failure"
	RetryStream          RetryReason = "stream_failure"
	RetryEffortFloor     RetryReason = "effort_floor"
)

// Transport is implemented by upstream.Client and bounded test transports.
type Transport interface {
	Stream(context.Context, upstream.Session, codexwire.Request) (*http.Response, error)
}

// RetryDiagnosticTransport persists the redacted request/response evidence for
// retry triggers that occur after a successful HTTP response was accepted.
type RetryDiagnosticTransport interface {
	DumpRetry(context.Context, upstream.Session, codexwire.Request, string, int, json.RawMessage)
}

type Request struct {
	Session     upstream.Session
	Wire        codexwire.Request
	Streaming   bool
	FloorEffort func(codexwire.Request) (codexwire.Request, bool, error)
}

type StreamHooks struct {
	// Ready commits downstream success headers. Engine calls it only after a
	// semantic event or an honest successful terminal decision is available.
	Ready func(http.Header) error
	Emit  func(reducer.Event) error
}

// DumpTrigger contains only redacted retry metadata; prompts and credentials
// are deliberately absent.
type DumpTrigger struct {
	Reason  RetryReason
	Attempt int
	Event   json.RawMessage
}

// Timing is one turn's latency decomposition, stamped via the injectable
// clock. Durations only — no wire content. The per-attempt legs describe the
// SUCCESSFUL attempt; Total spans the whole Run including retry waits, so
// pair it with Attempts when interpreting aggregates.
type Timing struct {
	// TransportWait is Transport.Stream call → upstream response headers.
	TransportWait time.Duration
	// FirstEvent is upstream headers → first SSE event decoded.
	FirstEvent time.Duration
	// Commit is upstream headers → commit-gate release (first client-visible
	// frame authorized). Zero for buffered turns, which never commit.
	Commit time.Duration
	// Total is Run entry → successful terminal.
	Total time.Duration
}

type Result struct {
	Response         reducer.Result
	Events           []reducer.Event
	Headers          http.Header
	Attempts         int
	EffortFloorCount int
	Timing           Timing
}

// Error is ready for the Anthropic HTTP boundary without hiding the real
// upstream status/message.
type Error struct {
	Failure failure.Failure
}

func (err *Error) Error() string {
	if err == nil {
		return ""
	}
	return err.Failure.Message
}

func (err *Error) AnthropicResponse() anthropic.ErrorResponse {
	return err.Failure.AnthropicResponse()
}

// Engine owns retry policy for all turns. Retry must be process-shared so its
// budget and circuit breaker protect the account globally.
type Engine struct {
	Transport Transport
	Retry     *retry.Controller
	// Nil uses the corresponding default. Pointers permit explicit zero.
	MaxEmptyRetries     *int
	MaxTransientRetries *int
	Wait                func(context.Context, int, string) error
	Now                 func() time.Time
	Dump                func(DumpTrigger)
	RateLimit           func(status.RateLimitSnapshot)
}

func (engine *Engine) Run(ctx context.Context, request Request, hooks StreamHooks) (Result, error) {
	if ctx == nil {
		return Result{}, errors.New("run Codex turn: nil context")
	}
	if engine == nil || engine.Transport == nil || engine.Retry == nil {
		return Result{}, errors.New("run Codex turn: transport and retry controller are required")
	}
	maxEmptyRetries, err := retryLimit(engine.MaxEmptyRetries, DefaultEmptyRetries, "empty completion")
	if err != nil {
		return Result{}, err
	}
	maxTransientRetries, err := retryLimit(engine.MaxTransientRetries, DefaultTransientRetries, "transient")
	if err != nil {
		return Result{}, err
	}
	current := request.Wire
	emptyRetriesUsed := 0
	transientRetriesUsed := 0
	effortFloorCount := 0
	effortFloored := false
	attempts := 0
	runStart := engine.now()
	holdingAttempt := false
	settled := false
	var probe retry.Probe
	defer func() {
		if holdingAttempt && !settled {
			engine.Retry.Failed(probe, true)
		}
	}()
	settleCancel := func() error {
		if !settled {
			engine.Retry.Abandon(probe)
			settled = true
		}
		return ctx.Err()
	}
	settlePrepareRetry := func(err error, releaseHalfOpen bool) error {
		if ctx.Err() != nil {
			return settleCancel()
		}
		if !settled {
			if releaseHalfOpen {
				engine.Retry.Failed(probe, false)
			}
			settled = true
		}
		return err
	}

	for {
		if err := ctx.Err(); err != nil {
			return Result{}, settleCancel()
		}
		if !holdingAttempt {
			var allowErr error
			probe, allowErr = engine.Retry.Allow()
			if allowErr != nil {
				return Result{}, protectionError(allowErr)
			}
			holdingAttempt = true
		}
		attempts++
		streamStart := engine.now()
		response, transportErr := engine.Transport.Stream(ctx, request.Session, current)
		if transportErr == nil && response == nil {
			transportErr = errors.New("Codex transport returned nil response")
		}
		if transportErr != nil {
			if ctx.Err() != nil {
				return Result{}, settleCancel()
			}
			var authenticationError *upstream.AuthenticationError
			if errors.As(transportErr, &authenticationError) {
				engine.Retry.Failed(probe, false)
				settled = true
				return Result{}, apiError(http.StatusUnauthorized, "authentication_error", authenticationError.Error(), "", false)
			}
			if transientRetriesUsed >= maxTransientRetries {
				engine.Retry.Failed(probe, true)
				settled = true
				return Result{}, networkError(transportErr)
			}
			engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryNetwork, Attempt: attempts, Event: redactedMessage(transportErr.Error())})
			if err := engine.prepareRetry(ctx, probe, transientRetriesUsed+1, "", true); err != nil {
				return Result{}, settlePrepareRetry(err, false)
			}
			holdingAttempt = false
			transientRetriesUsed++
			continue
		}

		if response.StatusCode < 200 || response.StatusCode >= 300 {
			body, readErr := readAndClose(response.Body)
			if readErr != nil {
				if ctx.Err() != nil {
					return Result{}, settleCancel()
				}
				if transientRetriesUsed >= maxTransientRetries {
					engine.Retry.Failed(probe, true)
					settled = true
					return Result{}, networkError(readErr)
				}
				engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryNetwork, Attempt: attempts, Event: redactedMessage(readErr.Error())})
				if err := engine.prepareRetry(ctx, probe, transientRetriesUsed+1, "", true); err != nil {
					return Result{}, settlePrepareRetry(err, false)
				}
				holdingAttempt = false
				transientRetriesUsed++
				continue
			}
			mapped := failure.FromHTTP(response.StatusCode, body, response.Header)
			if !effortFloored && request.FloorEffort != nil && unsupportedEffort(mapped, body) {
				floored, ok, floorErr := request.FloorEffort(current)
				if floorErr != nil {
					engine.Retry.Failed(probe, false)
					settled = true
					return Result{}, floorErr
				}
				if ok {
					engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryEffortFloor, Attempt: attempts})
					if err := engine.prepareRetry(ctx, probe, 1, "", false); err != nil {
						return Result{}, settlePrepareRetry(err, true)
					}
					current = floored
					effortFloored = true
					effortFloorCount++
					continue
				}
			}
			if !mapped.Retryable || transientRetriesUsed >= maxTransientRetries {
				engine.Retry.Failed(probe, mapped.Retryable)
				settled = true
				return Result{}, &Error{Failure: mapped}
			}
			engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryHTTP, Attempt: attempts})
			if err := engine.prepareRetry(ctx, probe, transientRetriesUsed+1, mapped.RetryAfter, true); err != nil {
				return Result{}, settlePrepareRetry(err, false)
			}
			holdingAttempt = false
			transientRetriesUsed++
			continue
		}

		attempt, err := engine.consume(ctx, request, response, hooks, engine.now().Sub(streamStart))
		if err == nil {
			engine.Retry.Succeeded(probe)
			settled = true
			attempt.result.Attempts = attempts
			attempt.result.EffortFloorCount = effortFloorCount
			attempt.result.Timing.Total = engine.now().Sub(runStart)
			return attempt.result, nil
		}
		if ctx.Err() != nil {
			return Result{}, settleCancel()
		}

		if attempt.committed {
			var committedError *Error
			if errors.As(err, &committedError) {
				engine.Retry.Failed(probe, committedError.Failure.Retryable)
				settled = true
			}
			return Result{}, err
		}
		if errors.Is(err, reducer.ErrEmptyCompletion) {
			if emptyRetriesUsed >= maxEmptyRetries {
				engine.Retry.Failed(probe, false)
				settled = true
				return Result{}, emptyCompletionError()
			}
			engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryEmptyCompletion, Attempt: attempts, Event: attempt.retryEvent})
			if retryErr := engine.prepareRetry(ctx, probe, emptyRetriesUsed+1, "", false); retryErr != nil {
				return Result{}, settlePrepareRetry(retryErr, true)
			}
			emptyRetriesUsed++
			continue
		}
		var apiError *Error
		if errors.As(err, &apiError) && apiError.Failure.Retryable && transientRetriesUsed < maxTransientRetries {
			engine.dump(ctx, request.Session, current, DumpTrigger{Reason: RetryStream, Attempt: attempts, Event: attempt.retryEvent})
			if retryErr := engine.prepareRetry(ctx, probe, transientRetriesUsed+1, apiError.Failure.RetryAfter, true); retryErr != nil {
				return Result{}, settlePrepareRetry(retryErr, false)
			}
			holdingAttempt = false
			transientRetriesUsed++
			continue
		}
		if errors.As(err, &apiError) {
			engine.Retry.Failed(probe, apiError.Failure.Retryable)
			settled = true
		}
		return Result{}, err
	}
}

func retryLimit(configured *int, fallback int, name string) (int, error) {
	if configured == nil {
		return fallback, nil
	}
	if *configured < 0 {
		return 0, errors.New("run Codex turn: " + name + " retries must not be negative")
	}
	return *configured, nil
}

type attemptResult struct {
	result     Result
	committed  bool
	retryEvent json.RawMessage
}

func (engine *Engine) consume(ctx context.Context, request Request, response *http.Response, hooks StreamHooks, transportWait time.Duration) (attemptResult, error) {
	streaming := request.Streaming
	closeBody := sync.OnceFunc(func() { _ = response.Body.Close() })
	defer closeBody()
	headers := response.Header.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	now := engine.now()
	headersAt := now
	var firstEventAt, commitAt time.Time
	if snapshot, ok := ratelimit.ParseHeaders(headers, now); ok {
		ratelimit.ApplyResponseHeaders(headers, snapshot)
		engine.rateLimit(request.Session.CatalogScope, snapshot)
	}

	parser := codexstream.New(ctx, response.Body, codexstream.Options{})
	reduce := reducer.New()
	var allEvents []reducer.Event
	var pending []reducer.Event
	committed := false
	var final *reducer.Result
	var retryEvent json.RawMessage

	commit := func(force bool) error {
		if !streaming || committed || !force {
			return nil
		}
		if hooks.Ready != nil {
			if err := hooks.Ready(headers.Clone()); err != nil {
				return err
			}
		}
		committed = true
		if commitAt.IsZero() {
			commitAt = engine.now()
		}
		if hooks.Emit != nil {
			for _, event := range pending {
				if err := hooks.Emit(event); err != nil {
					return err
				}
			}
		}
		pending = nil
		return nil
	}

	for {
		upstreamEvent, err := parser.Next()
		if err != nil {
			if final != nil {
				timing := Timing{TransportWait: transportWait}
				if !firstEventAt.IsZero() {
					timing.FirstEvent = firstEventAt.Sub(headersAt)
				}
				if !commitAt.IsZero() {
					timing.Commit = commitAt.Sub(headersAt)
				}
				return attemptResult{result: Result{Response: *final, Events: allEvents, Headers: headers, Timing: timing}, committed: committed}, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return attemptResult{committed: committed}, ctxErr
			}
			return attemptResult{committed: committed, retryEvent: retryEvent}, networkError(err)
		}
		if firstEventAt.IsZero() {
			firstEventAt = engine.now()
		}
		retryEvent = sanitizeEvent(upstreamEvent.Raw)
		if upstreamEvent.Type == "codex.rate_limits" {
			snapshot, parseErr := ratelimit.ParseEvent(upstreamEvent.Raw, engine.now())
			if parseErr != nil {
				continue
			}
			ratelimit.ApplyResponseHeaders(headers, snapshot)
			engine.rateLimit(request.Session.CatalogScope, snapshot)
		}
		if final != nil {
			continue
		}

		produced, pushErr := reduce.Push(upstreamEvent)
		allEvents = append(allEvents, produced...)
		if streaming {
			if committed {
				if hooks.Emit != nil {
					for _, event := range produced {
						if emitErr := hooks.Emit(event); emitErr != nil {
							return attemptResult{committed: true}, emitErr
						}
					}
				}
			} else {
				pending = append(pending, produced...)
				if semanticEvents(produced) {
					if err := commit(true); err != nil {
						return attemptResult{committed: committed}, err
					}
				}
			}
		}
		if pushErr != nil {
			if errors.Is(pushErr, reducer.ErrUpstreamFailed) {
				mapped := failureFromStream(upstreamEvent.Raw)
				return attemptResult{committed: committed, retryEvent: retryEvent}, &Error{Failure: mapped}
			}
			if errors.Is(pushErr, reducer.ErrEmptyCompletion) {
				return attemptResult{committed: committed, retryEvent: retryEvent}, reducer.ErrEmptyCompletion
			}
			return attemptResult{committed: committed, retryEvent: retryEvent}, apiError(http.StatusBadGateway, "api_error", pushErr.Error(), "", false)
		}
		for _, event := range produced {
			if event.Kind != reducer.KindTerminal {
				continue
			}
			result, resultErr := reduce.Result()
			if resultErr != nil {
				return attemptResult{committed: committed, retryEvent: retryEvent}, resultErr
			}
			final = &result
			if err := commit(true); err != nil {
				return attemptResult{committed: committed}, err
			}
			// Some upstream streams send quota telemetry after the terminal
			// event. Give it a bounded opportunity to arrive before returning.
			drain := time.AfterFunc(terminalDrainTimeout, closeBody)
			defer drain.Stop()
		}
	}
}

func semanticEvents(events []reducer.Event) bool {
	for _, event := range events {
		switch event.Kind {
		case reducer.KindContentDelta:
			if event.Delta.Text != "" {
				return true
			}
		case reducer.KindContentStart:
			if event.Block.Type == reducer.BlockToolUse || event.Block.Type == reducer.BlockServerToolUse {
				return true
			}
		}
	}
	return false
}

func (engine *Engine) prepareRetry(ctx context.Context, probe retry.Probe, attempt int, retryAfter string, failureEvent bool) error {
	if retryAfter != "" {
		if _, err := engine.Retry.Delay(attempt, retryAfter); err != nil {
			if failureEvent {
				engine.Retry.Failed(probe, true)
			}
			return wrapWaitError(err, retryAfter)
		}
	}
	if failureEvent {
		engine.Retry.Failed(probe, true)
		if engine.Retry.Snapshot().State == retry.StateOpen {
			return protectionError(retry.ErrCircuitOpen)
		}
	}
	if err := engine.Retry.ReserveRetry(); err != nil {
		return protectionError(err)
	}
	wait := engine.Wait
	if wait == nil {
		wait = engine.Retry.Wait
	}
	if err := wait(ctx, attempt, retryAfter); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return wrapWaitError(err, retryAfter)
	}
	return nil
}

func (engine *Engine) dump(ctx context.Context, session upstream.Session, request codexwire.Request, trigger DumpTrigger) {
	if diagnostic, ok := engine.Transport.(RetryDiagnosticTransport); ok {
		diagnostic.DumpRetry(ctx, session, request, string(trigger.Reason), trigger.Attempt, trigger.Event)
	}
	if engine.Dump != nil {
		engine.Dump(trigger)
	}
}

func (engine *Engine) rateLimit(scope string, snapshot status.RateLimitSnapshot) {
	snapshot.Scope = scope
	if engine.RateLimit != nil {
		engine.RateLimit(snapshot)
	}
}

func (engine *Engine) now() time.Time {
	if engine.Now != nil {
		return engine.Now()
	}
	return time.Now().UTC()
}

var effortRejection = regexp.MustCompile(`(?i)^(?:(?:invalid|unsupported) (?:reasoning[. ]+)?effort\b|(?:reasoning[. ]+)?effort (?:is )?(?:invalid|unsupported|not supported)\b)`)

func unsupportedEffort(mapped failure.Failure, body []byte) bool {
	if mapped.StatusCode != http.StatusBadRequest {
		return false
	}
	var response struct {
		Error struct {
			Param string `json:"param"`
			Code  string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &response) == nil && response.Error.Param != "" {
		return response.Error.Param == "reasoning.effort" &&
			(response.Error.Code == "invalid_value" || response.Error.Code == "unsupported_value" ||
				effortRejection.MatchString(mapped.Message))
	}
	return effortRejection.MatchString(mapped.Message)
}

func readAndClose(body io.ReadCloser) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, 1<<20))
}

func failureFromStream(raw []byte) failure.Failure {
	statusCode := 0
	type streamError struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Type   string `json:"type"`
	}
	var envelope struct {
		streamError
		Error    streamError `json:"error"`
		Response struct {
			Error streamError `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		if envelope.Response.Error.Status != 0 {
			statusCode = envelope.Response.Error.Status
		} else if envelope.Error.Status != 0 {
			statusCode = envelope.Error.Status
		} else if envelope.Status != 0 {
			statusCode = envelope.Status
		} else {
			// Statusless Responses failures otherwise default to retryable 502.
			// Replaying the same oversized prompt cannot make it fit.
			for _, detail := range []streamError{envelope.Response.Error, envelope.Error, envelope.streamError} {
				if detail.Code == "context_length_exceeded" || detail.Type == "invalid_request_error" {
					statusCode = http.StatusBadRequest
					break
				}
			}
		}
	}
	return failure.FromHTTP(statusCode, raw, nil)
}

func emptyCompletionError() *Error {
	return apiError(http.StatusServiceUnavailable, "api_error", "Codex completed without producing output", "", false)
}

func networkError(err error) *Error {
	return apiError(http.StatusServiceUnavailable, "api_error", redact.Text(err.Error()), "", true)
}

func protectionError(err error) *Error {
	return apiError(http.StatusServiceUnavailable, "api_error", err.Error(), "", false)
}

func wrapWaitError(err error, retryAfter string) *Error {
	if errors.Is(err, retry.ErrRetryAfterTooLong) {
		return apiError(http.StatusServiceUnavailable, "rate_limit_error", err.Error(), retryAfter, false)
	}
	return protectionError(err)
}

func apiError(statusCode int, errorType, message, retryAfter string, retryable bool) *Error {
	return &Error{Failure: failure.Failure{
		StatusCode: statusCode,
		Type:       errorType,
		Message:    message,
		RetryAfter: retryAfter,
		Retryable:  retryable,
	}}
}

func sanitizeEvent(raw []byte) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	if sanitized, err := redact.JSON(raw); err == nil {
		return json.RawMessage(sanitized)
	}
	return redactedMessage(string(raw))
}

func redactedMessage(message string) json.RawMessage {
	encoded, _ := json.Marshal(map[string]string{"message": redact.Text(message)})
	return encoded
}

var _ Transport = (*upstream.Client)(nil)
