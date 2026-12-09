#!/usr/bin/env bash
# Builds the image, loads it into the cluster of the current kubectl context and deploys the gateway.
# Usage (from any folder): gateway/deploy/deploy.sh [tag]   (default tag: v1)
set -euo pipefail

TAG="${1:-v1}"
IMAGE="dev.local/gateway:${TAG}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"   # folder containing gateway/ and gateway-status/
DEPLOY="${ROOT}/gateway/deploy"

docker build -f "${ROOT}/gateway/Dockerfile" -t "${IMAGE}" "${ROOT}"

# The image is not in a registry: it must be copied into the nodes' runtime.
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
      echo "Don't know how to load the image into context '${CONTEXT}' (expected kind, minikube or local k3s)." >&2
      exit 1
    fi
    ;;
esac

kubectl apply -f "${DEPLOY}/rbac.yaml"
kubectl apply -f "${DEPLOY}/gateway.yaml"
kubectl set image deploy/gateway gateway="${IMAGE}"
# Same tag with a new image does not trigger a rollout by itself.
kubectl rollout restart deploy/gateway
kubectl rollout status deploy/gateway --timeout=120s
kubectl logs deploy/gateway
