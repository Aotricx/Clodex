# GPT-6 verification

## GPT-6.3 Astra with Codex 0.177.3

On 2026-12-12 authenticated discovery returned 12 models with the old 0.172.0
pin and 13 with [0.177.3](https://github.com/openai/codex/releases/tag/rust-v0.177.3).
The latter advertised GPT-6.3 Astra with a 272,000-token active window, 872,000
maximum and low default effort. The same version is sent for inference.
The fallback contains only fields selected by the catalog model type.

All 16 canonical Astra IDs returned the requested text marker on one account.
This verifies request acceptance, including priority requests. Actual speed
and billing depend on the service. Separate probes returned signed thinking,
identified both colors in a synthetic PNG, transcribed synthetic WAV and MP3
speech, and called two tools in parallel and used both results in the next turn.
The audio estimate of 20 tokens per second comes from comparing 1.88 s and
11.29 s WAV inputs. No long-context capacity test was performed.

The live proxy smoke test passed for buffered and streaming text, forced tool
use with replay, and parallel calls. Astra also transcribed a WAV returned by
a tool. Claude Code 2.1.337 used Read and returned an exact random marker in
two turns with no permission denials. It logged `unrecognized_model` and
reported the wrapper's 1M context. The launcher sets
`CLAUDE_CODE_AUTO_COMPACT_WINDOW=272000` for Astra.

To repeat the proxy smoke test, set `CLODEX_LIVE_TESTS=1`, set
`CLODEX_LIVE_BASE_URL` to your running proxy URL, and run
`CLODEX_LIVE_MODEL=gpt-6.3-astra:low go test -v -count=1 ./internal/livesmoke`.

## Earlier verification with Codex 0.172.0

Authenticated discovery on 2026-12-01 returned 12 models and 160 canonical model IDs after
effort and speed suffix expansion. GPT-6.2 Sol and Astra first appeared in probes advertising
`0.166.0`. GPT-6.1 Terra appeared at `0.159.0`. GPT-5.5 was absent. Clodex uses the same version
for discovery and inference. [Codex 0.172.0 release](https://github.com/openai/codex/releases/tag/rust-v0.172.0)

The embedded fallback keeps the catalog's model metadata in response order. The model allowlist
omits account information, model instructions, and unknown fields. GPT-6.2 Sol and GPT-6.1 Terra
advertise 500,000 active tokens, as does GPT-6.1 Sol in the refreshed catalog. GPT-6.2 Astra
advertises 272,000 active tokens. All 12 advertise 872,000 as the maximum. The launcher sets
Claude Code's auto-compaction window from the active value.

| New slug | Default effort | Advertised efforts | Fast tier |
| --- | --- | --- | --- |
| `gpt-6.2-sol` | medium | low, medium, high, xhigh, max, ultra | 2× speed, increased usage |
| `gpt-6.2-astra` | low | low, medium, high, xhigh, max, ultra | 2× speed, increased usage |
| `gpt-6.1-terra` | low | low, medium, high, xhigh, max, ultra | 1.5× speed |

All three accept text, images, function tools, parallel tool calls, and requests using
Responses Lite. Clodex uses full Responses for parallel tool requests. It sends
`service_tier: "priority"` when the model ID ends in `:fast` and maps `ultra` to upstream
`max`. Codex CLI's automatic delegation remains specific to that harness. Direct requests on
both transport modes completed with `service_tier: "default"` in the response, including
requests for priority on the account tested. Those probes verified request acceptance.

A live Clodex run verified buffered replies on all 12 bare slugs. For each of the three new
models, it also verified all 13 effort and speed variants, streaming end-to-end, a forced
function call followed by its result, two parallel calls, token counting, and a synthetic
two-color PNG. Both GPT-6.2 models returned a correct answer and a signed thinking block
on the reasoning prompt. GPT-6.1 Terra returned signed thinking and missed the arithmetic
answer on the prompts used.

Claude Code 2.1.329 completed a Read-tool round trip on all seven GPT-6 slugs in two or
three turns per model. The live tests used one account and did not send a prompt longer
than 272,000 tokens. The larger advertised window was checked in the launcher configuration.

## Earlier pins and verification

Astra verified on 2026-09-12 and re-verified on 2026-09-13 on the 0.154.0 pin.
Sol and Luna added, and every catalog model re-verified, on 2026-09-28 with
Go 1.27.0 and 1.26.5, macOS ARM64, Codex CLI 0.156.1, and Claude Code 2.1.281.
GPT-6.1 Sol added, and every catalog model re-verified, on 2026-10-06 on the
0.160.1 pin with Codex CLI 0.160.1 and Claude Code 2.1.281.

## Why the version pins change

The backend gates each model on the client version the request advertises
(`minimal_client_version` in the catalog). Authenticated requests to the Codex
models endpoint returned:

| Advertised version | Models | GPT-6 |
| --- | --- | --- |
| 0.144.6 | 6 | none |
| 0.154.0 | 7 | `gpt-6-astra` (minimum 0.153.0) |
| 0.155.0, 0.156.0, 0.156.1 | 9 | `gpt-6-sol`, `gpt-6-astra`, `gpt-6-luna` (Sol and Luna minimum 0.155.0) |
| 0.158.0 | 9 | same as 0.156.1 |
| 0.159.0, 0.160.1, 0.161.0, 0.162.0 | 10 | adds `gpt-6.1-sol` |

GPT-6.1 Sol reports `minimal_client_version: 0.153.0`, yet the backend omits it
for every version below 0.159.0, so the effective gate is server-side and not
the advertised minimum.

On the 0.154.0 pin a request for `gpt-6-sol` failed with `requested model
"gpt-6-sol" is not present in catalog`. Updating discovery alone is not enough:
a Responses request advertising an older version than a model's minimum is
rejected with HTTP 400 (observed for Astra at 0.144.6). Both discovery and
transport therefore advertise 0.160.1, that release's stable Codex CLI version. The
0.159.0 and 0.160.1 catalogs are identical.

The existing Responses translation and the historical 0.144.6 fixtures remain
unchanged. This change does not claim to implement every new Codex feature.

## Fallback provenance

The fallback is a projection of the authenticated response from
`https://chatgpt.com/backend-api/codex/models?client_version=0.160.1` onto the
existing fallback schema, in upstream order. No credentials, account metadata, or
model instructions are included — `base_instructions` is rejected outright by the
fallback safety scan.

| Slug | Default | Efforts | Fast tier | Priority |
| --- | --- | --- | --- | --- |
| `gpt-6.1-sol` | medium | low–max, ultra | "2x speed, increased usage" | 0 |
| `gpt-6-astra` | low | low–max, ultra | "2x speed, increased usage" | 2 |
| `gpt-6-sol` | medium | low–max, ultra | "1.5x speed" | 3 |
| `gpt-6-luna` | medium | low–max | "1.5x speed" | 4 |

All four advertise text and image inputs, parallel tool calls, original image
detail, Responses Lite, a 272,000 context
window, and an 872,000 maximum context window. Upstream omits
`effective_context_window_percent` for every model, so each entry records the
schema's 95 percent default explicitly. The 0.160.1 refresh also picked up
upstream's renumbered priorities (`gpt-5.6-sol` 5, `gpt-5.6-terra` 6,
`gpt-5.6-luna` 7, `gpt-5.5` 8), GPT-6 Sol's new description ("Previous
generation workhorse model."), `gpt-5.5` moving to `visibility: hide`, and
upstream no longer sending `default_service_tier` except for `gpt-reserve` and
`codex-auto-review`. Upstream also marks `gpt-5.5` for retirement on
2026-10-14 with an upgrade to `gpt-6.1-sol`; the fallback schema does not carry
`upgrade`, and Clodex keeps serving whatever the live catalog lists. These are
Codex subscription capabilities, not public API model settings.

Clodex's defaults follow upstream's lead: the main model is now
`gpt-6.1-sol:medium` (upstream priority 0, the Codex CLI's own default) and the
small/fast model stays `gpt-6-luna:low`. The previous default was
`gpt-6-sol:medium`. `CLODEX_MODEL` and `CLODEX_SMALL_FAST_MODEL` still override
both.

## Capabilities Clodex does not carry over

The GPT-6 models advertise Codex-CLI harness settings that Clodex deliberately
ignores, because Claude Code supplies its own system prompt, tools, and
truncation: `base_instructions`, `tool_mode: code_mode_only`,
`apply_patch_tool_type`, `shell_type`, `web_search_tool_type`,
`truncation_policy`, `experimental_supported_tools`, and `prefer_websockets`.
Plain Responses function tools were exercised live against all four and work,
so `code_mode_only` is a CLI harness choice rather than a model requirement.

Three limits are real and shared with the other models:

- `ultra` is client-side. The backend answers
  `Invalid value: 'ultra'. Supported values are: 'none', 'minimal', 'low',
  'medium', 'high', 'xhigh', and 'max'.`, so Clodex sends `max` and does not
  reproduce the CLI's multi-agent delegation (`multi_agent_version: v2`).
  Luna does not advertise `ultra`, and Clodex rejects it.
- `max_context_window: 872000` is recorded but unused; the active window stays
  `context_window` (272,000) at the schema's 95 percent, as with every model.
- `support_verbosity`/`default_verbosity: low` are not sent; requests use the
  backend default rather than pinning Codex's verbosity.

Responses Lite applies to the GPT-6 models exactly as it does to the other Lite
models: the backend refuses Lite with `parallel_tool_calls: true`, so a request
that offers tools and allows parallel calls takes the full Responses path and
keeps parallel tool calls; Lite is used when parallelism is moot.

Extended thinking is the model's choice. With thinking enabled Clodex always
asks for `reasoning.summary: auto`, but a model may answer an easy prompt without
reasoning (upstream reports `reasoning_tokens: 0`), in which case no `thinking`
block is emitted. The old and new pins behaved the same way on repeated runs.

## Regression and live checks

The updated catalog, discovery-header, model-selection, transport-header, and
default-model checks failed before their corresponding implementation changes
and passed afterward. Selection covers every advertised effort, fast variants,
Claude model wrappers, defaults, and rejection of unsupported efforts (`none`
for all four, `ultra` for Luna).

Local validation passed on 2026-10-06:

- `gofmt -l`, `go vet ./...`
- `go test -race -count=1 ./...` (31 packages; live suites skipped by default)
- The same vet and race gate under the CI-pinned `GOTOOLCHAIN=go1.26.5`
- Static builds for darwin, linux, and windows, on amd64 and arm64

Live checks through a running proxy on the 0.160.1 pin, against every model the
live catalog serves (`gpt-6.1-sol`, `gpt-6-astra`, `gpt-6-sol`, `gpt-6-luna`,
`gpt-reserve`, `gpt-5.6-sol`, `gpt-5.6-terra`, `gpt-5.6-luna`, `gpt-5.5`,
`codex-auto-review`):

- Non-stream text for every advertised model id: the bare slug and each effort,
  each with and without `:fast` (128 ids, `ultra` sent as `max`)
- Per model: streaming text, forced tool call plus tool-result round trip, two
  parallel tool calls in one response, thinking request, and a base64 PNG image
  input (177 of 178 checks passed; the miss is described below)
- Per model at `medium` on a reasoning prompt: a signed `thinking` block for
  every model except `gpt-5.6-sol` and `gpt-reserve`, which answered without
  reasoning upstream on that run
- Claude Code Read-tool round trip on `gpt-6.1-sol:medium`, `gpt-6-sol:medium`,
  `gpt-6-astra:medium`, and `gpt-6-luna:medium`: two turns, correct marker, no
  permission denials, nonzero usage (`TestClaudeCodeGPT6E2E`)
- `internal/livesmoke` catalog, stream, tool round-trip, and parallel-tool
  subtests; `TestLiveModelDiscovery` (live source, ten models, first
  `gpt-6.1-sol`); and `TestLiveAuthStatus`

Image reading is the one soft spot, and it is upstream rather than Clodex.
Asked to name the left and right colors of a 256×256 half-red, half-blue PNG,
every model answered `left=red right=blue` on two runs except `gpt-6-luna`,
which answered wrongly both times. The official Codex CLI 0.160.1
(`codex exec -m gpt-6-luna -i …`) gave the same wrong answer (`left=blue
right=blue`) while `gpt-6-sol` was correct, so the request reaches Luna intact.
Tiny solid-color swatches (32×32) were also misnamed by `gpt-6.1-sol` and
`gpt-6-astra` while 256×256 images were read correctly; use realistic image
sizes when checking vision.

Repeat the opt-in Claude Code test with an unused local port and an
authenticated Codex account that has GPT-6 access:

```sh
go build -o /tmp/clodex-gpt6 ./cmd/clodex
CLODEX_E2E_TESTS=1 CLODEX_E2E_BINARY=/tmp/clodex-gpt6 CLODEX_E2E_PORT=18485 \
  go test ./internal/claudee2e -run '^TestClaudeCodeGPT6E2E$' -v -count=1
```

The launcher leaves its proxy running. Use a fresh port after rebuilding to avoid
reusing an older binary. The test uses a temporary marker file and only the Read
tool. It requires no private image fixture. Account availability can change;
GPT-6-specific live checks deliberately remain opt-in.

Not run here: `TestClaudeCodeE2E`, which needs a private Great Dane image
fixture; native Windows and Linux execution (the workflow covers the native
runners); `govulncheck`; and long-context behavior above 272,000 tokens.
