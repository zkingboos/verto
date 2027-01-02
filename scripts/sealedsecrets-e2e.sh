#!/usr/bin/env bash
set -euo pipefail

# Runs TestRealControllerAcceptsVertoSealedValues against a throwaway k3s
# cluster with a real Bitnami sealed-secrets controller. Never touches any
# existing kubeconfig or cluster.

NAME="verto-ss-e2e-$$"
TMPDIR="$(mktemp -d)"
KUBECONFIG="$TMPDIR/kubeconfig"
CERT_FILE="$TMPDIR/cert.pem"
K3S_IMAGE="${K3S_IMAGE:-rancher/k3s:v1.32.5-k3s1}"
SS_VERSION="${SS_VERSION:-v0.27.3}"
PORT="${K3S_API_PORT:-16443}"

cleanup() {
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  docker volume rm -f "${NAME}-data" >/dev/null 2>&1 || true
  rm -rf "$TMPDIR"
}
trap cleanup EXIT

echo "Starting throwaway k3s container $NAME ($K3S_IMAGE) on 127.0.0.1:$PORT..."
docker run -d --name "$NAME" --privileged \
  --tmpfs /run --tmpfs /var/run \
  -v "${NAME}-data:/var/lib/rancher/k3s" \
  -p "127.0.0.1:${PORT}:6443" \
  "$K3S_IMAGE" server --snapshotter=native --disable=traefik,servicelb,metrics-server >/dev/null

echo "Waiting for kubeconfig..."
for _ in $(seq 1 180); do
  if docker exec "$NAME" test -s /etc/rancher/k3s/k3s.yaml 2>/dev/null; then
    docker exec "$NAME" cat /etc/rancher/k3s/k3s.yaml | sed "s/127.0.0.1:6443/127.0.0.1:${PORT}/g" > "$KUBECONFIG"
    break
  fi
  sleep 1
done
if [ ! -s "$KUBECONFIG" ]; then
  echo "k3s did not write kubeconfig in time; container logs:" >&2
  docker logs --tail 40 "$NAME" >&2 || true
  exit 1
fi

echo "Waiting for Kubernetes API..."
for _ in $(seq 1 60); do
  if kubectl --kubeconfig "$KUBECONFIG" get nodes >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "Installing Bitnami sealed-secrets controller $SS_VERSION..."
kubectl --kubeconfig "$KUBECONFIG" apply -f \
  "https://github.com/bitnami-labs/sealed-secrets/releases/download/${SS_VERSION}/controller.yaml"

echo "Waiting for sealed-secrets-controller rollout..."
kubectl --kubeconfig "$KUBECONFIG" -n kube-system rollout status deployment/sealed-secrets-controller --timeout=180s

echo "Fetching public sealing certificate via API server proxy..."
for _ in $(seq 1 30); do
  if kubectl --kubeconfig "$KUBECONFIG" get --raw \
    /api/v1/namespaces/kube-system/services/http:sealed-secrets-controller:http/proxy/v1/cert.pem \
    > "$CERT_FILE" 2>/dev/null && grep -q "BEGIN CERTIFICATE" "$CERT_FILE"; then
    break
  fi
  sleep 1
done
grep -q "BEGIN CERTIFICATE" "$CERT_FILE"

echo "Running TestRealControllerAcceptsVertoSealedValues..."
VERTO_E2E_KUBECONFIG="$KUBECONFIG" VERTO_E2E_CERT_FILE="$CERT_FILE" \
  go test -v ./internal/sealedsecrets -run TestRealControllerAcceptsVertoSealedValues
