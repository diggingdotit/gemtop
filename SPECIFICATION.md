# gemtop — Specification v0.8.7 (POSIX Unix, Multi-Instance Isolation & Version-Agnostic Model Lifecycle)

A zero-install, real-time terminal capacity monitor, local gateway, and quota governance proxy for the Google Gemini API.

---

## Section 1: Project Overview & Engineering Standards

* **Binary Name:** `gemtop`
* **Repository:** [https://github.com/diggingdotit/gemtop](https://github.com/diggingdotit/gemtop)
* **Implementation Language:** Go 1.22+
* **Dependencies:** Strictly 100% Go standard library (`go.mod` has zero external dependencies; compiles with `CGO_ENABLED=0`).
* **Target Platforms:** POSIX Unix systems — macOS Apple Silicon (`darwin-arm64`), macOS Intel (`darwin-amd64`), Linux (`linux-amd64`, `linux-arm64`).
* **License:** Apache License 2.0 (`LICENSE`).
* **Distribution Mechanics:** Source compilation (`go build -ldflags="-s -w" -o gemtop ./cmd/gemtop`) and pre-compiled standalone Go binary releases accompanied by SHA256 integrity checksums (`checksums.txt`).
* **Standard Go Project Layout (`cmd/`, `internal/`, `tests/`):**
  * `cmd/gemtop/`: Composition root and main application entrypoint (`main.go`, `main_test.go`).
  * `internal/config/`: Configuration models, embedded defaults, user overlay (`~/.gemtop.json`), drift detector, and permission checks (`0600`).
  * `internal/proxy/`: Reverse proxy engine (`httputil.ReverseProxy.Rewrite`), bounded 64 KB tail stream tap, host/origin security guards.
  * `internal/stats/`: In-memory metrics engine, rolling 60s windows, 5m churn tracking, atomic disk persistence with `fsync`, and Pacific midnight rollover.
  * `internal/terminal/`: POSIX terminal control, dimensions (`TIOCGWINSZ`), raw mode, restore hooks, and terminal string sanitization.
  * `internal/tui/`: ANSI text UI rendering, WCAG double-encoded status badges, sparklines, screen formatters, and interactive keypress navigation.
  * `tests/`: Multi-package integration tests (`integration_test.go`) and compiled-binary E2E tests (`e2e_test.go`).
  * *Unit test co-location:* Unit tests are strictly co-located alongside domain implementations inside `internal/<pkg>/` per standard Go compiler visibility rules (allowing white-box access to package internals), whereas multi-package integration and system-level tests are segregated under `tests/` as external black-box consumers.
* **Style Guide Conformance:** Follows the [Google Go Style Guide](https://google.github.io/styleguide/go/) (Style Decisions & Best Practices):
  * Package-level documentation comments starting with `// Package <name> ...`.
  * All exported identifiers documented with complete English sentences beginning with the identifier name.
  * Standardized initialism casing (`URL`, `HTTP`, `JSON`, `API`, `SSE`, `EOF`, `RPM`, `TPM`, `RPD`, `ANSI`, `TTY`, `CSI`, `OSC`).
  * Guard clauses ("Keep the normal path on the left") for clean error handling.
  * Uniform single-letter method receivers (`s *GatewayState`, `r *inspectingReadCloser`).
  * Annotations for blank imports (e.g. `// Embed IANA timezone database... import _ "time/tzdata"`).

### 1.1 Strict Static Analysis & `gopls` Quality Gates
The codebase must pass `go vet ./...`, `staticcheck ./...`, and `gopls` with **zero warnings, zero diagnostics, and zero hints**:
1. **Loop Break Semantics (`SA4011`):** In Go, a bare `break` statement inside a `switch` branch only exits the `switch`, not an enclosing `for` loop. When parsing JSON or streaming tokens inside a loop, labeled breaks (`break scanLoop`) must be used to terminate the loop immediately upon completion.
2. **Zero-Allocation String Assembly (`writestring`):** `strings.Builder` is designed specifically to eliminate temporary heap allocations. Concatenating strings via `+` in `WriteString(expr + "\n")` forces a temporary heap allocation. All multi-line construction must use `writeLine(b *strings.Builder, s string)` or `b.WriteByte('\n')` to ensure zero allocations.
3. **Explicit Parameter Discarding (`unusedparams`):** Signatures satisfying callbacks or interfaces where certain parameters are intentionally disregarded (such as accessible screen-reader logging) must declare those parameters with blank identifiers (`_ UsageMetadata, _ bool`).
4. **Automated Security Gates (`.github/workflows/security.yml`):** Every push/PR to `main` and `development` plus a weekly Monday 06:00 UTC schedule runs `govulncheck ./...` (reachable Go stdlib CVEs), `gosec ./...` (Go SAST with audited inline `// #nosec` justifications for `G103`, `G304`, and `G117`), and `gitleaks detect --source . --redact --verbose` (full-history secret scanning, with `.gitleaksignore` restricted to 3 audited historical dummy test-fixture fingerprints). All third-party GitHub Actions across `ci.yml`, `release.yml`, and `security.yml` are pinned to full 40-character commit SHAs.

### 1.2 Zero-Trust Local Proxy Security Architecture & Hybrid Configuration
Local reverse proxies binding to loopback addresses (`localhost`) face distinct attack surfaces from browser sandboxes, local scripts, and terminal emulators:
1. **Drive-By CSRF & Origin Isolation:** Untrusted web applications loaded in a user's browser can issue cross-origin requests to `http://localhost:<port>`. Enforces origin validation and blocks any request with an external `Origin` or `Sec-Fetch-Site: cross-site`.
2. **Safe Ambient Credential Guard:** Ambient environment keys (`GEMINI_API_KEY`, `GOOGLE_API_KEY`) must **never** be injected on behalf of external browser origins. Injection is strictly restricted to verified loopback consumers.
3. **Zero-Leak Error Handling:** `httputil.ReverseProxy` must install a dedicated `ErrorHandler` that uses regex credential redaction (`proxy.SanitizeURL`) to prevent API keys in request paths from leaking to logs, error output, or terminal screens.
4. **ANSI/C1 & Unicode Terminal Injection Shield:** Upstream error messages or dynamic model identifiers could deliver malicious escape sequences. Sanitizes all terminal strings against C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), Unicode Bidirectional Overrides (`\u202A`–`\u202E`), and line delimiters.
5. **Hybrid Configuration System:** Combines an embedded default JSON configuration string via `//go:embed` / raw string literal with an optional user settings overlay (`~/.gemtop.json`), while persisting daily session statistics separately in `~/.gemtop-state.json`.
6. **Active Models Only:** Defaults to current active Gemini 4 models (`gemini-4-hydrogen`, `gemini-4-neon`, `gemini-4-carbon`), omitting deprecated Gemini 1.x–3.x models and `gemini-4-argon` from embedded defaults.

```text
[Local App / Browser Dev Server / IDE / CLI] ──(HTTP)──> [localhost:8080 (Dual-Stack IPv4 + IPv6)]
                                                                 │
                                                                 ▼
                                                      [Origin / Host / CSRF Guard]
                                                      (Host, Origin, Sec-Fetch-Site)
                                                                 │
                                        ┌────────────────────────┼────────────────────────┐
                                        ▼ (OPTIONS + loopback)   ▼ (/__gemtop/*)          ▼ (Proxied API Traffic)
                           [Loopback CORS Preflight]   [Local Gateway Endpoints]  [Ambient Key Auto-Injector]
                           (204 No Content + ACAO)     (/health & /status JSON)   (GEMINI_API_KEY / GOOGLE_API_KEY)
                                                                                          │
                                                                                          ▼
                                                                               [httputil.ReverseProxy Engine]
                                                                               (FlushInterval = -1, ACAO normalize)
                                                                                          │
                                                                                          ▼
                                                                               [generativelanguage.googleapis.com]
                                                                                          │
                                                                                          ▼
                                                                               [Streaming SSE Chunk Tap]
                                                                               (Bounded 64 KB Circular Tail Buffer)
                                                                                          │
                                                                                          ▼
                                                                               [In-Memory Metric Engine]
                                                                               (sync.RWMutex, Bounded Cardinality)
                                                                                          │
                                                                                          ▼
                                                                               [Precision TUI / Plaintext Engine]
                                                                               (Viewport Scroll & Injection Shield)
```

---

## Section 2: Data Models & Go Types

### 2.1 Telemetry & State Models (`internal/stats`)

```go
package stats

import (
	"sync"
	"time"
)

// UsageMetadata represents trailing token usage metadata returned by the Gemini API.
type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// RequestSample records a discrete timestamped request sample used for rolling window metrics.
type RequestSample struct {
	Timestamp time.Time
	Tokens    int
}

// ModelStats holds real-time telemetry, sliding-window rates, and cumulative quotas for a model.
type ModelStats struct {
	Name         string
	LastSeen     time.Time
	TotalReqs    int
	TotalTokens  int
	PromptTokens int
	OutputTokens int
	CachedTokens int

	// Rolling 60-second window.
	WindowHistory []RequestSample
	RPM           int
	TPM           int

	// 5-minute churn tracking.
	History5m    []RequestSample
	ChurnPercent float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// GatewayState maintains global gateway health, HTTP status breakdowns, and model metrics.
type GatewayState struct {
	sync.RWMutex
	Models               map[string]*ModelStats
	Total2xx             int
	Total4xx             int
	Total429             int
	Total5xx             int
	Last429Time          time.Time
	Last429RetryIn       time.Duration
	LastClientError      string
	LastClientTime       time.Time
	StartTime            time.Time
	IsPaused             bool
	SortBy               string // "tokens" or "requests"
	ShowHelp             bool
	ShowQuotas           bool   // [l] Quota Discovery overlay
	ScrollOffset         int    // Active models viewport scroll offset ([↑/↓], [j/k])
	CurrentProfile       string
	HasDeprecatedModels  bool
	DeprecatedModels     []string
	BaselineMajorVersion int
	OnCompletion         func(modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	OnClear              func()
}

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state.json.
type DiskState struct {
	Date      string         `json:"date"` // YYYY-MM-DD in Pacific Time.
	RPDCounts map[string]int `json:"rpdCounts"`
	TotalReqs map[string]int `json:"totalReqs"`
	Tokens    map[string]int `json:"tokens"`
	Total2xx  int            `json:"total2xx"`
	Total4xx  int            `json:"total4xx"`
	Total429  int            `json:"total429"`
	Total5xx  int            `json:"total5xx"`
}

// ModelSnapshot represents a JSON-serializable telemetry snapshot for a single model.
type ModelSnapshot struct {
	Name         string    `json:"name"`
	LastSeen     time.Time `json:"last_seen,omitempty"`
	TotalReqs    int       `json:"total_reqs"`
	TotalTokens  int       `json:"total_tokens"`
	PromptTokens int       `json:"prompt_tokens"`
	OutputTokens int       `json:"output_tokens"`
	CachedTokens int       `json:"cached_tokens"`
	RPM          int       `json:"rpm"`
	TPM          int       `json:"tpm"`
	RPD          int       `json:"rpd"`
	ChurnPercent float64   `json:"churn_percent"`
}

// StatusCounters groups aggregate HTTP status counts across all proxied traffic.
type StatusCounters struct {
	Total2xx int `json:"total_2xx"`
	Total4xx int `json:"total_4xx"`
	Total429 int `json:"total_429"`
	Total5xx int `json:"total_5xx"`
}

// StatusSnapshot represents a live JSON-serializable telemetry snapshot of GatewayState.
type StatusSnapshot struct {
	Version        string                   `json:"version"`
	Port           int                      `json:"port"`
	Profile        string                   `json:"profile"`
	UptimeSeconds  int64                    `json:"uptime_seconds"`
	TotalRequests  int                      `json:"total_requests"`
	TotalTokens    int                      `json:"total_tokens"`
	PromptTokens   int                      `json:"prompt_tokens"`
	OutputTokens   int                      `json:"output_tokens"`
	CachedTokens   int                      `json:"cached_tokens"`
	StatusCounts   StatusCounters           `json:"status_counts"`
	Models         map[string]ModelSnapshot `json:"models"`
	LastClientErr  string                   `json:"last_client_error,omitempty"`
	Last429RetryIn int64                    `json:"last_429_retry_seconds,omitempty"`
}
```

*(Note: `GeminiResponse` lives in `internal/proxy` alongside response stream inspection.)*

### 2.2 Configuration Models (`internal/config`)

```go
package config

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description,omitempty"`
	APIKey      string                 `json:"api_key,omitempty"`
	Models      map[string]ModelLimits `json:"models"`
}

// AppConfig represents unified configuration for gemtop parsed from embedded defaults and ~/.gemtop.json.
type AppConfig struct {
	Port              int                `json:"port,omitempty"`
	Target            string             `json:"target,omitempty"`
	APIKey            string             `json:"api_key,omitempty"`
	RefreshIntervalMS int                `json:"refresh_interval_ms,omitempty"`
	DefaultProfile    string             `json:"default_profile,omitempty"`
	DefaultSortBy     string             `json:"default_sort_by,omitempty"`
	TimeoutSeconds    int                `json:"timeout_seconds,omitempty"`
	AllowedHosts      []string           `json:"allowed_hosts,omitempty"`
	Profiles          map[string]Profile `json:"profiles,omitempty"`
}
```

---

## Section 3: Reverse Proxy & Stream Pipeline

### 3.1 Network Transport & Dual-Stack Binding
* Bind strictly to `localhost:<port>`. Binding to `0.0.0.0` or public interfaces is strictly prohibited.
* Go's `net.Listen("tcp", "localhost:8080")` resolves dual-stack `127.0.0.1` and `::1`.
* **Automatic Port Fallback (`-auto-port`):** When enabled, automatically increments and binds to the next available loopback port (`port+1` ... `port+10`) if the initial port is occupied.

### 3.2 Gzip Prevention & Rewrite Architecture
* Google Gemini API returns compressed JSON responses when clients emit `Accept-Encoding: gzip`.
* In `Rewrite` (`ProxyRequest.Rewrite`): Strip incoming `Accept-Encoding` header (`req.Header.Del("Accept-Encoding")`), rewrite target host, and inject ambient API keys (`GEMINI_API_KEY` / `GOOGLE_API_KEY`) for verified loopback origins.
* In `Transport`: Explicitly configure `DisableCompression: true`.

### 3.3 Streaming Low-Latency Forwarding
* Configure `ReverseProxy.FlushInterval = -1`.
* Every SSE event chunk (`data: {...}\n\n`) is forwarded immediately to the client with zero proxy buffering.

### 3.4 Bounded 64 KB Stream Tap with In-Place Buffer Recycling
* `inspectingReadCloser` wraps `res.Body`.
* Bytes read by the client are piped directly (`io.Reader`).
* Only the trailing 64 KB (`65536 bytes`) are preserved in memory to inspect `usageMetadata`.
* To prevent heap allocation churn during multi-megabyte streams, when buffer capacity exceeds 64 KB, the tail is copied in-place via `copy(r.tailBuf, r.tailBuf[len-maxTailBuf:])` and resliced, maintaining zero continuous heap allocations.

### 3.5 Decoupled Accounting Rule
* Cumulative request count (`TotalReqs` and `RPD`) increments immediately when HTTP status is received.
* Token count increments **only** if valid `usageMetadata` is present in the tail buffer.
* Failed requests (4xx, 5xx) increment request counters but contribute 0 tokens.

---

## Section 4: Hybrid Configuration & State Persistence

### 4.1 Hybrid Configuration System (`config.LoadAppConfig`)
* **Embedded Defaults:** `const DefaultConfigJSON` embedded in the binary containing active Gemini 4 models (`gemini-4-hydrogen`, `gemini-4-neon`, `gemini-4-carbon`) and default settings (`port: 8080`, `refresh_interval_ms: 1000`, etc.). Exact per-project quotas from Google AI Studio can be overlaid via `~/.gemtop.json` or `-override`.
* **User Settings Overlay:** On startup, `config.LoadAppConfig` checks for an optional `~/.gemtop.json` settings file. If present, it unmarshals user settings over the defaults.
* **CLI Precedence:** Explicit CLI flags (`-port`, `-profile`, `-config`, `-state-file`, `-reset-state`, `-auto-port`, `-target`) take precedence over both file settings and embedded defaults.

### 4.2 Telemetry Persistence (`config.ResolveStateFilePath`)
* Daily session statistics (RPD counts, token totals, HTTP status breakdowns) are persisted atomically to `~/.gemtop-state.json`.
* **Multi-Instance State Isolation:** Non-default ports (e.g. `8081`) automatically namespace their disk state to `~/.gemtop-state-<port>.json` (e.g. `~/.gemtop-state-8081.json`), unless an explicit path is specified via `-state-file`.
* **Periodic 30-Second Auto-Flush:** A dedicated background timer periodically saves disk state so crashes or hard termination never lose more than 30 seconds of telemetry.
* **Daily Slate Pruning & Manual Reset:** Resets automatically at 00:00 Pacific Time (`PacificLoc`). On startup, `stats.LoadDiskState` starts clean when the persisted state file is from a previous Pacific date and skips zero-RPD ghost models, preventing stale historical models from reappearing with zero traffic. Operators can also start fresh via `-reset-state` or clear and flush immediately via `[c]` (`GatewayState.Reset()` + `OnClear`).

---

## Section 5: Security & Host Validation

### 5.1 Host Header Validation (DNS Rebinding Guard)
* Verifies `Host` header against normalized loopback destinations (`localhost`, `localhost.`, `127.0.0.1`, `::1`) or custom configured `allowed_hosts`.

### 5.2 Origin, Loopback CORS & CSRF Isolation
* Blocks cross-origin requests with unauthorized `Origin` headers (requiring `http`/`https` loopback hosts without userinfo/path/query/fragment) or `Sec-Fetch-Site: cross-site`.
* Intercepts `OPTIONS` preflight requests from verified loopback origins (`localhost`, `127.0.0.1`, `::1`) locally with `204 No Content`, echoing `Access-Control-Allow-Origin` along with `Access-Control-Allow-Methods: GET, POST, OPTIONS`, `Access-Control-Allow-Headers`, and `Vary`.
* Normalizes `Access-Control-Allow-Origin` and `Vary: Origin` on proxied and `502` responses for verified loopback origins without header duplication.

### 5.3 Internal Gateway Endpoints
* Intercepts `GET`/`HEAD` requests to `/__gemtop/health` and `/__gemtop/status` behind all loopback security guards (`Host`, `Origin`, `Sec-Fetch-Site`) without proxying upstream or mutating telemetry counters. Non-`GET`/`HEAD` requests return `405 Method Not Allowed` with `Allow: GET, HEAD, OPTIONS`.
* Both endpoints return `Content-Type: application/json`, `Cache-Control: no-store`, and echoed `Access-Control-Allow-Origin` + `Vary: Origin` for verified loopback browser origins.
* **`GET /__gemtop/health`** response schema:
  ```json
  { "status": "ok", "version": "0.8.7", "port": 8080, "uptime_seconds": 142 }
  ```
* **`GET /__gemtop/status`** response schema (`stats.StatusSnapshot`):
  ```json
  {
    "version": "0.8.7",
    "port": 8080,
    "profile": "paid",
    "uptime_seconds": 142,
    "total_requests": 1,
    "total_tokens": 60,
    "prompt_tokens": 42,
    "output_tokens": 18,
    "cached_tokens": 10,
    "status_counts": { "total_2xx": 1, "total_4xx": 0, "total_429": 0, "total_5xx": 0 },
    "models": {
      "gemini-4-neon": {
        "name": "gemini-4-neon",
        "last_seen": "2026-12-04T21:54:48Z",
        "total_reqs": 1,
        "total_tokens": 60,
        "prompt_tokens": 42,
        "output_tokens": 18,
        "cached_tokens": 10,
        "rpm": 1,
        "tpm": 60,
        "rpd": 1,
        "churn_percent": 100
      }
    }
  }
  ```

### 5.4 Terminal Injection Shield
* Rejects C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), and Unicode Bidi overrides (`\u202A`–`\u202E`).

---

## Section 6: ANSI Terminal Formatting & Layout Engine

* **WCAG 2.1 Double-Encoding:** Color-coded status badges (`[OK]` green, `[WARN]` yellow, `[CRIT]` red) with visual text markers.
* **Visible Width Calculation (`tui.VisibleWidth`):** ANSI sequences and zero-width runes are stripped for exact column measurements.
* **Screen Anti-Ghosting (`tui.FormatScreen`):** Emits `\033[K` on every line and `\033[J` on the screen base.

---

## Section 7: Interactive Terminal Experience

### 7.1 Interactive Terminal Keybindings
* `[Space]`: Pause / Resume screen rendering (counters continue in background).
* `[p]`: Cycle active quota profile (`paid` ➔ `free` ➔ `custom`).
* `[s]`: Toggle model ranking metric (Tokens vs Requests) and reset viewport scroll offset.
* `[↑/↓]` / `[j/k]`: Scroll active model viewport when more active models exist than fit on screen (clamped safely on resize and model count changes).
* `[c]`: Clear active models, rolling counters, and status totals, flushing the clean state to disk immediately.
* `[h]` / `[?]`: Open Help & Metric Definitions overlay.
* `[l]`: Open Google Gemini Quota Portals & Limits navigation overlay.
* `[q]` / `Ctrl+C`: Graceful shutdown with state flush and terminal restoration.

---

## Section 8: Model Drift & Deprecation Detection System

* Normalizes model identifiers via `config.NormalizeModelID` and extracts `(major, minor)` versions via `config.ParseGeminiVersion` (`config.ExtractGeminiMajorVersion` wrapper), supporting legacy, current, and future (`Gemini 5+` / non-numeric) naming schemes.
* Evaluates configured models (`~/.gemtop.json`, `~/.gemtop-profiles.json`, `-override`) and live proxied traffic against active embedded defaults and `config.KnownDeprecatedModels` (catching both `< minActiveVersion` legacy models and same-generation/unversioned deprecations such as `gemini-4-argon` and `gemini-pro`), mapping deprecated auto-routed models to their replacement's quota limits when unlisted.
* Surfacing generation-agnostic warnings in TUI empty state, expanded diagnostics, and compact `80x24` layouts without exceeding the 76-column / 24-line budget.
* Verified offline (`TestDefaultConfigNoDeprecatedModels`, `TestExtractGeminiMajorVersion`) and against public Google AI docs in CI (`GEMTOP_VERIFY_LIVE_DOCS=1 go test -v -run TestDefaultConfigLivePublicDocs ./internal/config`).

---

## Section 9: Verification & E2E Testing

* **Domain Unit Tests:** Decomposed 1-to-1 into focused domain test suites:
  * `config_test.go`: Hybrid defaults, user overlay, profile overrides, model drift detection, secure file permissions (`0600`), timeout configuration, port-namespaced state paths, and profile API keys.
  * `proxy_test.go`: Model route extraction, usage metadata streaming parser, error message extraction, loopback/origin security, URL redaction, Go 1.22 `Rewrite` pipeline, and normalized loopback CORS headers (including `502` error responses).
  * `stats_test.go`: 60s sliding window rates, 5m churn tracking, atomic disk persistence with `fsync`, previous-day slate pruning, `Reset()`, and live `Snapshot()` generation.
  * `terminal_test.go`: C0/C1/Bidi injection shielding, `TIOCGWINSZ` terminal sizing, alternate screen restoration, panic hooks, `SIGWINCH` delivery.
  * `tui_test.go`: WCAG 2.1 status badge formatting, Unicode sparklines, box visual geometry (76 columns across empty/help/quota/active views), responsive 24/30-line layouts, viewport scroll clamping & rendering, ANSI CSI/SS3 keypress & `Ctrl+L` decoding, and concurrent render/scroll/plain-log race safety.
  * `main_test.go`: Server error context cancellation, CLI flag defaults, loopback CORS `OPTIONS` preflights, `/__gemtop/health` & `/__gemtop/status` endpoints, and concurrent endpoint/traffic race stress.
* **Integration Tests (`tests/integration_test.go`):** Executes full in-process proxy pipelines against live loopback HTTP/SSE mock servers using `proxy.NewGatewayReverseProxy` with complete host/origin guards matching `main.go`.
* **End-to-End Binary Tests (`tests/e2e_test.go`):** Compiles `./cmd/gemtop` and executes the real binary as an isolated subprocess to verify `-v`, loopback proxying, real `main.go` Host/Origin/Fetch-Metadata security guards, loopback CORS preflights & proxied response headers, `/__gemtop/health` & `/__gemtop/status` endpoints, `-port` collision / `-auto-port` fallback, `-reset-state`, `-plain` stdout logging, and graceful `SIGINT` state persistence.

---

## Section 10: Error Handling & Resilience Matrix

* **Port Collision (EADDRINUSE):** Helpful error with `-port=<port+1>` or automatic fallback with `-auto-port`.
* **Terminal Underflow (< 80x24):** Clean warning prompting user to resize window or run with `-plain`.
* **API Rate Limiting (429):** Displays `Retry-After` countdown and direct Google Cloud Quota Increase URL.

---

## Section 11: Specification Invariants & Compliance Checklist

* [x] **Zero Dependencies:** Pure Go standard library (`CGO_ENABLED=0`).
* [x] **Active Models Only:** Gemini 4 Hydrogen, Neon, Carbon.
* [x] **Multi-Instance Isolation:** Port-namespaced state files.
* [x] **POSIX Multi-Platform:** macOS and Linux support.
* [x] **Domain Modularization:** Cohesive split into domain modules (`config`, `proxy`, `stats`, `terminal`, `tui`, and `main`).
* [x] **Go 1.22 Proxy Modernization:** Modern `ProxyRequest.Rewrite` reverse proxy architecture.
* [x] **Modular Test Suite:** 1-to-1 domain unit test suites, multi-package integration suite (`tests/integration_test.go`), and compiled-binary E2E suite (`tests/e2e_test.go`).
* [x] **Standard Go Project Layout:** Segregated into `cmd/`, `internal/`, and `tests/`.
* [x] **Semantic Versioning:** Unified `v0.8.7` across binary, CLI flags (`-v`, `-version`), and documentation.

---

## Section 12: Version 1.41 Changelog & Engineering Invariants

* **12.1 Distribution Mechanics:** Pre-compiled standalone Go binaries for POSIX Unix platforms: macOS (`gemtop-darwin-arm64`, `gemtop-darwin-amd64`) and Linux (`gemtop-linux-amd64`, `gemtop-linux-arm64`) with `checksums.txt`.
* **12.2 Developer Ergonomics:** Streamlined onboarding and Diagnostic Resolution Matrix.
* **12.3 String Repetition Safety:** Bounds-checked `getBar()` logic preventing `RangeError`.

---

## Section 13: Version 1.42 Changelog & Multi-Instance POSIX Architecture

### 13.1 Quota Discovery & Console Navigation
* **`[l]` Keybinding & Limits Overlay:** Added interactive `[l]` modal displaying direct URLs to Google AI Studio API Keys & Project Billing Setup (`https://aistudio.google.com/app/apikey`), Google Cloud Quotas Console (`https://console.cloud.google.com/iam-admin/quotas?service=generativelanguage.googleapis.com`), and official Gemini API pricing and rate limits overview (`https://ai.google.dev/pricing`).
* **429 Actionable Resolution:** In-terminal Gateway Health diagnostics surface direct links to the Google Cloud Quota Increase console upon HTTP 429 throttling events.

### 13.2 Multi-Instance State Isolation & Auto-Port Binding
* **`-state-file` CLI Flag:** Enables custom persistent state paths for project-level isolation.
* **Port-Based State Namespacing (`resolveStateFilePath`):** Non-default ports automatically isolate disk metrics to `~/.gemtop-state-<port>.json` (e.g., `~/.gemtop-state-8081.json`), preventing file clobbering when running multiple concurrent proxies.
* **`-auto-port` Flag:** Scans up to 10 sequential ports to bind automatically if target port is occupied (`EADDRINUSE`).

### 13.3 Signal Hardening & 30s Periodic Persistence
* **`syscall.SIGQUIT` Support:** Gracefully catches `SIGQUIT` (`kill -3` / `Ctrl+\`), ensuring state flush and terminal restoration.
* **30-Second Background Flush Ticker:** Periodic atomic persistence guarantees session state is never staler than 30 seconds during sudden process terminations.

### 13.4 POSIX Unix Multi-Architecture Distribution
* **macOS & Linux Release Automation:** Automated GitHub Actions workflow cross-compiling standalone static binaries for:
  * `gemtop-darwin-arm64` (Apple Silicon M1/M2/M3/M4)
  * `gemtop-darwin-amd64` (Intel Mac)
  * `gemtop-linux-amd64` (Linux x86_64)
  * `gemtop-linux-arm64` (Linux ARM64 / Graviton)
* **Cryptographic Integrity:** Accompanied by SHA256 `checksums.txt` manifests.

### 13.5 Open-Source Apache 2.0 Licensing
* Official `LICENSE` file containing the Apache License 2.0, providing explicit patent protection and open-source licensing clarity.

---

## Section 14: Version 0.8.2 Changelog & Domain Modularization

### 14.1 Codebase Decomposition
* Decomposed monolithic 2,240-line `main.go` into cohesive domain files (`config.go`, `proxy.go`, `stats.go`, `terminal.go`, `tui.go`, and `main.go`).

### 14.2 Modern Go 1.22 Reverse Proxy Rewrite Pipeline
* Modernized `httputil.ReverseProxy` by replacing deprecated `Director` with `ProxyRequest.Rewrite` encapsulated within `newGatewayReverseProxy`.

### 14.3 Test Suite Decomposition & Modernized E2E Pipeline
* Decomposed monolithic `main_test.go` into 1-to-1 domain test suites and modernized `e2e_test.go`.

### 14.4 Standardized Semantic Versioning (v0.8.2)
* Unified SemVer `v0.8.2` across the entire project.

---

## Section 15: Version 0.8.3 Changelog & Standard Go Project Layout

### 15.1 Standard Go Project Layout Migration
* Reorganized repository structure into the canonical Standard Go Project Layout (`cmd/`, `internal/`, `test/`), eliminating root clutter on GitHub:
  * `cmd/gemtop/`: Binary entrypoint and composition root (`main.go`, `main_test.go`).
  * `internal/config/`: Configuration models, embedded defaults, user overlay, and drift detection.
  * `internal/proxy/`: Streaming reverse proxy, 64 KB tail inspection tap, origin isolation, and host guards.
  * `internal/stats/`: In-memory metrics engine, sliding windows, Pacific midnight rollover, and atomic persistence.
  * `internal/terminal/`: POSIX terminal controls, TIOCGWINSZ dimensions, raw mode, and injection protection.
  * `internal/tui/`: ANSI dashboard layout, status badges, sparklines, screen formatters, and keybindings.
  * `test/`: Black-box end-to-end integration tests (`e2e_test.go`).

### 15.2 Internal Package Encapsulation & Test Segregation
* Enforced Go compiler visibility restrictions: domain packages are private within `internal/` and cannot be imported by external downstream modules.
* Unit tests remain strictly co-located inside `internal/<pkg>/` to preserve white-box testing fidelity, while high-level system tests reside in `test/`.

### 15.3 Decoupled Telemetry Callback Hooks
* Introduced thread-safe `OnCompletion` callback hooks in `GatewayState`, completely decoupling accessible screen-reader plain-mode logging from proxy transport internals.

### 15.4 Build & CI Automation
* Updated all build targets in CI (`ci.yml`) and Release (`release.yml`) workflows to compile `./cmd/gemtop`.
* Anchored `.gitignore` binary patterns (`/gemtop`, `/gemtop-*`) to the repository root.

### 15.5 Standardized Semantic Versioning (v0.8.3)
* Unified SemVer `v0.8.3` across binary metadata, banners (`v0.8.3-local`), documentation, test assertions, and release configuration.

---

## Section 16: Version 0.8.4 Changelog — Gemini 4 Defaults, Binary E2E & CI Hardening

### 16.1 Gemini 4 Embedded Defaults & Drift Baseline
* Updated `DefaultConfigJSON` to the active Gemini 4 element lineup (`gemini-4-hydrogen`, `gemini-4-neon`, `gemini-4-argon`, `gemini-4-carbon`), raising the drift detector baseline from major version `3` to `4`.
* Updated `README.md` examples to `gemini-4-neon` and added a direct link to the live Google AI Studio Rate Limits dashboard (`https://aistudio.google.com/rate-limit`).

### 16.2 Bug Fixes
* Fixed `AllowedHosts` overlay merge in `config.LoadAppConfig` so user hosts append onto default loopback hosts instead of overwriting defaults and duplicating entries.
* Fixed a latent response-body drain race and nil dereference in `TestNewGatewayReverseProxyRewrite`.

### 16.3 Test Suite Expansion (`tests/`)
* Renamed `test/e2e_test.go` to `tests/integration_test.go` (`package tests`) to separate in-process multi-package integration tests from compiled-binary E2E tests.
* Added `tests/e2e_test.go` (`TestBinaryE2E`) compiling `./cmd/gemtop` and verifying `-v`, live proxying, `main.go` Host/Origin/Fetch-Metadata guards, `-port` collision / `-auto-port` fallback, `-plain` stdout logging, and graceful `SIGINT` state flushing.
* Added unit tests for `ResolveStateFilePath` and `GetProfileAPIKey`.

### 16.4 CI & Release Workflow Hardening
* Upgraded `ci.yml` and `release.yml` to `go-version: 'stable'` so builds always include current Go stdlib HTTP/TLS security patches.
* Enabled CI on `development` pushes/PRs with `concurrency` cancellation, least-privilege `permissions`, `gofmt` verification, and `-race -count=1` execution.
* Added `gofmt`, `go vet`, `-race` tests, and a tag-vs-binary version guard (`./dist/gemtop-linux-amd64 -v` == `gemtop ${GITHUB_REF_NAME}`) to `release.yml`.

### 16.5 Automated Security Pipeline & Supply-Chain Pinning
* Added `.github/workflows/security.yml` (`ubuntu-latest`) running `govulncheck`, `gosec`, and `gitleaks` on push/PR and weekly Monday cron.
* Pinned all GitHub Actions across `ci.yml`, `release.yml`, and `security.yml` to immutable 40-character commit SHAs (`actions/checkout` v7.0.1, `actions/setup-go` v7.1.0, `softprops/action-gh-release` v3.0.4).
* Added audited inline `#nosec` justifications (`G103`, `G304`, `G117`) and `.gitleaksignore` (3 audited historical dummy test-key fingerprints).

---

## Section 17: Version 0.8.5 Changelog — Daily Slate Pruning, Clear Disk Flush & `-reset-state`

### 17.1 Stale Model Pruning on Startup (Issue #4)
* Updated `stats.LoadDiskState` to start with a clean daily slate whenever `~/.gemtop-state.json` is from a previous Pacific date (`disk.Date != todayStr`), preventing stale historical models (such as legacy `gemini-2.x` entries) and old HTTP status totals from reappearing with zero traffic.
* Skipped zero-RPD ghost model entries (`rpd <= 0`) on same-day loads.

### 17.2 Full `[c]` Clear with Disk Persistence & `-reset-state` Flag
* Added `GatewayState.Reset()` and an `OnClear func()` callback wired in `cmd/gemtop/main.go` so pressing `[c]` clears tracked models, rolling windows, and status totals and immediately flushes the clean state to disk.
* Added the `-reset-state` CLI flag to start fresh and overwrite any persisted state file on startup.
* Added unit tests (`TestLoadDiskStatePrunesPreviousDayModels`, `TestLoadDiskStateSkipsZeroRPDModelsSameDay`, `TestGatewayStateReset`) and compiled-binary E2E coverage (`TestBinaryE2E/reset_state_flag`).

### 17.3 Standardized Semantic Versioning (v0.8.5)
* Unified SemVer `v0.8.5` across binary metadata (`AppVersion`), banners (`v0.8.5-local`), test assertions, `README.md`, and `SPECIFICATION.md`.

---

## Section 18: Version 0.8.6 Changelog — Loopback CORS, Local Telemetry Endpoints & TUI Viewport Scrolling

### 18.1 Loopback CORS Preflight & Response Handling (Issue #6)
* Intercepted `OPTIONS` preflight requests from verified loopback browser origins (`localhost`, `127.0.0.1`, `::1`) locally in `cmd/gemtop/main.go` (`newGatewayHandler`) returning `204 No Content` with echoed `Access-Control-Allow-Origin`, `Access-Control-Allow-Methods: GET, POST, OPTIONS`, `Access-Control-Allow-Headers`, and `Vary` headers without forwarding upstream or inflating metrics.
* Normalized `Access-Control-Allow-Origin` and deduplicated `Vary: Origin` on proxied responses (`ModifyResponse`) and `502` responses (`ErrorHandler`) in `internal/proxy/proxy.go`.
* Tightened `proxy.IsAllowedOrigin` to require `http`/`https` schemes without userinfo, path, query, or fragment.

### 18.2 Internal Gateway Endpoints (Issue #7)
* Added `GET`/`HEAD` `/__gemtop/health` (`status`, `version`, `port`, `uptime_seconds`) and `/__gemtop/status` (`stats.StatusSnapshot` via `GatewayState.Snapshot`) behind all loopback `Host`, `Origin`, and `Sec-Fetch-Site` guards without proxying upstream or mutating counters. Non-`GET`/`HEAD` requests return `405 Method Not Allowed`.

### 18.3 TUI Viewport Scrolling & Keypress Hardening (Issue #8)
* Added `ScrollOffset` to `stats.GatewayState` (reset on `Reset()` and sort toggle) with `tui.ActiveModelsPageSize` and `tui.ClampScrollOffset`, pre-clamping on resize before stepping.
* Added `tui.HandleKeypressesFromReader` supporting `j`/`k`, ANSI CSI/SS3 `Up`/`Down` arrow sequences (`\x1b[A`, `\x1b[B`, `\x1bOA`, `\x1bOB`), and `Ctrl+L` screen redraw while consuming full CSI sequences cleanly (and satisfying `gosec` G602 statically).
* Rendered a 76-column scroll indicator in `RenderTopModelsSection` while preserving the 24-line compact budget, updated `RenderQuotaOverlay` to Gemini 4 Hydrogen, and aligned fallback drift baseline to v4.

### 18.4 Architecture SVG & Documentation Sync
* Replaced ASCII diagram in `README.md` with a self-contained editable vector SVG (`docs/architecture.svg`), documented local telemetry endpoints, browser CORS integration, and `~/.gemtop.json` overlay examples, and added concurrent race stress tests across `cmd/gemtop`, `internal/tui`, `internal/stats`, `internal/proxy`, and `tests/e2e_test.go`.

### 18.5 Standardized Semantic Versioning (v0.8.6)
* Unified SemVer `v0.8.6` across binary metadata (`AppVersion`), banners (`v0.8.6-local`), test assertions, `README.md`, and `SPECIFICATION.md`.

---

## Section 19: Version 0.8.7 Changelog — Version-Agnostic Model Lifecycle, Live Deprecation Warnings & CI Public-Docs Gate

### 19.1 Model Lifecycle, Normalization & Future-Proof Quotas (Issue #12)
* Added `config.NormalizeModelID`, `(major, minor)` `config.ParseGeminiVersion`, and `config.KnownDeprecatedModels` (`gemini-4-argon` → `gemini-4-carbon`, plus retired unversioned models) with replacement quota mapping and hyphen-prefix fallback in `GetLimitsForModel`.
* Removed deprecated `gemini-4-argon` from `DefaultConfigJSON`, fixed `ApplyOverride` nil-map panic and partial-override zeroing of `TPM`/`RPD` on unlisted Gemini 5+ models, and evaluated drift in `cmd/gemtop/main.go` after `LoadCustomProfiles` and `ApplyOverride`.

### 19.2 Proxy Reasoning Tokens, Live Warnings & 80x24 TUI Hardening
* Added `ThoughtsTokenCount` and `ToolUsePromptTokenCount` to `stats.UsageMetadata` and `RecordCompletion`, hardened `ResolveModelName` (`/tunedModels/<id>`, lowercasing, leading-alnum guard, 128-byte cap), made `ExtractUsageMetadata` escape-aware, and bounded/sanitized `LoadDiskState`.
* Added zero-config live-traffic deprecation warnings on `GatewayState`, removed hardcoded Gemini 4 / `< v4` TUI labels, enforced strict 76-col / 24-row geometry across empty and active views, and fixed the cache hit-rate denominator.

### 19.3 Repository Hygiene & Key-Free Live Deprecation CI
* Centralized external URLs in `internal/config/config.go`, replaced `AIza*` test fixtures with synthetic placeholders, ignored `public/`, and replaced the CI shell check with `GEMTOP_VERIFY_LIVE_DOCS=1 go test -v -run TestDefaultConfigLivePublicDocs ./internal/config`.
* Unified SemVer `v0.8.7` across binary metadata (`AppVersion`), banners (`v0.8.7-local`), tests, `README.md`, and `SPECIFICATION.md`.
