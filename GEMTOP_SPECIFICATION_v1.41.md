# gemtop — Specification v1.41 (Distribution Integrity, Ergonomics & Runtime Hardening)

A zero-install, real-time terminal capacity monitor, local gateway, and quota governance proxy for the Google Gemini API.

---

## Section 1: Project Overview & Engineering Standards

* **Binary Name:** `gemtop`
* **Repository Placeholder:** [https://github.com/placeholder-org/gemtop](https://github.com/placeholder-org/gemtop)
* **Implementation Language:** Go 1.22+
* **Dependencies:** Strictly 100% Go standard library (`go.mod` has no external dependencies; compiles with `CGO_ENABLED=0`).
* **Target Platforms:** macOS Apple Silicon (`darwin-arm64`), macOS Intel (`darwin-amd64`), Linux (`linux-amd64`, `linux-arm64`), Windows (`windows-amd64.exe`).
* **Distribution Mechanics:** Source compilation (`go build -ldflags="-s -w" -o gemtop main.go`) and pre-compiled standalone Go binary releases accompanied by SHA256 integrity checksums (`checksums.txt`).
* **Style Guide Conformance:** Follows the [Google Go Style Guide](https://google.github.io/styleguide/go/) (Style Decisions & Best Practices):
  * Package-level documentation comments starting with `// Package main ...`.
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

### 1.2 Zero-Trust Local Proxy Security Architecture & Hybrid Configuration
Local reverse proxies binding to loopback addresses (`localhost`) face distinct attack surfaces from browser sandboxes, local scripts, and terminal emulators:
1. **Drive-By CSRF & Origin Isolation:** Untrusted web applications loaded in a user's browser can issue cross-origin requests to `http://localhost:<port>`. Enforces origin validation and blocks any request with an external `Origin` or `Sec-Fetch-Site: cross-site`.
2. **Safe Ambient Credential Guard:** Ambient environment keys (`GEMINI_API_KEY`, `GOOGLE_API_KEY`) must **never** be injected on behalf of external browser origins. Injection is strictly restricted to verified loopback consumers.
3. **Zero-Leak Error Handling:** `httputil.ReverseProxy` must install a dedicated `ErrorHandler` that uses regex credential redaction (`sanitizeURL`) to prevent API keys in request paths from leaking to logs, error output, or terminal screens.
4. **ANSI/C1 & Unicode Terminal Injection Shield:** Upstream error messages or dynamic model identifiers could deliver malicious escape sequences. Sanitizes all terminal strings against C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), Unicode Bidirectional Overrides (`\u202A`–`\u202E`), and line delimiters.
5. **Hybrid Configuration System:** Combines an embedded default JSON configuration string via `//go:embed` / raw string literal with an optional user settings overlay (`~/.gemtop.json`), while persisting daily session statistics separately in `~/.gemtop-state.json`.
6. **Active Models Only:** Strictly enforces current active models (`gemini-3.8-flash`, `gemini-3.5-flash-lite`, `gemini-3.1-pro-preview`), completely omitting deprecated Gemini 1.x and 2.x models.

```text
[Local App / IDE / Python / Swift] ──(HTTP)──> [localhost:8080 (Dual-Stack IPv4 + IPv6)]
                                                       │
                                         Host Header Guard: Normalize + RFC 1122 Loopback (127.0.0.0/8, ::1)
                                         Origin / Sec-Fetch-Site Guard: Block External Web Origins (Anti-CSRF)
                                         Director: Safe Ambient Key Injection (Local Only) & Gzip Prevention
                                         ReverseProxy: FlushInterval = -1 & Transport Hardening
                                         Custom ErrorHandler: Redacts Keys & Increments 5xx Metrics
                                         InspectingReadCloser (64 KB Bounded Tail Tap, Zero-Alloc Copy)
                                                       │
                                                       ▼
                                        [generativelanguage.googleapis.com] (TLS)
                                                       │
                                                       ▼
                                         [In-Memory Metric Engine] (sync.RWMutex, Bounded Cardinality)
                                                       │
                                                       ▼
                                        [Precision TUI / Plaintext Engine]
                                        (Visible Width Invariant & C0/C1/Bidi Injection Shield)
```

---

## Section 2: Data Models & Go Types

```go
package main

import (
	"sync"
	"time"
)

// UsageMetadata represents trailing token usage metadata returned by the Gemini API.
type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// GeminiResponse represents a minimal Gemini API response containing usage metadata.
type GeminiResponse struct {
	UsageMetadata UsageMetadata `json:"usageMetadata"`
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
	Models          map[string]*ModelStats
	Total2xx        int
	Total4xx        int
	Total429        int
	Total5xx        int
	Last429Time     time.Time
	Last429RetryIn  time.Duration
	LastClientError string
	LastClientTime  time.Time
	StartTime       time.Time
	IsPaused        bool
	SortBy          string // "tokens" or "requests"
	ShowHelp        bool
	CurrentProfile  string
}

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description"`
	Models      map[string]ModelLimits `json:"models"`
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

// AppConfig represents unified configuration for gemtop parsed from embedded defaults and ~/.gemtop.json.
type AppConfig struct {
	Port              int                `json:"port"`
	Target            string             `json:"target"`
	RefreshIntervalMS int                `json:"refresh_interval_ms"`
	DefaultProfile    string             `json:"default_profile"`
	DefaultSortBy     string             `json:"default_sort_by"`
	AllowedHosts      []string           `json:"allowed_hosts"`
	Profiles          map[string]Profile `json:"profiles"`
}
```

---

## Section 3: Reverse Proxy & Stream Pipeline

### 3.1 Network Transport & Dual-Stack Binding
* Bind strictly to `localhost:<port>`. Binding to `0.0.0.0` or public interfaces is strictly prohibited.
* Go's `net.Listen("tcp", "localhost:8080")` resolves dual-stack `127.0.0.1` and `::1`.

### 3.2 Gzip Prevention
* Google Gemini API returns compressed JSON responses when clients emit `Accept-Encoding: gzip`.
* In `Director`: Strip incoming `Accept-Encoding` header (`req.Header.Del("Accept-Encoding")`).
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

### 3.6 Model Name Resolution
* URL path parser extracting model identifier from `/v1beta/models/{model_id}:action` or `/v1/models/{model_id}`.
* Action suffixes (`:generateContent`, `:streamGenerateContent`, `:countTokens`, `:embedContent`) are stripped.
* Model strings are passed through `sanitizeTerminalString` before inclusion in internal telemetry tables.

### 3.7 Ambient Environment API Key Auto-Injection
* If an incoming client request does not supply an API key in query parameters (`?key=`), header (`x-goog-api-key`), or `Authorization` header:
* `gemtop` checks if the request is from a legitimate local loopback source:
  * No external `Origin` header.
  * No `Sec-Fetch-Site: cross-site` header.
* If safe, `gemtop` inspects its local environment for `GEMINI_API_KEY` or `GOOGLE_API_KEY` and injects it as `x-goog-api-key`.
* If a request originates from an untrusted browser origin, ambient key injection is completely bypassed, and the cross-origin request is rejected.

### 3.8 Custom Proxy Error Handler & Credential Shield
* Default `httputil.ReverseProxy` logs raw connection errors to stderr, which can leak sensitive URL query parameters (`?key=...`) and fail to increment gateway 5xx statistics.
* `proxy.ErrorHandler` is configured to:
  1. Increment `gatewayState.Total5xx`.
  2. Redact sensitive API keys in the URL using `sanitizeURL`.

---

## Section 4: Hybrid Configuration & State Persistence

### 4.1 Hybrid Configuration System (`loadAppConfig`)
* **Embedded Defaults:** `const defaultConfigJSON` embedded in the binary via `//go:embed` / raw string literal containing active models (`gemini-3.8-flash`, `gemini-3.5-flash-lite`, `gemini-3.1-pro-preview`) and default settings (`port: 8080`, `refresh_interval_ms: 1000`, etc.).
* **User Settings Overlay:** On startup, `loadAppConfig` checks for an optional `~/.gemtop.json` settings file. If present, it unmarshals user settings over the defaults.
* **CLI Precedence:** Explicit CLI flags (`-port`, `-profile`, `-config`, `-target`) take precedence over both file settings and embedded defaults.

### 4.2 Telemetry Persistence (`~/.gemtop-state.json`)
* Daily session statistics (RPD counts, token totals, HTTP status breakdowns) are persisted atomically to `~/.gemtop-state.json` (with backward compatibility fallback to legacy `~/.gemtop.json`).
* **Multi-Instance State Isolation:** When running on a non-default port (e.g. `8081`) without an explicit `-state-file` override, state automatically namespaces to `~/.gemtop-state-<port>.json` (e.g. `~/.gemtop-state-8081.json`). Custom state file locations are supported via `-state-file`.
* Resets automatically at 00:00 Pacific Time (`PacificLoc`).

---

## Section 5: Security & Host Validation

### 5.1 Host Header Validation (DNS Rebinding Guard)
* Verifies `Host` header against normalized loopback destinations (`localhost`, `localhost.`, `127.0.0.1`, `::1`) or custom configured `allowed_hosts`.

### 5.2 Origin & CSRF Isolation
* Blocks cross-origin requests with unauthorized `Origin` headers or `Sec-Fetch-Site: cross-site`.

### 5.3 Terminal Injection Shield
* Rejects C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), and Unicode Bidi overrides (`\u202A`–`\u202E`).

### 5.4 Shutdown Security Check (`ensureSecureConfigPermissions`)
* On application shutdown, `ensureSecureConfigPermissions()` inspects POSIX permissions on `~/.gemtop.json`.
* If permissions are wider than `0600` (e.g. `0644`), `os.Chmod` locks the permissions down to `0600` and prints a security log (`🔒 Secured ~/.gemtop.json permissions to 0600`).

---

## Section 6: Terminal Layout & Visual Geometry

### 6.1 ANSI-Invariant Visible Width Calculation
* `stripAnsi(s)` and `visibleWidth(s)` ensure accurate monospaced column footprints.

### 6.2 76-Column Card Framing (`BoxInnerWidth = 72`)
* Strict geometric box primitives (`makeBoxTop`, `makeBoxRow`, `makeBoxRowSplit`, `makeBoxBottom`).

### 6.3 Anti-Ghosting Screen Protocol (`formatScreen`)
* Appends `\033[K` per line and concludes with `\033[J` to prevent residual character bleed.

### 6.4 Compact ISO UK Datestamp Integration
* Live datestamps (`YYYYMMDDTHHmmss+0100` / `YYYYMMDDTHHmm+0100` in `Europe/London` timezone) are displayed across top workspace windows, navigation tabs, source code views, spec compliance certification banners, and quickstart SDK headers.

---

## Section 7: CLI Flags & Configuration Options

| Flag / Env Var | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `-port` | int | `8080` | Local loopback port (`localhost:<port>`). |
| `-profile` | string | `paid` | Active quota profile (`paid`, `free`, or custom profile name). |
| `-config` | string | `~/.gemtop.json` | Path to unified configuration JSON. |
| `-profiles-file` | string | `~/.gemtop-profiles.json` | Path to legacy custom profiles JSON. |
| `-override` | string | `""` | Ad-hoc limit override (e.g. `"gemini-3.8-flash:rpm=30,rpd=3000"`). |
| `-target` | string | `https://generativelanguage.googleapis.com` | Target upstream URL. |
| `-plain` | bool | `false` | Non-interactive accessible stream mode. |
| `-no-color` / `NO_COLOR` | bool | `false` | Strips all ANSI colors; activates monochrome layout. |

---

## Section 8: Verification & Quality Assurance Checklist

* [x] **Zero Dependencies:** Builds cleanly with `CGO_ENABLED=0` and empty `go.sum`.
* [x] **Google Go Style:** Fully conforms to Google Go Style Guide.
* [x] **Hybrid Configuration Engine:** Embedded defaults + `~/.gemtop.json` user settings overlay + CLI flag precedence.
* [x] **Active Models Only:** Deprecated Gemini 1.x and 2.x models fully removed; active models (`gemini-3.8-flash`, `gemini-3.5-flash-lite`, `gemini-3.1-pro-preview`) configured.
* [x] **Compact ISO UK Datestamps:** `Europe/London` timestamps integrated across all workspace windows and tabs.
* [x] **DNS Rebinding & CSRF Guards:** Full loopback verification and origin isolation.
* [x] **Terminal Safety & Anti-Ghosting:** Clean screen rendering protocol with `\033[K` and `\033[J`.

---

## Section 12: Version 1.41 Changelog & Engineering Invariants

### 12.1 Distribution Mechanics & Release Integrity Verification
* **Placeholder Repository Specification:** Official GitHub repository URI standardized as `https://github.com/placeholder-org/gemtop` across documentation, source headers, and UI preview controls.
* **Pre-Compiled Standalone Binary Distribution:** Standalone Go binaries cross-compiled with `CGO_ENABLED=0` for POSIX Unix platforms: macOS (`gemtop-darwin-arm64`, `gemtop-darwin-amd64`) and Linux (`gemtop-linux-amd64`, `gemtop-linux-arm64`).
* **SHA256 Integrity Verification Protocol:** Every release package includes an accompanying `checksums.txt` manifesto. Users verify artifact integrity via `shasum -a 256 -c checksums.txt --ignore-missing` before execution.

### 12.2 Developer-Ergonomic Onboarding & Diagnostic Matrix
* **30-Second Quickstart Ergonomics:** Restructured `README.md` onboarding sequence to prioritize immediate 1-line installation (`curl -fsSL ... | bash`) and source compilation instructions ahead of deep technical policy disclosures.
* **IDE & SDK Integration Cards:** Explicit zero-code-change configuration snippets for Cursor, VS Code, Python (`google-genai`), Node.js, Go, and OpenAI SDK compatibility.
* **Diagnostic Error Resolution Matrix:** Standardized troubleshooting guide mapping HTTP status codes (401, 403, 429, 502/503) and TUI rendering anomalies directly to concrete terminal commands and root-cause solutions.

### 12.3 Bounds-Checked String Repetition Invariant (`getBar`)
* **Runtime RangeError Prevention:** Refactored TUI and UI progress bar generation (`getBar(curr, limit, width)`) to calculate `safeWidth = Math.max(0, Math.floor(width))` and enforce non-negative values (`Math.max(0, ...)`):
  ```typescript
  const getBar = (curr: number, limit: number, width = 25) => {
    const safeWidth = Math.max(0, Math.floor(width));
    if (safeWidth === 0) return '';
    if (limit <= 0) {
      const fill = curr > 0 ? Math.min(safeWidth, Math.max(0, Math.round(safeWidth * 0.3))) : 0;
      const empty = Math.max(0, safeWidth - fill);
      return '█'.repeat(fill) + '░'.repeat(empty);
    }
    const ratio = Math.max(0, Math.min(1, curr / limit));
    const fill = Math.min(safeWidth, Math.max(0, Math.round(ratio * safeWidth)));
    const empty = Math.max(0, safeWidth - fill);
    return '█'.repeat(fill) + '░'.repeat(empty);
  };
  ```
* **Invariant:** Guarantees that neither `fill` nor `empty` passed to `String.prototype.repeat()` can ever be negative, preventing unhandled `RangeError: Invalid count value` exceptions under any input ratio or display constraint.
 
### 12.4 Multi-Instance State Isolation & Auto-Port Binding
* **Concurrent Multi-Project Execution:** Allows developers to execute multiple `gemtop` proxies concurrently on the same machine without port or state contention.
* **Auto-Port Detection (`-auto-port`):** When enabled, automatically scans and binds to the next available loopback port (`port+1` through `port+10`) if the initial port is busy (`EADDRINUSE`).
* **State File Namespacing (`resolveStateFilePath`):** Dynamically isolates disk telemetry per instance (`~/.gemtop-state-<port>.json`) or per custom flag (`-state-file`), preserving session telemetry integrity across projects.
