#!/usr/bin/env bash
# Testa o app acordando com várias réplicas pelo gateway e a divisão da carga entre os pods.
#
# Uso: gateway/deploy/test-scale.sh [réplicas] [requisições] [concorrência]
#      (padrão: 3 réplicas, 300 requisições, 20 em paralelo)
#
# Variáveis: APP (books), NS (default), HOST (books.site.com), GATEWAY (http://localhost:30080),
#            ADMIN (http://localhost:30081), WAKE_PATH (/healthz)
#
# Passos:
#   1. põe a annotation gateway/replicas=N no Deployment
#   2. escala o app para 0 (como o desligamento por ociosidade) e espera os pods sumirem
#   3. manda 1 requisição pelo gateway e mede o tempo de acordar
#   4. espera as N réplicas ficarem prontas
#   5. manda a carga em paralelo e conta os códigos HTTP
#   6. conta, pelo log de acesso de cada pod, quantas requisições cada um atendeu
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
fail() { printf '\033[31mFALHOU: %s\033[0m\n' "$*" >&2; exit 1; }
selector() { k get deploy "${APP}" -o go-template='{{range $k,$v := .spec.selector.matchLabels}}{{$k}}={{$v}},{{end}}' | sed 's/,$//'; }

command -v curl >/dev/null || fail "curl não encontrado"
k get deploy "${APP}" >/dev/null || fail "Deployment ${NS}/${APP} não existe"
SEL="$(selector)"

step "1. gateway/replicas=${REPLICAS} em ${NS}/${APP}"
k annotate deploy "${APP}" "gateway/replicas=${REPLICAS}" --overwrite

step "2. Desligando ${APP} (escala para 0)"
k scale deploy "${APP}" --replicas=0
k wait --for=delete pod -l "${SEL}" --timeout=90s 2>/dev/null || true
# O gateway lê o Deployment pelo watch: dá um instante para o cache ver as 0 réplicas.
sleep 2
echo "pods: $(k get pods -l "${SEL}" --no-headers 2>/dev/null | wc -l)"

step "3. Acordando pelo gateway (Host: ${HOST})"
START="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
read -r CODE SECS < <(curl -s -o /dev/null -m 90 -H "Host: ${HOST}" -w '%{http_code} %{time_total}\n' "${GATEWAY}${WAKE_PATH}")
echo "primeira resposta: HTTP ${CODE} em ${SECS}s"
[[ "${CODE}" == 200 ]] || fail "a requisição que acorda o app não deu 200"

step "4. Esperando ${REPLICAS} réplicas prontas"
DESIRED="$(k get deploy "${APP}" -o jsonpath='{.spec.replicas}')"
echo "spec.replicas = ${DESIRED}"
[[ "${DESIRED}" == "${REPLICAS}" ]] || fail "o gateway acordou com ${DESIRED} réplicas, esperado ${REPLICAS}"
k rollout status deploy "${APP}" --timeout=120s
k get pods -l "${SEL}" -o wide

step "5. Carga: ${TOTAL} requisições, ${CONC} em paralelo"
T0=$(date +%s.%N)
CODES="$(seq "${TOTAL}" | xargs -P "${CONC}" -I{} \
  curl -s -o /dev/null -m 30 -H "Host: ${HOST}" -w '%{http_code}\n' "${GATEWAY}${WAKE_PATH}" | sort | uniq -c)"
T1=$(date +%s.%N)
echo "${CODES}" | sed 's/^ */  /;s/ \([0-9]*\)$/ × HTTP \1/'
awk -v a="${T0}" -v b="${T1}" -v n="${TOTAL}" 'BEGIN{printf "  %.2fs, %.0f req/s\n", b-a, n/(b-a)}'
OK="$(echo "${CODES}" | awk '$2==200{print $1}')"
[[ "${OK:-0}" == "${TOTAL}" ]] || fail "só ${OK:-0} de ${TOTAL} deram 200"

step "6. Requisições atendidas por pod (log de acesso desde ${START})"
sleep 1
USED=0
for p in $(k get pods -l "${SEL}" -o jsonpath='{.items[*].metadata.name}'); do
  n="$(k logs "${p}" --since-time="${START}" 2>/dev/null | grep -c "\"GET ${WAKE_PATH}" || true)"
  printf '  %-36s %5d\n' "${p}" "${n}"
  (( n > 0 )) && USED=$((USED + 1))
done

step "Painel (${ADMIN}/status)"
curl -s -m 5 "${ADMIN}/status" | grep -E '"(name|state|readyReplicas|desiredReplicas|activeRequests)"' | sed 's/^ */  /' || true

echo
if (( USED >= REPLICAS )); then
  printf '\033[32mOK: %d réplicas e a carga passou por todas elas.\033[0m\n' "${REPLICAS}"
else
  printf '\033[33mATENÇÃO: %d réplicas prontas, mas só %d receberam requisições.\033[0m\n' "${REPLICAS}" "${USED}"
  echo "O gateway reaproveita conexões keep-alive com o Service, e o kube-proxy balanceia por conexão."
  exit 2
fi
