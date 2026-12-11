#!/usr/bin/env bash
# Tests the app waking up with several replicas through the gateway, and how load is spread across the pods.
#
# Usage: gateway/deploy/test-scale.sh [replicas] [requests] [concurrency]
#        (default: 3 replicas, 300 requests, 20 in parallel)
#
# Variables: APP (books), NS (default), HOST (books.site.com), GATEWAY (http://localhost:30080),
#            ADMIN (http://localhost:30081), WAKE_PATH (/healthz)
#
# Steps:
#   1. sets the gateway/replicas=N annotation on the Deployment
#   2. scales the app to 0 (like an idle shutdown) and waits for the pods to go away
#   3. sends 1 request through the gateway and measures the wake-up time
#   4. waits for the N replicas to become ready
#   5. sends the load in parallel and counts the HTTP status codes
#   6. counts, from each pod's access log, how many requests each one served
set -euo pipefail

REPLICAS="${1:-3}"
TOTAL="${2:-300}"
CONC="${3:-20}"
APP="${APP:-books}"
NS="${NS:-default}"
HOST="${HOST:-books.site.com}"
GATEWAY="${GATEWAY:-http://localhost:30080}"
ADMIN="${ADMIN:-http://localhost:30081}"
WAKE_PATH="${WAKE_PATH:-/healthz}"

k() { kubectl -n "${NS}" "$@"; }
step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
fail() { printf '\033[31mFAILED: %s\033[0m\n' "$*" >&2; exit 1; }
selector() { k get deploy "${APP}" -o go-template='{{range $k,$v := .spec.selector.matchLabels}}{{$k}}={{$v}},{{end}}' | sed 's/,$//'; }

command -v curl >/dev/null || fail "curl not found"
k get deploy "${APP}" >/dev/null || fail "Deployment ${NS}/${APP} does not exist"
SEL="$(selector)"

step "1. gateway/replicas=${REPLICAS} on ${NS}/${APP}"
k annotate deploy "${APP}" "gateway/replicas=${REPLICAS}" --overwrite

step "2. Shutting down ${APP} (scale to 0)"
k scale deploy "${APP}" --replicas=0
k wait --for=delete pod -l "${SEL}" --timeout=90s 2>/dev/null || true
# The gateway reads the Deployment via watch: give the cache a moment to see 0 replicas.
sleep 2
echo "pods: $(k get pods -l "${SEL}" --no-headers 2>/dev/null | wc -l)"

step "3. Waking up through the gateway (Host: ${HOST})"
START="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
read -r CODE SECS < <(curl -s -o /dev/null -m 90 -H "Host: ${HOST}" -w '%{http_code} %{time_total}\n' "${GATEWAY}${WAKE_PATH}")
echo "first response: HTTP ${CODE} in ${SECS}s"
[[ "${CODE}" == 200 ]] || fail "the request that wakes the app did not return 200"

step "4. Waiting for ${REPLICAS} ready replicas"
DESIRED="$(k get deploy "${APP}" -o jsonpath='{.spec.replicas}')"
echo "spec.replicas = ${DESIRED}"
[[ "${DESIRED}" == "${REPLICAS}" ]] || fail "the gateway woke the app with ${DESIRED} replicas, expected ${REPLICAS}"
k rollout status deploy "${APP}" --timeout=120s
k get pods -l "${SEL}" -o wide

step "5. Load: ${TOTAL} requests, ${CONC} in parallel"
T0=$(date +%s.%N)
CODES="$(seq "${TOTAL}" | xargs -P "${CONC}" -I{} \
  curl -s -o /dev/null -m 30 -H "Host: ${HOST}" -w '%{http_code}\n' "${GATEWAY}${WAKE_PATH}" | sort | uniq -c)"
T1=$(date +%s.%N)
echo "${CODES}" | sed 's/^ */  /;s/ \([0-9]*\)$/ × HTTP \1/'
awk -v a="${T0}" -v b="${T1}" -v n="${TOTAL}" 'BEGIN{printf "  %.2fs, %.0f req/s\n", b-a, n/(b-a)}'
OK="$(echo "${CODES}" | awk '$2==200{print $1}')"
[[ "${OK:-0}" == "${TOTAL}" ]] || fail "only ${OK:-0} of ${TOTAL} returned 200"

step "6. Requests served per pod (access log since ${START})"
sleep 1
USED=0
for p in $(k get pods -l "${SEL}" -o jsonpath='{.items[*].metadata.name}'); do
  n="$(k logs "${p}" --since-time="${START}" 2>/dev/null | grep -c "\"GET ${WAKE_PATH}" || true)"
  printf '  %-36s %5d\n' "${p}" "${n}"
  (( n > 0 )) && USED=$((USED + 1))
done

step "Dashboard (${ADMIN}/status)"
curl -s -m 5 "${ADMIN}/status" | grep -E '"(name|state|readyReplicas|desiredReplicas|activeRequests)"' | sed 's/^ */  /' || true

echo
if (( USED >= REPLICAS )); then
  printf '\033[32mOK: %d replicas and the load reached all of them.\033[0m\n' "${REPLICAS}"
else
  printf '\033[33mWARNING: %d replicas ready, but only %d received requests.\033[0m\n' "${REPLICAS}" "${USED}"
  echo "The gateway spreads requests over the ready endpoints of the Service. Check that rbac.yaml was applied"
  echo "(it needs services and endpointslices) and that the Service exposes the gateway/port port."
  exit 2
fi
