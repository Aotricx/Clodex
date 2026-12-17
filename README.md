<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/hero-dark.svg">
    <img src="docs/assets/hero-light.svg" alt="Clodex, Go edition: Claude Code talks to Clodex on 127.0.0.1:8484, which talks to the ChatGPT Codex backend" width="880">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/Aotricx/Clodex/actions/workflows/test.yml"><img src="https://github.com/Aotricx/Clodex/actions/workflows/test.yml/badge.svg?branch=main" alt="Test status"></a>
  <a href="https://github.com/Aotricx/Clodex/releases/latest"><img src="https://img.shields.io/github/v/release/Aotricx/Clodex?color=257de0" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/go-1.26-00add8?logo=go&logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/platforms-macOS%20%C2%B7%20Linux%20%C2%B7%20Windows-6a4ce2" alt="macOS, Linux and Windows">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-666666" alt="MIT license"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/stats-dark.svg">
    <img src="docs/assets/stats-light.svg" alt="1 static binary with CGO off, 0 API keys needed, 6 release targets, 0 errors in a 30-minute soak" width="880">
  </picture>
</p>

Clodex lets you run OpenAI's GPT/Codex models inside **Claude Code** using your existing ChatGPT subscription. You keep Claude Code's terminal UI, tool use, and agent loop, while a GPT model does the thinking on the other side.

It's a single static Go binary with no runtime dependencies, no OpenAI API keys, and no multi-provider router bolted on. Just one local proxy that translates cleanly between Claude Code and ChatGPT's Codex backend.

> [!TIP]
> **There's also a [Rust edition](https://github.com/Aotricx/Clodex-Rust).** Same behaviour, checked against this edition's outputs, in one std-only Rust binary with zero third-party crates: about 6× smaller, 4× lighter on memory and twice as fast to start, at the same throughput. [See the comparison](#go-vs-rust-edition).

Anthropic-to-Codex translation, streaming, and failure handling were adapted from [raine/claude-code-proxy](https://github.com/raine/claude-code-proxy) (MIT, © Raine Virta).

**Jump to:** [Who it's for](#who-its-for) · [Let your AI set it up](#just-point-your-ai-agent-at-this) · [How it works](#how-it-works) · [Why Clodex](#why-clodex-instead-of-another-proxy) · [Performance](#performance) · [Before you use it](#before-you-use-it) · [Manual setup](#manual-setup) · [Commands](#commands) · [Models](#models) · [Configuration](#configuration) · [Endpoints](#endpoints) · [Troubleshooting](#troubleshooting) · [Limitations](#limitations) · [Security](#security)

## Who it's for

If you like GPT models and don't care about your harness, try the Codex app. Clodex is for people who've built their workflow on Claude Code and want GPT models without leaving it:

- **Your setup carries over.** CLAUDE.md, hooks, skills, subagents, MCP servers, slash commands and permissions all keep working.
- **Use the ChatGPT plan you already pay for.** No API keys, no per-token bill.
- **Keep going when you hit Claude limits,** or pick the model per task, all in the same terminal.
- **Teams don't retrain.** Try GPT models without rolling out a second tool.

## Just point your AI agent at this

If you're here to run GPT inside Claude Code, you almost certainly already have a coding agent open. Don't bother downloading binaries, checking SHA-256 hashes, and editing your `PATH` by hand.

Paste this into Claude Code, Codex, Cursor, or whatever agent you use:

```text
Set up Clodex for me from https://github.com/Aotricx/Clodex.

1. Check my OS/architecture and confirm `claude` is on my PATH.
2. Download the matching binary and .sha256 file from the latest GitHub release
   (https://github.com/Aotricx/Clodex/releases/latest), verify the checksum,
   make it executable, and install it on my PATH as `clodex`
   (or build from source with the release workflow’s pinned Go toolchain if needed).
3. Run `clodex version` and `clodex auth status`.
4. If I'm not already authenticated (no ~/.codex/auth.json), stop and tell me
   to run `clodex auth login` (or `clodex auth device` if I'm on a headless box)
   so I can sign into ChatGPT myself.
5. Once auth is working, confirm everything is ready and give me the command
   to launch Claude Code through Clodex.
```

The agent can handle everything except clicking "Sign in" in your browser. Even better: if you're already logged into OpenAI's Codex CLI, Clodex reuses `~/.codex/auth.json` automatically, so you won't have to log in again.

If you'd rather do it by hand, jump to [Manual setup](#manual-setup).

## How it works

Think of Clodex like a **live interpreter on a phone call** between two people who don't speak the same language.

On one end of the call is **Claude Code**, which only speaks Anthropic's Messages API. On the other end is **ChatGPT's Codex backend** (`https://chatgpt.com/backend-api/codex`), which speaks OpenAI's Responses-style protocol and expects ChatGPT OAuth credentials (plus Codex CLI `0.177.3` headers).

Clodex sits in the middle on your laptop at `127.0.0.1:8484`:

```text
Claude Code --(Anthropic HTTP/SSE)--> Clodex --(Codex Responses HTTP/SSE)--> ChatGPT Codex backend
            <--(ordered reducer)-----        <--(real usage & errors)-------
```

1. Claude Code sends a request to `http://127.0.0.1:8484` thinking it's talking to `api.anthropic.com`.
2. Clodex unpacks that request (full conversation history, system prompt, tools, reasoning settings) and translates it into the exact stateless wire format (`store: false`) the pinned Codex CLI sends, authenticated with your `~/.codex/auth.json`.
3. As ChatGPT streams back text, tool calls, reasoning, token counts, or errors, Clodex translates every piece back into Anthropic's event format on the fly.

Claude Code thinks it's talking to Anthropic. ChatGPT thinks it's talking to the Codex CLI. Neither side has to know the other exists.

A sloppy interpreter paraphrases and drops details. Clodex runs both streaming and non-streaming responses through the same ordered reducer so tool arguments, stop sequences, token usage, and upstream errors come through accurately instead of turning into dropped fields or vague `500`s.

### `clodex claude` vs. `clodex serve`

- **`clodex claude`** is the one-command launcher. It checks whether Clodex is already listening on `127.0.0.1:8484` (verifying it's actually Clodex, not some other app on that port), starts it if not, points `ANTHROPIC_BASE_URL` at it, picks a model ID Claude Code accepts, sets auto-compaction to match the model's real context window, and starts `claude`.
- **`clodex serve`** runs just the proxy in the foreground if you want to manage Claude Code (or point another Anthropic-compatible client at it) yourself.

## Why Clodex instead of another proxy?

Most Claude Code proxies try to support everything at once: OpenAI, Gemini, DeepSeek, local Ollama models, and whatever else came out last week. That breadth has a predictable downside. Whichever backend the author uses daily works okay, and the rest "mostly work" until you're halfway through a real session and hit dropped tool arguments, guessed token counts, wrong compaction windows, or real rate-limit errors swallowed into a generic 500.

Clodex only does one pairing: ChatGPT Codex models inside Claude Code, using your ChatGPT subscription OAuth login. One backend, one wire format, one auth flow. Because the scope is small, the annoying parts actually get handled properly: streaming, tool-call and tool-result round-trips, reasoning effort, stop sequences, auto-compaction sizing, real usage counts, and real upstream errors.

That trade-off is on purpose. Clodex won't add API-key mode, a second provider, or unverified models. If you want a Swiss Army knife for ten providers, another proxy is a better fit. If you want Codex models in Claude Code to feel native instead of fragile, use this.

See [`docs/EVIDENCE.md`](docs/EVIDENCE.md) for what has been verified end to end against the live backend, and [Limitations](#limitations) for the known edges.

## Performance

Clodex is network-bound: the Codex backend's response time dominates every request, so the proxy's job is to add as little as possible and stay steady. Measured on an Apple M5 Max over loopback against a local fake Codex upstream, release build:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/soak-dark.svg">
  <img src="docs/assets/soak-light.svg" alt="Resident memory over a 30-minute soak: flat at about 43 MiB, zero errors" width="880">
</picture>

| Check | Result |
|---|---|
| **30-minute soak** | 102,875 requests, zero errors, memory flat at about 43 MiB |
| **240 concurrent clients** | about 31 ms added on top of the upstream (p50), 40 ms (p99), 705 requests/s |
| **Cancellation** | 50 of 50 mid-stream client disconnects tore down the upstream request |
| **Startup** | 24 ms from launch to listening |
| **Binary** | one static 22 MB binary per platform, no runtime dependencies |

### Go vs Rust edition

The [Rust edition](https://github.com/Aotricx/Clodex-Rust) was measured side by side with this one: same requests, same fake upstream, release builds ([method and raw numbers](https://github.com/Aotricx/Clodex-Rust/blob/main/docs/BENCHMARKS.md)).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/bench-dark.svg">
  <img src="docs/assets/bench-light.svg" alt="Rust vs Go: binary 3.8 vs 22.2 MB; peak memory 11.1 vs 43.8 MiB; warm startup 12.6 vs 24.0 ms; added latency p50 31.7 vs 30.9 ms and p99 42.7 vs 40.5 ms at 240 clients; throughput 700 vs 705 req/s" width="880">
</picture>

Both editions speak the same protocol to Claude Code and Codex, read the same `~/.codex/auth.json`, and use the same port and settings, so you can switch between them freely.

## Before you use it

- **Not affiliated.** Clodex is not affiliated with or endorsed by OpenAI or Anthropic. "Claude", "Claude Code", "ChatGPT", and "Codex" belong to their respective owners.
- **Your ChatGPT account carries the risk.** Clodex talks to the Codex backend from outside the official Codex CLI while using your ChatGPT OAuth credentials and the Codex CLI's public OAuth client ID and protocol headers. If OpenAI rate-limits, rejects requests, or takes action on accounts doing that, it lands on your account. OpenAI's terms govern what is permitted, not this repo.
- **Local machine only.** Clodex binds to IPv4 loopback (`127.0.0.1`), checks `Host` headers, and blocks cross-origin browser writes, but there's no auth on the local port. Any process on your machine can hit it and spend your subscription or inspect rate-limit state. See [Security](#security).

## Manual setup

You'll need Claude Code installed (`claude` on your `PATH`), an active ChatGPT subscription with Codex access, and credentials in `~/.codex/auth.json` (step 2 creates them if you don't already have them).

### 1. Install

Each [GitHub release](https://github.com/Aotricx/Clodex/releases/latest) includes six static binaries and matching `.sha256` checksum files:

- `clodex-darwin-arm64`, `clodex-darwin-amd64`
- `clodex-linux-arm64`, `clodex-linux-amd64`
- `clodex-windows-arm64.exe`, `clodex-windows-amd64.exe`

Download the pair for your machine, verify it, and put it on your `PATH`:

```sh
shasum -a 256 -c clodex-darwin-arm64.sha256   # Linux: sha256sum --check
chmod +x clodex-darwin-arm64
mv clodex-darwin-arm64 /usr/local/bin/clodex
```

To build from source, use the Go toolchain pinned in the release workflow. Local builds report `dev` when you run `clodex version`.

```sh
GOTOOLCHAIN=go1.26.12 go build -o clodex ./cmd/clodex
```

**Upgrading while a proxy is running:** stop and restart any older `clodex serve` process before launching Claude Code, or set `CLODEX_PORT` to a different port. The launcher checks that an existing proxy uses the same auth file path, so use separate ports if you juggle multiple `CODEX_HOME` profiles.

### 2. Sign in

`clodex claude` expects `~/.codex/auth.json` to exist. If you're already signed into the Codex CLI, you can skip this step. Otherwise, run one of:

```sh
clodex auth login    # browser PKCE login
clodex auth device   # headless device code (good for SSH / servers)
clodex auth status   # check credential source, masked account, plan, expiry
```

Both login flows write `~/.codex/auth.json` atomically with `0600` permissions in the standard Codex format, so the Codex CLI keeps working with it too.

### 3. Launch Claude Code

```sh
clodex claude
clodex claude --model gpt-6.3-astra:high:fast -- --print "Explain this repository"
```

Everything after `--` is passed straight through to `claude`, with one addition:

**Auto mode starts off.** Claude Code's auto permission mode needs a Claude model for its safety checks. They run either on Anthropic's servers (the `safeguards` request field and the `safeguard_results` it returns) or as separate classifier requests to a Claude model. A GPT backend can do neither, so Claude Code would stop at the first checked action with a "this session isn't eligible" dialog. Unless you choose a mode yourself, `clodex claude` passes `--settings '{"permissions":{"disableAutoMode":"disable"}}'` and prints one line saying so. Every other permission setting you have, such as `defaultMode: acceptEdits`, still applies, and actions go through Claude Code's normal permission prompts. If you pass your own `--settings`, Clodex passes `--permission-mode default` instead, because a second `--settings` would replace yours. To pick a mode, pass it after `--`, for example `clodex claude -- --permission-mode acceptEdits`. `--permission-mode auto` still works, but you get the dialog and Claude Code's own fallback classifier.

### 4. Or run the proxy standalone

`clodex serve` runs in the foreground, so start it in one terminal:

```sh
clodex serve --port 8484
```

Then point Claude Code at it from another:

```sh
export ANTHROPIC_BASE_URL=http://127.0.0.1:8484
export ANTHROPIC_AUTH_TOKEN=clodex-loopback-dummy   # required by Claude Code, not a secret
claude
```

## Commands

| Command | What it does |
| --- | --- |
| `clodex serve [--port N] [--debug-wire]` | Run the proxy in the foreground on `127.0.0.1`. `--port` overrides `CLODEX_PORT`; `--debug-wire` dumps every request/response pair, not just failures |
| `clodex auth login` | Browser PKCE sign-in; writes a Codex-compatible `~/.codex/auth.json` |
| `clodex auth device` | Headless device-code sign-in for machines without a browser |
| `clodex auth status` | Print credential source, masked account, plan, and token expiry |
| `clodex auth logout` | Remove the shared local `auth.json` file. This also signs the Codex CLI out of that profile. Remote tokens remain valid until revoked or expired. |
| `clodex claude [--model M] [--small-fast-model M] [-- <claude args>]` | Reuse or start the proxy, then launch Claude Code against it. `--model` sets the main model (`slug[:effort][:fast]`); `--small-fast-model` sets the model for Claude Code's cheap background calls; everything after `--` goes to `claude` untouched |
| `clodex version` | Print the build version |
| `clodex licenses` | Print embedded third-party attributions |
| `clodex help` | Print usage (also `--help`, `-h`) |

Environment variables are loaded first and CLI flags override them. `--port` and `--debug-wire` only exist on `serve`. `--model` and `--small-fast-model` only exist on `claude`, which rejects any other bare arguments before `--`. To run `clodex claude` on a non-default port, set `CLODEX_PORT`.

## Models

Pick a model with `clodex claude --model gpt-6.3-astra` or make it your default via `CLODEX_MODEL`.

Model IDs use the format `slug[:effort][:fast]`:
- **`:effort`** sets reasoning effort (for example `gpt-6.3-astra:high`).
- **`:fast`** requests priority service. It must come last and can consume more usage.

Clodex follows the [Codex `0.177.3` effort mapping](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/protocol/src/openai_models/reasoning_effort.rs). `ultra` maps to the model's advertised delegation effort (`xhigh` for GPT-6.3 Astra), falling back to `max`, while leaving tool orchestration to Claude Code. Astra's `persistent` preset maps to the Responses value `disabled` (`gpt-6.3-astra:persistent`) and does not change retry limits or enable server-side history storage.

Actual availability comes from your account's live catalog. When offline or falling back, Clodex ships with this embedded list:

| Slug | Default effort | Supported efforts | Active context |
| --- | --- | --- | ---: |
| `gpt-6.3-astra` | `low` | low, medium, high, xhigh, max, ultra, persistent | 272,000 |
| `gpt-6.2-sol` | `medium` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-6.2-astra` | `low` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-6.1-terra` | `low` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-reserve` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `gpt-6.1-sol` | `medium` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-6-astra` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-6-sol` | `medium` | low, medium, high, xhigh, max, ultra | 500,000 |
| `gpt-6-luna` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `gpt-5.6-sol` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-5.6-terra` | `medium` | low, medium, high, xhigh, max, ultra | 272,000 |
| `gpt-5.6-luna` | `medium` | low, medium, high, xhigh, max | 272,000 |
| `codex-auto-review` | `medium` | low, medium, high, xhigh, max | 272,000 |

Every fallback model supports `:fast`. They also advertise an 872,000-token maximum context window, while Clodex uses the active context column above to configure Claude Code's auto-compaction threshold.

A few model details worth knowing:
- **Built-in defaults:** `gpt-6.2-sol` for main turns and `gpt-6-luna:low` for small/fast calls. If your live catalog omits a built-in default, Clodex picks the highest-priority visible model instead. Explicitly configured models must exist in the catalog.
- **Model roles:** GPT-6.3 Astra is geared toward heavier reasoning work, and GPT-6.1 Terra is tuned for visual tasks and computer use. Clodex advertises Codex CLI `0.177.3` for discovery and inference (Astra requires `0.177.0`+, GPT-6.2 required `0.166.0`+, Terra required `0.159.0`+). Subscription catalogs can differ from the public OpenAI API. See [`docs/GPT6.md`](docs/GPT6.md).
- **See what your account actually has:** query a running proxy:

```sh
curl -s http://127.0.0.1:8484/v1/models | jq -r '.data[].id'
```

Clodex includes hidden models when the live catalog exposes them; the retired `gpt-5.5` is not in the fallback list.

- **Picker compatibility:** `clodex claude` passes `ANTHROPIC_MODEL` as a canonical GPT ID with a `[1m]` suffix (like `gpt-6.2-sol[1m]`), which current Claude Code strips automatically. `/v1/models` also lists reversible `anthropic-clodex-...[1m]` twin IDs for older pickers, and the proxy unwraps either back to the real catalog ID. That's just a picker shim, not a context expansion.
- **Direct audio blocks:** If you call `/v1/messages` directly on a model that advertises audio input, Clodex accepts inline WAV (`audio/wav`) and MP3 (`audio/mpeg`) `audio` blocks in user messages or tool results and estimates token counts from duration:

```json
{"type":"audio","source":{"type":"base64","media_type":"audio/wav","data":"BASE64_HERE"}}
```

## Configuration

| Variable | Default | What it controls |
| --- | --- | --- |
| `CLODEX_PORT` | `8484` | Loopback listen port |
| `CLODEX_MODEL` | `gpt-6.2-sol` | Default main model (`medium` effort by default) |
| `CLODEX_SMALL_FAST_MODEL` | `gpt-6-luna:low` | Default small/fast background model |
| `CLODEX_DEBUG_WIRE` | `false` | By default, redacted wire dumps are written to `~/.clodex/wire` only on failures. Set `true` (or pass `--debug-wire`) to record every request/response pair |
| `CLODEX_EMPTY_RETRIES` | `10` | Retries when upstream returns an empty completion |
| `CLODEX_TRANSIENT_RETRIES` | `3` | Retries on transient upstream failures |
| `CLODEX_RETRY_BASE_DELAY` / `CLODEX_RETRY_MAX_DELAY` | `250ms` / `5s` | Retry backoff floor and ceiling |
| `CLODEX_GLOBAL_RETRY_BUDGET` / `CLODEX_RETRY_BUDGET_WINDOW` | `100` / `1m` | Max retries allowed per window, and window length |
| `CLODEX_CIRCUIT_FAILURES` / `CLODEX_CIRCUIT_COOLDOWN` | `8` / `30s` | Consecutive failures before tripping the circuit breaker, and cooldown duration |

## Endpoints

All routes listen on `127.0.0.1` only and require no authentication.

| Route | Purpose |
| --- | --- |
| `GET /healthz` | Health and identity check used by `clodex claude` (status, service name, version and a hash of the auth file path) |
| `GET /status` | Auth summary, catalog source/freshness, rate limits, translation warnings, retry/breaker counters, active sessions, and latency ring buffer for the last 64 calls (`timing`: TTFT, total, upstream wait, first event, commit gate, attempt counts) |
| `GET /v1/models` | Catalog-derived model list (canonical GPT IDs plus carrier twins) |
| `GET /v1/models/{id}` | Metadata for a single model or variant |
| `POST /v1/messages` | Anthropic Messages endpoint (streaming or buffered, through one ordered reducer) |
| `POST /v1/messages/count_tokens` | Count text with `o200k_base` and estimate media offline using the current profile’s cached catalog or the embedded models |

A couple of API details:
- **No artificial output cap:** the Codex backend doesn't expose an output-token cap and rejects an output-limit field, so Clodex accepts Anthropic's `max_tokens` (logging a translation warning) instead of making up a number. Upstream output limits map to `stop_reason: max_tokens`, and content filters map to `stop_reason: refusal`.
- **Structured outputs & effort:** `/v1/messages` supports `output_config.format` with a Codex-compatible JSON Schema, strict function tools, and `output_config.effort`. An explicit effort suffix on the model ID overrides `output_config.effort`.

## Troubleshooting

| Problem | Why it happens | Fix |
| --- | --- | --- |
| `clodex claude requires credentials in <redacted>; run clodex auth login or clodex auth device first` | `clodex claude` refuses to launch without credentials (unlike `clodex serve`, which starts up and fails on the first request). Both respect `CODEX_HOME`. | Run `clodex auth login` or `clodex auth device`. |
| `foreign listener on Clodex port at http://127.0.0.1:8484` | Something else is already on that port and failed the `/healthz` identity check. Clodex won't reuse or kill it. | Stop whatever is using port 8484, or set `CLODEX_PORT` to a free port (`serve` also accepts `--port`). |
| `proxy did not become healthy within <timeout>` or `proxy exited before becoming healthy` | The background proxy `clodex claude` tried to spawn never came up or crashed on boot. | Run `clodex serve --port <N>` directly in a terminal to see the startup error. |
| `find claude executable: ...` | `claude` isn't on your `PATH`. | Install Claude Code or fix your `PATH`. |
| `claude exited: exit status N` | Claude Code itself exited non-zero (`clodex claude` mirrors its exit code). | Check Claude Code's own error output above that line. |
| `POST /v1/messages` returns `invalid_request_error` (e.g. `messages[1].role must be...`) | The incoming request body doesn't match the expected Messages schema. | The error points to the exact JSON path (`messages[N].field`); fix that field. |
| `[claude-code:unrecognized_model] {"model":"gpt-...` on stderr in `--print` runs | Claude Code prints this for any model ID it doesn't know. It is a diagnostic on stderr only, and stdout and the session are unaffected. Hiding it would mean giving Claude Code a Claude model ID, which would be false. | Ignore it, or redirect stderr (`2>/dev/null`). |
| Missing model/effort, or list looks stale | Live catalog discovery failed and Clodex silently fell back to its cached copy or the compiled offline list. | Inspect `catalog.source` via `curl -s http://127.0.0.1:8484/status` (`"live"` vs. a fallback). |

## Limitations

Things you can actually notice in day-to-day use. For the full verification ledger, see [`docs/EVIDENCE.md`](docs/EVIDENCE.md).

- **Stop sequences delay interleaved blocks.** When stop sequences are set, later interleaved blocks wait for earlier ones to close so a stop match cleanly discards them in both streaming and buffered modes.
- **`message_start` reports zero usage.** Codex only gives authoritative token usage at the end of a turn.
- **Long reasoning-only starts can look quiet.** Clodex holds back the first downstream bytes until semantic output arrives so a failed retry can still return an honest `503`. No keepalive pings are sent during that wait.
- **Remote image URLs count as plain URL text.** Offline token counting doesn't fetch remote images to measure dimensions. Inline base64 images are measured using Codex's 32-pixel patch geometry.
- **Parallel tool calls bypass Responses Lite.** The Codex backend rejects Responses Lite unless `parallel_tool_calls` is `false`. Any request that includes tools without `disable_parallel_tool_use` automatically uses the full Responses protocol so parallel tool calls work on every model. Requests with no tools (or with parallel tool use disabled) still use Lite. Clodex allows parallel calls, though the model itself still decides whether to issue them in parallel or one at a time.

## Security

Clodex binds only to IPv4 loopback (`127.0.0.1`), only accepts `Host` headers for `127.0.0.1` and `localhost`, and blocks cross-origin browser writes. Local processes on the same machine are trusted and can reach the port without a secret (`ANTHROPIC_AUTH_TOKEN=clodex-loopback-dummy` is just a placeholder so Claude Code is happy). Don't tunnel or expose the port off your machine.

Wire dumps under `~/.clodex/wire` redact recognizable credentials, account IDs, media payloads, attachment URLs and streamed output fragments. Prompts, tool data and complete model replies can still contain sensitive information. Keep these files private and review them before sharing.

## Credits and license

- [raine/claude-code-proxy](https://github.com/raine/claude-code-proxy) (MIT, © Raine Virta): source of the adapted Anthropic-to-Codex translation, streaming, and failure-handling behavior.
- [OpenAI Codex CLI](https://github.com/openai/codex) `rust-v0.144.6` (Apache-2.0): source of the adapted structural, encrypted-payload, and image token-estimation rules.

Full third-party notices live in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md) and are also compiled into the binary (`clodex licenses`).

Clodex is licensed under the MIT License (© 2026 Kunaii). See [`LICENSE`](LICENSE).
