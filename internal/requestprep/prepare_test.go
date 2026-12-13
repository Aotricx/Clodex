package requestprep

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Aotricx/Clodex/internal/anthropic"
	"github.com/Aotricx/Clodex/internal/catalog"
	"github.com/Aotricx/Clodex/internal/translate"
)

func TestPrepareUsesOneCatalogGroundedPathForMessagesAndCounting(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	message, err := anthropic.DecodeRequest(strings.NewReader(`{
		"model":"claude-opus-4-8","max_tokens":32000,
		"messages":[{"role":"user","content":"hello"}],
		"thinking":{"type":"enabled","budget_tokens":20000}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	count, err := anthropic.DecodeCountTokensRequest(strings.NewReader(`{
		"model":"claude-opus-4-8",
		"messages":[{"role":"user","content":"hello"}],
		"thinking":{"type":"enabled","budget_tokens":20000}
	}`))
	if err != nil {
		t.Fatal(err)
	}

	messagePrepared, err := Prepare(cat, message, "gpt-5.6-sol:medium", "session-1")
	if err != nil {
		t.Fatalf("Prepare(message) error = %v", err)
	}
	countPrepared, err := Prepare(cat, count, "gpt-5.6-sol:medium", "session-1")
	if err != nil {
		t.Fatalf("Prepare(count) error = %v", err)
	}
	if messagePrepared.Selection.Model.Slug != "gpt-5.6-sol" || messagePrepared.Selection.Effort != "medium" {
		t.Fatalf("message selection = %#v", messagePrepared.Selection)
	}
	if countPrepared.Selection.Model.Slug != messagePrepared.Selection.Model.Slug || countPrepared.Selection.Effort != messagePrepared.Selection.Effort || countPrepared.Selection.ServiceTier != messagePrepared.Selection.ServiceTier || countPrepared.Selection.Fast != messagePrepared.Selection.Fast {
		t.Fatalf("count selection = %#v, want %#v", countPrepared.Selection, messagePrepared.Selection)
	}
	if countPrepared.Translation.Request.PromptCacheKey != "session-1" {
		t.Fatalf("count prompt cache key = %q", countPrepared.Translation.Request.PromptCacheKey)
	}
	if warningCount(messagePrepared.Translation.Warnings, translate.WarningMaxTokensUnsupported) != 1 || warningCount(countPrepared.Translation.Warnings, translate.WarningMaxTokensUnsupported) != 0 {
		t.Fatalf("message/count warnings = %#v / %#v", messagePrepared.Translation.Warnings, countPrepared.Translation.Warnings)
	}
}

func TestPrepareDisabledThinkingStillEmitsCatalogReasoning(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	req, err := anthropic.DecodeRequest(strings.NewReader(`{
		"model":"gpt-5.6-sol","max_tokens":1,
		"messages":[{"role":"user","content":"x"}],
		"thinking":{"type":"disabled"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(cat, req, "gpt-5.6-sol", "")
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if prepared.Selection.Effort == "" || prepared.Translation.Request.Reasoning == nil || prepared.Translation.Request.Reasoning.Effort == "" {
		t.Fatalf("disabled thinking omitted reasoning: selection=%#v reasoning=%#v", prepared.Selection, prepared.Translation.Request.Reasoning)
	}
	if warningCount(prepared.Translation.Warnings, translate.WarningThinkingTypeUnsupported) != 1 {
		t.Fatalf("warnings = %#v, want thinking.type_unsupported", prepared.Translation.Warnings)
	}
}

func TestPrepareMapsOutputConfigEffortWithoutOverridingModelSuffix(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ model, want string }{
		{"claude-opus-4-8", "high"},
		{"gpt-6.2-sol[1m]", "high"},
		{"anthropic-clodex-gpt-6.2-sol:low[1m]", "low"},
	} {
		t.Run(test.model, func(t *testing.T) {
			req, err := anthropic.DecodeRequest(strings.NewReader(`{
				"model":"` + test.model + `","max_tokens":32000,
				"messages":[{"role":"user","content":"hello"}],
				"thinking":{"type":"enabled","budget_tokens":2048},
				"output_config":{"effort":"high"}
			}`))
			if err != nil {
				t.Fatal(err)
			}
			prepared, err := Prepare(cat, req, "gpt-6.2-sol:medium", "")
			if err != nil {
				t.Fatal(err)
			}
			reasoning := prepared.Translation.Request.Reasoning
			if prepared.Selection.Effort != test.want || reasoning == nil || reasoning.Effort != test.want {
				t.Fatalf("selection = %#v, reasoning = %#v, want effort %s", prepared.Selection, reasoning, test.want)
			}
		})
	}
}

func TestPrepareMapsHugeThinkingBudgetWithoutIntegerOverflow(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	req, err := anthropic.DecodeCountTokensRequest(strings.NewReader(`{
		"model":"gpt-5.6-sol","messages":[{"role":"user","content":"x"}],
		"thinking":{"type":"enabled","budget_tokens":9223372036854775807}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(cat, req, "gpt-5.6-sol", "")
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if prepared.Selection.Effort != "ultra" {
		t.Fatalf("effort = %q, want ultra", prepared.Selection.Effort)
	}
}

func TestPrepareReturnsHonestModelAndTranslationFailures(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	req := &anthropic.MessageRequest{Model: "gpt-5.6-sol:minimal"}
	if _, err := Prepare(cat, req, "gpt-5.6-sol:medium", ""); err == nil || !strings.Contains(err.Error(), "minimal") {
		t.Fatalf("Prepare() error = %v", err)
	}
	if _, err := Prepare(cat, nil, "gpt-5.6-sol:medium", ""); err == nil {
		t.Fatal("Prepare(nil) error = nil")
	}
}

func warningCount(warnings []translate.Warning, kind string) int {
	for _, warning := range warnings {
		if warning.Kind == kind {
			return warning.Count
		}
	}
	return 0
}

func TestAstraEffortAliases(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, wire string }{
		{"gpt-6.3-astra:persistent:fast", "disabled"},
		{"gpt-6.3-astra:ultra:fast", "xhigh"},
		{"gpt-6.3-astra:max:fast", "max"},
		{"gpt-6-sol:ultra:fast", "max"},
	} {
		got, err := Prepare(cat, &anthropic.MessageRequest{Model: tc.id, OutputConfig: &anthropic.OutputConfig{Effort: "low"}}, "gpt-6.2-sol", "")
		if err != nil {
			t.Fatal(err)
		}
		wire := got.Translation.Request
		if got.Selection.CanonicalID() != tc.id || wire.Reasoning == nil || wire.Reasoning.Effort != tc.wire || wire.ServiceTier != "priority" {
			t.Errorf("%s resolved to %s with reasoning %+v and tier %s", tc.id, got.Selection.CanonicalID(), wire.Reasoning, wire.ServiceTier)
		}
	}
}

func TestAudioInputAndToolResult(t *testing.T) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		t.Fatal(err)
	}
	const block = `{"type":"audio","source":{"type":"base64","media_type":"audio/wav","data":"UklGRg=="}}`
	for _, content := range []string{block, `{"type":"tool_result","tool_use_id":"call_1","content":[` + block + `]}`} {
		req, err := anthropic.DecodeRequest(strings.NewReader(`{"model":"gpt-6.3-astra","max_tokens":80,"messages":[{"role":"user","content":[` + content + `]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		prepared, err := Prepare(cat, req, "gpt-6.2-sol", "")
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(prepared.Translation.Request)
		if err != nil || !strings.Contains(string(wire), `"type":"input_audio","audio_url":"data:audio/wav;base64,UklGRg=="`) {
			t.Fatalf("audio: %s, %v", wire, err)
		}
		req.Model = "gpt-6.2-sol"
		if _, err := Prepare(cat, req, "gpt-6.2-sol", ""); err == nil || !strings.Contains(err.Error(), "does not support audio") {
			t.Fatalf("audio on text/image model: %v", err)
		}
	}
}

// Replay a coding conversation with several large tool results.
func BenchmarkToolHistory(b *testing.B) {
	cat, err := catalog.LoadFallback()
	if err != nil {
		b.Fatal(err)
	}
	var body strings.Builder
	body.WriteString(`{"model":"gpt-6.2-sol","max_tokens":8192,"messages":[{"role":"user","content":"Review the files."}`)
	output := strings.Repeat("if err != nil { return err }\n", 512)
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&body, `,{"role":"assistant","content":[{"type":"tool_use","id":"call_%d","name":"Read","input":{"file_path":"file%d.go"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_%d","content":%q}]}`, i, i, i, output)
	}
	body.WriteString(`]}`)
	b.SetBytes(int64(body.Len()))
	b.ReportAllocs()
	for b.Loop() {
		req, err := anthropic.DecodeRequest(strings.NewReader(body.String()))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Prepare(cat, req, "gpt-6.2-sol", "session"); err != nil {
			b.Fatal(err)
		}
	}
}
