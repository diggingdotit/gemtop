# Canonical Google AI Studio & Gemini Quota URL Standardization Plan

**Plan ID:** `gemtop-v1.42-quota-url-standardization-plan`  
**Created:** `2026-10-13T05:37:30Z`  
**Status:** `Completed & Verified`

---

## 1. Summary of Executed Changes

All non-resolving URLs have been replaced with canonical, resolving official Google endpoints across the CLI, simulator, specification, and documentation:

1. **Google AI Studio API Keys & Billing**:
   - URL: `https://aistudio.google.com/app/apikey`
   - Replaced: `https://aistudio.google.com/app/plan_and_billing`
   - Description: The canonical portal where developers manage API key identity, view linked Google Cloud projects, and access the "Set up billing" button.

2. **Google Cloud Console Quotas & Limits**:
   - URL: `https://console.cloud.google.com/iam-admin/quotas?service=generativelanguage.googleapis.com`
   - Retained: Official portal for viewing project quotas and requesting limit increases.

3. **Official Gemini Pricing & Rate Limits Overview**:
   - URL: `https://ai.google.dev/pricing`
   - Replaced: `https://ai.google.dev/gemini-api/docs/rate-limit` / `.../rate-limits`
   - Description: Canonical developer reference detailing model token pricing, Free vs Pay-as-you-go tiers, and RPM/TPM rate limits.

---

## 2. Updated Components

- **CLI Engine (`main.go`)**: Updated `renderQuotaOverlay()` ASCII box labels and URLs.
- **TUI Terminal Simulator (`src/App.tsx`)**:
  - Updated `showQuotas` ASCII box text.
  - Updated interactive button destinations: "AI Studio API Keys & Billing", "GCP Quota Console", and "Pricing & Rate Limits".
  - Updated Section 13.1 Spec Compliance card code snippet.
- **Specification (`GEMTOP_SPECIFICATION_v1.42.md`)**: Updated Section 13.1 reference URLs.
- **Documentation (`README.md`)**: Updated "Where to Find Your Exact Google Gemini Quotas & Limits" guide.

---

## 3. Verification

- `compile_applet`: Succeeded (0 errors).
- `lint_applet`: Succeeded (0 errors).
