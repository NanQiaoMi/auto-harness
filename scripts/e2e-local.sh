#!/bin/bash
# Run the live end-to-end suite against a local OpenAI-compatible endpoint.
#
# The route defaults to the local DSH gateway (magpie) because that is what
# this machine has; E2E_BASE_URL / E2E_MODEL / E2E_API_KEY override it. The
# suite skips itself when no key is present, so the script says why instead
# of reporting a vacuous pass.
set -u
cd "$(dirname "$0")/.." || exit 1

base="${E2E_BASE_URL:-http://127.0.0.1:3425/v1}"
model="${E2E_MODEL:-mistral/deepseek-v4-1-flash-1017}"
key="${E2E_API_KEY:-${MAGPIE_GATEWAY_KEY:-}}"

if [ -z "$key" ]; then
  echo "e2e-local: no key. Set E2E_API_KEY or MAGPIE_GATEWAY_KEY (the local" >&2
  echo "e2e-local: gateway uses MAGPIE_GATEWAY_KEY=magpie). Nothing was run." >&2
  exit 2
fi

if ! curl -sS -m 5 -o /dev/null -H "Authorization: Bearer $key" "${base%/}/models"; then
  echo "e2e-local: $base is not answering. Is the local gateway running?" >&2
  exit 2
fi

echo "e2e-local: $base model=$model"
log="$(mktemp -t harness-e2e-XXXXXX.log)"
E2E_BASE_URL="$base" E2E_MODEL="$model" E2E_API_KEY="$key" \
  go test -tags e2e -timeout 900s -v ./e2e/ >"$log" 2>&1
status=$?

passed=$(grep -c '^--- PASS' "$log")
failed=$(grep -c '^--- FAIL' "$log")
skipped=$(grep -c '^--- SKIP' "$log")
echo "e2e-local: $passed passed, $failed failed, $skipped skipped (log: $log)"
if [ "$failed" -gt 0 ]; then
  grep '^--- FAIL' "$log"
fi
exit "$status"
