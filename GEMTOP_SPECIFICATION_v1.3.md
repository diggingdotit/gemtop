# gemtop — Specification v1.3 (Zero-Trust Local Security Architecture & Quality Blueprint)

A zero-install, real-time terminal capacity monitor, local gateway, and quota governance proxy for the Google Gemini API.

---

## Section 1: Project Overview & Engineering Standards

* **Binary Name:** `gemtop`
* **Implementation Language:** Go 1.22+
* **Dependencies:** Strictly 100% Go standard library (`go.mod` has no external dependencies; compiles with `CGO_ENABLED=0`).
* **Target Platforms:** macOS Apple Silicon (`darwin-arm64`), Linux (`linux-amd64`, `linux-arm64`).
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

### 1.2 Zero-Trust Local Proxy Security Architecture (v1.3 Standard)
Local reverse proxies binding to loopback addresses (`localhost`) face distinct attack surfaces from browser sandboxes, local scripts, and terminal emulators:
1. **Drive-By CSRF & Origin Isolation:** Untrusted web applications loaded in a user's browser can issue cross-origin requests to `http://localhost:<port>`. v1.3 enforces origin validation and blocks any request with an external `Origin` or `Sec-Fetch-Site: cross-site`.
2. **Safe Ambient Credential Guard:** Ambient environment keys (`GEMINI_API_KEY`, `GOOGLE_API_KEY`) must **never** be injected on behalf of external browser origins. Injection is strictly restricted to verified loopback consumers.
3. **Zero-Leak Error Handling:** `httputil.ReverseProxy` must install a dedicated `ErrorHandler` that uses regex credential redaction (`sanitizeURL`) to prevent API keys in request paths from leaking to logs, error output, or terminal screens.
4. **ANSI/C1 & Unicode Terminal Injection Shield:** Upstream error messages or dynamic model identifiers could deliver malicious escape sequences. v1.3 sanitizes all terminal strings against C0 controls, 8-bit C1 controls (`0x80`–`0x9F`), Unicode Bidirectional Overrides (`\u202A`–`\u202E`), and line delimiters.
5. **Race-Free Atomic File Persistence:** Temporary files created for atomic disk writes (`~/.gemtop.json`) must use cryptographically unguessable temporary paths (`os.CreateTemp`) with POSIX `0600` permissions.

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

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop.json.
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

### 3.7 Ambient Environment API Key Auto-Injection (Hardened v1.3 Standard)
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
  3. Record sanitized error state in `gatewayState.LastClientError`.
  4. Write `HTTP 502 Bad Gateway` to the client with clean error text.

---

## Section 4: Quota Profiles & Atomic Persistence

### 4.1 Built-in Presets
* **`paid` (Default):**
  * `gemini-3.8-flash`: 1,000 RPM / 4.0M TPM / RPD: Inf (0)
  * `gemini-3.8-live`: 10 RPM / 4.0M TPM / RPD: Inf (0)
  * `gemini-3.5-flash-lite`: 1,000 RPM / 4.0M TPM / RPD: Inf (0)
  * `gemini-3.1-pro-preview`: 360 RPM / 2.0M TPM / RPD: Inf (0)
* **`free`:**
  * `gemini-3.8-flash`: 15 RPM / 1.0M TPM / 1,500 RPD
  * `gemini-3.8-live`: 10 RPM / 4.0M TPM / 1,500 RPD
  * `gemini-3.5-flash-lite`: 15 RPM / 1.0M TPM / 1,500 RPD
  * `gemini-3.1-pro-preview`: 2 RPM / 32k TPM / 50 RPD

### 4.2 Custom Profiles File (`~/.gemtop-profiles.json`)
Allows defining custom quota levels (e.g. elevated institutional or project tiers):
```json
{
  "ai-course-uk": {
    "description": "Google AI Professional Course (UK Elevated Free Tier)",
    "models": {
      "gemini-1.5-flash": { "rpm": 30, "tpm": 2000000, "rpd": 3000 },
      "gemini-1.5-pro":   { "rpm": 10, "tpm": 500000,  "rpd": 200 }
    }
  }
}
```

### 4.3 Daily Quota Midnight Rollover (Pacific Time)
* Gemini quotas reset daily at midnight Pacific Time (`00:00:00 America/Los_Angeles`).
* Embedded timezone database `time/tzdata` ensures accurate daylight saving transitions without external OS dependencies.
* When Pacific date changes, `RPD` counters reset to 0 across all tracked models.

---

## Section 5: Security & Isolation (v1.3 Hardened Standard)

### 5.1 Strict Loopback Isolation
* Bind strictly to `localhost:<port>`. Prohibit binding to `0.0.0.0` or external addresses.

### 5.2 Host Header Normalization & DNS Rebinding Guard
* Normalize `req.Host`:
  1. Strip port using `net.SplitHostPort`.
  2. Strip enclosing brackets (`[]`).
  3. Normalize to lowercase and remove trailing FQDN dot (`localhost.`).
* Verification logic:
  * Host equals `"localhost"`.
  * Or parsed as IP using `net.ParseIP` and satisfies `ip.IsLoopback()` (covers `127.0.0.1`, `127.0.0.0/8`, and `::1`).
* Any non-loopback Host header triggers immediate `HTTP 403 Forbidden`.

### 5.3 Drive-By CSRF & Origin Validation
* Web browsers running in user sessions can issue background cross-origin requests to `http://localhost:8080`.
* `isAllowedOrigin(originHeader string) bool`:
  * Empty `Origin` (e.g. CLI curl, Go SDK, VS Code extension) is permitted.
  * If `Origin` is present, parse host and verify `isAllowedHost(originHost)`.
  * External origins (e.g. `https://malicious.com`, `http://evil.org`) are rejected with `HTTP 403 Forbidden`.
* Check `Sec-Fetch-Site`: If header equals `"cross-site"`, reject with `HTTP 403 Forbidden`.
* Wildcard CORS headers (`Access-Control-Allow-Origin: *`) must never be emitted.

### 5.4 Credential Redaction (`sanitizeURL`)
* Client-supplied API keys must be forwarded upstream transparently, but never stored, logged, or printed.
* Sanitization regex:
  ```go
  regexp.MustCompile(`([?&]key=)[^&]+`).ReplaceAllString(rawURL, "$1[REDACTED]")
  ```
* Enforced across `proxy.ErrorHandler`, proxy error messages, and TUI diagnostic traces.

### 5.5 Race-Free Atomic State Persistence
* `saveDiskState` generates an unguessable temporary file using `os.CreateTemp(filepath.Dir(stateFile), ".gemtop-*.tmp")`.
* Sets permissions to POSIX `0600` (owner read/write only).
* Serializes JSON payload, closes the file, and executes atomic `os.Rename`.
* Protects against pre-created file symlink hijacking and multi-user race conditions.

### 5.6 Bounded Model Map Cardinality
* Maximum 64 distinct models tracked concurrently in `GatewayState.Models`.
* When limit is reached, evicts the oldest model by `LastSeen` timestamp, preventing memory exhaustion from arbitrary model path fuzzing.

### 5.7 HTTP Server & Transport Timeout Hardening
* HTTP Server configuration:
  * `ReadHeaderTimeout: 5 * time.Second`
  * `IdleTimeout: 60 * time.Second`
  * `MaxHeaderBytes: 1 << 20` (1 MB) to prevent Slowloris header memory exhaustion.
* Upstream `http.Transport` configuration:
  * `DisableCompression: true`
  * `ResponseHeaderTimeout: 30 * time.Second`
  * `DialContext` timeout: `10 * time.Second`
  * `TLSHandshakeTimeout: 10 * time.Second`

### 5.8 Advanced Terminal Injection & Visual Spoofing Shield
* `sanitizeTerminalString` neutralizes all terminal injection vectors:
  * Strips C0 controls (`0x00`–`0x1F`, DEL `0x7F`).
  * Strips C1 8-bit controls (`0x80`–`0x9F`), neutralizing 8-bit CSI (`0x9B`), OSC (`0x9D`), DCS, APC.
  * Strips Unicode Bidirectional Control runes (`unicode.Is(unicode.BidiControl, r)`: `\u202A`–`\u202E`, `\u2066`–`\u2069`) preventing Trojan Source RTL spoofing.
  * Strips Unicode line and paragraph separators (`\u2028`, `\u2029`).
  * Permits only safe printable runes (`unicode.IsPrint(r)`). Non-printable runes are replaced with `?`.

---

## Section 6: Usability, Accessibility & Terminal Safety

### 6.1 Terminal Raw Mode Guard
* Before calling `stty cbreak -echo`, verify `(fileInfo.Mode() & os.ModeCharDevice) != 0` on `os.Stdin`.
* If stdin is a pipe or redirected stream, bypass raw mode and fall back to plain log stream.
* On exit (`defer` and signal trapping for `SIGINT`, `SIGTERM`, `SIGHUP`), restore `stty -cbreak echo` and cursor visibility `\033[?25h`.

### 6.2 WCAG 2.1 Double-Encoding (Non-Color Indicators)
Never communicate quota status by color alone:
* `<80%`: `[OK]` (Green)
* `80%–89%`: `[WARN]` (Bold Amber)
* `≥90%`: `[CRIT]` (Bold Red)

### 6.3 `NO_COLOR` Compliance
* Honor `NO_COLOR` environment variable and `-no-color` CLI flag. When set, strip all ANSI color sequences while preserving text badges.

### 6.4 Light and Dark Theme Contrast
* Do not emit hardcoded background color codes (`\033[40m`). Use terminal-relative ANSI 16-color codes so text remains legible across dark and light terminal backgrounds.

### 6.5 Screen Reader Stream Mode (`-plain`)
* When `-plain` is set or `TERM=dumb`, disable the 1-second in-place refresh loop and Unicode blocks. Output timestamped log events instead:
  ```text
  [12:15:00] gemini-1.5-flash: 12/30 RPM (40%), 1.1M/2.0M TPM (55%), RPD: 1120/3000. Status: OK. (HTTP 200)
  ```

### 6.6 Viewport Dimension Guard & Responsive Layout Engine
* **Minimum Viewport Requirement:** The terminal viewport requires a minimum of 80 columns by 24 lines (`80×24`). If the window is smaller than 80×24, TUI redraws are suspended and an informative notice is displayed:
  ```text
  [gemtop: Terminal too small (need 80x24, currently WxH). Enlarge window or run with -plain]
  ```
* **Dynamic Terminal Height Responsiveness:** Terminal height `h` (from `getTerminalSize()`) is passed into `renderActiveDashboard` to ensure zero vertical scrolling or console buffer jumps:
  * **Standard Viewports (`h < 28` lines, e.g. 80×24):**
    * Top active models list is dynamically limited to the top 2 models (down from 3).
    * "GATEWAY HEALTH & DIAGNOSTICS" is condensed from a multi-line box into a single compact status line (`Health: ... │ Last Issue: ...`).
    * Inter-card blank newlines between Header, Aggregate Totals, and Models are eliminated.
    * Model detail rows use compact spacing without extra trailing blank lines.
    * Output is strictly constrained to $\le 24$ lines under all conditions.
  * **Expanded Viewports (`h >= 28` lines):**
    * Displays the full top 3 active models with full diagnostic box and detailed error log breakdown.
* **Line Budget Guarantee:** The rendered output of `renderActiveDashboard` strictly never exceeds 24 lines when $h < 28$, guaranteeing zero console scroll artifacts or flickering across all model counts and states.

### 6.7 Zero-Latency Event-Driven Redraw
* User interactive keypresses (`[Space]`, `[h]`, `[p]`, `[s]`, `[c]`) feed into an asynchronous notification channel (`triggerRender chan struct{}`).
* The dashboard re-renders with **0ms latency** upon keypress, completely bypassing the 1-second timer delay for interactive commands.

### 6.8 Port Collision Interception
* Intercept `syscall.EADDRINUSE` at startup and display:
  ```text
  ❌ Error: Port 8080 is in use. Run with -port=8081
  ```
  Exits cleanly with exit code 1.

---

## Section 7: Terminal Layout & Visual Geometry

### 7.1 ANSI-Invariant Visible Width Calculation
* `stripAnsi(s)`: Regex-strips escape sequences `\x1b\[[0-9;]*[a-zA-Z]`.
* `visibleWidth(s)`: Computes true monospaced column footprint:
  * Standard ASCII, box-drawing characters, and geometric symbols: 1 column.
  * Emojis (`0x1F300`–`0x1F9FF`): 2 columns.
  * Zero-width markers (`0x200B`, `0xFEFF`, combining marks): 0 columns.
* `padRight(s, w)` and `padLeft(s, w)`: Padded based on `visibleWidth`.

### 7.2 76-Column Card Framing (`BoxInnerWidth = 72`)
All bordered boxes are constructed through strict geometric primitives:
* `makeBoxTop(title string)`: Guaranteed 76 columns (`╭─ title ─────╮`).
* `makeBoxRow(content string)`: Left border `│ `, right border ` │`, inner padded to 72 columns.
* `makeBoxRowSplit(left, right string)`: Justifies left and right text with exact middle spacing so total outer width is 76 columns.
* `makeBoxBottom()`: Guaranteed 76 columns (`╰──────────────╯`).

### 7.3 Anti-Ghosting Screen Protocol (`formatScreen`)
To eliminate residual characters when switching between different screens or overlays:
* Every rendered line appends `\033[K` (Clear to end of line).
* The entire frame concludes with `\033[J` (Clear from cursor to bottom of screen).
* Rendering call: `fmt.Print("\033[H" + formatScreen(output))`.

### 7.4 Model Telemetry Column Stops
Every row in the active model list follows exact invariant column positions:
```text
#1 gemini-1.5-flash                             [ 68% of traffic ]  Seen: 2s
   RPM  [████████████░░░░░░░░]     12 / 30        40%  [OK]      Left: 18
   TPM  [████████████████░░░░]   1.1M / 2.0M      55%  [OK]      ▲ +18%
   RPD  [███████████░░░░░░░░░]  1,120 / 3,000     37%  [OK]      (1,880 left)
```
* **Label**: Fixed 9 columns (`    RPM  `)
* **Bar**: Fixed 22 columns (`[████████████░░░░░░░░]`, width 20)
* **Ratio**: Fixed 15 columns (`padLeft(curr, 6) + " / " + padRight(limit, 6)`)
* **Percentage**: Fixed 4 columns (`padLeft(pct, 4)`)
* **Badge**: Fixed 8 visible columns (`padRight(badge, 8)`)
* **Extra Metric**: Aligned starting at column 67

### 7.5 Full Dashboard Visual Mockup
```text
╭─ gemtop ─────────────────────────────────────────────── [ v1.3-local ] ──╮
│  Proxy:   http://localhost:8080 ➔ generativelanguage.googleapis.com       │
│  Profile: [ paid ]                      Active Models: 3     Uptime: 01h 14m │
│  Status:  ● NOMINAL                     Host Filter: ACTIVE (Dual-Stack)    │
╰──────────────────────────────────────────────────────────────────────────╯

 ╭─ [Σ] AGGREGATE TOTALS (All Models) ──────────────────────────────────────╮
 │  Throughput:  42 RPM                 TPM: 1.8M tokens/min   Churn: ▲ +12% │
 │  Activity:    ▂▃▅▄▇██▆▅▄ (5m trend)  Today: 1,842 reqs · 14.1M tokens     │
 │  Token Split: In: 1.5M (83%) [███████████████░░]  Out: 300k (17%) [███░░]│
 │  Efficiency:  420k tokens reused via Context Caching (23% hit rate)      │
 ╰──────────────────────────────────────────────────────────────────────────╯

 TOP 3 ACTIVE MODELS (Ranked by Token Volume · Last 15m)
 ────────────────────────────────────────────────────────────────────────────

 #1 gemini-1.5-flash                             [ 68% of traffic ]  Seen: 2s
    RPM  [████████████░░░░░░░░]     12 / 30        40%  [OK]      Left: 18
    TPM  [████████████████░░░░]   1.1M / 2.0M      55%  [OK]      ▲ +18%
    RPD  [███████████░░░░░░░░░]  1,120 / 3,000     37%  [OK]      (1,880 left)

 #2 gemini-1.5-pro                               [ 28% of traffic ]  Seen: 34s
    RPM  [████████████████████]      8 / 10        80%  [WARN]    Left: 2
    TPM  [████████████████████]   480k / 500k      96%  [CRIT]    ▲ +42%
    RPD  [████████████░░░░░░░░]    124 / 200       62%  [OK]      (76 left)

 #3 gemini-2.0-flash-exp                         [  4% of traffic ]  Seen: 3m
    RPM  [████░░░░░░░░░░░░░░░░]      2 / 10        20%  [OK]      Left: 8
    TPM  [██████░░░░░░░░░░░░░░]    80k / 4.0M       2%  [OK]      ▬  0%
    RPD  [████████░░░░░░░░░░░░]     82 / Inf

  + 1 other inactive/minor model (text-embedding-004) ➔ [<1% of traffic]
 ────────────────────────────────────────────────────────────────────────────
 GATEWAY HEALTH & DIAGNOSTICS
 Status Breakdown: 1,838x 2xx OK │ 3x 4xx Client Error │ 1x 429 Throttle │ 0x 5xx
 Last Issue:       403 Forbidden (Invalid API Key) · 2m 14s ago

 [q] Quit   [Space] Pause   [h/?] Help   [c] Clear   [p] Profile   [s] Sort
```

---

## Section 8: CLI Flags & Configuration Options

| Flag / Env Var | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `-port` | int | `8080` | Local loopback port (`localhost:<port>`). |
| `-profile` | string | `paid` | Active quota profile (`paid`, `free`, or custom profile name). |
| `-profiles-file` | string | `~/.gemtop-profiles.json` | Path to custom profiles JSON. |
| `-override` | string | `""` | Ad-hoc limit override (e.g. `"gemini-1.5-flash:rpm=30,rpd=3000"`). |
| `-target` | string | `https://generativelanguage.googleapis.com` | Target upstream URL. |
| `-plain` | bool | `false` | Non-interactive accessible stream mode. |
| `-no-color` / `NO_COLOR` | bool | `false` | Strips all ANSI colors; activates monochrome layout. |

---

## Section 9: Compilation Directives

```bash
# macOS Apple Silicon (M1/M2/M3/M4)
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w" -o gemtop main.go

# Linux AMD64 (x86_64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o gemtop-linux-amd64 main.go

# Linux ARM64 (Graviton/Raspberry Pi)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o gemtop-linux-arm64 main.go
```

---

## Section 10: Verification & Quality Assurance Checklist

* [x] **Zero Dependencies:** Builds cleanly with `CGO_ENABLED=0` and empty `go.sum`.
* [x] **Google Go Style:** Fully conforms to Google Go Style Guide (Decisions & Code Review Comments).
* [x] **`staticcheck` Clean:** 0 warnings across all packages (SA4011, writestring, unusedparams).
* [x] **`gopls` Clean:** 0 diagnostics or hints in language server.
* [x] **Gzip Prevention:** Upstream receives uncompressed request headers (`DisableCompression = true`).
* [x] **SSE Streaming Tap:** Chunked event streams delivered with zero latency; trailing `usageMetadata` parsed.
* [x] **Bounded Memory & Zero-Alloc Slicing:** 64 KB maximum tail buffer verified; in-place recycling prevents heap allocation loops.
* [x] **DNS Rebinding Guard:** Loopback validation covers normalized `localhost`, `localhost.`, and RFC 1122 `127.0.0.0/8` / `::1`.
* [x] **Anti-CSRF & Origin Isolation:** Rejects unauthorized external origins and `Sec-Fetch-Site: cross-site`.
* [x] **Safe Ambient Key Injection:** Only injects ambient API keys for verified local loopback calls.
* [x] **Credential Redaction in Errors:** Dedicated `proxy.ErrorHandler` sanitizes URLs and logs with `sanitizeURL`.
* [x] **Terminal Injection Shield:** Sanitizes against C0 controls, 8-bit C1 controls (`0x80`-`0x9F`), and Unicode Bidi overrides.
* [x] **Race-Free Atomic Persistence:** Cryptographically random temp files (`os.CreateTemp`) with POSIX `0600` permissions.
* [x] **Slowloris & Timeout Hardening:** `MaxHeaderBytes` capped at 1 MB; upstream transport has explicit dial and handshake timeouts.
* [x] **Pacific Midnight Rollover:** Counters reset daily at 00:00 Pacific Time.
* [x] **Terminal Safety:** Restores cursor visibility (`\033[?25h`) and echo (`stty echo`) on exit.
* [x] **Port Collision Interception:** Intercepts `syscall.EADDRINUSE` and advises alternate port.
* [x] **Visible Width Invariant:** All cards programmatically tested to exact 76-column bounds (`TestBoxAlignmentAndWidths`).
* [x] **80×24 Line Budget Guarantee:** `renderActiveDashboard` strictly verified $\le 24$ lines when $h < 28$ across any active model count (`TestActiveDashboardLineBudget`).
* [x] **Dynamic Terminal Height Responsiveness:** Seamless switching between 2-model compact footer and 3-model expanded layout based on $h$ (`TestTerminalHeightResponsiveLayout`).
* [x] **Anti-Ghosting Protocol:** `\033[K` and `\033[J` prevent character bleed-through across terminal screen switches.

---

## Section 11: Static Analysis, Linter & Security Rules Matrix

| Rule / Vulnerability Class | Classification | Threat / Defect | Required Engineering Pattern |
| :--- | :--- | :--- | :--- |
| **`CWE-352` / Drive-by CSRF** | High / Security | External website fetch hijacking local proxy and abusing user API keys. | `isAllowedOrigin`: Reject external `Origin` or `Sec-Fetch-Site: cross-site`. |
| **`CWE-532` / Key Exposure** | Medium / Security | API key query parameters logged during proxy errors or displayed in TUI. | `sanitizeURL` regex masking; custom `proxy.ErrorHandler`. |
| **`CWE-150` / Terminal Injection** | Medium / Security | Untrusted upstream response strings emitting C1 controls or Bidi overrides. | `sanitizeTerminalString` checking `unicode.IsPrint` & blocking `unicode.BidiControl`. |
| **`CWE-377` / Insecure Temp File** | Low / Security | Predictable static temp file (`.tmp`) vulnerable to symlink race condition. | `os.CreateTemp` in state dir with POSIX `0600` permissions. |
| **`CWE-400` / Slowloris / Memory** | Medium / Security | Header flood or slowloris connections starving reverse proxy resources. | Configure `MaxHeaderBytes: 1MB`, `ResponseHeaderTimeout: 30s`. |
| **`SA4011`** | Fatal Bug / Linter | Using bare `break` inside `switch` expecting to terminate `for` loop. | Use labeled breaks: `break scanLoop` targeting the outer loop label. |
| **`writestring`** | Inefficiency / Linter | String concatenation `+ "\n"` in `WriteString(...)`. | Use `writeLine(b, s)` or `b.WriteByte('\n')` to append newlines without allocations. |
| **`unusedparams`** | Style / Linter | Unread parameters in interface or callback methods. | Replace unused parameter names with blank identifiers `_ Type, _ bool`. |
