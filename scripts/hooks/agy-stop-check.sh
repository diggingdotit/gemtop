#!/bin/bash
#
# Query local gemtop /__gemtop/status and print active Antigravity quota
# threshold warnings so agentic coding sessions can hand off cleanly.

set -euo pipefail

#######################################
# Format active antigravity_alerts from JSON payload using jq.
# Globals:
#   None
# Arguments:
#   $1 - JSON response from /__gemtop/status
# Outputs:
#   Writes formatted [WARN]/[CRIT] lines to stdout if alerts exist.
#######################################
format_alerts_jq() {
  local payload="$1"
  jq -r '
    (.antigravity_alerts // [])[] |
    "[\(.severity | ascii_upcase)] \(.group_name) \(.window) at " +
    "\(.used_percent)% used (threshold \(.threshold)%)"
  ' <<<"${payload}"
}

#######################################
# Query local gemtop status and surface active quota warnings.
# Globals:
#   GEMTOP_PORT (optional, defaults to 8080)
# Arguments:
#   None
# Outputs:
#   Writes handoff warnings to stderr; exits 0 even if gemtop is stopped.
#######################################
main() {
  local port="${GEMTOP_PORT:-8080}"
  local url="http://localhost:${port}/__gemtop/status"
  local payload=""
  local alerts=""

  if ! command -v curl >/dev/null 2>&1; then
    return 0
  fi

  if ! payload="$(curl -fsS --max-time 2 "${url}" 2>/dev/null)"; then
    return 0
  fi

  if [[ "${payload}" != *'"antigravity_alerts"'* ]]; then
    return 0
  fi

  if command -v jq >/dev/null 2>&1; then
    alerts="$(format_alerts_jq "${payload}" || true)"
    if [[ -n "${alerts}" ]]; then
      printf 'gemtop quota alert:\n%s\n' "${alerts}" >&2
    fi
  else
    printf 'gemtop quota alert active (see %s)\n' "${url}" >&2
  fi
}

main "$@"
