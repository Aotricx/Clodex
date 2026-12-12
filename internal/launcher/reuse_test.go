package launcher

import (
	"context"
	"strings"
	"testing"
)

func TestRunRejectsProxyFromAnotherCodexHome(t *testing.T) {
	opts := testOptions(8484)
	opts.Dependencies = testDependencies()
	opts.AuthStoreID = "profile-B"
	opts.Dependencies.Probe = func(context.Context, string) (Health, error) {
		h := healthy()
		h.AuthStoreID = "profile-A"
		return h, nil
	}
	opts.Dependencies.Environ = func() []string { return []string{"CODEX_HOME=/other/profile"} }
	launched := false
	opts.Dependencies.Spawn = func(context.Context, Command) (Process, error) {
		launched = true
		p := newProcessStub()
		p.complete(nil)
		return p, nil
	}
	err := Run(t.Context(), nil, opts)
	if launched || err == nil || !strings.Contains(err.Error(), "CLODEX_PORT") {
		t.Fatalf("launched=%t err=%v", launched, err)
	}
}
