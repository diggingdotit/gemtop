package tui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

// PlainLogger serializes accessible -plain log writes to an io.Writer without package globals.
type PlainLogger struct {
	mu sync.Mutex
	w  io.Writer
}

// NewPlainLogger constructs a PlainLogger writing to w (defaulting to os.Stdout when w is nil).
func NewPlainLogger(w io.Writer) *PlainLogger {
	if w == nil {
		w = os.Stdout
	}
	return &PlainLogger{w: w}
}

// LogForSource writes a timestamped, screen-reader-friendly completion summary line
// scoped strictly to source ("proxy" or "antigravity").
func (p *PlainLogger) LogForSource(state *stats.GatewayState, catalog QuotaCatalog, source, modelName string, statusCode int) {
	line := formatPlainLogLineForSource(state, catalog, source, modelName, statusCode)
	p.mu.Lock()
	_, _ = io.WriteString(p.w, line)
	p.mu.Unlock()
}

func formatPlainLogLineForSource(state *stats.GatewayState, catalog QuotaCatalog, source, modelName string, statusCode int) string {
	cat := resolveCatalog(catalog)
	nowStr := time.Now().Format("15:04:05")
	safeName := terminal.SanitizeTerminalString(modelName)

	depSuffix := ""
	if cat.IsModelDeprecated(modelName) {
		depSuffix = " [DEPRECATED]"
	}

	if source == config.SourceAntigravity {
		turns5h, tokens5h, burnPerMin, _ := state.AntigravityModelSummary(modelName, time.Time{})
		return fmt.Sprintf("[%s] [antigravity] %s: 5h %dt, %s tok (%s/m, sub pool)%s\n",
			nowStr,
			safeName,
			turns5h,
			FormatCount(tokens5h),
			FormatCount(burnPerMin),
			depSuffix,
		)
	}

	rpm, tpm, rpd, profName, _ := state.ModelMetricsForSource(config.SourceProxy, modelName)

	limits := cat.LimitsForModel(profName, modelName)

	rpmPct := 0
	if limits.RPM > 0 {
		rpmPct = int(float64(rpm) / float64(limits.RPM) * 100)
	}
	tpmPct := 0
	if limits.TPM > 0 {
		tpmPct = int(float64(tpm) / float64(limits.TPM) * 100)
	}
	rpdPct := 0
	if limits.RPD > 0 {
		rpdPct = int(float64(rpd) / float64(limits.RPD) * 100)
	}

	status := "OK"
	switch {
	case statusCode == http.StatusTooManyRequests:
		status = "THROTTLED"
	case statusCode >= 400:
		status = "ERROR"
	case rpmPct >= 90 || tpmPct >= 90 || rpdPct >= 90:
		status = "CRIT ! NEAR LIMIT"
	case rpmPct >= 80 || tpmPct >= 80 || rpdPct >= 80:
		status = "WARN"
	}

	return fmt.Sprintf("[%s] %s: %d/%d RPM (%d%%), %s/%s TPM (%d%%), RPD: %d/%s. Status: %s. (HTTP %d)%s\n",
		nowStr,
		safeName,
		rpm, limits.RPM, rpmPct,
		FormatCount(tpm), FormatCount(limits.TPM), tpmPct,
		rpd, FormatRPD(limits.RPD),
		status,
		statusCode,
		depSuffix,
	)
}
