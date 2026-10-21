package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UsageMetadata represents the trailing token usage metadata returned by the Gemini API.
type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// GeminiResponse represents a minimal Gemini API response payload containing usage metadata.
type GeminiResponse struct {
	UsageMetadata UsageMetadata `json:"usageMetadata"`
}

const maxTailBuf = 64 * 1024 // 64 KB bounded tail buffer.

// resolveModelName extracts the model ID from the request URL path.
func resolveModelName(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p == "models" && i+1 < len(parts) {
			rawModel := parts[i+1]
			if rawModel == "" {
				continue
			}
			// Strip action suffix like :generateContent or :countTokens.
			if idx := strings.Index(rawModel, ":"); idx != -1 {
				rawModel = rawModel[:idx]
			}
			if rawModel != "" {
				return sanitizeTerminalString(rawModel)
			}
		}
	}
	return "system-or-meta"
}

// inspectingReadCloser transparently proxies bytes to the client while tapping the trailing 64 KB.
type inspectingReadCloser struct {
	rc         io.ReadCloser
	statusCode int
	modelName  string
	headers    http.Header
	state      *GatewayState
	tailBuf    []byte
	mu         sync.Mutex
	completed  bool
}

// newInspectingReadCloser constructs an inspectingReadCloser stream tap.
func newInspectingReadCloser(rc io.ReadCloser, statusCode int, modelName string, headers http.Header, state *GatewayState) *inspectingReadCloser {
	return &inspectingReadCloser{
		rc:         rc,
		statusCode: statusCode,
		modelName:  modelName,
		headers:    headers,
		state:      state,
		tailBuf:    make([]byte, 0, 8192),
	}
}

// Read implements io.Reader, piping bytes directly and storing only the tail buffer.
func (r *inspectingReadCloser) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		r.mu.Lock()
		r.tailBuf = append(r.tailBuf, p[:n]...)
		// Section 5.4: Buffer safety caps tail inspection buffer at 64 KB.
		if len(r.tailBuf) > maxTailBuf {
			copy(r.tailBuf, r.tailBuf[len(r.tailBuf)-maxTailBuf:])
			r.tailBuf = r.tailBuf[:maxTailBuf]
		}
		r.mu.Unlock()
	}
	if err == io.EOF {
		r.mu.Lock()
		r.finishLocked()
		r.mu.Unlock()
	}
	return n, err
}

// Close implements io.Closer, finalizing stream accounting and closing the underlying stream.
func (r *inspectingReadCloser) Close() error {
	r.mu.Lock()
	r.finishLocked()
	r.mu.Unlock()
	return r.rc.Close()
}

// extractUsageMetadata parses usageMetadata from the tail buffer.
func extractUsageMetadata(data []byte) (UsageMetadata, bool) {
	key := []byte(`"usageMetadata"`)
	idx := bytes.LastIndex(data, key)
	if idx == -1 {
		return UsageMetadata{}, false
	}
	braceOffset := bytes.IndexByte(data[idx:], '{')
	if braceOffset == -1 {
		return UsageMetadata{}, false
	}
	start := idx + braceOffset
	depth := 0
	end := -1
scanLoop:
	for i := start; i < len(data); i++ {
		switch data[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
				break scanLoop
			}
		}
	}
	if end == -1 {
		return UsageMetadata{}, false
	}
	var meta UsageMetadata
	if err := json.Unmarshal(data[start:end], &meta); err == nil {
		if meta.TotalTokenCount > 0 || meta.PromptTokenCount > 0 || meta.CandidatesTokenCount > 0 {
			return meta, true
		}
	}
	return UsageMetadata{}, false
}

// extractErrorMessage extracts readable error information from API error responses.
func extractErrorMessage(data []byte, statusCode int) string {
	type ErrorResponse struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	var errResp ErrorResponse
	if err := json.Unmarshal(data, &errResp); err == nil && errResp.Error.Message != "" {
		msg := sanitizeTerminalString(errResp.Error.Message)
		if len(msg) > 40 {
			msg = msg[:37] + "..."
		}
		return fmt.Sprintf("%d %s (%s)", statusCode, http.StatusText(statusCode), msg)
	}
	return fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))
}

// finishLocked processes usage metadata and updates telemetry state upon stream conclusion.
func (r *inspectingReadCloser) finishLocked() {
	if r.completed {
		return
	}
	r.completed = true

	usage, hasUsage := extractUsageMetadata(r.tailBuf)

	var retryIn time.Duration
	if r.statusCode == http.StatusTooManyRequests {
		if ra := r.headers.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil {
				retryIn = time.Duration(secs) * time.Second
			}
		}
	}

	var clientErr string
	if r.statusCode >= 400 {
		clientErr = extractErrorMessage(r.tailBuf, r.statusCode)
	}

	// Section 3.5: Decoupled Accounting Rule.
	r.state.recordCompletion(r.modelName, r.statusCode, usage, hasUsage, retryIn, clientErr)

	if *flagPlain {
		r.state.printPlainLog(r.modelName, r.statusCode, usage, hasUsage)
	}
}

// isAllowedHost verifies that the Host header matches loopback destinations or configured allowed_hosts to mitigate DNS rebinding.
func isAllowedHost(hostHeader string) bool {
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}

	// Check configured allowed hosts
	for _, allowed := range appConfig.AllowedHosts {
		clean := allowed
		if h, _, err := net.SplitHostPort(clean); err == nil {
			clean = h
		}
		clean = strings.Trim(clean, "[]")
		clean = strings.TrimSuffix(strings.ToLower(clean), ".")
		if host == clean {
			return true
		}
	}

	return false
}

// isAllowedOrigin verifies that the Origin header (if present) targets a local loopback origin,
// mitigating drive-by cross-origin attacks (CSRF) from untrusted browser websites.
func isAllowedOrigin(originHeader string) bool {
	if originHeader == "" {
		return true
	}
	u, err := url.Parse(originHeader)
	if err != nil {
		return false
	}
	return isAllowedHost(u.Host)
}

// sanitizeURL removes sensitive API keys from logged URL query parameters.
func sanitizeURL(rawURL string) string {
	return keySanitizer.ReplaceAllString(rawURL, "$1[REDACTED]")
}
