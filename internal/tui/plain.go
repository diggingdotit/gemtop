package tui

import (
	"fmt"
	"io"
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

// Log writes a timestamped, screen-reader-friendly AI Studio proxy completion summary line.
func (p *PlainLogger) Log(state *stats.GatewayState, catalog QuotaCatalog, modelName string, statusCode int) {
	p.LogForSource(state, catalog, config.SourceProxy, modelName, statusCode)
}

// LogForSource writes a timestamped, screen-reader-friendly completion summary line
// scoped strictly to source ("proxy" or "antigravity").
func (p *PlainLogger) LogForSource(state *stats.GatewayState, catalog QuotaCatalog, source, modelName string, statusCode int) {
	line := formatPlainLogLineForSource(state, catalog, source, modelName, statusCode)
	p.mu.Lock()
	_, _ = io.WriteString(p.w, line)
	p.mu.Unlock()
}

// PrintPlainLog logs timestamped metrics to os.Stdout formatted for screen reader accessibility.
func PrintPlainLog(state *stats.GatewayState, catalog QuotaCatalog, modelName string, statusCode int) {
	FprintPlainLog(os.Stdout, state, catalog, modelName, statusCode)
}

// FprintPlainLog logs timestamped AI Studio proxy metrics to writer w formatted for screen reader accessibility.
func FprintPlainLog(w io.Writer, state *stats.GatewayState, catalog QuotaCatalog, modelName string, statusCode int) {
	FprintPlainLogForSource(w, state, catalog, config.SourceProxy, modelName, statusCode)
}

// FprintPlainLogForSource logs timestamped metrics to writer w scoped strictly to source.
func FprintPlainLogForSource(w io.Writer, state *stats.GatewayState, catalog QuotaCatalog, source, modelName string, statusCode int) {
	_, _ = io.WriteString(w, formatPlainLogLineForSource(state, catalog, source, modelName, statusCode))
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

	status := "OK"
	if rpmPct >= 90 || tpmPct >= 90 {
		status = "CRIT ! NEAR LIMIT"
	} else if rpmPct >= 80 || tpmPct >= 80 {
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
