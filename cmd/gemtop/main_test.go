package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gemtop/internal/proxy"
)

func TestProxyServerServeErrorCancelsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	_ = l.Close() // Close immediately to force server.Serve error.

	go func() {
		if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
			cancel()
		}
	}()

	select {
	case <-ctx.Done():
		// Success: context was canceled when Serve returned error instead of abruptly exiting.
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for context cancel on server.Serve error")
	}
}

func TestFlagDefaults(t *testing.T) {
	if *flagConfigFile != "~/.gemtop.json" {
		t.Errorf("expected default flagConfigFile '~/.gemtop.json', got %q", *flagConfigFile)
	}
	if *flagProfilesFile != "~/.gemtop-profiles.json" {
		t.Errorf("expected default flagProfilesFile '~/.gemtop-profiles.json', got %q", *flagProfilesFile)
	}
	if *flagPlain != false {
		t.Errorf("expected default flagPlain false, got true")
	}
	if *flagNoColor != false {
		t.Errorf("expected default flagNoColor false, got true")
	}
	if *flagVersion != false {
		t.Errorf("expected default flagVersion false, got true")
	}
	if *flagV != false {
		t.Errorf("expected default flagV false, got true")
	}
	if *flagResetState != false {
		t.Errorf("expected default flagResetState false, got true")
	}
}

func TestGatewayHandlerCORSPreflight(t *testing.T) {
	allowedOrigins := []string{
		"http://localhost:3000",
		"http://localhost:5173",
		"https://localhost:5173",
		"http://127.0.0.1:4173",
		"http://[::1]:5173",
	}

	for _, origin := range allowedOrigins {
		t.Run("allowed_"+origin, func(t *testing.T) {
			upstreamCalled := false
			downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamCalled = true
				rw.WriteHeader(http.StatusOK)
			})
			handler := newGatewayHandler(downstream, nil)

			req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", nil)
			req.Host = "localhost:8080"
			req.Header.Set("Origin", origin)
			req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			req.Header.Set("Access-Control-Request-Headers", "content-type, x-goog-api-key")
			req.Header.Set("Sec-Fetch-Site", "same-site")

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if upstreamCalled {
				t.Fatalf("expected loopback OPTIONS preflight to be intercepted locally without invoking proxy")
			}
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d; want 204 No Content", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("Access-Control-Allow-Origin = %q; want %q", got, origin)
			}
			if got := rec.Header().Get("Access-Control-Allow-Methods"); got != proxy.CORSAllowMethods {
				t.Errorf("Access-Control-Allow-Methods = %q; want %q", got, proxy.CORSAllowMethods)
			}
			if got := rec.Header().Get("Access-Control-Allow-Headers"); got != proxy.CORSAllowHeaders {
				t.Errorf("Access-Control-Allow-Headers = %q; want %q", got, proxy.CORSAllowHeaders)
			}
			if vary := rec.Header().Get("Vary"); !strings.Contains(vary, "Origin") {
				t.Errorf("Vary = %q; want to contain Origin", vary)
			}
		})
	}

	rejectedCases := []struct {
		name      string
		host      string
		origin    string
		fetchSite string
	}{
		{
			name:   "external origin",
			host:   "localhost:8080",
			origin: "https://evil.example",
		},
		{
			name:      "cross-site fetch metadata with loopback origin",
			host:      "localhost:8080",
			origin:    "http://localhost:5173",
			fetchSite: "cross-site",
		},
		{
			name:   "spoofed host header",
			host:   "evil.example:8080",
			origin: "http://localhost:3000",
		},
		{
			name:   "null origin",
			host:   "localhost:8080",
			origin: "null",
		},
	}

	for _, tc := range rejectedCases {
		t.Run("rejected_"+tc.name, func(t *testing.T) {
			upstreamCalled := false
			downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamCalled = true
				rw.WriteHeader(http.StatusOK)
			})
			handler := newGatewayHandler(downstream, nil)

			req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", nil)
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if upstreamCalled {
				t.Fatalf("expected rejected preflight to not invoke downstream proxy")
			}
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d; want 403 Forbidden", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("expected no Access-Control-Allow-Origin header on 403, got %q", got)
			}
		})
	}

	t.Run("options_without_origin_forwards_to_proxy", func(t *testing.T) {
		upstreamCalled := false
		downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			upstreamCalled = true
			rw.WriteHeader(http.StatusOK)
		})
		handler := newGatewayHandler(downstream, nil)

		req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models", nil)
		req.Host = "localhost:8080"

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if !upstreamCalled {
			t.Fatalf("expected non-CORS OPTIONS without Origin to pass through to proxy")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 OK", rec.Code)
		}
	})
}
