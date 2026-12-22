package proxy

import (
	"encoding/json"
	"net/http"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
)

// HealthResponse defines the JSON payload returned by GET /__gemtop/health.
type HealthResponse struct {
	Status        string `json:"status"`
	Version       string `json:"version"`
	Port          int    `json:"port"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

func writeLocalJSON(rw http.ResponseWriter, req *http.Request, origin string, payload any) {
	if origin != "" {
		rw.Header().Set("Access-Control-Allow-Origin", origin)
		rw.Header().Add("Vary", "Origin")
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")

	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(rw, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	rw.WriteHeader(http.StatusOK)
	if req.Method == http.MethodHead {
		return
	}
	_, _ = rw.Write(append(data, '\n'))
}

// NewGatewayHandler wraps proxyHandler with gemtop's loopback security guards
// (Host DNS-rebinding guard, Origin CSRF guard, Sec-Fetch-Site check), local
// OPTIONS CORS preflight handling for verified loopback browser origins, and
// internal /__gemtop/health and /__gemtop/status JSON endpoints.
func NewGatewayHandler(proxyHandler http.Handler, allowedHosts []string, telemetry Telemetry, port int) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Section 5.1: Host header validation (DNS rebinding guard).
		if !IsAllowedHost(req.Host, allowedHosts) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		// Section 5.2: Origin validation (Anti-CSRF / Drive-by cross-site attack guard).
		origin := req.Header.Get("Origin")
		if origin != "" && !IsAllowedOrigin(origin) {
			http.Error(rw, "Forbidden: Cross-origin request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Section 5.2: Fetch metadata cross-site guard.
		if fetchSite := req.Header.Get("Sec-Fetch-Site"); fetchSite == "cross-site" {
			http.Error(rw, "Forbidden: Cross-site request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Loopback CORS preflight handling: reply locally without forwarding upstream.
		if req.Method == http.MethodOptions && origin != "" {
			rw.Header().Set("Access-Control-Allow-Origin", origin)
			rw.Header().Set("Access-Control-Allow-Methods", CORSAllowMethods)
			rw.Header().Set("Access-Control-Allow-Headers", CORSAllowHeaders)
			rw.Header().Set("Vary", "Origin, Access-Control-Request-Method, Access-Control-Request-Headers")
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		// Internal gateway endpoints: serve locally without proxying upstream or mutating metrics.
		switch req.URL.Path {
		case "/__gemtop/health":
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				if origin != "" {
					rw.Header().Set("Access-Control-Allow-Origin", origin)
					rw.Header().Add("Vary", "Origin")
				}
				rw.Header().Set("Allow", "GET, HEAD, OPTIONS")
				http.Error(rw, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			var uptimeSec int64
			if telemetry != nil {
				uptimeSec = int64(telemetry.Uptime(time.Now()).Seconds())
			}
			writeLocalJSON(rw, req, origin, HealthResponse{
				Status:        "ok",
				Version:       config.AppVersion,
				Port:          port,
				UptimeSeconds: uptimeSec,
			})
			return

		case "/__gemtop/status":
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				if origin != "" {
					rw.Header().Set("Access-Control-Allow-Origin", origin)
					rw.Header().Add("Vary", "Origin")
				}
				rw.Header().Set("Allow", "GET, HEAD, OPTIONS")
				http.Error(rw, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			var snap stats.StatusSnapshot
			if telemetry != nil {
				snap = telemetry.Snapshot(time.Now(), config.AppVersion, port)
			} else {
				snap = stats.StatusSnapshot{
					Version: config.AppVersion,
					Port:    port,
					Models:  make(map[string]stats.ModelSnapshot),
				}
			}
			writeLocalJSON(rw, req, origin, snap)
			return
		}
		proxyHandler.ServeHTTP(rw, req)
	})
}
