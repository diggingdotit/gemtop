# gemtop — Specification v1.20270101.1 (POSIX Unix, Cost & Runway Telemetry, Official `agy /usage` Quotas & Version-Agnostic Model Lifecycle)

A zero-install, real-time terminal capacity monitor, local gateway, and quota governance proxy for the Google Gemini API.

---

## Section 1: Project Overview & Engineering Standards

* **Binary Name:** `gemtop`
* **Repository:** [https://github.com/diggingdotit/gemtop](https://github.com/diggingdotit/gemtop)
* **Implementation Language:** Go 1.26+
* **Dependencies:** Strictly 100% Go standard library (`go.mod` has zero external dependencies; compiles with `CGO_ENABLED=0`).
* **Target Platforms:** POSIX Unix systems — macOS Apple Silicon (`darwin-arm64`), macOS Intel (`darwin-amd64`), Linux (`linux-amd64`, `linux-arm64`).
* **License:** Apache License 2.0 (`LICENSE`).
* **Distribution Mechanics:** Source compilation (`go build -ldflags="-s -w" -o gemtop ./cmd/gemtop`) and pre-compiled standalone Go binary releases accompanied by SHA256 integrity checksums (`checksums.txt`).
* **Self-Contained Repository & Portable Paths:** All tracked source files, scripts, hooks, CI workflows, and documentation must be strictly self-contained with zero machine-local paths (`/Users/...`, `/home/...`, personal workspace directories, or hardcoded external tool locations). Runtime user-home paths (`~/.gemtop.json`, `~/.gemtop-state*.json`, `~/.gemini/...`) must resolve portably via `os.UserHomeDir()`, and optional developer hooks (such as `scripts/hooks/pre-push`) must resolve helper tools via environment override or `PATH` with a clean fallback to standard Go tooling (`go vet`, `go test -race`).
* **Standard Go Project Layout (`cmd/`, `internal/`, `tests/`):**
  * `cmd/gemtop/`: Composition root and main application entrypoint (`main.go`, `main_test.go`).
  * `internal/antigravity/`: Passive, read-only `os.OpenRoot`-confined byte-offset polling watcher for local Antigravity JSONL transcripts (`watcher.go`, `watcher_test.go`) plus configurable, non-blocking `agy usage --output-format json` quota poller (`usage_poller.go`, `usage_poller_test.go`).
  * `internal/config/`: Configuration models, embedded defaults & pricing rates (`ModelPricing`), user overlay (`~/.gemtop.json`), drift/deprecation detector, weekly anchor parser, and permission checks (`0600`).
  * `internal/fsutil/`: Zero-dependency leaf package providing `os.OpenRoot`-confined atomic `0600` writes, `O_NOFOLLOW` regular-file readers, bounded byte reads, and `0600` permission tightening.
  * `internal/proxy/`: Reverse proxy engine (`httputil.ReverseProxy.Rewrite`), bounded 64 KB tail stream tap, host/origin security guards.
  * `internal/stats/`: In-memory metrics engine, rolling 60s/5m/10m windows, 4-way cost split & runway calculation, atomic disk persistence with `fsync`, and Pacific midnight rollover.
  * `internal/terminal/`: POSIX terminal control, dimensions (`TIOCGWINSZ`), raw mode, restore hooks, and terminal string sanitization.
  * `internal/tui/`: 76-col ANSI text UI rendering, WCAG double-encoded status badges, pool progress bars, sparklines, screen formatters, and interactive keypress navigation.
  * `tests/`: Multi-package integration tests (`integration_test.go`), compiled-binary E2E tests (`e2e_test.go`), and documentation/overlay parity tests (`docs_parity_test.go`).
  * *Unit test co-location:* Unit tests are strictly co-located alongside domain implementations inside `internal/<pkg>/` per standard Go compiler visibility rules (allowing white-box access to package internals), whereas multi-package integration and system-level tests are segregated under `tests/` as external black-box consumers.
* **Style Guide Conformance:** Follows the [Google Go Style Guide](https://google.github.io/styleguide/go/) (Style Decisions & Best Practices):
  * Package-level documentation comments starting with `// Package <name> ...`.
  * All exported identifiers documented with complete English sentences beginning with the identifier name.
  * Standardized initialism casing (`URL`, `HTTP`, `JSON`, `API`, `SSE`, `EOF`, `RPM`, `TPM`, `RPD`, `ANSI`, `TTY`, `CSI`, `OSC`).
  * Guard clauses ("Keep the normal path on the left") for clean error handling.
  * Uniform single-letter method receivers (`s *GatewayState`, `r *InspectingReadCloser`).
  * Annotations for blank imports (e.g. `// Embed IANA timezone database... import _ "time/tzdata"`).

### 1.1 Strict Static Analysis & `gopls` Quality Gates

The codebase must pass `go vet ./...`, `staticcheck ./...`, and `gopls` with **zero warnings, zero diagnostics, and zero hints**:

1. **Loop Break Semantics (`SA4011`):** In Go, a bare `break` statement inside a `switch` branch only exits the `switch`, not an enclosing `for` loop. When parsing JSON or streaming tokens inside a loop, labeled breaks (`break scanLoop`) must be used to terminate the loop immediately upon completion.
2. **Zero-Allocation String Assembly (`writestring`):** `strings.Builder` is designed specifically to eliminate temporary heap allocations. Concatenating strings via `+` in `WriteString(expr + "\n")` forces a temporary heap allocation. All multi-line construction must use `writeLine(b *strings.Builder, s string)` or `b.WriteByte('\n')` to ensure zero allocations.
3. **Explicit Parameter Discarding (`unusedparams`):** Signatures satisfying callbacks or interfaces where certain parameters are intentionally disregarded (such as accessible screen-reader logging) must declare those parameters with blank identifiers (`_ UsageMetadata, _ bool`).
4. **Automated Security Gates (`.github/workflows/security.yml`):** Every push/PR to `main` and `development` plus a weekly Monday 06:00 UTC schedule runs `govulncheck ./...` (reachable Go stdlib CVEs), `gosec ./...` (Go SAST with 1 audited inline `// #nosec` justification for `G103` POSIX `TIOCGWINSZ` ioctl), and `gitleaks detect --source . --redact --verbose` (full-history secret scanning, with `.gitleaksignore` restricted to 3 audited historical dummy test-fixture fingerprints). All third-party GitHub Actions across all workflows are pinned to full 40-character commit SHAs.

### 1.2 Zero-Trust Local Proxy Security Architecture & Hybrid Configuration

Local reverse proxies binding to loopback addresses (`localhost`) face distinct attack surfaces from browser sandboxes, local scripts, and terminal emulators:

1. **Drive-By CSRF & Origin Isolation:** Untrusted web applications loaded in a user's browser can issue cross-origin requests to `http://localhost:<port>`. Enforces origin validation and blocks any request with an external `Origin` or `Sec-Fetch-Site: cross-site`.
2. **Safe Ambient Credential Guard:** Ambient environment keys (`GEMINI_API_KEY`, `GOOGLE_API_KEY`) must **never** be injected on behalf of external browser origins. Injection is strictly restricted to verified loopback and explicitly configured `allowed_hosts` consumers.
3. **Zero-Leak Error Handling:** `httputil.ReverseProxy` must install a dedicated `ErrorHandler` that uses regex credential redaction (`proxy.SanitizeURL`) to prevent API keys in request paths from leaking to logs, error output, or terminal screens.
4. **ANSI/C1 & Unicode Terminal Injection Shield:** Upstream error messages or dynamic model identifiers could deliver malicious escape sequences. Sanitizes all terminal strings against C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), Unicode Bidirectional Overrides (`\u202A`–`\u202E`), and line delimiters.
5. **Hybrid Configuration System:** Combines an embedded `const DefaultConfigJSON` raw string literal with an optional user settings overlay (`~/.gemtop.json`), while persisting daily session statistics separately in `~/.gemtop-state.json`.
6. **Active Models Only:** Defaults to current active Gemini 4, Gemini Helium, and active Gemini 3.x / 2.5 Flash-Lite models (`gemini-4-carbon`, `gemini-4-neon`, `gemini-helium`, `gemini-4-hydrogen`, `gemini-3.8-flash`, `gemini-3.6-flash`, `gemini-3.5-flash-lite`, `gemini-2.5-flash-lite`), omitting paid-only models (`gemini-4-carbon`, `gemini-4-neon`) from the `free` profile and omitting retired/deprecated endpoints (`gemini-4-argon`, `gemini-2.5-pro`, `gemini-2.5-flash`, Gemini 1.x/2.0) from embedded defaults.

```text
[Local App / Browser Dev Server / IDE / CLI] ──(HTTP)──> [localhost:8080 (Loopback Only)]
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
                                                                               [Streaming SSE Chunk Tap]   [Antigravity Telemetry]
                                                                               (Bounded 64 KB Tail Buffer) (-w JSONL + -U agy /usage)
                                                                                          │                              │
                                                                                          └──────────────┬───────────────┘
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
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount,omitempty"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// RequestSample records a discrete timestamped request sample used for rolling window metrics.
type RequestSample struct {
	Timestamp      time.Time
	Tokens         int
	UncachedPrompt int
	CachedTokens   int
	OutputTokens   int
	ThoughtsTokens int
	SpendUSD       float64
	SavedUSD       float64
}

// AntigravityPoolLimit represents official 5h/weekly remaining quota headroom from `agy usage`.
type AntigravityPoolLimit struct {
	RemainingPercent int       `json:"remaining_percentage"`
	ResetTime        time.Time `json:"reset_time,omitempty"`
	Omitted          bool      `json:"omitted,omitempty"`
}

// AntigravityQuotaGroup captures official quota pools for a model family group.
type AntigravityQuotaGroup struct {
	GroupName string               `json:"group_name"`
	FiveHour  AntigravityPoolLimit `json:"five_hour_limit"`
	Weekly    AntigravityPoolLimit `json:"weekly_limit"`
}

// AntigravityQuotaSnapshot stores the latest `agy /usage` state or explicit fallback reason.
type AntigravityQuotaSnapshot struct {
	Available bool                    `json:"available"`
	Source    string                  `json:"source,omitempty"`
	Reason    string                  `json:"reason,omitempty"`
	UpdatedAt time.Time               `json:"updated_at,omitempty"`
	Groups    []AntigravityQuotaGroup `json:"groups,omitempty"`
}

// ModelStats holds real-time telemetry, sliding-window rates, cost burn, and cumulative quotas for a model.
type ModelStats struct {
	Name                string
	LastSeen            time.Time
	TotalReqs           int
	TotalTokens         int
	PromptTokens        int
	OutputTokens        int
	ThoughtsTokens      int
	ToolUsePromptTokens int
	CachedTokens        int
	SpendUSD            float64
	SavedUSD            float64

	// Rolling 10-minute sample history powering 60s RPM/TPM/$/hr, 5m sparkline/churn, and 10m spend.
	Samples        []RequestSample
	RPM            int
	TPM            int
	CostPerHourUSD float64
	PeakRPM        int
	PeakTPM        int
	Spend10mUSD    float64
	ChurnPercent   float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// HourlyBucket aggregates Antigravity transcript usage in 1-hour UTC buckets across the 7-day / anchored weekly window.
type HourlyBucket struct {
	HourUnix int64  `json:"hour_unix"`
	Model    string `json:"model"`
	Turns    int    `json:"turns"`
	Tokens   int    `json:"tokens"`
	Prompt   int    `json:"prompt"`
	Output   int    `json:"output"`
	Thoughts int    `json:"thoughts"`
	Cached   int    `json:"cached"`
}

// SourceSummary aggregates per-source metrics for StatusSnapshot.SourcesBreakdown ("proxy" vs "antigravity").
type SourceSummary struct {
	BillingModel     string                `json:"billing_model"`
	TotalRequests    int                   `json:"total_requests"`
	TotalTokens      int                   `json:"total_tokens"`
	EstimatedCostUSD float64               `json:"estimated_cost_usd"`
	CacheSavedUSD    float64               `json:"cache_saved_usd"`
	Spend10mUSD      float64               `json:"spend_10m_usd"`
	Window5hTurns    int                   `json:"window_5h_turns,omitempty"`
	Window5hTokens   int                   `json:"window_5h_tokens,omitempty"`
	Window7dTurns    int                   `json:"window_7d_turns,omitempty"`
	Window7dTokens   int                   `json:"window_7d_tokens,omitempty"`
	Models           map[string]ModelStats `json:"models"`
}

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state*.json.
type DiskState struct {
	Date              string                  `json:"date"` // YYYY-MM-DD in Pacific Time.
	RPDCounts         map[string]int          `json:"rpdCounts"`
	TotalReqs         map[string]int          `json:"totalReqs"`
	Tokens            map[string]int          `json:"tokens"`
	PromptTokens      map[string]int          `json:"promptTokens,omitempty"`
	OutputTokens      map[string]int          `json:"outputTokens,omitempty"`
	ThoughtsTokens    map[string]int          `json:"thoughtsTokens,omitempty"`
	CachedTokens      map[string]int          `json:"cachedTokens,omitempty"`
	SpendUSD          map[string]float64      `json:"spendUsd,omitempty"`
	SavedUSD          map[string]float64      `json:"savedUsd,omitempty"`
	Total2xx          int                     `json:"total2xx"`
	Total4xx          int                     `json:"total4xx"`
	Total429          int                     `json:"total429"`
	Total5xx          int                      `json:"total5xx"`
	AntigravityHourly []HourlyBucket           `json:"antigravity_hourly,omitempty"`
	AntigravityAlerts []AntigravityAlertRecord `json:"antigravity_alerts,omitempty"`
}

// ModelSnapshot represents a JSON-serializable telemetry snapshot for a single model.
type ModelSnapshot struct {
	Name                string    `json:"name"`
	LastSeen            time.Time `json:"last_seen,omitempty"`
	TotalReqs           int       `json:"total_reqs"`
	TotalTokens         int       `json:"total_tokens"`
	PromptTokens        int       `json:"prompt_tokens"`
	OutputTokens        int       `json:"output_tokens"`
	ThoughtsTokens      int       `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens int       `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens        int       `json:"cached_tokens"`
	EstimatedCostUSD    float64   `json:"estimated_cost_usd"`
	CacheSavedUSD       float64   `json:"cache_saved_usd"`
	Spend10mUSD         float64   `json:"spend_10m_usd"`
	CostPerHourUSD      float64   `json:"cost_per_hour_usd"`
	RPM                 int       `json:"rpm"`
	TPM                 int       `json:"tpm"`
	PeakRPM             int       `json:"peak_rpm,omitempty"`
	PeakTPM             int       `json:"peak_tpm,omitempty"`
	RPD                 int       `json:"rpd"`
	ChurnPercent        float64   `json:"churn_percent"`
}

// StatusCounters groups aggregate HTTP status counts across all proxied traffic.
type StatusCounters struct {
	Total2xx int `json:"total_2xx"`
	Total4xx int `json:"total_4xx"`
	Total429 int `json:"total_429"`
	Total5xx int `json:"total_5xx"`
}

// StatusSnapshot represents a live JSON-serializable telemetry snapshot of GatewayState.
// Top-level request/token/cost aggregates and Models reflect AI Studio API ("proxy") traffic;
// Antigravity subscription-pool telemetry is exposed in SourcesBreakdown["antigravity"]
// (billing_model: "subscription", estimated_cost_usd: 0) and AntigravityQuotas.
type StatusSnapshot struct {
	Version              string                    `json:"version"`
	Port                 int                       `json:"port"`
	Profile              string                    `json:"profile"`
	Sources              []string                  `json:"sources,omitempty"`
	UptimeSeconds        int64                     `json:"uptime_seconds"`
	TotalRequests        int                       `json:"total_requests"`
	TotalTokens          int                       `json:"total_tokens"`
	PromptTokens         int                       `json:"prompt_tokens"`
	OutputTokens         int                       `json:"output_tokens"`
	ThoughtsTokens       int                       `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens  int                       `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens         int                       `json:"cached_tokens"`
	EstimatedCostUSD     float64                   `json:"estimated_cost_usd"`
	CacheSavedUSD        float64                   `json:"cache_saved_usd"`
	Spend10mUSD          float64                   `json:"spend_10m_usd"`
	Spend10mWarnUSD      float64                   `json:"spend_10m_warn_usd,omitempty"`
	Spend10mWarnExceeded bool                      `json:"spend_10m_warn_exceeded,omitempty"`
	CostPerHourUSD       float64                   `json:"cost_per_hour_usd"`
	StatusCounts         StatusCounters            `json:"status_counts"`
	Models               map[string]ModelSnapshot  `json:"models"`
	SourcesBreakdown     map[string]SourceSummary  `json:"sources_breakdown,omitempty"`
	AntigravityQuotas    *AntigravityQuotaSnapshot `json:"antigravity_quotas,omitempty"`
	AntigravityAlerts    []AntigravityAlert        `json:"antigravity_alerts,omitempty"`
	HasDeprecatedModels  bool                      `json:"has_deprecated_models,omitempty"`
	DeprecatedModels     []string                  `json:"deprecated_models,omitempty"`
	AntigravityAnchored  bool                      `json:"antigravity_anchored,omitempty"`
	AntigravityNextReset time.Time                 `json:"antigravity_next_reset,omitempty"`
	Antigravity5hRolloff time.Time                 `json:"antigravity_5h_rolloff,omitempty"`
	LastClientErr        string                    `json:"last_client_error,omitempty"`
	ConfigWarning        string                    `json:"config_warning,omitempty"`
	Last429RetryIn       int64                     `json:"last_429_retry_seconds,omitempty"`
}
```

### 2.2 Configuration Models (`internal/config`)

```go
package config

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// ModelPricing specifies USD token rates per 1 million tokens for a model family.
type ModelPricing struct {
	InputPer1M       float64 `json:"input_per_1m"`
	CachedInputPer1M float64 `json:"cached_input_per_1m"`
	OutputPer1M      float64 `json:"output_per_1m"`
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description,omitempty"`
	APIKey      string                 `json:"api_key,omitempty"`
	Models      map[string]ModelLimits `json:"models"`
}

// AppConfig represents unified configuration for gemtop parsed from embedded defaults and ~/.gemtop.json.
type AppConfig struct {
	Port                        int                     `json:"port,omitempty"`
	Target                      string                  `json:"target,omitempty"`
	APIKey                      string                  `json:"api_key,omitempty"`
	RefreshIntervalMS           int                     `json:"refresh_interval_ms,omitempty"`
	DefaultProfile              string                  `json:"default_profile,omitempty"`
	DefaultSortBy               string                  `json:"default_sort_by,omitempty"`
	TimeoutSeconds              int                     `json:"timeout_seconds,omitempty"`
	WatchAntigravity            *bool                   `json:"watch_antigravity,omitempty"`
	AntigravityWeekStart        string                    `json:"antigravity_week_start,omitempty"`
	AntigravityUsagePollSeconds *int                      `json:"antigravity_usage_poll_seconds,omitempty"`
	AntigravityWarnThresholds   AntigravityWarnThresholds `json:"antigravity_warn_thresholds,omitempty"`
	UsageLog                    string                  `json:"usage_log,omitempty"`
	Spend10mWarnUSD             float64                 `json:"spend_10m_warn_usd,omitempty"`
	AllowedHosts                []string                `json:"allowed_hosts,omitempty"`
	Pricing                     map[string]ModelPricing `json:"pricing,omitempty"`
	Profiles                    map[string]Profile      `json:"profiles,omitempty"`
}
```

---

## Section 3: Reverse Proxy & Stream Pipeline

### 3.1 Network Transport & Loopback Binding

* Bind strictly to `localhost:<port>`. Binding to `0.0.0.0` or public interfaces is strictly prohibited.
* `bindLoopbackListener` calls Go's `net.Listen("tcp", "localhost:<port>")`, which binds the single resolved loopback address for `localhost` on the host OS (typically `127.0.0.1` or `::1` depending on `/etc/hosts` and resolver order).
* **Automatic Port Fallback (`-auto-port`):** When enabled, automatically increments and binds to the next available loopback port (`port+1` ... `port+10`) if the initial port is occupied.

### 3.2 Gzip Prevention & Rewrite Architecture

* Google Gemini API returns compressed JSON responses when clients emit `Accept-Encoding: gzip`.
* In `Rewrite` (`ProxyRequest.Rewrite`): Strip incoming `Accept-Encoding` header (`req.Header.Del("Accept-Encoding")`), rewrite target host, and inject ambient API keys (`GEMINI_API_KEY` / `GOOGLE_API_KEY`) only for verified loopback or explicitly configured `allowed_hosts` origins.
* In `Transport`: Explicitly configure `DisableCompression: true`.

### 3.3 Streaming Low-Latency Forwarding

* Configure `ReverseProxy.FlushInterval = -1`.
* Every SSE event chunk (`data: {...}\n\n`) is forwarded immediately to the client with zero proxy buffering.

### 3.4 Bounded 64 KB Stream Tap with In-Place Buffer Recycling

* `InspectingReadCloser` wraps `res.Body`.
* Bytes read by the client are piped directly (`io.Reader`).
* Only the trailing 64 KB (`65536 bytes`) are preserved in memory to inspect `usageMetadata`.
* To prevent heap allocation churn during multi-megabyte streams, when buffer capacity exceeds 64 KB, the tail is copied in-place via `copy(r.tailBuf, r.tailBuf[len-maxTailBuf:])` and resliced, maintaining zero continuous heap allocations.

### 3.5 Decoupled Accounting Rule

* HTTP `StatusCounters` (`Total2xx`, `Total4xx`, `Total429`, `Total5xx`) increment strictly for proxied HTTP traffic (`source == "proxy"`).
* Per-model active tracking (`shouldTrackModelInActiveView`) increments `TotalReqs` and `RPD` for `2xx`, `5xx`, and genuine `429` throttles; non-`429` `4xx` responses are excluded from per-model counters, and inaccessible/retired statuses (`401`, `403`, `404`, `410`, or `429` with `limit: 0`) evict the model from the active view.
* Token counts increment **only** if valid `usageMetadata` (or Interactions `usage`) is present in the tail buffer.

---

## Section 4: Hybrid Configuration & State Persistence

### 4.1 Hybrid Configuration System (`config.LoadCatalog`)

* **Embedded Defaults:** `const DefaultConfigJSON` embedded in the binary containing active Gemini 4, Gemini Helium, and active Gemini 3.x / 2.5 Flash-Lite models (`paid` and `free` tiers, with paid-only `gemini-4-carbon` and `gemini-4-neon` omitted from `free`), token pricing catalog, and default settings (`port: 8080`, `refresh_interval_ms: 1000`, etc.). Exact per-project quotas from Google AI Studio can be overlaid via `~/.gemtop.json` or `-override`.
* **User Settings Overlay:** On startup, `config.LoadCatalog` checks for an optional `~/.gemtop.json` settings file. If present, it unmarshals user settings over the defaults.
* **CLI Precedence:** Explicit CLI flags take precedence over both file settings (`~/.gemtop.json`, including `watch_antigravity`) and embedded defaults. Both single-dash (`-flag`) and double-dash (`--flag`) forms are accepted interchangeably (Go stdlib `flag`; short flags are not clustered):

| Short | Full Flag | Type | Default | Role |
| :--- | :--- | :--- | :--- | :--- |
| `-a` | `--auto-port` | `bool` | `false` | Automatic loopback port fallback (`port+1`..`port+10`) |
| `-c` | `--config` | `string` | `~/.gemtop.json` | Unified configuration JSON path |
| `-f` | `--profiles-file` | `string` | `~/.gemtop-profiles.json` | Optional legacy custom profiles JSON path |
| `-h` | `--help` | `bool` | `false` | Print grouped CLI usage and exit `0` |
| — | `--init-config` | `bool` | `false` | Write default configuration JSON to `--config` path (`0600`, refuses to overwrite) and exit `0` |
| `-l` | `--plain` | `bool` | `false` | Non-interactive accessible plain stream log mode |
| `-n` | `--no-color` | `bool` | `false` | Strip ANSI colors (monochrome layout) |
| `-o` | `--override` | `string` | `""` | Ad-hoc model quota override (`model:rpm=...,tpm=...,rpd=...`) |
| `-p` | `--port` | `int` | `8080` | Local loopback port (`localhost:<port>`) |
| `-P` | `--profile` | `string` | `paid` | Active quota profile (`paid`, `free`, or custom) |
| `-r` | `--reset-state` | `bool` | `false` | Start clean and clear persisted session state |
| `-s` | `--state-file` | `string` | `~/.gemtop-state[-<port>].json` | Custom session state JSON path |
| `-t` | `--target` | `string` | `https://generativelanguage.googleapis.com` | Target upstream URL |
| `-T` | `--timeout` | `int` | `60` | Upstream response header timeout (seconds) |
| `-u` | `--usage-log` | `string` | `""` | Append-only `0600` JSONL completion telemetry log path |
| `-U` | `--agy-usage-interval` | `int` | `15` | Poll interval in seconds for `agy usage --output-format json` (`min 5`, `0` to disable) |
| `-v` | `--version` | `bool` | `false` | Print version and exit `0` |
| `-w` | `--watch-antigravity` | `bool` | `true` | Enable passive Antigravity `transcript.jsonl` watcher (`-w=false` to disable) |

### 4.2 Telemetry Persistence (`config.ResolveStateFilePath`) & Cost Accounting

* Daily session statistics (RPD counts, 4-way token breakdowns, cumulative `SpendUSD` / `SavedUSD`, and HTTP status breakdowns) are persisted atomically to `~/.gemtop-state.json`.
* **4-Way Cost & Quota Contract (`config.EstimateTokenCostUSD`, `stats.ComputeModelRunway`):**
  * Prompt tokens split into **Uncached Input** (`prompt - cached`) at `input_per_1m` and **Cached Input** at `cached_input_per_1m` (~95% discount, computing `CacheSavedUSD` relative to uncached list rates while still counting 1:1 against **TPM** limits).
  * Output tokens split into **Visible Output** (`candidates - thoughts`) and **Thinking** (`thoughts`), both billed at `output_per_1m`.
  * Under the `free` profile, displayed active spend is `$0.00` while estimated list savings are preserved.
  * **Time-to-Limit Runway:** Computes bottleneck duration from active RPM/TPM burn rates or remaining RPD headroom (e.g., `4m TPM`, `12m RPM`, `18req RPD`, `45m RPD`, or `SAFE`).
* **Multi-Instance State Isolation:** Non-default ports (e.g. `8081`) automatically namespace their disk state to `~/.gemtop-state-<port>.json` (e.g. `~/.gemtop-state-8081.json`), unless an explicit path is specified via `-state-file`.
* **Periodic 30-Second Auto-Flush & Graceful Signals:** A background timer periodically flushes disk state (`0600` + `fsync`), and `SIGINT`/`SIGTERM` handlers flush telemetry and restore terminal state on exit. Disk loads enforce bounded reads (`io.LimitReader`) and model-map cardinality caps.
* **Daily Slate Pruning & Manual Reset:** Resets automatically at 00:00 Pacific Time (`America/Los_Angeles` via embedded `time/tzdata`). On startup, `StateStore.Load` starts clean when the persisted state file is from a previous Pacific date and skips zero-RPD ghost models, preventing stale historical models from reappearing with zero traffic. Operators can also start fresh via `-reset-state` or clear and flush immediately via `[c]` (`GatewayState.Reset()` + `OnClear`).

### 4.3 Passive Antigravity Watcher & `agy /usage` Poller (`internal/antigravity`)

* Enabled by default (opt-out via `-w=false` / `--watch-antigravity=false` or `"watch_antigravity": false` in `~/.gemtop.json`); rendered in its own independent **ANTIGRAVITY** section on the unified single-screen dashboard with zero combined aggregation against AI Studio API limits.
* **Official `agy usage --output-format json` Poller (`UsagePoller`):** Resolves `agy` via `exec.LookPath("agy")` without a shell, runs at `15s` default cadence (configurable via `antigravity_usage_poll_seconds` or `-U` / `--agy-usage-interval`, clamped to a `5s` safety floor when positive, or `0` to disable CLI subprocess polling), enforces a `5s` timeout, `64 KB` stdout/stderr caps, and `atomic.Bool` single-flight guard, and maps official quota pools returned by `agy usage` (`Gemini pool` and `Claude pool`, each with `5h` & `weekly` remaining % + reset countdown). Missing binary, BYOK/unauthenticated sessions, timeouts, and disabled polling emit explicit non-blocking fallback reasons.
* **Passive Transcript Watcher (`Watcher`):** Polls `~/.gemini/antigravity*/brain/*/.system_generated/logs/transcript.jsonl` read-only via `os.OpenRoot` (`internal/fsutil`) byte-offset cursors (1.5s cadence, bounded `256 KB` line reader, max 64 active files, rejecting symlinks/FIFOs, seeking to EOF on pre-existing transcripts at startup and reading newly created conversations from offset `0`), computing live `5h` burn rates and cache efficiency.
* Ingests `PLANNER_RESPONSE` (`status == "DONE"`) and `CHECKPOINT` (`/compact`, attributed to the conversation's last seen model) using additive token accounting (`PromptTokenCount = input_tokens + cache_read_tokens`), emitting sanitized model IDs and numeric `stats.UsageMetadata` into `GatewayState.RecordCompletionWithSource("antigravity", ...)` without retaining or exposing prompt text or filesystem paths.

### 4.4 Append-Only JSONL Usage Telemetry Export (`stats.UsageLogger`)

* Enabled via `-u` / `--usage-log <path>` or `"usage_log"` in `~/.gemtop.json` (disabled by default).
* Opens parent directory via stdlib `os.OpenRoot` (`Go 1.26+` security-supported toolchain floor), rejects pre-existing non-regular targets (directories, symlinks, FIFOs), enforces `0700` parent directories and `0600` owner-only file permissions, and appends one compact JSONL object per completion (`ts`, `source`, `profile`, `model`, `status_code`, and numeric token counts only — zero API keys, prompt text, response bodies, or local paths).

---

## Section 5: Security & Host Validation

### 5.1 Host Header Validation (DNS Rebinding Guard)

* Verifies `Host` header against normalized loopback destinations (`localhost`, `localhost.`, `127.0.0.1`, `::1`) or custom configured `allowed_hosts`.

### 5.2 Origin, Loopback CORS & CSRF Isolation

* Blocks cross-origin requests with unauthorized `Origin` headers (requiring `http`/`https` loopback hosts or explicitly configured `allowed_hosts`, without userinfo/path/query/fragment) or `Sec-Fetch-Site: cross-site`.
* Intercepts `OPTIONS` preflight requests from verified loopback or `allowed_hosts` origins locally with `204 No Content`, echoing `Access-Control-Allow-Origin` along with `Access-Control-Allow-Methods: GET, POST, OPTIONS`, `Access-Control-Allow-Headers`, and `Vary`.
* Normalizes `Access-Control-Allow-Origin` and `Vary: Origin` on proxied and `502` responses for verified loopback and `allowed_hosts` origins without header duplication.

### 5.3 Internal Gateway Endpoints

* Intercepts `GET`/`HEAD` requests to `/__gemtop/health` and `/__gemtop/status` behind all loopback security guards (`Host`, `Origin`, `Sec-Fetch-Site`) without proxying upstream or mutating telemetry counters. Non-`GET`/`HEAD` requests return `405 Method Not Allowed` with `Allow: GET, HEAD, OPTIONS`.

* Both endpoints return `Content-Type: application/json`, `Cache-Control: no-store`, and echoed `Access-Control-Allow-Origin` + `Vary: Origin` for verified loopback browser origins.

* **`GET /__gemtop/health`** response schema:

  ```json
  { "status": "ok", "version": "1.20270101.1", "port": 8080, "uptime_seconds": 142 }
  ```

* **`GET /__gemtop/status`** response schema (`stats.StatusSnapshot`):

  ```json
  {
    "version": "1.20270101.1",
    "port": 8080,
    "profile": "paid",
    "sources": ["Proxy", "Antigravity"],
    "uptime_seconds": 142,
    "total_requests": 1,
    "total_tokens": 60,
    "prompt_tokens": 42,
    "output_tokens": 18,
    "cached_tokens": 10,
    "estimated_cost_usd": 0.000368,
    "cache_saved_usd": 0.0000285,
    "spend_10m_usd": 0.000368,
    "cost_per_hour_usd": 0.02208,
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
        "estimated_cost_usd": 0.000368,
        "cache_saved_usd": 0.0000285,
        "spend_10m_usd": 0.000368,
        "cost_per_hour_usd": 0.02208,
        "rpm": 1,
        "tpm": 60,
        "rpd": 1,
        "churn_percent": 100
      }
    },
    "sources_breakdown": {
      "proxy": { "billing_model": "api", "total_requests": 1, "total_tokens": 60, "estimated_cost_usd": 0.000368, "models": {} },
      "antigravity": { "billing_model": "subscription", "total_requests": 4, "total_tokens": 12400, "estimated_cost_usd": 0, "window_5h_turns": 4, "window_5h_tokens": 12400, "models": {} }
    },
    "antigravity_quotas": {
      "available": true,
      "source": "agy /usage",
      "groups": [
        {
          "group_name": "Gemini models",
          "five_hour_limit": { "remaining_percentage": 60 },
          "weekly_limit": { "remaining_percentage": 78 }
        }
      ]
    }
  }
  ```

### 5.4 Terminal Injection Shield

* Rejects C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), and Unicode Bidi overrides (`\u202A`–`\u202E`).

### 5.5 HTTP Server Timeout Hardening

* Enforces `ReadHeaderTimeout: 5s`, `IdleTimeout: 60s`, and `MaxHeaderBytes: 1 MB` on the loopback `http.Server` to prevent slow-header or connection-starvation abuse.

---

## Section 6: ANSI Terminal Formatting & Layout Engine

* **WCAG 2.1 Double-Encoding:** Color-coded status badges (`[OK]` green, `[WARN]` yellow, `[CRIT]` red) with visual text markers.
* **Strict 76-Column Single-Screen Adaptive Layout:** Displays **AI STUDIO API** (`$ today`, `$/hr`, `Saved`, live `Burn` + `HOT+X%` flag, `Runway`, `Cache %`, `Thk %`, and `4-way` detailed token split) and **ANTIGRAVITY** (`agy /usage` 5h/weekly pool bars for Gemini and Claude pools + local `5h BURN`, `5h TOK`, and `7d TOK` transcript table sorted with active `5h` models ahead of idle `7d`-only models within each provider pool) on one screen with zero combined aggregation; idle sections collapse to 1 line, and visible model counts plus verbosity (`Compact` `h <= 24`, `Standard` `25..33`, `Detailed` `h >= 34`, overridable via `[v]`) dynamically fill available height (`<= h`, strict `<= 24` when `h <= 24`) with clamped per-section pagination (`tui.ResolveSectionScrollBounds`, `tui.ClampScrollOffset`).
* **Visible Width Calculation (`tui.VisibleWidth`, `tui.TruncateVisible`):** ANSI sequences and zero-width runes are handled consistently for exact column measurements and truncation.
* **Screen Anti-Ghosting (`tui.FormatScreen`):** Emits `\033[K` on every line and `\033[J` on the screen base.

---

## Section 7: Interactive Terminal Experience

### 7.1 Interactive Terminal Keybindings

* `[Space]`: Pause / Resume screen rendering (counters continue in background).
* `[p]`: Cycle active quota profile (`paid` ➔ `free` ➔ `custom`).
* `[s]`: Cycle model ranking metric (`tokens` ➔ `requests` ➔ `cost`) and reset viewport scroll offset.
* `[v]`: Cycle layout density (`Auto` ➔ `Compact` ➔ `Detailed`).
* `[↑/↓]` / `[j/k]`: Scroll the focused model table when more active models exist than fit on screen (clamped safely on `SIGWINCH` resize and model count changes; `tui.HandleKeypressesFromReaderWithHeight` consumes full ANSI CSI/SS3 sequences cleanly).
* `[Tab]`: Switch `[↑/↓]` / `[j/k]` scroll focus between the AI Studio API and Antigravity tables when both overflow.
* `Ctrl+L`: Trigger immediate full-screen redraw.
* `[c]`: Clear active models, rolling counters, and status totals, flushing the clean state to disk immediately.
* `[h]` / `[?]`: Open Help & Metric Definitions overlay.
* `[l]`: Open Google Gemini Quota Portals & Limits navigation overlay.
* `[q]` / `Ctrl+C`: Graceful shutdown with state flush and terminal restoration.

---

## Section 8: Model Drift & Deprecation Detection System

* Normalizes model identifiers via `config.NormalizeModelID` and extracts `(major, minor)` versions via `config.ParseGeminiVersion` (`config.ExtractGeminiMajorVersion` wrapper), supporting legacy, current, and future (`Gemini 5+` / non-numeric) naming schemes.
* Evaluates configured models (`~/.gemtop.json`, `~/.gemtop-profiles.json`, `-override`) and live proxied traffic against active embedded defaults and `config.KnownDeprecatedModels` (catching both `< minActiveVersion` legacy models and same-generation/unversioned deprecations such as `gemini-4-argon` and `gemini-pro`), mapping deprecated auto-routed models to their replacement's quota limits when unlisted.
* Surfacing generation-agnostic warnings in TUI empty state, expanded diagnostics, and compact `80x24` layouts without exceeding the 76-column / 24-line budget.
* Verified offline (`TestDefaultConfigNoDeprecatedModels`, `TestExtractGeminiMajorVersion`), on push/PR CI (`GEMTOP_VERIFY_LIVE_DOCS=1 go test -v -run TestDefaultConfigLivePublicDocs ./internal/config`), and via a daily scheduled GitHub Actions workflow (`.github/workflows/catalog-drift.yml`) that checks `models.md.txt`, `deprecations.md.txt`, and `pricing.md.txt` for newly launched GA models, pricing/date transitions, Free Tier changes, and deprecations.

---

## Section 9: Verification & E2E Testing

* **Domain Unit Tests:** Decomposed 1-to-1 into focused domain test suites:
  * `antigravity/watcher_test.go` & `usage_poller_test.go`: Startup seek-to-end with `lastModel` tail seeding, incremental JSONL appends, `PLANNER_RESPONSE` + `CHECKPOINT` additive token accounting, oversized line bounds (`256 KB`), truncation rewind; plus `agy usage --output-format json` parsing, fallback classifications, `5s` clamping / `0` disable, and `-race` single-flight execution.
  * `config_test.go` & `doc_parser_test.go`: Hybrid defaults, user overlay & malformed JSON error surfacing, profile overrides, pricing rates & 4-way USD estimation (`EstimateTokenCostUSD`), poll interval resolution, generation-agnostic model drift/deprecation detection, public-docs Markdown validation, secure file permissions (`0600`), timeout configuration, port-namespaced state paths, and profile/top-level API keys.
  * `fsutil/fsutil_test.go`: `os.OpenRoot`-confined atomic `0600` writes, exclusive `O_CREATE|O_EXCL|O_NOFOLLOW` config initialization, bounded regular-file reads, symlink/FIFO rejection, and `0600` permission tightening.
  * `proxy_test.go`: Model route extraction (including native Gemini Interactions API `/v1*/interactions` JSON/SSE model & snake_case usage parsing), usage metadata streaming parser, error message extraction, loopback/origin security, URL redaction, Go 1.22 `Rewrite` pipeline, and normalized loopback CORS headers (including `502` error responses).
  * `stats_test.go` & `usage_log_test.go`: 60s sliding window rates, 5m churn tracking, 10m spend window, `free` profile `$0.00` spend + savings tracking, `ComputeModelRunway`, `SetAntigravityQuotas`, atomic disk persistence with `fsync`, previous-day slate pruning, `Reset()`, live `Snapshot()` generation, and append-only `0600` `UsageLogger` JSONL export (symlink/directory rejection, permission tightening, and `-race` concurrency).
  * `terminal_test.go`: C0/C1/Bidi injection shielding, `TIOCGWINSZ` terminal sizing, alternate screen restoration, panic hooks, `SIGWINCH` delivery.
  * `tui_test.go`: WCAG 2.1 status badge formatting, Unicode sparklines, pool progress bars, box visual geometry (76 columns across empty/help/quota/active views), adaptive 24/30/38-line single-screen layouts (`[v]` density cycling, `[s]` 3-way cost sort & `[Tab]` per-section focus), official `agy /usage` + fallback rendering, viewport scroll clamping & rendering, ANSI CSI/SS3 keypress & `Ctrl+L` decoding, and concurrent render/scroll/plain-log race safety.
  * `main_test.go`: Server error context cancellation, CLI flag defaults, single-letter & double-dash flag alias precedence (including `-U` / `--agy-usage-interval`), grouped usage output, loopback CORS `OPTIONS` preflights, `/__gemtop/health` & `/__gemtop/status` endpoints (with cost & `antigravity_quotas` payloads), and concurrent endpoint/traffic race stress.
* **Integration Tests (`tests/integration_test.go`):** Executes full in-process proxy pipelines against live loopback HTTP/SSE mock servers using `proxy.NewGatewayReverseProxy` with complete host/origin guards matching `main.go`.
* **End-to-End Binary Tests (`tests/e2e_test.go`):** Compiles `./cmd/gemtop` and executes the real binary as an isolated subprocess to verify `-v`, `-h`/`--help` (exit `0` + grouped aliases), single-letter CLI aliases (`-w`, `-l`, `-n`, `-r`, `-p`, `-P`, `-c`, `-s`, `-t`, `-T`, `-U`), loopback proxying (including `gemini-5-*` future models), `-watch-antigravity` passive transcript tailing, real `main.go` Host/Origin/Fetch-Metadata security guards, loopback CORS preflights & proxied response headers, `/__gemtop/health` & `/__gemtop/status` endpoints, `-port` collision / `-auto-port` fallback, `-reset-state`, `-plain` stdout logging, and graceful `SIGINT` state persistence.

---

## Section 10: Error Handling & Resilience Matrix

* **Port Collision (EADDRINUSE):** Helpful error with `-port=<port+1>` or automatic fallback with `-auto-port`.
* **Terminal Underflow (< 80x24):** Clean warning prompting user to resize window or run with `-plain`.
* **API Rate Limiting (429):** Displays `Retry-After` countdown and direct Google Cloud Quota Increase URL.

---

## Section 11: Specification Invariants & Compliance Checklist

* [x] **Zero Dependencies:** Pure Go standard library (`CGO_ENABLED=0`).
* [x] **Self-Contained & Portable:** Zero machine-local paths or hardcoded external tool paths in tracked files; runtime home paths resolve portably and developer hooks fall back cleanly to standard Go tooling.
* [x] **Active Models Only:** Gemini 4 (Carbon, Neon, Hydrogen), Gemini Helium, and active Gemini 3.x / 2.5 Flash-Lite models.
* [x] **Multi-Instance Isolation:** Port-namespaced state files.
* [x] **POSIX Multi-Platform:** macOS and Linux support.
* [x] **Domain Modularization:** Cohesive split into domain modules (`antigravity`, `config`, `fsutil`, `proxy`, `stats`, `terminal`, `tui`, and `main`).
* [x] **Go 1.22 Proxy Modernization:** Modern `ProxyRequest.Rewrite` reverse proxy architecture.
* [x] **Modular Test Suite:** 1-to-1 domain unit test suites, multi-package integration suite (`tests/integration_test.go`), and compiled-binary E2E suite (`tests/e2e_test.go`).
* [x] **Standard Go Project Layout:** Segregated into `cmd/`, `internal/`, and `tests/`.
* [x] **Go-Safe CalVer:** Unified `v1.20270101.1` (`v1.YYYYMMDD.N`, 1-indexed) across binary, CLI flags (`-v`, `--version`), and documentation.
