# Security Policy

## Supported Versions

Only the latest released version of `gemtop` (built with the currently supported Go toolchain floor, Go `1.26+`) receives security updates.

| Version | Supported |
| --- | --- |
| `v1.YYYYMMDD.N` (latest) | Yes |
| `< v1.20261224.1` | No |

## Security Model & Guarantees

`gemtop` is designed as a strictly local developer tool with zero external Go dependencies (`CGO_ENABLED=0`, 100% Go stdlib):

- **Loopback-only listener:** Binds strictly to `localhost:<port>` (`127.0.0.1` / `::1`), enforcing loopback `Host`, `Origin`, and `Sec-Fetch-Site != "cross-site"` guards.
- **Filesystem confinement:** Config (`~/.gemtop.json`), state (`~/.gemtop-state*.json`), optional usage logs, and passive Antigravity transcript reads use `os.OpenRoot` + `syscall.O_NOFOLLOW` + bounded readers and atomic `0600` writes.
- **Data minimisation:** API keys are redacted in URLs/logs, terminal control/Bidi sequences are stripped, and neither `/__gemtop/*` nor `~/.gemtop-state*.json` ever store prompt/response contents, keys, or filesystem paths.

## Reporting a Vulnerability

Please **do not** open a public GitHub Issue for security vulnerabilities.

Instead, report vulnerabilities privately via [GitHub Private Vulnerability Reporting](https://github.com/diggingdotit/gemtop/security/advisories/new) (see also [published security advisories](https://github.com/diggingdotit/gemtop/security/advisories)). Please include:

- A clear description of the vulnerability and its impact.
- Reproduction steps or a minimal proof-of-concept.
- The `gemtop -v` version and OS/architecture affected.

We aim to acknowledge reports within 72 hours and publish a coordinated fix and advisory as soon as a patch is verified.
