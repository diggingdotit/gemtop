// Package proxy implements the HTTP reverse proxy gateway, low-latency streaming pipeline,
// 64 KB bounded tail stream tap, host header validation, and origin anti-CSRF security guards.
package proxy

import (
	"bytes"
	"encoding/json"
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

	"gemtop/internal/stats"
)

// GeminiResponse represents a minimal Gemini API response payload containing usage metadata.
type GeminiResponse struct {
	UsageMetadata stats.UsageMetadata `json:"usageMetadata"`
}

// MaxTailBuf is the bounded 64 KB trailing window size for response stream inspection.
const MaxTailBuf = 64 * 1024
const maxTailBuf = MaxTailBuf

const (
	// CORSAllowMethods lists HTTP methods allowed for verified loopback CORS preflights.
	CORSAllowMethods = "GET, POST, OPTIONS"
	// CORSAllowHeaders lists request headers allowed for verified loopback CORS preflights.
	CORSAllowHeaders = "Content-Type, Authorization, x-goog-api-key, x-goog-api-client, x-goog-user-project"
)

var keySanitizer = regexp.MustCompile(`([?&]key=)[^&]+`)

// NewGatewayReverseProxy constructs a configured httputil.ReverseProxy using the Go 1.22+ Rewrite hook.
func NewGatewayReverseProxy(targetURL *url.URL, timeout time.Duration, state *stats.GatewayState, keyProvider ...func(profile string) string) *httputil.ReverseProxy {
	var getKey func(profile string) string
	if len(keyProvider) > 0 {
		getKey = keyProvider[0]
	}

	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(targetURL)
			r.Out.Host = targetURL.Host
			r.Out.Header.Del("Accept-Encoding") // Section 3.2: Gzip prevention.

			// Fallback: If client did not provide an API key in query params or headers,
			// inject key from active profile, appConfig, or ambient environment variables ONLY for safe local non-cross-origin requests.
			if r.In.URL.Query().Get("key") == "" && r.In.Header.Get("x-goog-api-key") == "" && r.In.Header.Get("Authorization") == "" {
				if IsAllowedOrigin(r.In.Header.Get("Origin")) && r.In.Header.Get("Sec-Fetch-Site") != "cross-site" {
					state.RLock()
					activeProfile := state.CurrentProfile
					state.RUnlock()

					keyToInject := ""
					if getKey != nil {
						keyToInject = getKey(activeProfile)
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
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, _ error) {
			state.Lock()
			state.Total5xx++
			sanitizedURL := SanitizeURL(req.URL.String())
			errMsg := fmt.Sprintf("502 Bad Gateway (Upstream error for %s)", sanitizedURL)
			if len(errMsg) > 60 {
				errMsg = errMsg[:57] + "..."
			}
			state.LastClientError = errMsg
			state.LastClientTime = time.Now()
			state.Unlock()

			if origin := req.Header.Get("Origin"); origin != "" && IsAllowedOrigin(origin) && req.Header.Get("Sec-Fetch-Site") != "cross-site" {
				rw.Header().Set("Access-Control-Allow-Origin", origin)
				addVaryHeader(rw.Header(), "Origin")
			}
			http.Error(rw, "Bad Gateway: Upstream connection error", http.StatusBadGateway)
		},
		ModifyResponse: func(res *http.Response) error {
			if res.Request != nil {
				if origin := res.Request.Header.Get("Origin"); origin != "" && IsAllowedOrigin(origin) && res.Request.Header.Get("Sec-Fetch-Site") != "cross-site" {
					res.Header.Set("Access-Control-Allow-Origin", origin)
					addVaryHeader(res.Header, "Origin")
				}
			}
			modelName := ResolveModelName(res.Request.URL.Path)
			res.Body = NewInspectingReadCloser(res.Body, res.StatusCode, modelName, res.Header, state)
			return nil
		},
	}
	return proxy
}

// inspectingReadCloser taps response streams to extract UsageMetadata from the trailing 64 KB.
type inspectingReadCloser struct {
	io.ReadCloser
	statusCode int
	modelName  string
	header     http.Header
	state      *stats.GatewayState
	tailBuf    []byte
	hasUsage   bool
	metadata   stats.UsageMetadata
	retryAfter int
	clientErr  string
	mu         sync.Mutex
	completed  bool
}

// NewInspectingReadCloser wraps an HTTP response body with real-time stream inspection.
func NewInspectingReadCloser(rc io.ReadCloser, status int, model string, hdr http.Header, state *stats.GatewayState) *inspectingReadCloser {
	retrySec := 0
	if status == http.StatusTooManyRequests {
		if ra := hdr.Get("Retry-After"); ra != "" {
			if s, err := strconv.Atoi(ra); err == nil && s > 0 {
				retrySec = s
			}
		}
	}
	return &inspectingReadCloser{
		ReadCloser: rc,
		statusCode: status,
		modelName:  model,
		header:     hdr,
		state:      state,
		tailBuf:    make([]byte, 0, 4096),
		retryAfter: retrySec,
	}
}

// TailBufferLen returns the current byte length of the trailing response buffer.
func (r *inspectingReadCloser) TailBufferLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tailBuf)
}

func (r *inspectingReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.mu.Lock()
		r.tailBuf = append(r.tailBuf, p[:n]...)
		if len(r.tailBuf) > maxTailBuf {
			// In-place buffer copy eliminates continuous heap allocation churn on multi-megabyte streams.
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

func (r *inspectingReadCloser) finishLocked() {
	if r.completed {
		return
	}
	r.completed = true

	if r.statusCode >= 400 {
		r.clientErr = ExtractErrorMessage(r.tailBuf, r.statusCode)
	} else if meta, ok := ExtractUsageMetadata(r.tailBuf); ok {
		r.hasUsage = true
		r.metadata = meta
	}

	retryDur := time.Duration(r.retryAfter) * time.Second
	r.state.RecordCompletion(r.modelName, r.statusCode, r.metadata, r.hasUsage, retryDur, r.clientErr)
}

func (r *inspectingReadCloser) Close() error {
	r.mu.Lock()
	r.finishLocked()
	r.tailBuf = nil // Free buffer
	r.mu.Unlock()
	return r.ReadCloser.Close()
}

// ExtractUsageMetadata searches buffer for Gemini usageMetadata JSON.
func ExtractUsageMetadata(data []byte) (stats.UsageMetadata, bool) {
	key := []byte(`"usageMetadata"`)
	idx := bytes.LastIndex(data, key)
	if idx == -1 {
		return stats.UsageMetadata{}, false
	}
	braceOffset := bytes.IndexByte(data[idx:], '{')
	if braceOffset == -1 {
		return stats.UsageMetadata{}, false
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
		return stats.UsageMetadata{}, false
	}
	var meta stats.UsageMetadata
	if err := json.Unmarshal(data[start:end], &meta); err == nil {
		if meta.TotalTokenCount > 0 || meta.PromptTokenCount > 0 || meta.CandidatesTokenCount > 0 {
			return meta, true
		}
	}
	return stats.UsageMetadata{}, false
}

// ExtractErrorMessage retrieves diagnostic error messages from upstream 4xx/5xx responses.
func ExtractErrorMessage(data []byte, statusCode int) string {
	type ErrorResponse struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	var errResp ErrorResponse
	if err := json.Unmarshal(data, &errResp); err == nil && errResp.Error.Message != "" {
		msg := errResp.Error.Message
		if len(msg) > 55 {
			msg = msg[:52] + "..."
		}
		return fmt.Sprintf("%d %s (%s)", statusCode, http.StatusText(statusCode), msg)
	}
	return fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))
}

var modelPathRegex = regexp.MustCompile(`/models/([a-zA-Z0-9.\-_]+)`)

// ResolveModelName parses the canonical model name from incoming URL path.
func ResolveModelName(urlPath string) string {
	cleanPath := urlPath
	if idx := strings.Index(cleanPath, ":"); idx != -1 {
		cleanPath = cleanPath[:idx]
	}

	m := modelPathRegex.FindStringSubmatch(cleanPath)
	if len(m) >= 2 {
		return m[1]
	}
	return "system-or-meta"
}

// IsAllowedHost validates incoming Host header against local loopback and optional custom allowed hosts.
func IsAllowedHost(hostHeader string, customAllowed ...[]string) bool {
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

	if len(customAllowed) > 0 {
		for _, allowed := range customAllowed[0] {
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
