#!/usr/bin/env bash
# End-to-end test: deploy the operator to a throwaway kind cluster, apply the
# sample PreviewEnvironment and fetch the app through its preview URL.
#
# Needs docker, kind, kubectl and helm, and port 80 free on this machine.
# Set KEEP_CLUSTER=1 to leave the cluster running afterwards.
set -euo pipefail

cd "$(dirname "$0")/../.."

CLUSTER=${CLUSTER:-preview-e2e}
# The image config/manager/manager.yaml deploys.
IMG=preview-env-operator:dev
TRAEFIK_CHART_VERSION=43.2.0
OPERATOR_NAMESPACE=preview-env-operator-system

# Use a private kubeconfig so the script never touches, or switches, the
# contexts you already have.
KUBECONFIG=$(mktemp)
export KUBECONFIG

step() { printf '\n==> %s\n' "$*"; }

cleanup() {
  status=$?
  if [[ $status -ne 0 ]]; then
    step "Failed; collecting diagnostics"
    kubectl get pods,previewenvironments --all-namespaces || true
    kubectl -n "$OPERATOR_NAMESPACE" logs deployment/preview-env-operator-controller-manager --tail=100 || true
  fi
  if [[ -z ${KEEP_CLUSTER:-} ]]; then
    kind delete cluster --name "$CLUSTER"
  else
    echo "Cluster kept. Point kubectl at it with: kind export kubeconfig --name $CLUSTER"
  fi
  rm -f "$KUBECONFIG"
}

step "Creating kind cluster $CLUSTER"
kind create cluster --name "$CLUSTER" --config hack/e2e/kind.yaml --wait 120s
trap cleanup EXIT

step "Installing the ingress controller"
helm install traefik traefik --repo https://traefik.github.io/charts \
  --version "$TRAEFIK_CHART_VERSION" --namespace traefik --create-namespace \
  --set ports.web.hostPort=80 --set service.spec.type=ClusterIP \
  --wait --timeout 3m

step "Building and deploying the operator"
docker build -t "$IMG" .
kind load docker-image "$IMG" --name "$CLUSTER"
kubectl apply -k config/default
kubectl -n "$OPERATOR_NAMESPACE" rollout status deployment/preview-env-operator-controller-manager --timeout=120s

step "Sharing a secret"
kubectl create namespace preview-secrets
kubectl -n preview-secrets create secret generic shared-api-key --from-literal=key=e2e
kubectl -n preview-secrets annotate secret shared-api-key preview.jatin4114.github.io/sync=true

step "Creating a preview environment"
kubectl apply -k config/samples
kubectl wait previewenvironment/pr-42 --for=condition=Ready --timeout=180s
namespace=$(kubectl get previewenvironment pr-42 -o jsonpath='{.status.namespace}')
url=$(kubectl get previewenvironment pr-42 -o jsonpath='{.status.url}')

step "Checking the shared secret reached $namespace"
kubectl -n "$namespace" wait secret/shared-api-key --for=create --timeout=60s

step "Fetching $url"
# Resolve the preview host to the kind node directly, so the test does not
# depend on public DNS.
body=$(curl --fail --silent --show-error --retry 30 --retry-delay 2 --retry-all-errors \
  --resolve "${url#http://}:80:127.0.0.1" "$url")
echo "$body"
grep -q '^Server name: app-' <<<"$body"

step "Checking the operator's metrics"
pod=$(kubectl -n "$OPERATOR_NAMESPACE" get pods -l app.kubernetes.io/name=preview-env-operator -o jsonpath='{.items[0].metadata.name}')
kubectl get --raw "/api/v1/namespaces/$OPERATOR_NAMESPACE/pods/$pod:8080/proxy/metrics" |
  grep '^preview_environments{phase="Ready"} 1$'

step "Deleting the preview environment"
kubectl delete previewenvironment pr-42 --timeout=180s
kubectl wait "namespace/$namespace" --for=delete --timeout=60s

step "End-to-end test passed"
