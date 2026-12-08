#!/usr/bin/env bash
# Build da imagem, carga no cluster do contexto atual do kubectl e deploy do gateway.
# Uso (de qualquer pasta): gateway/deploy/deploy.sh [tag]   (tag padrão: v1)
set -euo pipefail

TAG="${1:-v1}"
IMAGE="dev.local/gateway:${TAG}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"   # pasta com gateway/ e gateway-status/
DEPLOY="${ROOT}/gateway/deploy"

docker build -f "${ROOT}/gateway/Dockerfile" -t "${IMAGE}" "${ROOT}"

# A imagem não está em registry: precisa ser copiada para o runtime dos nós.
CONTEXT="$(kubectl config current-context)"
case "${CONTEXT}" in
  kind-*)
    kind load docker-image "${IMAGE}" --name "${CONTEXT#kind-}"
    ;;
  minikube)
    minikube image load "${IMAGE}"
    ;;
  *)
    if command -v k3s >/dev/null 2>&1; then
      docker save "${IMAGE}" | sudo k3s ctr images import -
    else
      echo "Não sei carregar a imagem no contexto '${CONTEXT}' (esperado kind, minikube ou k3s local)." >&2
      exit 1
    fi
    ;;
esac

kubectl apply -f "${DEPLOY}/rbac.yaml"
kubectl apply -f "${DEPLOY}/gateway.yaml"
kubectl set image deploy/gateway gateway="${IMAGE}"
# Mesma tag com imagem nova não dispara rollout sozinha.
kubectl rollout restart deploy/gateway
kubectl rollout status deploy/gateway --timeout=120s
kubectl logs deploy/gateway
