#!/usr/bin/env bash
# Shuts down all services deployed by this project (Helm releases + namespaces)
# while KEEPING the minikube cluster and the Docker PostgreSQL container running.
#
# Removed:  user-api, monitoring (kube-prometheus-stack), nacos releases/namespaces
# Kept:     minikube nodes + kube-system, Docker `postgres` + `userdb` data,
#           monitoring CRDs, cached user-api:1.0.0 image, local repo/.env
#
# Usage: ./scripts/shutdown.sh   (or: make shutdown)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

RELEASES=("user-api:user-api" "monitoring:monitoring" "nacos:nacos")
NAMESPACES=("user-api" "monitoring" "nacos")

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }

if ! kubectl cluster-info >/dev/null 2>&1; then
  echo "ERROR: Kubernetes API is not reachable. Is minikube running? Check: minikube status (start with: minikube start)" >&2
  exit 1
fi

log "Uninstalling Helm releases (reverse order)..."
for pair in "${RELEASES[@]}"; do
  rel="${pair%%:*}"
  ns="${pair##*:}"
  if helm list -n "$ns" -q 2>/dev/null | grep -qx "$rel"; then
    helm uninstall "$rel" -n "$ns" || true
  else
    echo "    release ${rel} not found in namespace ${ns} (already removed, skipping)"
  fi
done

log "Deleting namespaces (removes leftover hook resources: Job, Secret, ConfigMap)..."
for ns in "${NAMESPACES[@]}"; do
  kubectl delete namespace "$ns" --ignore-not-found --wait=false >/dev/null 2>&1 || true
done

wait_namespaces_gone() {
  local tries="$1" ns left
  for _ in $(seq 1 "$tries"); do
    left=0
    for ns in "${NAMESPACES[@]}"; do
      if kubectl get namespace "$ns" >/dev/null 2>&1; then left=1; fi
    done
    [ "$left" = "0" ] && return 0
    sleep 2
  done
  return 1
}

# The Prometheus CR carries a monitoring.coreos.com/status-cleanup finalizer that
# is normally removed by the operator. Since the operator is uninstalled first,
# clear it (and any similar operator finalizers) if the namespace hangs.
if ! wait_namespaces_gone 25; then
  log "Namespaces still terminating; clearing operator finalizers on remaining CRs..."
  for ns in "${NAMESPACES[@]}"; do
    kubectl get namespace "$ns" >/dev/null 2>&1 || continue
    for res in prometheuses.monitoring.coreos.com alertmanagers.monitoring.coreos.com thanosrulers.monitoring.coreos.com; do
      while IFS= read -r cr; do
        [ -z "$cr" ] && continue
        echo "    clearing finalizers on ${ns}/${cr}"
        kubectl -n "$ns" patch "$cr" --type merge -p '{"metadata":{"finalizers":[]}}' >/dev/null 2>&1 || true
      done < <(kubectl get "$res" -n "$ns" -o name 2>/dev/null || true)
    done
  done
  if ! wait_namespaces_gone 60; then
    echo "WARNING: some namespaces are still terminating:"
    kubectl get ns "${NAMESPACES[@]}" 2>/dev/null || true
  fi
fi

log "Verifying what is still running (minikube + PostgreSQL must stay up)..."
echo "-- namespaces --"
kubectl get ns
echo "-- nodes --"
kubectl get nodes
echo "-- non-kube-system pods (expected: none) --"
kubectl get pods -A --no-headers 2>/dev/null | grep -v '^kube-system ' || echo "none"
echo "-- NodePort services (expected: none) --"
kubectl get svc -A 2>/dev/null | grep NodePort || echo "none"
echo "-- helm releases (expected: none) --"
helm list -A 2>/dev/null || true
echo "-- postgres --"
if docker ps --format '{{.Names}}\t{{.Status}}\t{{.Ports}}' | grep -q '^postgres\b'; then
  docker ps --format '{{.Names}}\t{{.Status}}\t{{.Ports}}' | grep '^postgres\b'
  docker exec postgres psql -U postgres -d userdb -tAc 'select count(*) from users;' 2>/dev/null \
    | sed 's/^/    userdb users: /' || true
else
  echo "    postgres container is not running (start it with: docker start postgres)"
fi

log "Done. Services are stopped; minikube and PostgreSQL were left running."
echo "    Restart everything with: make deploy && make smoke"
