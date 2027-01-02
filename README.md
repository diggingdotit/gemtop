# gemtop — Terminal Capacity Monitor & Local Gateway for Google Gemini API

[![GitHub Repository](https://img.shields.io/badge/GitHub-diggingdotit%2Fgemtop-blue?logo=github)](https://github.com/diggingdotit/gemtop)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go)](https://golang.org)
[![License](https://img.shields.io/badge/License-Apache%202.0-emerald.svg)](LICENSE)

> **Zero-install, real-time terminal capacity monitor, quota tracker, and local reverse proxy gateway for the Google Gemini API.**  
> Built with 100% Go Standard Library (`CGO_ENABLED=0`, zero external dependencies). Fully compliant with v1.20270102.1 specification.  
> **Repository:** [https://github.com/diggingdotit/gemtop](https://github.com/diggingdotit/gemtop)

## Contents

1. [Architecture](#architecture)
2. [30-Second Quickstart & Pre-Compiled Releases](#quickstart)
3. [Environment Configuration & Quick Verification](#configuration)
4. [Options & CLI Flags](#cli-flags)
5. [Diagnostic & Troubleshooting Matrix](#troubleshooting)
6. [IDE & Coding Assistant Integrations](#integrations)
7. [Local Telemetry Endpoints & `~/.gemtop.json`](#telemetry-and-config)
8. [Interactive Terminal Keybindings](#keybindings)
9. [Where to Find Your Exact Google Gemini Quotas & Limits](#quotas)
10. [Security, Privacy & Zero-Trust Guarantees](#security)

---

<a id="architecture"></a>
<p align="center">
  <img src="docs/architecture.svg" alt="gemtop Architecture — Local Gateway & Capacity Monitor" width="720">
</p>

---

<a id="quickstart"></a>

## 🚀 30-Second Quickstart & Pre-Compiled Releases

Because `gemtop` is strictly **zero-phone-home** at runtime (it never checks for updates on startup), use one of the standard install/upgrade options below:

### Option A: Install or Upgrade in 1 Command *(`go install` or `mise`)*

```bash
# With Go 1.26+ (installs or upgrades via Go-safe CalVer v1.YYYYMMDD.N)
go install github.com/diggingdotit/gemtop/cmd/gemtop@latest

# With mise (downloads prebuilt GitHub Release binary — no Go required)
mise use -g github:diggingdotit/gemtop
# Upgrade later: mise upgrade
```

> **New to `mise`?** [mise](https://mise.jdx.dev/) is a lightweight, cross-platform tool manager that downloads and updates prebuilt command-line tools for you automatically without needing Go or Homebrew.

### Option B: Download Pre-Compiled Binary & Verify SHA256 *(No Go Required)*

Standalone binaries (`darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`) and SHA256 checksum manifests are published on [GitHub Releases](https://github.com/diggingdotit/gemtop/releases):

```bash
VERSION="v1.20270102.1"
PLATFORM="darwin-arm64" # Options: darwin-arm64, darwin-amd64, linux-amd64, linux-arm64

# 1. Download binary and checksum manifest
curl -fsSLO "https://github.com/diggingdotit/gemtop/releases/download/${VERSION}/gemtop-${PLATFORM}"
curl -fsSLO "https://github.com/diggingdotit/gemtop/releases/download/${VERSION}/checksums.txt"

# 2. Verify SHA256 integrity checksum (Linux: sha256sum -c checksums.txt --ignore-missing)
shasum -a 256 -c checksums.txt --ignore-missing
# Output: gemtop-darwin-arm64: OK

# 3. (Optional) Verify SLSA Build Provenance attestation via GitHub CLI (v1.20261224.1+)
gh attestation verify "gemtop-${PLATFORM}" --repo diggingdotit/gemtop

# 4. Grant execution permissions & launch
chmod +x "gemtop-${PLATFORM}"
./"gemtop-${PLATFORM}"
```

### Option C: Build from Source *(Go 1.26+, `CGO_ENABLED=0`)*

```bash
# 1. Clone repository & enter directory
git clone https://github.com/diggingdotit/gemtop.git
cd gemtop

# 2. Build natively using Go (zero external dependencies)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o gemtop ./cmd/gemtop

# 3. Launch proxy & terminal dashboard
./gemtop
```

### Optional: Put `gemtop` on Your `PATH` *(No `sudo` Required)*

To run `gemtop` from any directory, move the binary into a user-owned folder such as `~/bin` (or `~/.local/bin`):

```bash
mkdir -p ~/bin
mv "gemtop-${PLATFORM}" ~/bin/gemtop   # or: cp gemtop ~/bin/gemtop (if built from source)
```

If `~/bin` is not already in your `PATH`, add this line to your `~/.zshrc` (macOS) or `~/.bashrc` (Linux), then open a new terminal:

```bash
export PATH="$HOME/bin:$PATH"
```

---

<a id="configuration"></a>

## 🔑 Environment Configuration & Quick Verification

> **Need a Gemini API key?** Create or copy your key in [Google AI Studio](https://aistudio.google.com/app/apikey), or see Google's official [Gemini API Keys guide](https://aistudio.google.com/docs/api-key) for setup and billing details.

### 1. Set Environment Variables

Configure your API key and point client tools to `localhost:8080` (run in your current shell, or add to `~/.zshrc` / `~/.bashrc` and open a new terminal):

```bash
# Add to your ~/.zshrc or ~/.bashrc:
export GEMINI_API_KEY="your-gemini-api-key"
export GOOGLE_GEMINI_BASE_URL="http://localhost:8080"
```

### 2. Verify Pipeline in 1 Command

In another terminal window, verify live traffic streaming through `gemtop`:

```bash
# Connectivity & Model Listing
curl "http://localhost:8080/v1beta/models?key=$GEMINI_API_KEY"

# Local Health & Live JSON Telemetry (served locally, never proxied upstream)
curl -s http://localhost:8080/__gemtop/health
curl -s http://localhost:8080/__gemtop/status

# Generative Inference Test (gemini-4-hydrogen — works on Free & Paid tiers)
curl -X POST "http://localhost:8080/v1beta/models/gemini-4-hydrogen:generateContent?key=$GEMINI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"parts":[{"text":"Explain quantum computing in one sentence."}]}]}'
```

---

<a id="cli-flags"></a>

## ⚙️ Options & CLI Flags

Both single-dash (`-flag`) and double-dash (`--flag`) forms are accepted interchangeably at runtime (via Go's stdlib `flag` package; short flags are not clustered, e.g. use `-w -n` rather than `-wn`).

| Flag | Type | Description |
| :--- | :--- | :--- |
| **`-a`**, `--auto-port` | `bool` | Automatically bind to the next available loopback port if target port is already in use *(default: `false`)* |
| **`-c`**, `--config` | `string` | Path to unified configuration JSON *(default: `~/.gemtop.json`)* |
| **`-f`**, `--profiles-file` | `string` | Path to legacy custom profiles JSON, optional *(default: `~/.gemtop-profiles.json`)* |
| **`-h`**, `--help` | `bool` | Show grouped CLI usage help and exit `0` *(default: `false`)* |
| `--init-config` | `bool` | Write default configuration JSON to `--config` path (`0600`, refuses to overwrite) and exit *(default: `false`)* |
| **`-l`**, `--plain` | `bool` | Non-interactive accessible plain stream log mode, ideal for CI/CD and screen readers *(default: `false`)* |
| **`-n`**, `--no-color` | `bool` | Strips all ANSI colors; activates monochrome layout *(default: `false`)* |
| **`-o`**, `--override` | `string` | Ad-hoc limit override, e.g. `-o "gemini-4-neon:rpm=30"` *(default: `""`)* |
| **`-p`**, `--port` | `int` | Local loopback port `localhost:<port>` *(default: `8080`)* |
| **`-P`**, `--profile` | `string` | Active quota profile: `paid`, `free`, or custom profile name *(default: `paid`)* |
| **`-r`**, `--reset-state` | `bool` | Start with a clean session state and clear any persisted state file *(default: `false`)* |
| **`-s`**, `--state-file` | `string` | Custom path to session state JSON file *(default: `~/.gemtop-state[-<port>].json`)* |
| **`-t`**, `--target` | `string` | Target upstream URL *(default: `https://generativelanguage.googleapis.com`)* |
| **`-T`**, `--timeout` | `int` | Upstream response header timeout in seconds *(default: `60`)* |
| **`-u`**, `--usage-log` | `string` | Append-only `0600` JSONL path for numeric completion telemetry *(default: `""`)* |
| **`-U`**, `--agy-usage-interval` | `int` | Poll interval in seconds for `agy usage --output-format json`; `min 5`, `0` disables *(default: `15`)* |
| **`-v`**, `--version` | `bool` | Print `gemtop` version and exit *(default: `false`)* |
| **`-w`**, `--watch-antigravity` | `bool` | Passively tail local Antigravity `transcript.jsonl` files for live token usage; `-w=false` to disable *(default: `true`)* |

---

<a id="troubleshooting"></a>

## 🛠️ Diagnostic & Troubleshooting Matrix

Common HTTP issues and 1-line self-service resolutions:

| Symptom / Error | Root Cause | 1-Line Fix / Solution |
| :--- | :--- | :--- |
| **HTTP 403 `PERMISSION_DENIED`**<br>`Unregistered callers` | Client omitted `?key=` query parameter or `x-goog-api-key` header. | Pass `?key=$GEMINI_API_KEY` or export `GEMINI_API_KEY` in shell before starting `./gemtop` (auto-injects for local loopback). |
| **HTTP 429 `RESOURCE_EXHAUSTED`**<br>`Rate limit ceiling reached` | Quota exceeded on current model for RPM/TPM/RPD limits. | Press `[p]` in terminal dashboard to switch profile from `paid` to `custom`, or use `-override="gemini-4-neon:rpm=1000"`. |
| **Connection Refused**<br>`curl: (7) Failed to connect` | `gemtop` proxy server is not running on port 8080. | Launch `./gemtop -port=8080` or verify port availability with `lsof -i :8080`. |
| **Garbled Terminal / Screen Drift** | Terminal window resized or ANSI sequences interrupted. | Press `[Ctrl+L]` to force screen redraw, or run `./gemtop -plain` for accessible plain text streaming log mode. |
| **Antigravity Quota Fallback**<br>`agy CLI not found` / `timed out` / `BYOK / unauthenticated` / `unavailable` | `agy` is missing from `PATH`, `agy usage --output-format json` exceeded the `5s` timeout, Antigravity is using BYOK, or returned an unexpected format. | Local `transcript.jsonl` burn tracking continues automatically. Run `agy usage --output-format json` to inspect CLI status, or pass `-U 0` (`"antigravity_usage_poll_seconds": 0`) to silence CLI polling. |

---

<a id="integrations"></a>

## 💻 IDE & Coding Assistant Integration Cards

Direct client traffic from your favorite AI coding extensions and SDKs through `gemtop` to track real-time token spend:

| Extension / Tool | Configuration File | Setting / Variable |
| :--- | :--- | :--- |
| **Google Antigravity** *(CLI, App, IDE, Subagents)* | Zero client changes (passive JSONL watcher) | Launch `./gemtop -w` / `./gemtop --watch-antigravity` (or `"watch_antigravity": true` in `~/.gemtop.json`) |
| **Gemini CLI (`gemini-cli`)** *(API Key auth)* | Shell Environment | `export GOOGLE_GEMINI_BASE_URL="http://localhost:8080"` |
| **VS Code / Cursor / Windsurf** | Project `.env` | `GOOGLE_GEMINI_BASE_URL=http://localhost:8080` |
| **Continue.dev** | `~/.continue/config.json` | `"apiBase": "http://localhost:8080"` |
| **Cline / Roo Code** | Extension Settings | Provider: **Gemini**, Base URL: `http://localhost:8080` |
| **Python SDK (`google-genai`)** | Shell Environment | `export GOOGLE_GEMINI_BASE_URL="http://localhost:8080"` |
| **Node.js (`@google/genai`)** | Shell Environment or Client Constructor | `export GOOGLE_GEMINI_BASE_URL="http://localhost:8080"` or `new GoogleGenAI({ httpOptions: { baseUrl: "http://localhost:8080" } })` |
| **Local Web Dev Servers** *(Vite, Next.js, React)* | Browser `fetch()` | Point to `http://localhost:8080` — loopback `OPTIONS` CORS preflights handled locally (`localhost`, `127.0.0.1`, `::1`) |

### Snippet Examples:

#### A. VS Code / Cursor Project `.env`:

```env
GEMINI_API_KEY=your-gemini-api-key
GOOGLE_GEMINI_BASE_URL=http://localhost:8080
```

#### B. Continue.dev (`~/.continue/config.json`):

```json
{
  "models": [
    {
      "title": "Gemini 4 Neon (via gemtop)",
      "provider": "gemini",
      "model": "gemini-4-neon",
      "apiKey": "your-api-key",
      "apiBase": "http://localhost:8080"
    }
  ]
}
```

#### C. Python SDK (`google-genai`):

```python
from google import genai
from google.genai import types

client = genai.Client(
    api_key="your-gemini-api-key",
    http_options=types.HttpOptions(base_url="http://localhost:8080")
)
```

#### D. Node.js / TypeScript SDK (`@google/genai`):

```typescript
import { GoogleGenAI } from '@google/genai';

const ai = new GoogleGenAI({
  apiKey: process.env.GEMINI_API_KEY,
  httpOptions: {
    baseUrl: 'http://localhost:8080',
  },
});
```

---

<a id="telemetry-and-config"></a>

## 📊 Local Telemetry Endpoints & Custom Config (`~/.gemtop.json`)

### Local Health & JSON Telemetry (`/__gemtop/health` & `/__gemtop/status`)

Query live gateway state directly from shell scripts, `tmux`, SketchyBar, or local dashboards without proxying upstream or inflating RPD counters:

```bash
# Lightweight readiness probe
curl -s http://localhost:8080/__gemtop/health
# {"status":"ok","version":"1.20270102.1","port":8080,"uptime_seconds":142}

# Live JSON snapshot (cost velocity, 10m spend guard, model RPM/TPM, and official agy /usage pools)
curl -s http://localhost:8080/__gemtop/status | jq '{spend_usd: .estimated_cost_usd, spend_10m: .spend_10m_usd, agy: .antigravity_quotas.groups}'
```

### Append-Only Usage Log (`-u` / `--usage-log`)

Passing `-u ~/.gemtop-usage.jsonl` appends one compact, `0600` owner-only JSONL record per completed proxy or Antigravity turn (strictly numeric metadata — never API keys, prompts, responses, or local paths):

```json
{"ts":"2026-12-27T14:22:05Z","source":"proxy","profile":"paid","model":"gemini-4-neon","status_code":200,"prompt_tokens":1840,"output_tokens":420,"thoughts_tokens":160,"cached_tokens":1200,"total_tokens":2420}
```

* **Fields:** `ts` (UTC RFC3339), `source` (`"proxy"` or `"antigravity"`), `profile`, `model`, `status_code`, `prompt_tokens`, `output_tokens`, `thoughts_tokens` *(omitted when `0`)*, `tool_use_prompt_tokens` *(omitted when `0`)*, `cached_tokens`, `total_tokens`.
* **Example `jq` summary:** `jq -s 'group_by(.model) | map({model: .[0].model, reqs: length, tokens: (map(.total_tokens) | add)})' ~/.gemtop-usage.jsonl`

### Optional `~/.gemtop.json` Overlay

`gemtop` ships with embedded defaults for Gemini 4 (Carbon, Neon, Hydrogen), Gemini Helium, active Gemini 3.x Flash/Flash-Lite, and Gemini 2.5 Flash-Lite models and needs no config file. Precedence is **`CLI flags > ~/.gemtop.json > embedded defaults`**, and `~/.gemtop.json` is a **sparse overlay** (`0600` enforced automatically) — you only need to include the keys you want to override:

```json
{
  "default_profile": "free"
}
```

Or generate a full starter file with `gemtop --init-config`.

#### `~/.gemtop.json` Reference

| Field | Type | Description |
| :--- | :--- | :--- |
| `port` | `int` | Localhost loopback proxy port `1..65535` *(default: `8080`)* |
| `target` | `string` | Upstream Gemini API base URL (`http`/`https`, no userinfo/fragment) *(default: `https://generativelanguage.googleapis.com`)* |
| `api_key` | `string` | Fallback Gemini API key used when clients omit auth, same-origin loopback only *(default: `""`)* |
| `refresh_interval_ms` | `int` | TUI redraw cadence in milliseconds *(default: `1000`)* |
| `default_profile` | `string` | Startup quota profile: `"paid"`, `"free"`, or a key under `profiles` *(default: `"paid"`)* |
| `default_sort_by` | `string` | Startup model table sort order: `"tokens"`, `"requests"`, or `"cost"` *(default: `"tokens"`)* |
| `timeout_seconds` | `int` | Upstream HTTP request timeout in seconds *(default: `60`)* |
| `watch_antigravity` | `bool` | Enable passive Antigravity JSONL transcript watching; `false` disables *(default: `true`)* |
| `antigravity_week_start` | `string` | Optional weekly anchor, e.g. `"Thu 14:00 UTC"` *(default: `""`)* |
| `antigravity_usage_poll_seconds` | `int` | `agy usage --output-format json` poll interval; `0` disables, min `5` *(default: `15`)* |
| `antigravity_warn_thresholds` | `object` | Optional warn % used triggers (`gemini_5h_used_pct`, `claude_5h_used_pct`, `weekly_used_pct`); auto-escalates to `[CRIT]` at `>= 90%`, or `>= 95%` when warn `>= 90%` *(default: `{}`)* |
| `usage_log` | `string` | Optional path to append `0600` structured JSONL usage records; disabled when empty *(default: `""`)* |
| `spend_10m_warn_usd` | `float` | Optional 10-minute rolling spend warning threshold in USD; `0` disables *(default: `0`)* |
| `allowed_hosts` | `[]string` | Extra loopback `Host` header entries permitted by the proxy *(default: `["localhost","127.0.0.1","::1"]`)* |
| `pricing` | `object` | Per-model pricing overrides: `input_per_1m`, `cached_input_per_1m`, `output_per_1m` *(default: embedded)* |
| `profiles` | `object` | Named quota profiles: `description`, optional `api_key`, `models` map of `rpm`/`tpm`/`rpd` *(default: embedded)* |

Illustrative overlay combining custom limits, pricing overrides, and alert thresholds (all fields optional):

```json
{
  "port": 8080,
  "default_profile": "custom",
  "timeout_seconds": 60,
  "spend_10m_warn_usd": 8.0,
  "watch_antigravity": true,
  "antigravity_usage_poll_seconds": 15,
  "antigravity_week_start": "Thu 14:00 UTC",
  "antigravity_warn_thresholds": {
    "gemini_5h_used_pct": 80,
    "claude_5h_used_pct": 70,
    "weekly_used_pct": 85
  },
  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],
  "pricing": {
    "gemini-4-neon": { "input_per_1m": 3.0, "cached_input_per_1m": 0.15, "output_per_1m": 15.0 }
  },
  "profiles": {
    "custom": {
      "description": "My Google AI Studio Tier",
      "models": {
        "gemini-4-neon": { "rpm": 1000, "tpm": 4000000, "rpd": 0 }
      }
    }
  }
}
```

---

<a id="keybindings"></a>

## ⌨️ Interactive Terminal Keybindings

While `gemtop` is running in your terminal, press any of these keys:

| Key | Action | Description |
| :---: | :--- | :--- |
| `[Space]` | **Pause / Resume** | Pauses visual rendering while metric accumulation continues in background. |
| `[p]` | **Cycle Quota Profile** | Toggles between `paid`, `free`, and `custom` profile settings (`free` shows `$0.00` spend + list savings). |
| `[s]` | **Cycle Metric Sorting** | Cycles model ranking by **Tokens** ➔ **Requests** ➔ **Cost ($)**. |
| `[v]` | **Cycle View Density** | Cycles layout density between `Auto` (height-adaptive), `Compact`, and `Detailed` (bottleneck bar + 4-way token split). |
| `[↑/↓]` / `[j/k]` | **Scroll Active Models** | Scrolls the focused model table when more models are active than fit on screen. |
| `[Tab]` | **Switch Scroll Focus** | Moves `[↑/↓]` / `[j/k]` scroll focus between the AI Studio API table and the Antigravity table when both overflow. |
| `[l]` | **Quotas & Billing Explainer** | Displays AI Studio vs. Antigravity quota differences (including BYOK) and official Google portal links. |
| `[c]` | **Clear Session Data** | Resets active models, counters, and sliding windows, and flushes cleared state to disk. |
| `[h]` / `[?]` | **Toggle Help Overlay** | Displays keybinding summary and metric definitions in terminal. |
| `[Ctrl+L]` | **Force Screen Redraw** | Immediately redraws the dashboard without altering counters. |
| `[q]` / `Ctrl+C` | **Clean Exit** | Flushes state to `~/.gemtop-state.json`, restores cursor and TTY attributes. |

---

<a id="quotas"></a>

## 🔍 AI Studio API vs. Antigravity Quotas & Billing Explainer

Google AI Studio (Gemini Developer API) and Google Antigravity use **completely separate quota and billing pools**—so `gemtop` displays them in **two strictly separate sections on one adaptive screen** (idle tracks collapse to a single status line, and visible model counts & verbosity scale dynamically with terminal height) with **zero combined aggregation**:

| Surface / Sign-In Mode | Billing & Quota Pool | Limit Dimensions | Shared with AI Studio API Key? |
| :--- | :--- | :--- | :--- |
| **Google AI Studio (Web UI)** *(Browser Google Login)* | Free daily web allowance (`aistudio.google.com`) | Independent daily web usage limits *(not proxied by `gemtop`)* | **No — independent** of API key & Antigravity. |
| **Google AI Studio (Gemini Developer API)** *(Tracked live by `gemtop`)* | Per-GCP-project API tier (Free / Paid Tier 1–3) | **RPM / TPM / RPD** (60s rolling + 00:00 Pacific reset; Paid also has rolling 10-min spend limit; **no weekly quota**) | *(Baseline AI Studio pool)* |
| **Antigravity — Personal Account** *(Free / AI Plus / AI Pro / AI Ultra — Also tracked live by `gemtop`)* | Google One subscription baseline quota (+ optional AI Credit overages on paid Pro/Ultra) | **5-hour & weekly** resets (Pro/Ultra) or **weekly** (Free/Plus) | **No — separate.** |
| **Antigravity — Google Workspace** *(Team Standard / Team Premium / Workspace PAYG / Starter)* | Per-seat Gemini for business entitlement or org Workspace prepaid AI credits | Team / Workspace quota (no consumer 5h/weekly countdown bars; managed in `gemini.admin.google.com`) | **No — separate.** |
| **Antigravity — Personal BYOK** *(Bring Your Own Gemini API Key)* | Your personal Google AI Studio Gemini API key | **RPM / TPM / RPD** on that AI Studio project | **YES — shared.** |
| **Antigravity — GCP Pay As You Go** | Cloud Billing on your GCP project (Vertex AI API) | Vertex AI project quotas | **Separate quota surface** (Vertex AI vs. AI Studio). |

* **Cost Math, Caching & Hot Burn:** AI Studio tracks a 4-way token split (**Uncached Input**, **Cached Read** at ~95% USD discount while still counting 1:1 toward **TPM**, **Visible Output**, and **Thinking** billed at output rate), surfacing live **`$/hr`**, **10m Spend** guard, **Cache Saved**, **`HOT+X%`** spike detection, and estimated **Time-to-Limit Runway**.
* **Paid-Only Models & Rolling 10-Minute Spend Limits:** On the Gemini Developer API, **`gemini-4-carbon`** and **`gemini-4-neon`** are **Paid-only** (omitted from the embedded `free` profile). In addition to per-model RPM/TPM/RPD limits, Paid Tier 1 and Tier 2 projects enforce a project-wide **rolling 10-minute spend cap** — `gemtop`'s `10m Spend` readout tracks this live (see Google's [Rate Limits docs](https://aistudio.google.com/docs/rate-limits)).
* **Official Antigravity Quotas (`agy /usage` + Local Burn):** When `-w` is active, `gemtop` polls `agy usage --output-format json` non-blockingly every **15s** (configurable via `"antigravity_usage_poll_seconds"` or `-U`, `min 5s`, `0` to disable CLI subprocess polling) to display the **Gemini pool** and **Claude pool** (when reported by `agy usage`) `5h` and `Weekly` remaining % bars and reset countdowns alongside local `transcript.jsonl` burn rates (`tok/m` & cache efficiency). When the `agy` CLI is absent or using BYOK, `gemtop` shows an explicit fallback notice while continuing local transcript burn tracking.
* **Official Google AI Studio & Cloud Quota portals:**

1. **Google AI Studio (Live Rate Limits Dashboard)**: [https://aistudio.google.com/rate-limit](https://aistudio.google.com/rate-limit)  
   *Inspect your exact project-level Gemini 4 RPM, TPM, and RPD allocations for your current billing tier.*
2. **Google AI Studio (API Keys & Billing Setup)**: [https://aistudio.google.com/app/apikey](https://aistudio.google.com/app/apikey)  
   *Inspect whether your API key is on the Free Tier or Pay-as-you-go, and manage linked Google Cloud project billing.*
3. **Google Cloud Console (IAM & Quotas)**: [https://console.cloud.google.com/iam-admin/quotas?service=generativelanguage.googleapis.com](https://console.cloud.google.com/iam-admin/quotas?service=generativelanguage.googleapis.com)  
   *View project-level quotas and submit requests for Quota Increases (e.g. 10,000 RPM).*
4. **Official Gemini Pricing & Rate Limits Reference**: [https://aistudio.google.com/docs/pricing](https://aistudio.google.com/docs/pricing) & [https://aistudio.google.com/docs/rate-limits](https://aistudio.google.com/docs/rate-limits)  
   *Official Google documentation detailing standard tier allocations, rolling 10-minute spend limits, and token pricing.*

Inside `gemtop`, simply press `[l]` at any time to view the quota explainer and these URLs directly in your terminal.

---

<a id="security"></a>

## 🛡️ Security, Privacy & Zero-Trust Guarantees

* **Loopback Binding Only:** Binds strictly to `localhost:<port>` (`127.0.0.1` / `::1`). Never opens external listening sockets (`0.0.0.0`).
* **Anti-CSRF & Loopback CORS:** Rejects unauthorized cross-origin requests bearing non-loopback `Origin` (outside loopback and explicitly configured `allowed_hosts`) or `Sec-Fetch-Site: cross-site` headers, while handling `OPTIONS` preflights (`204 No Content`), echoing `Access-Control-Allow-Origin`, and allowing ambient API key injection only for verified loopback and `allowed_hosts` origins.
* **Local Telemetry Endpoints:** Exposes `/__gemtop/health` and `/__gemtop/status` behind the same loopback security guards for scripts, `tmux`, SketchyBar, and editor status bars without proxying upstream or mutating usage counters.
* **Credential Masking:** Query string API keys (`?key=...`) are sanitized in logs, error outputs, and TUI metrics (`key=[REDACTED]`).
* **Terminal Injection Shield:** Strips control characters (C0/C1), Unicode Bidi Overrides, and unsafe line breaks from model output streams.
* **Passive Read-Only Antigravity Watcher:** When `-w` / `--watch-antigravity` is enabled, transcripts (`~/.gemini/antigravity*/brain/*/.system_generated/logs/transcript.jsonl`) are opened strictly read-only via `os.OpenRoot` (`O_NOFOLLOW`, blocking symlinks and non-regular files) with a `256 KB` bounded line reader—extracting only model IDs and numeric token counts while never storing, logging, or exposing prompt text or filesystem paths.
* **Append-Only JSONL Usage Export (`-u` / `--usage-log`):** Optional `0600` owner-only JSONL completion log confined via `os.OpenRoot` (blocking symlinks and traversal) recording strictly UTC timestamps, source, sanitized model/profile IDs, HTTP status, and numeric token counts.
* **Supported Go Toolchain Floor (`Go 1.26+`):** Requires Go `1.26+` to enforce an actively security-patched Go runtime (Go's two-release support window) and OS-level `os.OpenRoot` filesystem confinement.
* **Atomic State Flushing:** Atomic POSIX `0600` owner-only file writes for `~/.gemtop-state.json` and `~/.gemtop.json`.
* **Automated CI Security Gates:** Every push/PR and weekly schedule runs `govulncheck` (Go stdlib CVE reachability), `gosec` (Go SAST), and `gitleaks` (full-history secret scanning) with 40-char SHA-pinned GitHub Actions.
