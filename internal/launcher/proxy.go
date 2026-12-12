package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	maxHealthResponseBytes = 64 << 10
	healthRequestTimeout   = time.Second
	proxyCleanupTimeout    = 5 * time.Second
)

var (
	// ErrProxyUnavailable means no HTTP service answered the loopback probe.
	ErrProxyUnavailable = errors.New("Clodex proxy unavailable")
	// ErrForeignListener means the port answered but did not prove Clodex identity.
	ErrForeignListener = errors.New("foreign listener on Clodex port")
)

// Health is the exact identity contract served by Clodex /healthz.
type Health struct {
	AuthStoreID string `json:"auth_store"`
	Service     string `json:"service"`
	Status      string `json:"status"`
	Version     string `json:"version"`
}

// ProbeFunc probes one exact health URL.
type ProbeFunc func(context.Context, string) (Health, error)

// ProbeHealth performs one bounded GET and accepts only an HTTP 200 JSON Clodex
// identity with status ok and a non-empty version.
func ProbeHealth(ctx context.Context, target string) (Health, error) {
	if ctx == nil {
		return Health{}, errors.New("probe Clodex health: nil context")
	}
	if err := ctx.Err(); err != nil {
		return Health{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Health{}, fmt.Errorf("probe Clodex health: create request: %w", err)
	}
	client := &http.Client{
		Timeout: healthRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return Health{}, ctx.Err()
		}
		kind := ErrProxyUnavailable
		if isProbeTimeout(err) {
			kind = ErrForeignListener
		}
		return Health{}, fmt.Errorf("%w at %s: %v", kind, target, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Health{}, fmt.Errorf("%w at %s: HTTP %d", ErrForeignListener, target, response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxHealthResponseBytes+1))
	if err != nil {
		return Health{}, fmt.Errorf("%w at %s: read health response: %v", ErrForeignListener, target, err)
	}
	if len(body) > maxHealthResponseBytes {
		return Health{}, fmt.Errorf("%w at %s: oversized health response", ErrForeignListener, target)
	}
	var health Health
	if err := json.Unmarshal(body, &health); err != nil {
		return Health{}, fmt.Errorf("%w at %s: invalid health JSON: %v", ErrForeignListener, target, err)
	}
	if err := validateHealth(target, health); err != nil {
		return Health{}, err
	}
	return health, nil
}

func isProbeTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func validateHealth(target string, health Health) error {
	if health.Service != "clodex" || health.Status != "ok" || strings.TrimSpace(health.Version) == "" {
		return fmt.Errorf("%w at %s: service=%q status=%q version=%q", ErrForeignListener, target, health.Service, health.Status, health.Version)
	}
	return nil
}

func ensureProxy(ctx context.Context, healthURL string, environment []string, options Options, dependencies Dependencies) error {
	probe := dependencies.Probe
	if options.AuthStoreID != "" {
		probe = func(ctx context.Context, target string) (Health, error) {
			health, err := dependencies.Probe(ctx, target)
			if err == nil && health.AuthStoreID != options.AuthStoreID {
				return Health{}, fmt.Errorf("proxy uses a different CODEX_HOME or predates profile checks. Restart the proxy or select a different CLODEX_PORT")
			}
			return health, err
		}
	}
	err := probeOnce(ctx, healthURL, probe)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrProxyUnavailable) {
		return fmt.Errorf("run Claude Code: refusing proxy reuse: %w", err)
	}

	executable, err := dependencies.Executable()
	if err != nil {
		return fmt.Errorf("run Claude Code: resolve current Clodex executable: %w", err)
	}
	if strings.TrimSpace(executable) == "" {
		return errors.New("run Claude Code: current executable lookup returned an empty path")
	}
	// exec.Cmd connects nil streams to the null device. A launcher-owned pipe
	// would close on exit and leave the reusable proxy writing to a dead pipe.
	process, err := dependencies.Spawn(context.Background(), Command{
		Path:               executable,
		Args:               []string{"serve", "--port", strconv.Itoa(options.Port)},
		Env:                append([]string(nil), environment...),
		DetachProcessGroup: true,
	})
	if err != nil {
		return fmt.Errorf("run Claude Code: start Clodex proxy: %w", err)
	}
	if process == nil {
		return errors.New("run Claude Code: start Clodex proxy returned a nil process")
	}

	exited := make(chan error, 1)
	go func() {
		exited <- process.Wait()
	}()
	return waitForProxy(ctx, healthURL, process, exited, options, probe)
}

func waitForProxy(ctx context.Context, healthURL string, process Process, exited <-chan error, options Options, probe ProbeFunc) error {
	readyCtx, cancel := context.WithTimeout(ctx, options.ReadyTimeout)
	defer cancel()
	ticker := time.NewTicker(options.ProbeInterval)
	defer ticker.Stop()
	timeoutError := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("run Claude Code: proxy did not become healthy within %s", options.ReadyTimeout)
	}

	for {
		err := probeOnce(readyCtx, healthURL, probe)
		if readyCtx.Err() != nil {
			return errors.Join(timeoutError(), stopFailedProxy(process, exited))
		}
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrProxyUnavailable) {
			cleanupErr := stopFailedProxy(process, exited)
			return errors.Join(fmt.Errorf("run Claude Code: spawned proxy failed identity check: %w", err), cleanupErr)
		}

		select {
		case <-readyCtx.Done():
			return errors.Join(timeoutError(), stopFailedProxy(process, exited))
		case waitErr := <-exited:
			probeErr := probeOnce(readyCtx, healthURL, probe)
			if readyCtx.Err() != nil {
				return timeoutError()
			}
			if probeErr == nil {
				return nil
			}
			if !errors.Is(probeErr, ErrProxyUnavailable) {
				return fmt.Errorf("run Claude Code: spawned proxy failed identity check: %w", probeErr)
			}
			if waitErr == nil {
				return errors.New("run Claude Code: proxy exited before becoming healthy")
			}
			return fmt.Errorf("run Claude Code: proxy exited before becoming healthy: %w", waitErr)
		case <-ticker.C:
		}
	}
}

func probeOnce(ctx context.Context, target string, probe ProbeFunc) error {
	health, err := probe(ctx, target)
	if err != nil {
		return err
	}
	return validateHealth(target, health)
}

func stopFailedProxy(process Process, exited <-chan error) error {
	killErr := process.Kill()
	if errors.Is(killErr, os.ErrProcessDone) {
		killErr = nil
	}
	timer := time.NewTimer(proxyCleanupTimeout)
	defer timer.Stop()
	select {
	case <-exited:
		if killErr != nil {
			return fmt.Errorf("kill failed proxy: %w", killErr)
		}
		return nil
	case <-timer.C:
		if killErr != nil {
			return errors.Join(fmt.Errorf("kill failed proxy: %w", killErr), errors.New("wait for failed proxy timed out"))
		}
		return errors.New("wait for failed proxy timed out")
	}
}
