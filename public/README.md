# gemtop — Terminal Capacity Monitor & Local Gateway for Google Gemini API

> **Zero-install, real-time terminal capacity monitor, quota tracker, and local reverse proxy gateway for Google Gemini API.**  
> Built with 100% Go Standard Library (`CGO_ENABLED=0`, zero external dependencies).

```text
[Local App / IDE / SDK] ──(HTTP)──> [localhost:8080 (Dual-Stack)] ──(TLS)──> [generativelanguage.googleapis.com]
                                           │
                             Director: Strip Accept-Encoding
                             Transport: DisableCompression = true
                             ReverseProxy: FlushInterval = -1
                             Stream Tap: 64 KB Bounded Tail Inspection
                                           │
                                           ▼
                             [In-Memory Metric Engine] (sync.RWMutex)
                                           │
                                           ▼
                             [Live ANSI Dashboard / TUI]
```

---

## 🚀 Quickstart

### 1. Build & Run on macOS Apple Silicon (M1 / M2 / M3 / M4)

```bash
mkdir -p ~/gemtop && cd ~/gemtop

# Compile natively using Go:
go build -ldflags="-s -w" -o gemtop main.go

# Start the gateway & dashboard:
./gemtop
```

*(Optional: Install globally so you can run `gemtop` from any directory: `sudo cp gemtop /usr/local/bin/`)*

### 2. Linux (x86_64 or ARM64)

```bash
go build -ldflags="-s -w" -o gemtop main.go
./gemtop
```

---

## 🔑 Environment Variables & Terminal Testing

### 1. Required Environment Variables

To test and use `gemtop`, you need:

| Variable | Description | Example / Value |
| :--- | :--- | :--- |
| `GEMINI_API_KEY` | **Required by Google Gemini.** Your API key from [Google AI Studio](https://aistudio.google.com/app/apikey). | `AIzaSy...` |
| `GEMINI_API_ENDPOINT` | **Routing endpoint for SDKs & IDEs.** Directs SDK client traffic through the local `gemtop` gateway. | `http://localhost:8080` |
| `GOOGLE_API_KEY` | *(Alternative)* Supported by older Google SDKs and tools as an alias for `GEMINI_API_KEY`. | `AIzaSy...` |

In your terminal (or add to your `~/.zshrc` / `~/.bashrc`):

```bash
export GEMINI_API_KEY="your-gemini-api-key"
export GEMINI_API_ENDPOINT="http://localhost:8080"
```

---

### 2. Troubleshooting 403 "Method doesn't allow unregistered callers"

If you run `curl http://localhost:8080/v1beta/models` and receive:
```json
{
  "error": {
    "code": 403,
    "message": "Method doesn't allow unregistered callers (callers without established identity). Please use API Key or other form of API consumer identity to call this API.",
    "status": "PERMISSION_DENIED"
  }
}
```

#### Why this happens:
`gemtop` is a transparent reverse proxy that forwards traffic directly to Google's upstream servers at `https://generativelanguage.googleapis.com`. Google requires all callers to provide an API key. A bare curl request without a key is rejected upstream by Google with HTTP 403.

#### How to fix it:
Pass your key using either of these two methods:

```bash
# Method A: Query Parameter (?key=)
curl "http://localhost:8080/v1beta/models?key=$GEMINI_API_KEY"

# Method B: Header (x-goog-api-key)
curl -H "x-goog-api-key: $GEMINI_API_KEY" http://localhost:8080/v1beta/models
```

> **Pro-tip:** If you export `GEMINI_API_KEY` in the shell before launching `./gemtop`, `gemtop` will also automatically fallback-inject your key if a client request omits credentials!

---

### 3. Verify Full Pipeline with `curl`

In a separate terminal window, run these commands to watch `gemtop` update in real time:

```bash
# 1. Connectivity probe (List Models):
curl "http://localhost:8080/v1beta/models?key=$GEMINI_API_KEY"

# 2. Generative test (gemini-1.5-flash):
curl -X POST "http://localhost:8080/v1beta/models/gemini-1.5-flash:generateContent?key=$GEMINI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"parts":[{"text":"Explain quantum computing in one sentence."}]}]}'

# 3. Real-time streaming test (SSE chunking):
curl -N -X POST "http://localhost:8080/v1beta/models/gemini-1.5-flash:streamGenerateContent?alt=sse&key=$GEMINI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"parts":[{"text":"Count from 1 to 5 slowly."}]}]}'
```

Watch your `gemtop` terminal window instantly render live throughput, token split percentages, and 5-minute activity sparklines!

---

## ⚡ Short Guidance for IDE Users (At a Glance)

You do **not** need to change your application logic. You only need to tell your IDE or tool to talk to `http://localhost:8080` instead of Google's public endpoint.

| IDE / Extension | Where to configure | Setting / Configuration |
| :--- | :--- | :--- |
| **VS Code / Cursor / Windsurf** | Project `.env` file | `GEMINI_API_ENDPOINT=http://localhost:8080` |
| **Continue.dev** | `~/.continue/config.json` | Set `"apiBase": "http://localhost:8080"` |
| **Cline / Roo Code** | Extension Settings | Select **Gemini**, set Base URL: `http://localhost:8080` |
| **JetBrains (IntelliJ / PyCharm)** | Run ➔ Edit Configurations | Add Env: `GEMINI_API_ENDPOINT=http://localhost:8080` |
| **Apple Xcode** | Swift `RequestOptions` | `RequestOptions(baseUrl: "http://localhost:8080")` |
| **Aider CLI** | Terminal Environment | `export GEMINI_API_ENDPOINT="http://localhost:8080"` |
| **Python SDK (`google-genai`)** | Terminal Environment | `export GEMINI_API_ENDPOINT="http://localhost:8080"` *(auto-detected)* |
| **Node.js (`@google/genai`)** | Client Constructor | `new GoogleGenAI({ baseUrl: "http://localhost:8080" })` |

---

## 💻 Detailed IDE & Editor Integration Guide

Route requests from your favorite IDEs and AI coding assistants through `gemtop` to monitor real-time token spend, rate limits, and latency.

### 1. VS Code / Cursor / Windsurf

Set the endpoint in your project's `.env` file or `.vscode/settings.json`:

#### Option A: Project `.env` file
Add to your project root `.env`:
```env
GEMINI_API_KEY=your-actual-api-key
GEMINI_API_ENDPOINT=http://localhost:8080
```

#### Option B: VS Code Launch Configuration (`.vscode/launch.json`)
```json
{
  "version": "0.2.0",
  "configurations": [
    {
      "name": "Python: Current File (via gemtop)",
      "type": "python",
      "request": "launch",
      "program": "${file}",
      "env": {
        "GEMINI_API_KEY": "${env:GEMINI_API_KEY}",
        "GEMINI_API_ENDPOINT": "http://localhost:8080"
      }
    }
  ]
}
```

---

### 2. AI Coding Assistants (Continue.dev, Cline, Roo Code, Aider)

If you use AI coding extensions in VS Code / Cursor:

#### Continue.dev (`~/.continue/config.json`)
```json
{
  "models": [
    {
      "title": "Gemini 1.5 Flash (gemtop)",
      "provider": "gemini",
      "model": "gemini-1.5-flash",
      "apiKey": "your-api-key",
      "apiBase": "http://localhost:8080"
    }
  ]
}
```

#### Cline / Roo Code / Aider
In extension settings:
* **API Provider:** `Google Gemini`
* **Custom Base URL:** `http://localhost:8080`
* **API Key:** `your-gemini-api-key`

#### Aider CLI
```bash
export GEMINI_API_KEY="your-api-key"
export GEMINI_API_ENDPOINT="http://localhost:8080"
aider --model gemini/gemini-1.5-flash
```

---

### 3. JetBrains IDEs (PyCharm, IntelliJ IDEA, GoLand, WebStorm)

1. Open **Run** ➔ **Edit Configurations...**
2. In the **Environment Variables** field, add:
   ```text
   GEMINI_API_KEY=your-api-key;GEMINI_API_ENDPOINT=http://localhost:8080
   ```
3. Apply and run. All Gemini calls made by the application will route through `gemtop`.

---

### 4. Apple Xcode (Swift SDK)

In your iOS/macOS app code:

```swift
import GoogleGenerativeAI

let model = GenerativeModel(
    name: "gemini-1.5-flash",
    apiKey: ProcessInfo.processInfo.environment["GEMINI_API_KEY"] ?? "YOUR_KEY",
    requestOptions: RequestOptions(
        baseUrl: "http://localhost:8080"
    )
)
```

---

### 5. Python SDKs (`google-genai` & `google-generativeai`)

No code changes are required! The official Google Gen AI SDK respects the `GEMINI_API_ENDPOINT` environment variable:

```bash
export GEMINI_API_KEY="your-api-key"
export GEMINI_API_ENDPOINT="http://localhost:8080"

python my_agent.py
```

Or configure programmatically in Python:
```python
from google import genai
from google.genai import types

client = genai.Client(
    api_key="your-api-key",
    http_options=types.HttpOptions(base_url="http://localhost:8080")
)
```

---

### 6. TypeScript / Node.js (`@google/genai`)

```typescript
import { GoogleGenAI } from '@google/genai';

const ai = new GoogleGenAI({
  apiKey: process.env.GEMINI_API_KEY,
  baseUrl: 'http://localhost:8080',
});

const response = await ai.models.generateContent({
  model: 'gemini-1.5-flash',
  contents: 'Hello gemtop!',
});
```

---

## ⌨️ Interactive Keybindings

When running `gemtop` in your terminal, the dashboard accepts single-keystroke commands:

| Key | Action | Description |
| :---: | :--- | :--- |
| `[Space]` | **Pause / Resume** | Freezes screen refresh so you can inspect values. Telemetry keeps recording in background. |
| `[p]` | **Cycle Profile** | Toggles between `paid`, `free`, and custom profiles (`ai-course-uk`). |
| `[s]` | **Toggle Sort** | Switches model ranking between **Token Volume** and **Request Count**. |
| `[c]` | **Clear Session** | Clears current 60s/5m sliding windows and reset counters. |
| `[h]` / `[?]` | **Help Overlay** | Toggles metric definitions and keybinding cheatsheet. |
| `[Esc]` | **Close Overlay** | Closes help overlay and returns to dashboard. |
| `[q]` / `Ctrl+C` | **Clean Exit** | Flushes state to `~/.gemtop.json`, restores terminal attributes and cursor. |

---

## ⚙️ CLI Flags & Options

```text
Usage of gemtop:
  -port int
        Local loopback port (default 8080)
  -profile string
        Active quota profile: paid, free, or custom name (default "paid")
  -profiles-file string
        Path to custom profiles JSON (default "~/.gemtop-profiles.json")
  -override string
        Ad-hoc limit override (e.g. -override="gemini-1.5-flash:rpm=30,rpd=3000")
  -target string
        Target upstream URL (default "https://generativelanguage.googleapis.com")
  -plain
        Non-interactive accessible stream mode (ideal for screen readers & logs)
  -no-color
        Strips all ANSI colors; activates monochrome layout (also respects NO_COLOR env var)
```

### Custom Quota Profiles (`~/.gemtop-profiles.json`)

To configure custom tiers (e.g. educational quotas, elevated enterprise tiers), create `~/.gemtop-profiles.json`:

```json
{
  "my-team-tier": {
    "description": "Team Internal Elevated Tier",
    "models": {
      "gemini-1.5-flash": { "rpm": 60, "tpm": 2000000, "rpd": 5000 },
      "gemini-1.5-pro":   { "rpm": 15, "tpm": 1000000, "rpd": 500 }
    }
  }
}
```

Run with:
```bash
./gemtop -profile="my-team-tier"
```

---

## 🛡️ Security & Privacy Guarantees

* **Loopback Only:** Binds strictly to `localhost:<port>` (dual-stack IPv4 `127.0.0.1` and IPv6 `::1`). Never exposes ports to external interfaces (`0.0.0.0`).
* **DNS Rebinding Mitigation:** Validates incoming `Host` headers; rejects non-loopback requests with `HTTP 403 Forbidden`.
* **Credential Redaction:** API keys passed in query strings (`?key=AIza...`) are forwarded to Google transparently, but immediately sanitized to `key=[REDACTED]` in internal logs and UI metrics.
* **Bounded Tail Inspection:** Response bodies are piped directly to the client with zero latency; only a bounded 64 KB tail buffer is retained to parse `usageMetadata`.
* **Atomic Persistence:** State files (`~/.gemtop.json`) are written atomically with POSIX `0600` permissions (owner read/write only).
* **Pacific Midnight Rollover:** Evaluates Pacific Time (`America/Los_Angeles`) date boundaries to automatically reset Daily Request (`RPD`) counters at 00:00 PT.

---

## ♿ Accessibility (WCAG 2.1)

* **Double-Encoding:** Status indicators never rely on color alone:
  * `<80%`: `[OK]` (Green)
  * `80%–89%`: `[WARN] ⚠` (Bold Amber)
  * `≥90%`: `[CRIT] ! NEAR LIMIT 🛑` (Bold Red)
* **Screen Reader Mode (`-plain`):**
  Disables in-place screen updates and outputs clean, timestamped stream logs:
  `[12:15:00] gemini-1.5-flash: 12/30 RPM (40%), 1.1M/2.0M TPM (55%), RPD: 1120/3000. Status: OK. (HTTP 200)`
* **`NO_COLOR` Compliance:** Automatically respects the `NO_COLOR` standard.
