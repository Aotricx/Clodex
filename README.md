# Clodex

<p align="center">
  <img src="docs/assets/blue-claude.png" alt="Blue Claude logo" width="240">
</p>

Clodex lets you run **GPT/Codex models inside Claude Code** — same terminal harness, same tool
use, same agentic loop, different model underneath. It's a local proxy: Claude Code speaks the
Anthropic Messages API on one side, the ChatGPT Codex backend
(`https://chatgpt.com/backend-api/codex`) speaks its own Responses-style protocol on the other, and
Clodex translates faithfully between them, advertising Codex CLI `0.177.3` for model discovery
and requests, and authenticating with your ChatGPT subscription OAuth credentials in the Codex CLI's shared
`~/.codex/auth.json`. No OpenAI API-key path, no second provider, one backend. One static Go
binary, no runtime dependencies.

Anthropic-to-Codex translation, streaming, and failure-handling behavior was adapted from
[raine/claude-code-proxy](https://github.com/raine/claude-code-proxy) (MIT, © Raine Virta).

**Contents:** [Why Clodex](#why-clodex-over-other-solutions) · [Before you use this](#before-you-use-this) ·
[How it works](#how-it-works) · [Quick start](#quick-start) · [Commands](#commands) ·
[Models](#models) · [Configuration](#configuration) · [Endpoints](#endpoints) ·
[Troubleshooting](#troubleshooting) · [Limitations](#limitations) · [Security](#security)

## Why Clodex over other solutions?

Most Claude Code proxies are multi-provider: one binary that claims to route to OpenAI, Gemini,
DeepSeek, local models, and everything else. Breadth like that has a cost. Each backend gets a
thin adapter, edge cases get handled for whichever provider the author uses most, and the rest
"mostly works" — tool calls that drop arguments mid-stream, usage counts that are guesses, cache
and context windows that are wrong, errors that get swallowed into a generic 500. You find out
which parts are broken by hitting them in the middle of a real session.

Clodex does one thing: run Codex models inside Claude Code, correctly. One backend, one protocol
(the pinned Codex CLI wire format), one auth path. Every Claude Code behavior that matters —
streaming, tool-call and tool-result round-trips, thinking/reasoning, stop sequences,
auto-compaction sizing, real token usage, real rate-limit and error propagation — is translated
end to end and checked against the real backend, not approximated. When Claude Code does
something, the Codex model sees it; when the backend answers, Claude Code gets the exact
Anthropic-shaped equivalent, on both the streaming and buffered paths.

The trade-off is deliberate. Clodex is not a jack of all trades — it will never add a second
provider, an API-key mode, or a model it can't fully verify. It is meant to be the one adapter you
don't have to think about. If you want many models with rough edges, another proxy will serve you
better; if you want Codex in Claude Code to behave like it belongs there, this is the tool.

See [`docs/EVIDENCE.md`](docs/EVIDENCE.md) for what has been demonstrated end to end, and
[Limitations](#limitations) for what has not.

## Before you use this

**Not affiliated.** Clodex is not affiliated with or endorsed by OpenAI or Anthropic. "Claude",
"Claude Code", "ChatGPT", and "Codex" are their respective owners' marks.

**Your ChatGPT account carries the risk.** Clodex drives the Codex backend from a client other than
the Codex CLI those credentials were issued for, identifying itself with the Codex CLI's public
OAuth client id and pinned protocol headers. Whatever follows from that — rate limiting, request
rejection, or action against the account — lands on your ChatGPT account. OpenAI's terms, not this
project, govern what is permitted.

**Treat the proxy as trusted-local only.** It accepts loopback hostnames and checks the browser
origin of writes. Any local process with access to the port can still use your subscription and
read rate-limit state. See [Security](#security).

## How it works

```
Claude Code --Anthropic HTTP/SSE--> Clodex --Responses HTTP/SSE--> ChatGPT Codex backend
            <--ordered reducer-----        <--real usage/errors----
```

Claude Code talks to Clodex exactly as it would talk to `api.anthropic.com` — same request/response
shape, same SSE event stream. Clodex decodes that request, translates it into the Codex backend's
wire format (full conversation history each turn; the backend is stateless, `store:false`), and
replays the exact HTTP/SSE protocol the pinned Codex CLI would send, using your ChatGPT OAuth
credentials. Whatever comes back — text, tool calls, reasoning, streamed deltas, real usage counts,
real errors — gets folded back into Anthropic's wire shape by one ordered reducer shared by both the
streaming and buffered paths, so a client sees the same content either way.

`clodex claude` (the launcher) automates the tedious part of that: it checks whether a Clodex proxy
is already listening on `127.0.0.1:8484` and answering as *Clodex* — not just any process holding
that port — reuses it if so, otherwise starts one; then it launches `claude` with `ANTHROPIC_BASE_URL`
pointed at it, a model id Claude Code's picker will accept, and its auto-compaction window set from
the resolved model's real context size. `clodex serve` is the same proxy without any of that —
useful when you'd rather manage the Claude Code side yourself (see step 4 below).

## Quick start

You need Claude Code installed with `claude` on your `PATH`, an active ChatGPT subscription with
Codex access, and credentials at `~/.codex/auth.json` — step 2 creates them if you have none.

**1. Install.** Each [release](https://github.com/Aotricx/Clodex/releases/latest) publishes six
static binaries, each with a `.sha256` beside it: `clodex-darwin-amd64`, `clodex-darwin-arm64`,
`clodex-linux-amd64`, `clodex-linux-arm64`, `clodex-windows-amd64.exe`,
`clodex-windows-arm64.exe`. Download the pair for your platform, then:

```sh
shasum -a 256 -c clodex-darwin-arm64.sha256   # or: sha256sum --check
chmod +x clodex-darwin-arm64
mv clodex-darwin-arm64 /usr/local/bin/clodex
```

From a clone, build it yourself instead — the only path that needs Go (1.26+). `clodex version` then
reports `dev`, because the release tag is stamped in at release build time:

```sh
go build -o clodex ./cmd/clodex
```

**Upgrading a running proxy.** Restart any older `clodex serve` instance before
launching Claude Code, or set `CLODEX_PORT` to a free port. The launcher checks
that a running proxy uses the same auth file path. Use separate ports for
different `CODEX_HOME` profiles.

**2. Authenticate first.** If `~/.codex/auth.json` is missing, `clodex claude` fails. An existing
Codex CLI login is reused as-is; otherwise create one with either flow below, which writes the
shared Codex-compatible file atomically at mode `0600`, so the Codex CLI keeps using it too:

```sh
clodex auth login    # browser PKCE
clodex auth device   # headless device code, for machines with no browser
clodex auth status   # source, masked account, plan, token expiry
```

**3. Launch Claude Code through Clodex** (see [How it works](#how-it-works) for what this does).
Everything after `--` reaches `claude` untouched.

```sh
clodex claude
clodex claude --model gpt-6.3-astra:high:fast -- --print "Explain this repository"
```

**4. Or run the proxy standalone** and point an existing Claude Code at it. `clodex serve` runs in
the foreground, so use a second shell:

```sh
clodex serve --port 8484
```

```sh
export ANTHROPIC_BASE_URL=http://127.0.0.1:8484
export ANTHROPIC_AUTH_TOKEN=clodex-loopback-dummy   # must be set; not a secret, see Security
claude
```

## Commands

| Command | Purpose |
| --- | --- |
| `clodex serve [--port N] [--debug-wire]` | Run the proxy in the foreground on IPv4 loopback. `--port` overrides `CLODEX_PORT`; `--debug-wire` records **all** request/response pairs, not just failures |
| `clodex auth login` | Browser PKCE login; writes a Codex-compatible `~/.codex/auth.json` |
| `clodex auth device` | Headless device-code login, for machines without a browser |
| `clodex auth status` | Report credential source, masked account, plan, and expiry |
| `clodex claude [--model M] [--small-fast-model M] [-- <claude args>]` | Reuse or start the proxy, then launch Claude Code against it. `--model` sets the main model (`slug[:effort][:fast]`), `--small-fast-model` the model Claude Code uses for cheap background calls; everything after `--` goes to `claude` untouched |
| `clodex version` | Print the build version |
| `clodex licenses` | Print the third-party attributions embedded in the binary |
| `clodex help` | Print usage (also `--help`, `-h`) |

Environment is read first; these flags override it. `--port` and `--debug-wire` exist only on
`serve`, `--model` and `--small-fast-model` only on `claude`, which rejects any other bare argument
before `--`. `clodex claude` reads the rest of its config, port included, from the environment
only: to move the launcher off `8484`, set `CLODEX_PORT`.

## Models

Use `clodex claude --model gpt-6.3-astra` for Astra or set `CLODEX_MODEL` to
make it your default. Model IDs take the form `slug[:effort][:fast]`. The optional
`:fast` suffix requests priority service and must come last. It can increase usage.

Clodex follows [Codex effort mapping](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/protocol/src/openai_models/reasoning_effort.rs).
`ultra` uses the model's advertised delegation effort (`xhigh` for GPT-6.3 Astra),
falling back to `max`. Clodex leaves tool orchestration to Claude Code. Astra's
`persistent` preset maps to the Responses value `disabled`. Select it explicitly
with `gpt-6.3-astra:persistent`. It does not change Clodex's retry limits or
store conversation history.

The live catalog determines availability. The embedded fallback contains these models.

| Slug | Default effort | Supported efforts | Active context |
| --- | --- | --- | ---: |
| `gpt-6.3-astra` | `low` | low, medium, high, xhigh, max, ultra, persistent | 272,000 |
| `gpt-6.2-sol` | `medium` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-6.2-astra` | `low` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-6.1-terra` | `low` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-reserve` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `gpt-6.1-sol` | `medium` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-6-astra` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-6-sol` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-6-luna` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `gpt-5.6-sol` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-5.6-terra` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-5.6-luna` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `codex-auto-review` | `medium` | low, medium, high, xhigh, max | 272,000 |

Each fallback model offers `:fast`. These models also advertise an 872,000-token maximum
context window. Clodex uses the active context window in the table for Claude Code's
auto-compaction setting.

GPT-6.2 Sol is the built-in default. If the live catalog omits a built-in model, Clodex
selects its highest-priority visible model. An explicitly configured model must appear in
the catalog. GPT-6.3 Astra handles more demanding work and GPT-6.1 Terra is optimized for
visual tasks and computer use. GPT-6.3 Astra lists Codex `0.177.0` as its minimum. Discovery required `0.166.0`
for the GPT-6.2 models and `0.159.0` for Terra. Clodex advertises `0.177.3` for discovery and
inference. The catalog reflects Codex subscription capabilities, which can differ from the
public API. [GPT-6 verification](docs/GPT6.md)

For clients using the Messages endpoint directly, Clodex accepts an `audio` block in
user messages or tool results on models advertising audio input. This extension
accepts inline WAV (`audio/wav`) and MP3 (`audio/mpeg`). Replace the placeholder
with the base64-encoded recording. Token counts are estimated from audio duration.

```json
{"type":"audio","source":{"type":"base64","media_type":"audio/wav","data":"BASE64_HERE"}}
```

Clodex also lists hidden models when present in the catalog.
The retired `gpt-5.5` is absent from the fallback. For your account's real list, ask a running proxy:

```sh
curl -s http://127.0.0.1:8484/v1/models | jq -r '.data[].id'
```

`clodex claude` sets `ANTHROPIC_MODEL` to a canonical GPT id plus `[1m]` (for example
`gpt-6.2-sol[1m]`). Current Claude Code strips that marker itself. `/v1/models` still
lists reversible `anthropic-clodex-…[1m]` twins so older pickers keep working, and the proxy
unwraps either form back to a catalog GPT id — a shim, not an alias policy or a context expansion.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `CLODEX_PORT` | `8484` | Loopback listen port |
| `CLODEX_MODEL` | `gpt-6.2-sol` | Main model, with medium effort by default |
| `CLODEX_SMALL_FAST_MODEL` | `gpt-6-luna:low` | Small/fast model |
| `CLODEX_DEBUG_WIRE` | `false` | Wire dumps are failure-triggered and redacted, written under `~/.clodex/wire`; `true` (or `--debug-wire`) records **every** request/response pair |
| `CLODEX_EMPTY_RETRIES` | `10` | Retries for an empty upstream completion |
| `CLODEX_TRANSIENT_RETRIES` | `3` | Retries for a transient upstream failure |
| `CLODEX_RETRY_BASE_DELAY` / `CLODEX_RETRY_MAX_DELAY` | `250ms` / `5s` | Backoff floor and ceiling |
| `CLODEX_GLOBAL_RETRY_BUDGET` / `CLODEX_RETRY_BUDGET_WINDOW` | `100` / `1m` | Retries per window, and the window |
| `CLODEX_CIRCUIT_FAILURES` / `CLODEX_CIRCUIT_COOLDOWN` | `8` / `30s` | Failures that open the breaker, and its cooldown |

## Endpoints

All on `127.0.0.1` only, none authenticated.

| Route | Purpose |
| --- | --- |
| `GET /healthz` | Health probe the launcher uses: status, service name, version |
| `GET /status` | Auth summary, catalog freshness, rate limits, translation-warning and retry/breaker counters, active sessions, and a bounded ring of the last 64 calls' latency (`timing`: TTFT, total, upstream-wait, first-event, and commit-gate durations, plus attempt counts) |
| `GET /v1/models` | Catalog-derived model list — canonical GPT ids and their carrier twins |
| `GET /v1/models/{id}` | Metadata for one catalog model or variant |
| `POST /v1/messages` | Anthropic Messages, streaming or buffered, through one ordered reducer |
| `POST /v1/messages/count_tokens` | Offline exact `o200k_base` counting; no network call |

Clodex sets no output-token cap: the Codex backend exposes no output-token maximum and rejects an
output-limit field, so Anthropic `max_tokens` is accepted and warning-accounted rather than turned
into an invented cap. An upstream output-token limit maps to `stop_reason: max_tokens`, and a
content filter maps to `stop_reason: refusal`.

Messages accept `output_config.format` with a JSON schema, strict function tools, and
`output_config.effort`. Schemas must use the Codex-supported subset of JSON Schema. An effort
suffix in a model ID takes precedence over the request's output effort.

## Troubleshooting

| Symptom | What's happening | Fix |
| --- | --- | --- |
| `clodex claude` fails with `clodex claude requires credentials in …/auth.json; run clodex auth login or clodex auth device first` (wrapped with `open …/auth.json: no such file or directory`) | `clodex claude` requires real credentials before it will launch anything — unlike `clodex serve` alone, which starts fine with no auth and only fails once a request actually needs it. Auth commands honor `CODEX_HOME` the same way `serve` does | `clodex auth login` or `clodex auth device` first |
| `foreign listener on Clodex port at http://127.0.0.1:8484: ...` | Something else is already listening on that port and it isn't Clodex (it fails the `/healthz` identity check). Clodex refuses to reuse it and won't kill it | Free the port, or point Clodex elsewhere with `CLODEX_PORT` (`clodex claude` has no `--port` flag; `clodex serve` accepts `--port`) |
| `run Claude Code: proxy did not become healthy within <timeout>` or `...proxy exited before becoming healthy` | Clodex tried to spawn its own proxy and it never came up (or came up and died) | Run `clodex serve --port <N>` standalone in a second shell and read what it prints on startup — usually a config or auth problem |
| `run Claude Code: find claude executable: ...` | Claude Code isn't on `PATH` | Install Claude Code, or fix `PATH` |
| `run Claude Code: claude exited: exit status N` | Claude Code itself exited non-zero — `clodex claude`'s own exit code mirrors it | Not a Clodex failure; look at Claude Code's own stderr above this line |
| `POST /v1/messages` returns `invalid_request_error` with a message like `messages[1].role must be user, assistant, or system` | The request body itself is malformed for the shape Clodex/Claude Code expects | The message always names the exact JSON path (`messages[N].field`) — fix that field |
| Model list looks stale, or a model/effort you expect is missing | Discovery hits the live catalog over the network; if that fails, Clodex falls back to a cached copy and finally to the compiled offline list below — silently, with no error | Check `catalog.source` in `curl -s http://127.0.0.1:<port>/status` (`"live"` vs a fallback) |

## Limitations

Behavior you can observe. [`docs/EVIDENCE.md`](docs/EVIDENCE.md) is the full engineering ledger.

- **Requests with stop sequences stream blocks in content order.** A later interleaved block waits
  for earlier blocks to close so a stop match can discard it fully in both response modes.
- **`message_start` reports zero usage** — Codex supplies authoritative usage only at the terminal event.
- **A reasoning-only opening can look like a hang.** Clodex delays initial downstream bytes until
  semantic output, so a terminal-only retry can still return an honest 503; that gap carries no pings.
- **Image URLs are counted as URL text**, because offline counting cannot inspect remote dimensions.
  Decodable inline images use Codex's 32-pixel patch geometry.
- **Parallel tool calls force a request off Responses Lite.** The backend rejects the Lite path
  unless `parallel_tool_calls` is `false` (`X-OpenAI-Internal-Codex-Responses-Lite requires
  \`parallel_tool_calls\` to be false`), so a request that offers tools and has not set
  `disable_parallel_tool_use` is sent over the full Responses protocol instead, which preserves
  parallel tool calls on every model. Requests with no tools, or with parallel tool use disabled,
  still use Lite. Clodex enables the capability but does not override the model's choice — a model
  may still answer with sequential tool turns.

## Security

Clodex binds to IPv4 loopback, accepts `Host` values for `127.0.0.1` and `localhost`, and blocks
cross-origin browser writes. The proxy trusts local processes on that port.
`ANTHROPIC_AUTH_TOKEN=clodex-loopback-dummy` is a public constant used to configure Claude Code.
Keep the port local to your machine. Wire dumps redact recognizable credentials and account
identifiers, but can contain conversation text, tool data, and model output. Keep them private.

## Credits and license

- [raine/claude-code-proxy](https://github.com/raine/claude-code-proxy) (MIT, © Raine Virta) —
  Anthropic-to-Codex translation, streaming, and failure-handling behavior was adapted from it.
- [OpenAI Codex CLI](https://github.com/openai/codex) `rust-v0.144.6` (Apache-2.0) — the
  token-estimate rules adapt its structural, encrypted-payload, and image estimation behavior.

Full terms are in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md); the same attributions ship in
the binary and print with `clodex licenses`. Clodex itself is MIT — © 2026 Kunaii, [`LICENSE`](LICENSE).
