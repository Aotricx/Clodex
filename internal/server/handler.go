package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Aotricx/Clodex/internal/anthropic"
	"github.com/Aotricx/Clodex/internal/catalog"
	"github.com/Aotricx/Clodex/internal/codexwire"
	"github.com/Aotricx/Clodex/internal/model"
	"github.com/Aotricx/Clodex/internal/redact"
	"github.com/Aotricx/Clodex/internal/requestprep"
	clodexstatus "github.com/Aotricx/Clodex/internal/status"
)

const defaultMaxJSONBodyBytes int64 = 32 << 20

// maxJSONBodyBytes caps JSON request bodies for /v1/messages and
// /v1/messages/count_tokens. Tests may lower it to exercise the overflow path
// without allocating 32MiB.
var maxJSONBodyBytes = defaultMaxJSONBodyBytes

// CatalogResolver is implemented by catalog.Manager.
type CatalogResolver interface {
	Resolve(context.Context) (catalog.Resolution, error)
	ResolveOffline(context.Context) (catalog.Resolution, error)
}

// RequestCounter is implemented by tokenizer.Counter.
type RequestCounter interface {
	CountRequest(codexwire.Request) (int, error)
}

// Options contains required HTTP-boundary dependencies.
type Options struct {
	AuthStoreID          string
	Version              string
	Status               *clodexstatus.State
	Catalog              CatalogResolver
	Counter              RequestCounter
	DefaultModel         string
	DefaultModelExplicit bool
	Messages             http.Handler
	BeforeStatus         func(context.Context) error
}

// Handler serves the Anthropic-compatible loopback surface.
type Handler struct {
	authStoreID          string
	version              string
	status               *clodexstatus.State
	catalog              CatalogResolver
	counter              RequestCounter
	defaultModel         string
	defaultModelExplicit bool
	messages             http.Handler
	beforeStatus         func(context.Context) error
}

// New validates every shipping dependency before exposing an HTTP handler.
func New(options Options) (*Handler, error) {
	if strings.TrimSpace(options.Version) == "" {
		return nil, errors.New("create Clodex handler: version is required")
	}
	if options.Status == nil {
		return nil, errors.New("create Clodex handler: status state is required")
	}
	if options.Catalog == nil {
		return nil, errors.New("create Clodex handler: catalog resolver is required")
	}
	if options.Counter == nil {
		return nil, errors.New("create Clodex handler: tokenizer is required")
	}
	if strings.TrimSpace(options.DefaultModel) == "" {
		return nil, errors.New("create Clodex handler: default model is required")
	}
	if options.Messages == nil {
		return nil, errors.New("create Clodex handler: messages handler is required")
	}
	options.Status.SetVersion(options.Version)
	return &Handler{
		authStoreID: options.AuthStoreID, version: options.Version, status: options.Status, catalog: options.Catalog,
		counter: options.Counter, defaultModel: options.DefaultModel, defaultModelExplicit: options.DefaultModelExplicit,
		messages: options.Messages, beforeStatus: options.BeforeStatus,
	}, nil
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Clodex-Version", handler.version)
	writer.Header().Set("Cache-Control", "no-store")

	switch request.URL.Path {
	case "/":
		handler.writeNotFound(writer, request.Method == http.MethodHead)
	case "/healthz":
		if !allowMethod(writer, request, http.MethodGet, http.MethodHead) {
			return
		}
		handler.health(writer, request.Method == http.MethodHead)
	case "/status":
		if !allowMethod(writer, request, http.MethodGet, http.MethodHead) {
			return
		}
		if handler.beforeStatus != nil {
			if err := handler.beforeStatus(request.Context()); err != nil {
				handler.writeError(writer, http.StatusServiceUnavailable, "api_error", redact.Text(err.Error()))
				return
			}
		}
		handler.writeJSON(writer, http.StatusOK, handler.status.Snapshot(), request.Method == http.MethodHead)
	case "/v1/models":
		if !allowMethod(writer, request, http.MethodGet, http.MethodHead) {
			return
		}
		handler.models(writer, request)
	case "/v1/messages/count_tokens":
		if !allowMethod(writer, request, http.MethodPost) {
			return
		}
		if !requireJSON(writer, request) || !limitJSONBody(writer, request) {
			return
		}
		handler.countTokens(writer, request)
	case "/v1/messages":
		if !allowMethod(writer, request, http.MethodPost) {
			return
		}
		if !requireJSON(writer, request) || !limitJSONBody(writer, request) {
			return
		}
		end := handler.status.BeginSession()
		defer end()
		handler.messages.ServeHTTP(writer, request)
	default:
		if id, ok := strings.CutPrefix(request.URL.Path, "/v1/models/"); ok && id != "" && !strings.Contains(id, "/") {
			if allowMethod(writer, request, http.MethodGet, http.MethodHead) {
				handler.getModel(writer, request, id)
			}
			return
		}
		handler.writeNotFound(writer, request.Method == http.MethodHead)
	}
}

func (handler *Handler) health(writer http.ResponseWriter, head bool) {
	handler.writeJSON(writer, http.StatusOK, map[string]string{
		"status": "ok", "service": "clodex", "version": handler.version, "auth_store": handler.authStoreID,
	}, head)
}

func (handler *Handler) models(writer http.ResponseWriter, request *http.Request) {
	resolution, err := handler.resolveCatalog(request.Context())
	if err != nil {
		handler.writeError(writer, http.StatusServiceUnavailable, "api_error", redact.Text(err.Error()))
		return
	}
	list, err := ListModels(resolution.Catalog, request.URL.Query())
	if err != nil {
		handler.writeAnyError(writer, err)
		return
	}
	handler.writeJSON(writer, http.StatusOK, list, request.Method == http.MethodHead)
}

func (handler *Handler) getModel(writer http.ResponseWriter, request *http.Request, id string) {
	head := request.Method == http.MethodHead
	resolution, err := handler.resolveCatalog(request.Context())
	if err != nil {
		handler.writeJSON(writer, http.StatusServiceUnavailable, anthropic.ErrorResponse{
			Type: "error", Error: anthropic.ErrorDetail{Type: "api_error", Message: redact.Text(err.Error())},
		}, head)
		return
	}
	models := expandModels(resolution.Catalog)
	index := modelIndex(models, id)
	if index < 0 {
		handler.writeNotFound(writer, head)
		return
	}
	handler.writeJSON(writer, http.StatusOK, models[index], head)
}

func (handler *Handler) countTokens(writer http.ResponseWriter, request *http.Request) {
	decoded, err := anthropic.DecodeCountTokensRequest(request.Body)
	if err != nil {
		handler.writeAnyError(writer, err)
		return
	}
	resolution, err := handler.catalog.ResolveOffline(request.Context())
	if err != nil {
		handler.writeError(writer, http.StatusServiceUnavailable, "api_error", redact.Text(err.Error()))
		return
	}
	session, err := sessionFromHeader(request.Header.Get("x-claude-code-session-id"))
	if err != nil {
		handler.writeError(writer, http.StatusInternalServerError, "api_error", redact.Text(err.Error()))
		return
	}
	defaultModel, err := model.ResolveConfiguredDefault(resolution.Catalog, handler.defaultModel, handler.defaultModelExplicit)
	if err != nil {
		handler.writeError(writer, http.StatusBadRequest, "invalid_request_error", redact.Text(err.Error()))
		return
	}
	prepared, err := requestprep.Prepare(resolution.Catalog, decoded, defaultModel, session.ThreadID)
	if err != nil {
		handler.writeError(writer, http.StatusBadRequest, "invalid_request_error", redact.Text(err.Error()))
		return
	}
	for _, warning := range prepared.Translation.Warnings {
		handler.status.RecordWarnings(warning.Kind, int64(warning.Count))
	}
	count, err := handler.counter.CountRequest(prepared.Translation.Request)
	if err != nil {
		handler.writeError(writer, http.StatusInternalServerError, "api_error", redact.Text(err.Error()))
		return
	}
	handler.writeJSON(writer, http.StatusOK, struct {
		InputTokens int `json:"input_tokens"`
	}{InputTokens: count}, false)
}

func (handler *Handler) resolveCatalog(ctx context.Context) (catalog.Resolution, error) {
	resolution, err := handler.catalog.Resolve(ctx)
	if err != nil {
		return catalog.Resolution{}, err
	}
	handler.status.SetCatalog(string(resolution.Source), resolution.Catalog.FetchedAt)
	return resolution, nil
}

func allowMethod(writer http.ResponseWriter, request *http.Request, methods ...string) bool {
	for _, method := range methods {
		if request.Method == method {
			return true
		}
	}
	writer.Header().Set("Allow", strings.Join(methods, ", "))
	writeError(writer, http.StatusMethodNotAllowed, "invalid_request_error", fmt.Sprintf("method %s is not allowed for %s", request.Method, request.URL.Path))
	return false
}

func requireJSON(writer http.ResponseWriter, request *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "Content-Type must be application/json")
		return false
	}
	return true
}

func limitJSONBody(writer http.ResponseWriter, request *http.Request) bool {
	if request.ContentLength > maxJSONBodyBytes {
		writeRequestTooLarge(writer)
		return false
	}
	request.Body = http.MaxBytesReader(writer, request.Body, maxJSONBodyBytes)
	// net/http enforces the declared length. Decode directly from that
	// bounded stream. Only chunked bodies need a size check before dispatch.
	if request.ContentLength >= 0 {
		return true
	}
	body, err := io.ReadAll(request.Body)
	_ = request.Body.Close()
	if err != nil {
		if isRequestTooLarge(err) {
			writeRequestTooLarge(writer)
			return false
		}
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "request body is invalid")
		return false
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	return true
}

func isRequestTooLarge(err error) bool {
	if err == nil {
		return false
	}
	var maxBytes *http.MaxBytesError
	return errors.As(err, &maxBytes)
}

func writeRequestTooLarge(writer http.ResponseWriter) {
	writeError(writer, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the maximum allowed size")
}

func (handler *Handler) writeNotFound(writer http.ResponseWriter, head bool) {
	writeJSON(writer, http.StatusNotFound, anthropic.ErrorResponse{
		Type: "error", Error: anthropic.ErrorDetail{Type: "not_found_error", Message: "requested Clodex endpoint was not found"},
	}, head)
}

func (handler *Handler) writeAnyError(writer http.ResponseWriter, err error) {
	var requestError *anthropic.RequestError
	if errors.As(err, &requestError) {
		handler.writeJSON(writer, requestError.StatusCode, requestError.Response, false)
		return
	}
	handler.writeError(writer, http.StatusInternalServerError, "api_error", redact.Text(err.Error()))
}

func (handler *Handler) writeError(writer http.ResponseWriter, statusCode int, errorType, message string) {
	writeError(writer, statusCode, errorType, message)
}

func writeError(writer http.ResponseWriter, statusCode int, errorType, message string) {
	writeJSON(writer, statusCode, anthropic.ErrorResponse{
		Type: "error", Error: anthropic.ErrorDetail{Type: errorType, Message: message},
	}, false)
}

func (handler *Handler) writeJSON(writer http.ResponseWriter, statusCode int, value any, head bool) {
	writeJSON(writer, statusCode, value, head)
}

func writeJSON(writer http.ResponseWriter, statusCode int, value any, head bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		encoded = []byte(`{"type":"error","error":{"type":"api_error","message":"encode Clodex response"}}`)
		statusCode = http.StatusInternalServerError
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(statusCode)
	if head {
		return
	}
	_, _ = writer.Write(encoded)
}
