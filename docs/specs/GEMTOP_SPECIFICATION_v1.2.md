# gemtop — Specification v1.2 (Production Architecture & Quality Blueprint)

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
  * Standardized initialism casing (`URL`, `HTTP`, `JSON`, `API`, `SSE`, `EOF`, `RPM`, `TPM`, `RPD`, `ANSI`, `TTY`).
  * Guard clauses ("Keep the normal path on the left") for clean error handling.
  * Uniform single-letter method receivers (`s *GatewayState`, `r *inspectingReadCloser`).
  * Annotations for blank imports (e.g. `// Embed IANA timezone database... import _ "time/tzdata"`).

### 1.1 Strict Static Analysis & `gopls` Quality Gates (v1.2 Standard)
The codebase must pass `go vet ./...`, `staticcheck ./...`, and `gopls` with **zero warnings, zero diagnostics, and zero hints**:
1. **Loop Break Semantics (`SA4011`):** In Go, a bare `break` statement inside a `switch` branch only exits the `switch`, not an enclosing `for` loop. When parsing JSON or streaming tokens inside a loop, labeled breaks (`break scanLoop`) must be used to terminate the loop immediately upon completion.
2. **Zero-Allocation String Assembly (`writestring`):** `strings.Builder` is designed specifically to eliminate temporary heap allocations. Concatenating strings via `+` in `WriteString(expr + "\n")` forces a temporary heap allocation. All multi-line construction must use `writeLine(b *strings.Builder, s string)` or `b.WriteByte('\n')` to ensure zero allocations.
3. **Explicit Parameter Discarding (`unusedparams`):** Signatures satisfying callbacks or interfaces where certain parameters are intentionally disregarded (such as accessible screen-reader logging) must declare those parameters with blank identifiers (`_ UsageMetadata, _ bool`).

```text
[Local App / IDE / Python / Swift] ──(HTTP)──> [localhost:8080 (Dual-Stack IPv4 + IPv6)]
                                                      │
                                        Host Header Guard: localhost / 127.0.0.1 / ::1
                                        Director: Strip Accept-Encoding & Ambient Key Fallback
                                        Transport: DisableCompression = true
                                        ReverseProxy: FlushInterval = -1
                                        InspectingReadCloser (64 KB Bounded Tail Tap)
                                                      │
                                                      ▼
                                       [generativelanguage.googleapis.com] (TLS)
                                                      │
                                                      ▼
                                        [In-Memory Metric Engine] (sync.RWMutex)
                                                      │
                                                      ▼
                                       [Precision TUI / Plaintext Engine]
                                       (Visible Width Invariant & Anti-Ghosting)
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
	Date      string         `json:"date"` // YYYY-MM-DD Pacific Time.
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

### 3.1 Dual-Stack Loopback Binding
* Bind strictly using `net.Listen("tcp", "localhost:"+port)`.
* On macOS and dual-stack Linux systems, this binds to both `127.0.0.1` (IPv4) and `::1` (IPv6), preventing connection refused errors when `URLSession`, Node.js 18+, or Python HTTP clients resolve IPv6 loopback addresses first.
* Binding to `0.0.0.0` is strictly forbidden.

### 3.2 Gzip Prevention & Transport Compression Disabling
* In `proxy.Director`: Remove client header: `req.Header.Del("Accept-Encoding")`.
* **Transport Compression Rule:** Configure the proxy transport with `DisableCompression: true`:
  ```go
  proxy.Transport = &http.Transport{
      DisableCompression: true,
  }
  ```
  *Rationale:* Go's default `http.Transport` automatically injects `Accept-Encoding: gzip` when the outbound request lacks an `Accept-Encoding` header. Setting `DisableCompression: true` ensures that upstream Google servers send uncompressed JSON/SSE directly over loopback, allowing the inspection engine to read raw bytes without decompression overhead.

### 3.3 Streaming Flush
* Set `proxy.FlushInterval = -1` on `httputil.ReverseProxy`.
* Disables internal write-buffering so chunked SSE tokens (`streamGenerateContent`) stream to client applications with zero latency.

### 3.4 Non-Blocking Inspection (`InspectingReadCloser`)
* Wrap `res.Body` in a custom `io.ReadCloser` that pipes incoming bytes directly to the client inside `Read()`.
* Accumulate chunks in a bounded tail buffer capped at 64 KB (`maxTailBuf = 64 * 1024`).
* Parse `"usageMetadata"` upon `io.EOF` in `Read()` or within `Close()`, protected by an idempotent `completed` guard.

### 3.5 Decoupled Accounting Rule
* **Every completed HTTP response** (`2xx`, `4xx`, `429`) increments `TotalReqs`, `RPM`, and `RPD` for the detected model.
* Tokens are parsed and accumulated into `TPM` **only if** `usageMetadata` is present.
* Non-generative endpoints (such as `countTokens`, `embedContent`, and `models.list`) are tracked accurately in request counts without misrepresenting token metrics.

### 3.6 Model Identifier Resolution
* Extract model names from the URL path:
  `/v1beta/models/{model_id}:action` $\to$ `{model_id}` (e.g. `/v1beta/models/gemini-1.5-flash:generateContent` $\to$ `gemini-1.5-flash`).
* Strip any action suffix following a colon (`:streamGenerateContent`, `:countTokens`, `:embedContent`).
* Also handles `/v1/models/{model_id}`.
* If a path does not target a specific model (e.g. `/v1beta/models`), classify as `system-or-meta`.

### 3.7 Ambient Environment API Key Auto-Injection (v1.2 Feature)
* If an incoming client request does not supply an API key in query parameters (`?key=`), header (`x-goog-api-key`), or `Authorization` header:
* `gemtop` inspects its local environment for `GEMINI_API_KEY` or `GOOGLE_API_KEY`.
* If found, `gemtop` injects it upstream as `x-goog-api-key`. This allows seamless terminal testing:
  ```bash
  curl http://localhost:8080/v1beta/models
  ```

---

## Section 4: Quota Profiles & Atomic Persistence

### 4.1 Built-in Presets
* **`paid` (Default):**
  * `gemini-1.5-flash`: 1,000 RPM / 4.0M TPM / RPD: Inf (0)
  * `gemini-1.5-pro`: 360 RPM / 2.0M TPM / RPD: Inf (0)
  * `gemini-2.0-flash`: 2,000 RPM / 4.0M TPM / RPD: Inf (0)
  * `gemini-2.0-flash-exp`: 10 RPM / 4.0M TPM / RPD: Inf (0)
* **`free`:**
  * `gemini-1.5-flash`: 15 RPM / 1.0M TPM / 1,500 RPD
  * `gemini-1.5-pro`: 2 RPM / 32k TPM / 50 RPD
  * `gemini-2.0-flash`: 10 RPM / 4.0M TPM / 1,500 RPD
  * `gemini-2.0-flash-exp`: 10 RPM / 4.0M TPM / 1,500 RPD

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

### 4.3 Ad-Hoc Flag Overrides (`-override`)
Allows ad-hoc command-line overrides for specific models without modifying profile files:
```bash
./gemtop -override="gemini-1.5-flash:rpm=30,tpm=2000000,rpd=3000"
```

### 4.4 Daily Midnight Rollover
* Embed the IANA timezone database via `import _ "time/tzdata"`.
* Evaluate timestamps against `time.LoadLocation("America/Los_Angeles")` (falling back to `PST` fixed offset).
* When the Pacific calendar date advances past 00:00 PT, reset all `RPD` counters to 0 and atomically persist state.

### 4.5 Atomic Disk Writes (`~/.gemtop.json`)
* Prevents file corruption or truncation during abrupt process termination:
  1. Serialize `DiskState` to `~/.gemtop.json.tmp` with POSIX permissions `0600`.
  2. Atomically rename `~/.gemtop.json.tmp` $\to$ `~/.gemtop.json`.
* Loads prior cumulative metrics on boot; preserves `RPD` if the saved calendar date matches the current Pacific date.

---

## Section 5: Security & Isolation

### 5.1 Strict Loopback Isolation
* Bind strictly to `localhost:<port>`. Binding to `0.0.0.0` is prohibited.

### 5.2 Host Header Validation (DNS Rebinding Guard)
* Normalize the `Host` header using `net.SplitHostPort(req.Host)`.
* If the extracted host is not `localhost`, `127.0.0.1`, or `::1`, return `HTTP 403 Forbidden`.
* Wildcard CORS headers (`Access-Control-Allow-Origin: *`) must never be returned.

### 5.3 Credential Redaction
* Client-supplied API keys must be forwarded upstream transparently, but never stored, logged, or printed.
* Query string sanitization regex:
  ```go
  regexp.MustCompile(`([?&]key=)[^&]+`).ReplaceAllString(rawURL, "$1[REDACTED]")
  ```

### 5.4 Buffer Safety
* The in-memory tail buffer for response inspection must not exceed 64 KB (`65536 bytes`).

### 5.5 File Permissions
* `~/.gemtop.json` and `~/.gemtop-profiles.json` must be created and maintained with POSIX permissions `0600` (owner read/write only).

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

### 6.6 Viewport Dimension Guard
* If the terminal window is smaller than 80×24, suspend TUI redraws and display:
  ```text
  [gemtop: Terminal too small (need 80x24, currently WxH). Enlarge window or run with -plain]
  ```

### 6.7 Zero-Latency Event-Driven Redraw (v1.2 Feature)
* User interactive keypresses (`[Space]`, `[h]`, `[p]`, `[s]`, `[c]`) feed into an asynchronous notification channel (`triggerRender chan struct{}`).
* The dashboard re-renders with **0ms latency** upon keypress, completely bypassing the 1-second timer delay for interactive commands.

### 6.8 Port Collision Interception
* Intercept `syscall.EADDRINUSE` at startup and display:
  ```text
  ❌ Error: Port 8080 is in use. Run with -port=8081
  ```
  Exits cleanly with exit code 1.

---

## Section 7: Terminal Layout & Visual Geometry (v1.2 Invariant Architecture)

### 7.1 ANSI-Invariant Visible Width Calculation
Standard Go string formatters (`fmt.Sprintf("%-27s", s)`) measure raw byte count. ANSI escape sequences (`\033[32m...`) and multi-byte UTF-8 runes (`●`, `█`, `░`, `▲`, `▼`, `▬`) cause column staggering.
The rendering pipeline mandates:
1. `stripAnsi(s)`: Regex-strips escape sequences `\x1b\[[0-9;]*[a-zA-Z]`.
2. `visibleWidth(s)`: Computes true monospaced column footprint:
   * Standard ASCII, box-drawing characters, and geometric symbols: 1 column.
   * Emojis (`0x1F300`–`0x1F9FF`): 2 columns.
   * Zero-width markers (`0x200B`, `0xFEFF`, combining marks): 0 columns.
3. `padRight(s, w)` and `padLeft(s, w)`: Padded based on `visibleWidth`.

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
╭─ gemtop ─────────────────────────────────────────────── [ v1.0-local ] ──╮
│  Proxy:   http://localhost:8080 ➔ generativelanguage.googleapis.com       │
│  Profile: [ ai-course-uk ]              Active Models: 4     Uptime: 01h 14m │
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
* [x] **Bounded Memory:** 64 KB maximum tail buffer verified against large (1 MB+) payloads.
* [x] **DNS Rebinding Guard:** Non-loopback `Host` headers rejected with `HTTP 403 Forbidden`.
* [x] **Credential Redaction:** API keys in query parameters redacted in all logs and error traces.
* [x] **Pacific Midnight Rollover:** Counters reset daily at 00:00 Pacific Time.
* [x] **Atomic Persistence:** Atomic disk rename with POSIX `0600` permissions.
* [x] **Terminal Safety:** Restores cursor visibility (`\033[?25h`) and echo (`stty echo`) on exit.
* [x] **Port Collision Interception:** Intercepts `syscall.EADDRINUSE` and advises alternate port.
* [x] **Visible Width Invariant:** All cards programmatically tested to exact 76-column bounds (`TestBoxAlignmentAndWidths`).
* [x] **Anti-Ghosting Protocol:** `\033[K` and `\033[J` prevent character bleed-through across terminal screen switches.

---

## Section 11: Static Analysis, Linter & `gopls` Rules Matrix

| Linter Rule / Diagnostic | Classification | Cause & Anti-Pattern | Required Engineering Pattern |
| :--- | :--- | :--- | :--- |
| **`SA4011`** | Fatal Bug / Dead Code | Using `break` inside a `switch` statement expecting to terminate the enclosing `for` loop. | Use labeled breaks: `break scanLoop` targeting the outer loop label. |
| **`writestring`** | Memory Inefficiency | Concatenating string with `+ "\n"` in `buf.WriteString(...)`, allocating a heap string. | Use `writeLine(b, s)` or `b.WriteByte('\n')` to append newlines without allocations. |
| **`unusedparams`** | Unused Argument | Declaring named function parameters in callback implementations that are unread in the body. | Replace unused parameter names with blank identifiers `_ Type, _ bool`. |
| **`S1002`** | Redundant If | `if expr { return true } return false` | Return `expr` directly. |
| **`ST1003`** | Identifier Casing | Non-standard acronym casing like `Url` or `Rpm`. | Standard initialisms: `URL`, `RPM`, `TPM`, `RPD`, `HTTP`, `ANSI`. |
| **`ST1005`** | Error String Style | Capitalizing or punctuating error strings: `errors.New("Failed.")` | Lowercase error strings without punctuation: `errors.New("failed")`. |
