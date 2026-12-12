# AGENTS.md — gemtop

Zero-dependency Go terminal capacity monitor and local loopback gateway for the Google Gemini API. Read `SPECIFICATION.md` on demand when touching data schemas, Pacific midnight rollover, or the 64 KB stream tap.

## Commands & Gates

- **Format & vet:** `gofmt -l . && go vet ./...` (keep zero `staticcheck` / `gopls` hints)
- **Tests (race required):** `go test -v -race -count=1 ./...` (cover CLI/gateway changes in compiled-binary `tests/e2e_test.go`; `TestDefaultConfigNoDeprecatedModels` blocks deprecated models in `DefaultConfigJSON`)
- **Release build (post-CI on `development`):** After GitHub Actions pass on `development`, rebuild the local macOS binary: `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o gemtop ./cmd/gemtop && ./gemtop -v`
- **Security CI (`govulncheck`, `gosec`, `gitleaks`):** Write `gosec`-provable bounds checks (clamp `n` to `len(buf)` and slice `data := buf[:n]` with `len(data)` guards for `G602`). Never add `#nosec` annotations or `.gitleaksignore` entries without explicit user approval.
- **Secret hygiene in tests:** Never use realistic API key prefixes (`AIza...`) in test fixtures or mocks; use synthetic placeholders (e.g. `dummy-api-key`, `test-gemini-key`).

## Structure & Invariants

- **GitHub as source of truth:** GitHub is the sole repository source of truth. Never import, sync, or push back from stale AI Studio Build snapshots or web preview templates.
- **Layout boundaries:** Standard Go layout only (`cmd/gemtop/` for entrypoint, `internal/*` for private packages, `tests/` for black-box/e2e integration). Reject any root-level web scaffolding (`src/`, `public/`, `package.json`, Vite/React configs).
- **100% Go stdlib:** `go.mod` must keep zero external dependencies (`CGO_ENABLED=0`, POSIX macOS/Linux).
- **Go style:** Follow the Google Go Style Guide (exported doc comments, standard initialisms `URL`/`HTTP`/`RPM`/`ANSI`, zero-alloc `strings.Builder` assembly).
- **TUI & input:** Preserve 76-col boxes, strict `<=24`-line compact budget (`h < 28`), WCAG text+colour badges, and full ANSI CSI/SS3 escape consumption in raw-mode key loops.
- **External URLs:** Centralize external service and documentation URLs (AI Studio, Cloud Console, dev docs) rather than scattering string literals; keep URLs verified and live.

## Security Boundaries

- **Loopback & CORS:** Bind strictly to `localhost:<port>` (never `0.0.0.0`). Enforce loopback `Host`, `Origin` (`http`/`https` only, no path/userinfo), and `Sec-Fetch-Site != "cross-site"` across all proxied routes, `OPTIONS` preflights, and `/__gemtop/*`; echo only verified loopback origins (normalize upstream `*` in `ModifyResponse`) and never inject ambient API keys cross-origin.
- **Bounded memory & I/O:** Enforce `http.Server` header/idle timeouts, bounded stream/line readers (such as the 64 KB stream tap — never unbounded `io.ReadAll` on streams or watched logs), and bounded model-map cardinality.
- **Data minimisation & file safety:** Redact keys in URLs/errors (`proxy.SanitizeURL`), strip `C0`/`C1`/Bidi controls (`terminal.SanitizeTerminalString`) on all external/log strings, open watched files read-only, and persist config/state atomically (`0600` + `fsync`). Never expose API keys, local filesystem paths, or prompt/transcript contents in `/__gemtop/*` JSON or `~/.gemtop-state*.json` (numeric metrics and sanitized model IDs only).
- **CI supply chain:** Pin all GitHub Actions in `.github/workflows/*.yml` to full 40-char commit SHAs with least-privilege `permissions:` (`contents: read` outside `release.yml`).

## Docs, SVG & Workflow

- **Docs & SVG sync:** On proxy, security, endpoint, watcher, CLI flag, or TUI changes — and before releases — sync `docs/architecture.svg` (self-contained XML `<g id="...">` nodes, zero external assets), `README.md` (top `Contents` index + flags), and `SPECIFICATION.md` (keep `SPECIFICATION.md` strictly as a living architecture & contract spec — no per-release changelogs; release history belongs in GitHub Releases, git tags, and the developer diary).
- **Release SemVer:** Keep SemVer unified across `internal/config/config.go` (`AppVersion`, `AppVersionBanner`), tests, `README.md`, and `SPECIFICATION.md` (`release.yml` enforces `gemtop -v` == signed `v*` tag).
- **Branches & hygiene:** Do all work on `development` with linear history (`--ff-only` into `main`) and signed Conventional Commits. Never stage or commit local `CHECKPOINT.md`.

## Security Domain Configuration
- **Active Skills:** `~/VSCODE/ai_toolkit/skills/go-security.md`
- **Allowed Native Tools:** `~/VSCODE/ai_toolkit/tools/go-local-audit.sh`

### Automation Routing Rules
1. Whenever the user requests code generation, refactoring, or a pre-push
   review for this Go package, you must prioritize the instructions outlined
   in the `~/VSCODE/ai_toolkit/skills/go-security.md` skill layout.
2. Before declaring any task finished, invoke the machine's native execution
   pipeline by running the local command:
   `~/VSCODE/ai_toolkit/tools/go-local-audit.sh`.
3. Read the local terminal output buffer directly. If any vulnerabilities,
   lint issues, or data races are exposed, fail the operation and use
   Gemini 4 Carbon to formulate code-level patches before prompting the user.

