package tests

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/tui"
)

func extractReadmeSection(t *testing.T, content, startAnchor, endAnchor string) string {
	t.Helper()
	start := strings.Index(content, startAnchor)
	if start < 0 {
		t.Fatalf("README.md missing anchor %q", startAnchor)
	}
	sub := content[start:]
	if endAnchor != "" {
		if end := strings.Index(sub, endAnchor); end > 0 {
			sub = sub[:end]
		}
	}
	return sub
}

func TestHelpQuotaREADMEParity(t *testing.T) {
	readmeBytes, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := string(readmeBytes)

	keybindingsSection := extractReadmeSection(t, readme, `<a id="keybindings"></a>`, `<a id="quotas"></a>`)
	quotasSection := extractReadmeSection(t, readme, `<a id="quotas"></a>`, `<a id="security"></a>`)

	helpText := tui.RenderHelpOverlay()
	quotaText := tui.RenderQuotaOverlay()

	// 1. Every interactive keybinding shown in [h] Help must be documented in README Keybindings.
	keybindings := []string{"[Space]", "[c]", "[p]", "[s]", "[v]", "[↑/↓]", "[Tab]", "[l]", "[Ctrl+L]", "[q]"}
	for _, kb := range keybindings {
		if !strings.Contains(helpText, kb) {
			t.Errorf("RenderHelpOverlay missing keybinding %q", kb)
		}
		if !strings.Contains(keybindingsSection, kb) {
			t.Errorf("README.md #keybindings missing keybinding %q", kb)
		}
	}

	// 2. Every portal/doc URL shown in [l] Quotas must appear in README Section 9.
	quotaURLs := []string{
		config.URLAIStudioPortal,
		config.URLCloudQuotas,
		config.URLGeminiPricing,
	}
	for _, u := range quotaURLs {
		if !strings.Contains(quotaText, u) {
			t.Errorf("RenderQuotaOverlay missing URL %q", u)
		}
		if !strings.Contains(quotasSection, u) {
			t.Errorf("README.md #quotas missing URL %q", u)
		}
	}

	// 3. All three Google Gemini quota surfaces must be documented in README Section 9 and [l] Quotas.
	for _, surface := range []string{
		"Google AI Studio (Web UI)",
		"Google AI Studio (Gemini Developer API)",
		"Antigravity",
	} {
		if !strings.Contains(quotasSection, surface) {
			t.Errorf("README.md #quotas missing quota surface %q", surface)
		}
	}
	for _, label := range []string{"AI STUDIO API", "ANTIGRAVITY", "AI STUDIO WEB UI"} {
		if !strings.Contains(quotaText, label) {
			t.Errorf("RenderQuotaOverlay missing surface section %q", label)
		}
	}

	// 4. Baseline Free/Paid numbers in [l] Quotas must remain consistent with DefaultConfigJSON.
	cat := config.NewDefaultCatalog()
	freeLim := cat.LimitsForModel("free", "gemini-4-hydrogen")
	paidLim := cat.LimitsForModel("paid", "gemini-4-neon")
	wantFree := fmt.Sprintf("Free: %d RPM / %dM TPM / %d RPD", freeLim.RPM, freeLim.TPM/1_000_000, freeLim.RPD)
	wantPaid := fmt.Sprintf("Paid: %d RPM / %dM TPM", paidLim.RPM, paidLim.TPM/1_000_000)
	if !strings.Contains(quotaText, wantFree) {
		t.Errorf("RenderQuotaOverlay Free baseline drifted from DefaultConfigJSON: want %q in:\n%s", wantFree, quotaText)
	}
	if !strings.Contains(quotaText, wantPaid) {
		t.Errorf("RenderQuotaOverlay Paid baseline drifted from DefaultConfigJSON: want %q in:\n%s", wantPaid, quotaText)
	}
}

func TestLiveQuotaDocsAndLinks(t *testing.T) {
	if os.Getenv("GEMTOP_VERIFY_LIVE_DOCS") != "1" {
		t.Skip("set GEMTOP_VERIFY_LIVE_DOCS=1 to verify live Google quota docs and portal links")
	}

	client := &http.Client{Timeout: 15 * time.Second}

	// 1. Verify live Google Gemini API rate-limits.md.txt policy invariants.
	req, err := http.NewRequest(http.MethodGet, config.URLGeminiRateLimitsDoc, nil)
	if err != nil {
		t.Fatalf("build rate-limits doc request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("fetch %s: %v", config.URLGeminiRateLimitsDoc, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s returned HTTP %d; want 200", config.URLGeminiRateLimitsDoc, resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		t.Fatalf("read %s: %v", config.URLGeminiRateLimitsDoc, err)
	}
	lowerBody := strings.ToLower(string(bodyBytes))

	for _, needle := range []string{
		"rpm",
		"tpm",
		"rpd",
		"per project",
		"midnight pacific",
		"rolling 10-minute",
		"tier 1",
		"tier 2",
	} {
		if !strings.Contains(lowerBody, needle) {
			t.Errorf("live %s no longer mentions %q — review [l] Quotas overlay and README.md #quotas", config.URLGeminiRateLimitsDoc, needle)
		}
	}

	// 2. Verify HTTP reachability of public docs & portal URLs referenced in [l] and README #quotas.
	noRedirectClient := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	urls := []struct {
		url            string
		allowAuthRedir bool
	}{
		{"https://aistudio.google.com/docs/api-key", false},
		{config.URLGeminiPricing, false},
		{"https://aistudio.google.com/docs/rate-limits", false},
		{"https://aistudio.google.com/rate-limit", true},
		{config.URLAIStudioPortal, true},
		{config.URLCloudQuotas, true},
	}

	for _, tc := range urls {
		hReq, err := http.NewRequest(http.MethodHead, tc.url, nil)
		if err != nil {
			t.Errorf("build HEAD request for %s: %v", tc.url, err)
			continue
		}
		hResp, err := noRedirectClient.Do(hReq)
		if err != nil {
			t.Errorf("HEAD %s failed: %v", tc.url, err)
			continue
		}
		status := hResp.StatusCode
		_ = hResp.Body.Close()

		if status == http.StatusMethodNotAllowed {
			gReq, gErr := http.NewRequest(http.MethodGet, tc.url, nil)
			if gErr != nil {
				t.Errorf("build GET fallback for %s: %v", tc.url, gErr)
				continue
			}
			gResp, gErr := noRedirectClient.Do(gReq)
			if gErr != nil {
				t.Errorf("GET fallback %s failed: %v", tc.url, gErr)
				continue
			}
			status = gResp.StatusCode
			_ = gResp.Body.Close()
		}

		if status == http.StatusOK {
			continue
		}
		if tc.allowAuthRedir && status >= 300 && status < 400 {
			continue
		}
		t.Errorf("URL %s returned unexpected HTTP %d", tc.url, status)
	}
}
