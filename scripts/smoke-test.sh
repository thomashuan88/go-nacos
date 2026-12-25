#!/usr/bin/env bash
# End-to-end smoke test: API CRUD + Nacos config + Nacos discovery + Prometheus + Grafana.
set -euo pipefail

IP="${MINIKUBE_IP:-$(minikube ip)}"
API="http://${IP}:30080"
NACOS="http://${IP}:30000"
PROM="http://${IP}:30090"
GRAFANA="http://${IP}:30300"

pass() { printf '  \033[32mPASS\033[0m %s\n' "$*"; }
fail() { printf '  \033[31mFAIL\033[0m %s\n' "$*" >&2; exit 1; }

echo "== API health =="
# After a rolling update, give kube-proxy/NodePort a moment to converge on the new pods.
ready=0
for _ in $(seq 1 30); do
  if curl -fsS -m 5 "${API}/healthz" >/dev/null 2>&1 \
      && curl -fsS -m 5 "${API}/readyz" 2>/dev/null | grep -q '"ready"'; then
    ready=1
    break
  fi
  sleep 2
done
[ "$ready" = "1" ] && pass "GET /healthz" || fail "healthz"
pass "GET /readyz (database reachable)"

echo "== API CRUD =="
curl -fsS -m 5 "${API}/api/v1/users" | python3 -c 'import sys,json; d=json.load(sys.stdin); assert d["total"] >= 5 and any(u["username"]=="alice" for u in d["items"]); print("  PASS GET /api/v1/users ->", d["total"], "users")'

SUFFIX="$(date +%s)"
USERNAME="smoke_${SUFFIX}"
EMAIL="${USERNAME}@example.com"
CREATED="$(curl -fsS -m 5 -X POST "${API}/api/v1/users" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${USERNAME}\",\"email\":\"${EMAIL}\",\"full_name\":\"Smoke Test\",\"role\":\"user\"}")"
ID="$(printf '%s' "$CREATED" | python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])')"
pass "POST /api/v1/users -> id=${ID}"

curl -fsS -m 5 "${API}/api/v1/users/${ID}" | grep -q "${USERNAME}" && pass "GET /api/v1/users/${ID}" || fail "get user"
curl -fsS -m 5 -X PUT "${API}/api/v1/users/${ID}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${USERNAME}\",\"email\":\"${EMAIL}\",\"full_name\":\"Smoke Test Updated\",\"role\":\"editor\"}" \
  | grep -q 'Smoke Test Updated' && pass "PUT /api/v1/users/${ID}" || fail "update user"
CODE="$(curl -s -m 5 -o /dev/null -w '%{http_code}' -X DELETE "${API}/api/v1/users/${ID}")"
[ "$CODE" = "204" ] && pass "DELETE /api/v1/users/${ID}" || fail "delete user (HTTP ${CODE})"

echo "== Metrics =="
curl -fsS -m 5 "${API}/metrics" | grep -q '^user_api_http_requests_total{' && pass "GET /metrics exposes user_api_* metrics" || fail "metrics"

echo "== Nacos config =="
curl -fsS -m 5 "${NACOS}/nacos/v1/cs/configs?dataId=user-api.yaml&group=DEFAULT_GROUP" \
  | grep -q 'name: userdb' && pass "config user-api.yaml present in Nacos" || fail "nacos config"

echo "== Nacos service discovery =="
curl -fsS -m 5 "${NACOS}/nacos/v1/ns/instance/list?serviceName=user-api&groupName=DEFAULT_GROUP" \
  | python3 -c 'import sys,json; d=json.load(sys.stdin); hosts=d.get("hosts") or []; assert len(hosts) >= 1, "no user-api instances registered"; print("  PASS user-api instances registered in Nacos:", len(hosts))'

echo "== Prometheus =="
# On a fresh install kubelet can take ~2 minutes to propagate the updated
# Prometheus config secret after the ServiceMonitor is created.
ok=0
for _ in $(seq 1 50); do
  if curl -fsS -m 5 "${PROM}/api/v1/query?query=up%7Bjob%3D%22user-api%22%7D" \
      | python3 -c 'import sys,json; d=json.load(sys.stdin); r=d["data"]["result"]; assert r and all(x["value"][1]=="1" for x in r)'; then
    ok=1; break
  fi
  sleep 3
done
[ "$ok" = "1" ] && pass "Prometheus scrapes user-api targets (up == 1)" || fail "prometheus user-api targets"

echo "== Grafana dashboard =="
ok=0
for _ in $(seq 1 30); do
  if curl -fsS -m 5 -u admin:admin123 "${GRAFANA}/api/search?query=User%20API" \
      | python3 -c 'import sys,json; d=json.load(sys.stdin); assert any(x["uid"]=="user-api-demo" for x in d), "dashboard not loaded yet"'; then
    ok=1; break
  fi
  sleep 3
done
[ "$ok" = "1" ] && pass "Grafana dashboard user-api-demo loaded" || fail "grafana dashboard"

echo "All smoke tests passed."
