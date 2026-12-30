// Package proxy implements the HTTP reverse proxy gateway, low-latency streaming pipeline,
// 64 KB bounded tail stream tap, host header validation, and origin anti-CSRF security guards.
package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

// MaxTailBuf is the bounded 64 KB trailing window size for response stream inspection.
const MaxTailBuf = 64 * 1024

const (
	// CORSAllowMethods lists HTTP methods allowed for verified loopback CORS preflights.
	CORSAllowMethods = "GET, POST, OPTIONS"
	// CORSAllowHeaders lists request headers allowed for verified loopback CORS preflights.
	CORSAllowHeaders = "Content-Type, Authorization, x-goog-api-key, x-goog-api-client, x-goog-user-project"
)

var keySanitizer = regexp.MustCompile(`(?i)([?&](?:key|api_key|apikey|access_token)=)[^&\s#]*`)

// Telemetry captures proxy request completions, upstream errors, active profile lookups,
// and gateway health/status snapshots without coupling proxy to concrete *stats.GatewayState.
type Telemetry interface {
	RecordCompletion(modelName string, statusCode int, usage stats.UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string)
	RecordUpstreamError(errMsg string)
	ActiveProfile() string
	Snapshot(now time.Time, version string, port int) stats.StatusSnapshot
	Uptime(now time.Time) time.Duration
}

// KeyProvider resolves an optional fallback API key for the active profile.
type KeyProvider interface {
	ProfileAPIKey(profileName string) string
}

// KeyProviderFunc adapts a function to KeyProvider.
type KeyProviderFunc func(profileName string) string

// ProfileAPIKey calls f(profileName).
func (f KeyProviderFunc) ProfileAPIKey(profileName string) string { return f(profileName) }

// NewGatewayReverseProxy constructs a configured httputil.ReverseProxy using the Go 1.22+ Rewrite hook.
func NewGatewayReverseProxy(targetURL *url.URL, timeout time.Duration, telemetry Telemetry, keyProvider KeyProvider, allowedHosts ...[]string) *httputil.ReverseProxy {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(targetURL)
			r.Out.Host = targetURL.Host
			r.Out.Header.Del("Accept-Encoding") // Section 3.2: Gzip prevention.

			// Fallback: If client did not provide an API key in query params or headers,
			// inject key from active profile, appConfig, or ambient environment variables ONLY for safe local non-cross-origin requests.
			if r.In.URL.Query().Get("key") == "" && r.In.Header.Get("x-goog-api-key") == "" && r.In.Header.Get("Authorization") == "" {
				if _, originOK := validateOriginHeaders(r.In.Header, allowedHosts...); originOK && !isCrossSiteRequest(r.In.Header) {
					activeProfile := ""
					if telemetry != nil {
						activeProfile = telemetry.ActiveProfile()
					}

					keyToInject := ""
					if keyProvider != nil {
						keyToInject = keyProvider.ProfileAPIKey(activeProfile)
					}
					if keyToInject == "" {
						keyToInject = os.Getenv("GEMINI_API_KEY")
					}
					if keyToInject == "" {
						keyToInject = os.Getenv("GOOGLE_API_KEY")
					}
					if keyToInject != "" {
						r.Out.Header.Set("x-goog-api-key", keyToInject)
					}
				}
			}
		},
		FlushInterval: -1, // Section 3.3: Streaming flush.
		Transport: &http.Transport{
			DisableCompression:    true, // Prevents automatic gzip injection.
			ResponseHeaderTimeout: timeout,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			sanitizedURL := terminal.SanitizeTerminalString(SanitizeURL(req.URL.String()))
			if origin, originOK := validateOriginHeaders(req.Header, allowedHosts...); originOK && origin != "" && !isCrossSiteRequest(req.Header) {
				rw.Header().Set("Access-Control-Allow-Origin", origin)
				addVaryHeader(rw.Header(), "Origin")
			}
			var netErr net.Error
			if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
				if telemetry != nil {
					telemetry.RecordUpstreamError(fmt.Sprintf("504 Gateway Timeout (Upstream timeout for %s)", sanitizedURL))
				}
				http.Error(rw, "Gateway Timeout: Upstream response timed out", http.StatusGatewayTimeout)
				return
			}
			if telemetry != nil {
				telemetry.RecordUpstreamError(fmt.Sprintf("502 Bad Gateway (Upstream error for %s)", sanitizedURL))
			}
			http.Error(rw, "Bad Gateway: Upstream connection error", http.StatusBadGateway)
		},
		ModifyResponse: func(res *http.Response) error {
			modelName := config.ModelIDSystemOrMeta
			isInteractions := false
			if res.Request != nil {
				if origin, originOK := validateOriginHeaders(res.Request.Header, allowedHosts...); originOK && origin != "" && !isCrossSiteRequest(res.Request.Header) {
					res.Header.Set("Access-Control-Allow-Origin", origin)
					addVaryHeader(res.Header, "Origin")
				} else {
					res.Header.Del("Access-Control-Allow-Origin")
				}
				if res.Request.URL != nil {
					modelName = ResolveModelName(res.Request.URL.Path)
					isInteractions = IsInteractionsPath(res.Request.URL.Path)
				}
			} else {
				res.Header.Del("Access-Control-Allow-Origin")
			}
			if res.StatusCode == http.StatusSwitchingProtocols {
				// Preserve the underlying io.ReadWriteCloser for httputil.ReverseProxy.handleUpgradeResponse.
				return nil
			}
			rc := NewInspectingReadCloser(res.Body, res.StatusCode, modelName, res.Header, telemetry)
			rc.isInteractions = isInteractions
			res.Body = rc
			return nil
		},
	}
	return proxy
}

// InspectingReadCloser taps response streams to extract UsageMetadata from the trailing 64 KB.
type InspectingReadCloser struct {
	io.ReadCloser
	statusCode     int
	modelName      string
	isInteractions bool
	header         http.Header
	telemetry      Telemetry
	tailBuf        []byte
	hasUsage       bool
	metadata       stats.UsageMetadata
	retryAfter     int
	clientErr      string
	mu             sync.Mutex
	completed      bool
}

// NewInspectingReadCloser wraps an HTTP response body with real-time stream inspection.
func NewInspectingReadCloser(rc io.ReadCloser, status int, model string, hdr http.Header, telemetry Telemetry) *InspectingReadCloser {
	retrySec := 0
	if status == http.StatusTooManyRequests {
		if ra := hdr.Get("Retry-After"); ra != "" {
			if s, err := strconv.Atoi(ra); err == nil && s > 0 {
				retrySec = s
			}
		}
	}
	return &InspectingReadCloser{
		ReadCloser: rc,
		statusCode: status,
		modelName:  model,
		header:     hdr,
		telemetry:  telemetry,
		tailBuf:    make([]byte, 0, 4096),
		retryAfter: retrySec,
	}
}

// TailBufferLen returns the current byte length of the trailing response buffer.
func (r *InspectingReadCloser) TailBufferLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tailBuf)
}

func (r *InspectingReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > len(p) {
		n = len(p)
	}
	if n > 0 {
		chunk := p[:n]
		r.mu.Lock()
		r.tailBuf = append(r.tailBuf, chunk...)
		if r.isInteractions && r.modelName == config.ModelIDSystemOrMeta {
			if m, ok := ExtractInteractionsModel(r.tailBuf); ok {
				r.modelName = m
			}
		}
		if len(r.tailBuf) > MaxTailBuf {
			// In-place buffer copy eliminates continuous heap allocation churn on multi-megabyte streams.
			copy(r.tailBuf, r.tailBuf[len(r.tailBuf)-MaxTailBuf:])
			r.tailBuf = r.tailBuf[:MaxTailBuf]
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

func (r *InspectingReadCloser) finishLocked() {
	if r.completed {
		return
	}
	r.completed = true

	if r.isInteractions && r.modelName == config.ModelIDSystemOrMeta {
		if m, ok := ExtractInteractionsModel(r.tailBuf); ok {
			r.modelName = m
		}
	}

	if r.statusCode >= 400 {
		r.clientErr = ExtractErrorMessage(r.tailBuf, r.statusCode)
	} else if meta, ok := ExtractUsageMetadata(r.tailBuf); ok {
		r.hasUsage = true
		r.metadata = meta
	} else if r.isInteractions {
		if meta, ok := ExtractInteractionsUsage(r.tailBuf); ok {
			r.hasUsage = true
			r.metadata = meta
		}
	}

	retryDur := time.Duration(r.retryAfter) * time.Second
	if r.telemetry != nil {
		r.telemetry.RecordCompletion(r.modelName, r.statusCode, r.metadata, r.hasUsage, retryDur, r.clientErr)
	}
}

// Close finalizes stream telemetry, releases the tail buffer, and closes the underlying body.
func (r *InspectingReadCloser) Close() error {
	r.mu.Lock()
	r.finishLocked()
	r.tailBuf = nil // Free buffer
	r.mu.Unlock()
	return r.ReadCloser.Close()
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// scanLastJSONKeyValue searches data from the end for an unescaped JSON key followed by ":"
// and optional JSON whitespace, then invokes accept with the slice starting at the value's
// first byte until accept returns true.
func scanLastJSONKeyValue(data, key []byte, accept func(val []byte) bool) bool {
	searchUpper := len(data)
	for searchUpper >= len(key) {
		idx := bytes.LastIndex(data[:searchUpper], key)
		if idx == -1 {
			return false
		}
		searchUpper = idx

		// Reject escaped quotes (\"key\") appearing inside JSON string values.
		backslashes := 0
		for b := idx - 1; b >= 0 && data[b] == '\\'; b-- {
			backslashes++
		}
		if backslashes%2 == 1 {
			continue
		}

		// Require ":" (with optional JSON whitespace) immediately following key.
		pos := idx + len(key)
		for pos < len(data) && isJSONSpace(data[pos]) {
			pos++
		}
		if pos >= len(data) || data[pos] != ':' {
			continue
		}
		pos++
		for pos < len(data) && isJSONSpace(data[pos]) {
			pos++
		}
		if pos >= len(data) {
			continue
		}
		if accept(data[pos:]) {
			return true
		}
	}
	return false
}

// scanLastJSONObject searches data from the end for an unescaped JSON key followed by ": { ... }"
// and invokes accept on each matched object slice until accept returns true.
func scanLastJSONObject(data, key []byte, accept func([]byte) bool) bool {
	return scanLastJSONKeyValue(data, key, func(val []byte) bool {
		if len(val) == 0 || val[0] != '{' {
			return false
		}

		depth := 0
		inString := false
		escaped := false
		end := -1

	scanLoop:
		for i := 0; i < len(val); i++ {
			c := val[i]
			if inString {
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			switch c {
			case '"':
				inString = true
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
			return false
		}
		return accept(val[:end])
	})
}

// ExtractUsageMetadata searches buffer from the end for an unescaped Gemini usageMetadata JSON object,
// tracking JSON string literals and escape sequences so model prose mentioning "usageMetadata" cannot spoof metrics.
func ExtractUsageMetadata(data []byte) (stats.UsageMetadata, bool) {
	var result stats.UsageMetadata
	ok := scanLastJSONObject(data, []byte(`"usageMetadata"`), func(obj []byte) bool {
		var meta stats.UsageMetadata
		if err := json.Unmarshal(obj, &meta); err == nil {
			if meta.TotalTokenCount > 0 ||
				meta.PromptTokenCount > 0 ||
				meta.CandidatesTokenCount > 0 ||
				meta.ThoughtsTokenCount > 0 ||
				meta.ToolUsePromptTokenCount > 0 ||
				meta.CachedContentTokenCount > 0 {
				result = meta
				return true
			}
		}
		return false
	})
	return result, ok
}

// ExtractInteractionsUsage searches buffer from the end for a Gemini Interactions API snake_case "usage" object
// and maps its token counters into stats.UsageMetadata.
func ExtractInteractionsUsage(data []byte) (stats.UsageMetadata, bool) {
	type interactionsUsage struct {
		TotalInputTokens   int `json:"total_input_tokens"`
		TotalOutputTokens  int `json:"total_output_tokens"`
		TotalCachedTokens  int `json:"total_cached_tokens"`
		TotalThoughtTokens int `json:"total_thought_tokens"`
		TotalToolUseTokens int `json:"total_tool_use_tokens"`
		TotalTokens        int `json:"total_tokens"`
	}
	var result stats.UsageMetadata
	ok := scanLastJSONObject(data, []byte(`"usage"`), func(obj []byte) bool {
		var u interactionsUsage
		if err := json.Unmarshal(obj, &u); err != nil {
			return false
		}
		if u.TotalTokens == 0 && u.TotalInputTokens == 0 && u.TotalOutputTokens == 0 &&
			u.TotalCachedTokens == 0 && u.TotalThoughtTokens == 0 && u.TotalToolUseTokens == 0 {
			return false
		}
		result = stats.UsageMetadata{
			PromptTokenCount:        u.TotalInputTokens,
			CandidatesTokenCount:    u.TotalOutputTokens,
			CachedContentTokenCount: u.TotalCachedTokens,
			ThoughtsTokenCount:      u.TotalThoughtTokens,
			ToolUsePromptTokenCount: u.TotalToolUseTokens,
			TotalTokenCount:         u.TotalTokens,
		}
		return true
	})
	return result, ok
}

// ExtractInteractionsModel extracts a validated, normalized Gemini model ID from an unescaped
// `"model": "<id>"` JSON field in an Interactions API response or SSE chunk.
func ExtractInteractionsModel(data []byte) (string, bool) {
	var result string
	ok := scanLastJSONKeyValue(data, []byte(`"model"`), func(val []byte) bool {
		if len(val) == 0 || val[0] != '"' {
			return false
		}

		escaped := false
		end := -1
		for i := 1; i < len(val) && i <= config.MaxModelIDLen+32; i++ {
			c := val[i]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				end = i + 1
				break
			}
		}
		if end == -1 {
			return false
		}

		var raw string
		if err := json.Unmarshal(val[:end], &raw); err != nil {
			return false
		}
		norm := config.NormalizeModelID(terminal.SanitizeTerminalString(raw))
		if len(norm) > config.MaxModelIDLen {
			norm = norm[:config.MaxModelIDLen]
		}
		if config.IsValidModelID(norm) {
			result = norm
			return true
		}
		return false
	})
	return result, ok
}

// extractUpstreamErrorMessage locates and unmarshals the last `"error": {...}` JSON object
// from REST error objects, :streamGenerateContent JSON arrays, or SSE error frames.
func extractUpstreamErrorMessage(data []byte) (string, bool) {
	type upstreamError struct {
		Message string `json:"message"`
	}
	var message string
	found := scanLastJSONObject(data, []byte(`"error"`), func(obj []byte) bool {
		var e upstreamError
		if err := json.Unmarshal(obj, &e); err == nil && e.Message != "" {
			message = e.Message
			return true
		}
		return false
	})
	return message, found
}

// IsZeroQuota429 reports whether an HTTP 429 payload indicates zero allocated quota ("limit: 0"),
// which Google Gemini API returns when a model is unavailable on the caller's current tier.
func IsZeroQuota429(data []byte, statusCode int) bool {
	if statusCode != http.StatusTooManyRequests || len(data) == 0 {
		return false
	}
	if msg, ok := extractUpstreamErrorMessage(data); ok {
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "limit: 0") || strings.Contains(lower, "limit:0") {
			return true
		}
	}
	lowerRaw := strings.ToLower(string(data))
	return strings.Contains(lowerRaw, "limit: 0") || strings.Contains(lowerRaw, `"quotavalue": "0"`) || strings.Contains(lowerRaw, `"quotavalue":"0"`)
}

// ExtractErrorMessage extracts and sanitizes a concise upstream API error message from a JSON error payload.
func ExtractErrorMessage(data []byte, statusCode int) string {
	if IsZeroQuota429(data, statusCode) {
		return "429 No Access (limit: 0 on current tier)"
	}
	if msg, ok := extractUpstreamErrorMessage(data); ok {
		clean := stats.SanitizeClientError(SanitizeURL(msg), 55)
		return fmt.Sprintf("%d %s (%s)", statusCode, http.StatusText(statusCode), clean)
	}
	return fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))
}

var (
	modelPathRegex        = regexp.MustCompile(`(?i)/(?:models|tunedmodels)/([a-z0-9][a-z0-9.\-_]*)(?:$|[/:#?])`)
	interactionsPathRegex = regexp.MustCompile(`(?i)^/v1(?:beta|alpha)?/interactions(?:$|/)`)
)

// IsInteractionsPath reports whether urlPath targets Google's native Gemini Interactions API.
func IsInteractionsPath(urlPath string) bool {
	return interactionsPathRegex.MatchString(urlPath)
}

// ResolveModelName parses and normalizes the canonical model name from an incoming URL path,
// supporting both /models/<id> and /tunedModels/<id> with a leading-alphanumeric guard and 128-byte cap.
func ResolveModelName(urlPath string) string {
	m := modelPathRegex.FindStringSubmatch(urlPath)
	if len(m) >= 2 {
		name := strings.ToLower(m[1])
		if len(name) > config.MaxModelIDLen {
			name = name[:config.MaxModelIDLen]
		}
		if config.IsValidModelID(name) {
			return name
		}
	}
	return config.ModelIDSystemOrMeta
}

func normalizeHost(raw string) string {
	host := raw
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// IsAllowedHost validates incoming Host header against local loopback and optional custom allowed hosts.
func IsAllowedHost(hostHeader string, customAllowed ...[]string) bool {
	host := normalizeHost(hostHeader)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}

	if len(customAllowed) > 0 {
		for _, allowed := range customAllowed[0] {
			if host == normalizeHost(allowed) {
				return true
			}
		}
	}

	return false
}

// IsAllowedOrigin verifies that the Origin header (if present) targets a local loopback origin,
// mitigating drive-by cross-origin attacks (CSRF) from untrusted browser websites.
func IsAllowedOrigin(originHeader string, customAllowed ...[]string) bool {
	if originHeader == "" {
		return true
	}
	u, err := url.Parse(originHeader)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return IsAllowedHost(u.Host, customAllowed...)
}

// validateOriginHeaders inspects all Origin headers on a request. It rejects requests
// carrying multiple Origin headers (header smuggling / bypass) or any non-allowed origin.
func validateOriginHeaders(h http.Header, customAllowed ...[]string) (origin string, ok bool) {
	origins := h.Values("Origin")
	if len(origins) == 0 {
		return "", true
	}
	if len(origins) > 1 {
		return "", false
	}
	if origins[0] == "" {
		return "", true
	}
	if !IsAllowedOrigin(origins[0], customAllowed...) {
		return "", false
	}
	return origins[0], true
}

// isCrossSiteRequest reports whether any Sec-Fetch-Site header declares a cross-site request
// using case-insensitive, whitespace-trimmed comparison.
func isCrossSiteRequest(h http.Header) bool {
	for _, v := range h.Values("Sec-Fetch-Site") {
		if strings.EqualFold(strings.TrimSpace(v), "cross-site") {
			return true
		}
	}
	return false
}

// addVaryHeader appends each token to the Vary response header if not already present.
func addVaryHeader(h http.Header, tokens ...string) {
	existing := make(map[string]struct{})
	for _, v := range h.Values("Vary") {
		for _, part := range strings.Split(v, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				existing[strings.ToLower(trimmed)] = struct{}{}
			}
		}
	}
	for _, tok := range tokens {
		key := strings.ToLower(strings.TrimSpace(tok))
		if key == "" {
			continue
		}
		if _, ok := existing[key]; !ok {
			h.Add("Vary", tok)
			existing[key] = struct{}{}
		}
	}
}

// SanitizeURL removes sensitive API keys from logged URL query parameters.
func SanitizeURL(rawURL string) string {
	return keySanitizer.ReplaceAllString(rawURL, "$1[REDACTED]")
}
