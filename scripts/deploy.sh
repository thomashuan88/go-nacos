#!/usr/bin/env bash
# Deploys the whole demo stack to minikube (idempotent).
#
# Usage:
#   ./scripts/deploy.sh            # everything: db, image, nacos, monitoring, api
#   ./scripts/deploy.sh db         # only initialise Postgres
#   ./scripts/deploy.sh image      # only build + load the API image
#   ./scripts/deploy.sh nacos      # only deploy Nacos
#   ./scripts/deploy.sh monitoring # only deploy kube-prometheus-stack
#   ./scripts/deploy.sh api        # only deploy the Go API
#   ./scripts/deploy.sh urls       # print access URLs
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

APP_IMAGE="${APP_IMAGE:-user-api:1.0.0}"
APP_VERSION="${APP_VERSION:-1.0.0}"
PG_CONTAINER="${PG_CONTAINER:-postgres}"

# Local secrets live in the gitignored .env file (see .env.example).
if [ -f "$ROOT_DIR/.env" ]; then
  set -a
  # shellcheck disable=SC1091
  . "$ROOT_DIR/.env"
  set +a
fi
DB_PASSWORD="${DB_PASSWORD:-}"

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }

require_db_password() {
  if [ -z "${DB_PASSWORD:-}" ] || [ "$DB_PASSWORD" = "change-me" ]; then
    echo "ERROR: DB_PASSWORD is not set. Copy .env.example to .env and set DB_PASSWORD (it is gitignored)." >&2
    exit 1
  fi
}

db_init() {
  log "Creating userdb database, schema and seed data in Docker Postgres (${PG_CONTAINER})..."
  docker exec -i "$PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 < sql/init.sql
  log "Database ready."
}

build_image() {
  log "Building ${APP_IMAGE}..."
  docker build --build-arg VERSION="$APP_VERSION" -t "$APP_IMAGE" app
  log "Loading ${APP_IMAGE} into all minikube nodes..."
  minikube image load "$APP_IMAGE" --overwrite
}

wait_for_nacos() {
  log "Waiting for Nacos to be ready..."
  kubectl -n nacos rollout status statefulset/nacos --timeout=300s
}

deploy_nacos() {
  log "Deploying Nacos (official chart, standalone + embedded storage)..."
  helm upgrade --install nacos charts/nacos -n nacos --create-namespace \
    -f deploy/values/nacos.yaml
  wait_for_nacos
}

wait_for_monitoring() {
  log "Waiting for monitoring stack to be ready..."
  kubectl -n monitoring rollout status deploy/monitoring-kube-prometheus-operator --timeout=300s
  kubectl -n monitoring rollout status deploy/monitoring-grafana --timeout=300s
  kubectl -n monitoring rollout status statefulset/prometheus-monitoring-kube-prometheus-prometheus --timeout=300s
}

deploy_monitoring() {
  log "Deploying kube-prometheus-stack (Prometheus + Grafana + exporters)..."
  helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update >/dev/null
  helm repo update >/dev/null
  helm upgrade --install monitoring prometheus-community/kube-prometheus-stack \
    -n monitoring --create-namespace -f deploy/values/monitoring.yaml --timeout 12m
  wait_for_monitoring
}

deploy_api() {
  require_db_password
  local image_repo="${APP_IMAGE%:*}"
  local image_tag="${APP_IMAGE##*:}"
  log "Deploying user-api ${image_repo}:${image_tag} (Helm chart + Nacos config publish hook Job)..."
  helm upgrade --install user-api charts/user-api -n user-api --create-namespace \
    -f deploy/values/user-api.yaml \
    --set-string "config.database.password=${DB_PASSWORD}" \
    --set "image.repository=${image_repo}" \
    --set "image.tag=${image_tag}" \
    --timeout 5m
  kubectl -n user-api rollout status deploy/user-api --timeout=300s
  wait_for_api_convergence
}

# After a rolling update the Deployment is complete before the old pods have
# finished terminating, and kube-proxy needs a moment to drop their NodePort
# endpoints. Waiting here avoids transient connection timeouts in smoke tests.
wait_for_api_convergence() {
  local desired pods ready terminating
  desired="$(kubectl -n user-api get deploy user-api -o jsonpath='{.spec.replicas}')"
  log "Waiting for ${desired} ready user-api pod(s) and old pods to terminate..."
  for _ in $(seq 1 120); do
    pods="$(kubectl -n user-api get pods -l app.kubernetes.io/name=user-api \
      --field-selector=status.phase=Running --no-headers 2>/dev/null || true)"
    ready="$(printf '%s\n' "$pods" | awk '
      $3 == "Running" && $2 ~ /^[0-9]+\/[0-9]+$/ { split($2, a, "/"); if (a[1] == a[2]) c++ }
      END { print c + 0 }')"
    terminating="$(printf '%s\n' "$pods" | grep -c 'Terminating' || true)"
    if [ "$ready" -ge "${desired:-1}" ] && [ "$terminating" -eq 0 ]; then
      break
    fi
    sleep 1
  done
  if [ "$ready" -lt "${desired:-1}" ] || [ "$terminating" -ne 0 ]; then
    log "WARNING: user-api pods did not fully converge (ready=${ready}, terminating=${terminating}, desired=${desired})"
  fi
  # Let kube-proxy/NodePort iptables catch up with the removed pod endpoints.
  sleep 3
}

print_urls() {
  local ip
  ip="$(minikube ip)"
  cat <<URLS

Access URLs (minikube node IP: ${ip})
  Nacos console : http://${ip}:30000/nacos/
  User API      : http://${ip}:30080/          (try /api/v1/users and /metrics)
  Prometheus    : http://${ip}:30090/
  Grafana       : http://${ip}:30300/          (admin / admin123)
                  Dashboard: "User API — Go / Nacos / PostgreSQL"

Read the Nacos config published by the Helm hook:
  curl "http://${ip}:30000/nacos/v1/cs/configs?dataId=user-api.yaml&group=DEFAULT_GROUP"

URLS
}

case "${1:-all}" in
  all)
    require_db_password
    db_init
    build_image
    deploy_nacos
    deploy_monitoring
    deploy_api
    print_urls
    ;;
  db)         db_init ;;
  image)      build_image ;;
  nacos)      deploy_nacos ;;
  monitoring) deploy_monitoring ;;
  api)        deploy_api ;;
  urls)       print_urls ;;
  *)
    echo "Unknown target: $1" >&2
    echo "Usage: $0 [all|db|image|nacos|monitoring|api|urls]" >&2
    exit 1
    ;;
esac
