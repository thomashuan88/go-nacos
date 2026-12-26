# Implementation Record — Go Nacos User API on Minikube

This document records the complete, verified approach used to build and deploy this project
during the working session: the decisions that worked, the exact order of operations, the
verification steps, and every pitfall encountered with its fix. If you need to rebuild the
project from scratch or change it later, follow this file.

Everything below was actually executed and verified on this machine unless marked as an
optional/production note.

---

## 1. Final state

| Item | Value |
|---|---|
| Cluster | minikube, 2 nodes (`minikube`, `minikube-m02`), Kubernetes v1.37.0, containerd runtime, host IP `192.168.49.2` |
| Nacos | release `nacos` in ns `nacos`, chart `nacos-1.3.0` (vendored official nacos-k8s chart), image **`nacos/nacos-server:v2.5.5`**, standalone + embedded storage, NodePort **30000** |
| Go API | release `user-api` in ns `user-api`, chart `user-api-1.0.0`, image `user-api:1.0.0` (loaded into both minikube nodes), 2 replicas, NodePort **30080** |
| PostgreSQL | Docker container `postgres` on the host (`0.0.0.0:5432`), user `postgres` / password from gitignored `.env` (`DB_PASSWORD`), database `userdb`, table `users` with 5 seed rows |
| Monitoring | release `monitoring` in ns `monitoring`, `kube-prometheus-stack-96.9.5` (Prometheus Operator v0.96.0, Prometheus 3.17, Grafana 13.4.1-distroless), Prometheus NodePort **30090**, Grafana NodePort **30300** (`admin` / `admin123`) |
| Tooling | Helm v4.1.1, kubectl, Docker, Go 1.27.5 (`/usr/lib/golang/bin/go`), python3 |
| App deps | `pgx/v5 v5.14.0`, `nacos-sdk-go/v2 v2.3.6`, `prometheus/client_golang v1.25.0`, `yaml.v3 v3.0.1`; `go.mod` directive `go 1.26.0` |

Architecture:

```
host (Docker)                              minikube
┌──────────────────────────┐               ┌──────────────────────────────────────────────┐
│ postgres:latest          │               │ ns nacos                                      │
│ 0.0.0.0:5432 -> 5432     │◄── 5432 ──────│  nacos-cs: 8848/9848/9849 (NodePort 30000)    │
│ db: userdb               │ host.minikube │    ▲ config user-api.yaml + naming register   │
└──────────────────────────┘ .internal     │    │                                          │
                                           │ ns user-api                                   │
                                           │  Deployment user-api x2 :8080 (NodePort 30080)│
                                           │    /metrics                                   │
                                           │    │                                          │
                                           │ ns monitoring                                 │
                                           │  Prometheus :9090 (NodePort 30090) ◄──────────┘
                                           │  Grafana    :80   (NodePort 30300)
                                           └──────────────────────────────────────────────┘
```

---

## 2. Golden path (exact order)

Prerequisites: minikube running, `helm`, `kubectl`, `docker`, the `postgres` container running,
and internet access for image pulls.

```bash
cd /home/thomas/projects/golang/go-nacos

# 0. Secrets: track only placeholders; real credentials live in gitignored .env
cp .env.example .env          # then set DB_PASSWORD=<postgres password>
# scripts/deploy.sh loads .env automatically and passes to Helm:
#   --set-string config.database.password="$DB_PASSWORD"

# 1. Database: create userdb, users table, 5 seed rows (idempotent)
./scripts/deploy.sh db
# or: docker exec -i postgres psql -U postgres -v ON_ERROR_STOP=1 < sql/init.sql

# 2. Build the API image and load it into BOTH minikube nodes
./scripts/deploy.sh image
# docker build --build-arg VERSION=1.0.0 -t user-api:1.0.0 app
# minikube image load user-api:1.0.0 --overwrite

# 3. Deploy Nacos from the vendored official Helm chart (values: v2.5.5 override)
./scripts/deploy.sh nacos
# helm upgrade --install nacos charts/nacos -n nacos --create-namespace \
#   -f deploy/values/nacos.yaml

# 4. Deploy Prometheus + Grafana + exporters (CRDs are installed here)
./scripts/deploy.sh monitoring
# helm repo add prometheus-community https://prometheus-community.github.io/helm-charts --force-update
# helm upgrade --install monitoring prometheus-community/kube-prometheus-stack \
#   -n monitoring --create-namespace -f deploy/values/monitoring.yaml --timeout 12m

# 5. Deploy the API: the pre-install hook Job publishes config to Nacos, then pods start
./scripts/deploy.sh api
# helm upgrade --install user-api charts/user-api -n user-api --create-namespace \
#   -f deploy/values/user-api.yaml \
#   --set-string config.database.password="$DB_PASSWORD" --timeout 5m

# 6. Verify end to end
./scripts/smoke-test.sh        # API CRUD, metrics, Nacos config/discovery, Prometheus, Grafana
./scripts/traffic.sh 30        # optional demo load so dashboards have data

# Or simply: make deploy && make smoke
```

Order matters: monitoring must be installed **before** user-api so the `ServiceMonitor` and
`PrometheusRule` CRDs exist; Nacos must be reachable before the user-api hook Job publishes
config (the Job itself also waits up to 3 minutes for Nacos readiness).

---

## 3. Verified design decisions (the "right ways")

### 3.1 Nacos deployment

- **Use the official nacos-k8s Helm chart, vendored locally** at `charts/nacos/`, because the
  old `https://nacos-group.github.io/nacos-k8s/` Helm repo URL returns 404. Clone
  `https://github.com/nacos-group/nacos-k8s` and copy its `helm/` directory into `charts/nacos/`.
- **Pin the image to Nacos `v2.5.5`**, not the chart default `v3.3.0`:
  - Nacos 3.3 enables Client API authentication by default and uses the `/v3/auth/user/login`
    endpoint; the Go SDK `nacos-sdk-go/v2 v2.3.6` still logs in via `/v1/auth/users/login`.
  - Nacos 3.x also requires initializing the admin password via the console before the API works.
  - Nacos 2.x keeps client auth off by default and is protocol-compatible with SDK v2.
  - The chart's `nacos.isV3` helper detects `v2.*` tags automatically; the console remains at
    `/nacos` on port 8848 (no separate 8080 console port).
- **Standalone + embedded storage** (`global.mode: standalone`, `nacos.storage.type: embedded`,
  `persistence.enabled: false`) is the correct lightweight choice for a local demo. No MySQL
  is needed.
- **JVM limits**: set `JVM_XMS=512m`, `JVM_XMX=1024m`, `JVM_XMN=256m` via `nacos.extraEnv`, with
  container requests `250m/768Mi` and limits `1 CPU / 1536Mi` (observed usage ~43% of limit).
- **Explicitly set `NACOS_AUTH_ENABLE=false`** in `nacos.extraEnv` for the local demo, with a
  comment that production must enable auth + token/identity.
- **NodePort 30000** for HTTP/console. Inside the cluster the chart's `nacos-cs` Service exposes
  8848 (HTTP) **and 9848/9849 (client/raft gRPC)** — required by the Nacos 2.x client SDK.

### 3.2 PostgreSQL on Docker + connectivity from pods

- Database is created before deployment by `sql/init.sql` (`CREATE DATABASE userdb` via `\gexec`,
  `\connect userdb`, table with unique `username`/`email`, `created_at`/`updated_at`, 5 seed rows
  with `ON CONFLICT DO NOTHING`).
- Pods reach the Dockerised Postgres through **`host.minikube.internal:5432`**. Verified from a
  pod with `busybox:1.36`: DNS resolves `host.minikube.internal` → `192.168.49.1` and TCP 5432 is
  open. This works because the Postgres container publishes `0.0.0.0:5432` on the host.
- The host alias only exists inside minikube, so local runs of the API use `127.0.0.1:5432`
  (tested with a temporary `user-api-local.yaml` dataId in Nacos).
- **Secrets handling**: tracked files only ever contain the placeholders `change-me` /
  `__DB_PASSWORD__`. The real PostgreSQL password is stored in the gitignored `.env`
  (`DB_PASSWORD`, see `.env.example`); `scripts/deploy.sh` loads `.env` and passes it to Helm with
  `--set-string config.database.password="$DB_PASSWORD"`, which populates the Secret
  `user-api-db`. The hook Job substitutes `__DB_PASSWORD__` with `sed` at runtime.
  `git grep` must never find the real password. (For special characters in passwords, extend the
  substitution; keep the real value only in `.env`.)

### 3.3 Go API

- **Bootstrap vs runtime config split**:
  - Environment variables (from the Helm Deployment): `NACOS_SERVER`, `NACOS_NAMESPACE`,
    `NACOS_GROUP`, `NACOS_DATA_ID`, `NACOS_SERVICE_NAME`, `NACOS_SERVICE_GROUP`,
    `NACOS_CLUSTER_NAME`, `POD_IP` (downward API), `APP_PORT` (fallback only), `LOG_LEVEL`.
  - Everything else (HTTP port, DB host/credentials, feature flags) comes from Nacos
    `dataId=user-api.yaml`, `group=DEFAULT_GROUP`.
- **Config hot reload**: `ListenConfig` callback parses the new YAML and swaps an
  `atomic.Pointer[Config]` (`config.Manager`). `features.read_only` is enforced by the write
  handlers (POST/PUT/DELETE return `503`); `server`/`database` changes are logged as
  "restart required". Verified in-cluster: toggling `read_only` in Nacos immediately made both
  pods reject writes, then recover on revert.
- **Service discovery**: naming client registers the pod's IP (`POD_IP`) and port as an ephemeral
  `user-api` instance in `DEFAULT_GROUP`, with up to 5 retries; graceful shutdown deregisters it
  after the HTTP server drains. Registration failure is logged but does not crash the pod.
- **Resilience**: config fetch retries 10 × 2s, DB connect retries 15 × 2s, DB ping in `/readyz`,
  `/healthz` for liveness, DB-backed startup retries for the config hook Job.
- **HTTP layer**: Go 1.22+ method/path patterns on `http.ServeMux`; metrics middleware uses
  `r.Pattern` as the route label (low cardinality: e.g. `GET /api/v1/users/{id}`). Input
  validation: username regex `^[a-z0-9_.-]{3,64}$`, `mail.ParseAddress` requiring the bare
  address, `full_name` required ≤128 chars, role ∈ {user, editor, admin}. Duplicate unique
  violations (`23505`) map to `409` with the specific field (`username`/`email`) via
  `ConflictError`.
- **Metrics** (`/metrics`, prometheus client default registry):
  - `user_api_http_requests_total{method,route,status}`
  - `user_api_http_request_duration_seconds` histogram (default buckets)
  - `user_api_http_requests_in_flight`
  - `user_api_users_total` (per-pod gauge refreshed every 15s from `count(*)`)
  - `user_api_db_pool_{acquired,idle,total,max}_connections` via `GaugeFunc` reading `pool.Stat()`
  - `user_api_info{version}`
  - Standard `go_*` / `process_*` collectors.
- **Image**: multi-stage build with `golang:1.26-alpine` (go.mod requires go ≥ 1.26.0) and
  `alpine:3.20` runtime, non-root user `10001`, `CGO_ENABLED=0`, version injected with
  `-ldflags "-X user-api/internal/version.Version=..."`. Nacos SDK writes logs/cache under
  `/tmp/nacos`; therefore the Deployment uses `readOnlyRootFilesystem: true` with an `emptyDir`
  mounted at `/tmp`, and securityContext drops all capabilities.
- **Multi-node image loading**: `minikube image load user-api:1.0.0 --overwrite` loaded the image
  into **both** nodes (verified with `minikube ssh -n <node> -- sudo crictl images | grep user-api`).
  The chart uses `imagePullPolicy: IfNotPresent`.
- **Two replicas spread across nodes** using preferred `podAntiAffinity` on
  `kubernetes.io/hostname`; observed one pod on each node.

### 3.4 user-api Helm chart — hook ordering and config publishing

This was the trickiest part; the working design is:

1. `templates/secret.yaml` (DB password) and `templates/nacos-config-configmap.yaml` (config
   template with `__DB_PASSWORD__`) carry:
   ```yaml
   "helm.sh/hook": pre-install,pre-upgrade
   "helm.sh/hook-weight": "-10"
   "helm.sh/hook-delete-policy": before-hook-creation
   ```
2. `templates/nacos-config-job.yaml` carries the same hook with weight `"-5"`:
   - waits for `http://<nacos>/nacos/v1/console/health/readiness` (60 × 3s),
   - optionally logs in (`POST /nacos/v1/auth/users/login`) when `nacos.username` is set,
   - substitutes `__DB_PASSWORD__` from the Secret into `/tmp/user-api.yaml`,
   - POSTs to `/nacos/v1/cs/configs` with `dataId`, `group`, `type=yaml`, `content@file`
     (plus `tenant` when a namespace is configured).
3. The Deployment has `checksum/config: sha256sum(ConfigMap template)` so changing the `config:`
   values triggers a rollout, and uses only env vars (no ConfigMap mount).
4. Dashboard ConfigMap, ServiceMonitor, PrometheusRule and the Deployment/Service are regular
   resources.

Why hooks: Helm executes pre-install hooks **before** regular manifests, so a pre-install Job
cannot mount a regular-resource Secret/ConfigMap. Making the Secret and ConfigMap pre-install
hooks at an earlier weight guarantees they exist when the Job runs. Verified with
`helm upgrade` (revision 2): hook Job completed in ~3s and pods were untouched when config was
unchanged.

### 3.5 Monitoring stack (kube-prometheus-stack)

Values that make it work correctly on minikube (`deploy/values/monitoring.yaml`):

- `prometheus.prometheusSpec.serviceMonitorSelectorNilUsesHelmValues: false`,
  `ruleSelectorNilUsesHelmValues: false`, `podMonitorSelectorNilUsesHelmValues: false`,
  `probeSelectorNilUsesHelmValues: false`, plus
  `serviceMonitorNamespaceSelector: {}`, `podMonitorNamespaceSelector: {}`,
  `ruleNamespaceSelector: {}` → Prometheus selects ServiceMonitors/PrometheusRules in **all**
  namespaces. Without the namespace selectors, only objects in `monitoring` would be selected.
- Disable unreachable minikube control-plane targets: `kubeEtcd.enabled: false`,
  `kubeControllerManager.enabled: false`, `kubeScheduler.enabled: false`,
  `kubeProxy.enabled: false`; keep kubelet, apiserver, CoreDNS, node-exporter, kube-state-metrics.
- `alertmanager.enabled: false` to save resources (rules still load and evaluate).
- `prometheusOperator.admissionWebhooks.enabled: false` **requires**
  `prometheusOperator.tls.enabled: false`, otherwise Helm template rendering fails with
  *"prometheusOperator.tls.enabled is true, but neither the certgen job ... nor cert-manager ..."*.
- Grafana: `adminPassword: admin123` works (Grafana subchart supports top-level
  `adminPassword`), `sidecar.dashboards.searchNamespace: ALL` (sidecar picks up ConfigMaps
  labelled `grafana_dashboard=1` in **any** namespace), datasource uid is `prometheus` by
  default. **Memory: request 256Mi, limit 1Gi** — see pitfall 4.5.
- Prometheus: retention 6h, scrape/evaluation interval 15s, no persistence (emptyDir),
  `service.type: NodePort` port 9090 / nodePort 30090.
- Grafana service: NodePort 80 / nodePort 30300.
- Grafana dashboard: ConfigMap `user-api-grafana-dashboard` in ns `user-api` with
  `grafana_dashboard: "1"`, JSON in `charts/user-api/files/user-api-dashboard.json`
  (uid `user-api-demo`, 13 panels, datasource variable query `prometheus`).
- ServiceMonitor: `jobLabel: app.kubernetes.io/name` (Service label is `user-api`) → scraped
  series carry `job="user-api"`. Verified with `up{job="user-api"}` returning 2 series.
- PrometheusRule: `UserApiDown`, `UserApiHighErrorRate`, `UserApiHighLatencyP95`, labelled
  `release: monitoring` (also matches the Helm release label convention).
- Dashboard queries use `max(user_api_users_total)` — **not** `sum(...)` — because every replica
  reports the same DB row count (sum would double it: 5 users × 2 pods = 10).
- Database pool metrics and `go_*` metrics are per pod → keep the `pod` label in legends.

### 3.6 Toolchain specifics on this machine

- `/usr/local/go/bin/go` is 1.27.0 but its `GOROOT` (`/usr/lib/golang`) contains 1.27.5, so builds
  fail with `compile: version "go1.27.5" does not match go tool version "go1.27.0"`.
- **Use `/usr/lib/golang/bin/go`** (or `export PATH=/usr/lib/golang/bin:$PATH`). Example:
  `make test-go GO=/usr/lib/golang/bin/go`. Docker builds are unaffected (image has matching Go).
- The Nacos 2.x SDK needs HTTP 8848 **and gRPC 9848** on the same host. For local debugging use
  `kubectl -n nacos port-forward svc/nacos-cs 8848:8848 9848:9848` and
  `NACOS_SERVER=127.0.0.1:8848`; NodePort 30000 alone is fine for curl/console but not the SDK.

---

## 4. Pitfalls encountered and their fixes

### 4.1 Nacos Helm repo 404 / chart default Nacos 3.3
- **Symptom:** `helm repo add nacos https://nacos-group.github.io/nacos-k8s/` → 404; ArtifactHub
  alternatives had stale Nacos 2.2 charts or unreachable repos.
- **Fix:** vendor the official chart from the GitHub repo (`helm/` directory) into `charts/nacos/`,
  and override `nacos.image.tag: v2.5.5` + `nacos.extraEnv` JVM/auth settings in
  `deploy/values/nacos.yaml`.

### 4.2 `pkill -f` killed the test shell
- **Symptom:** a local smoke-test script exited with `-15` immediately.
- **Cause:** `pkill -f "/tmp/user-api"` matched the bash command line itself.
- **Fix:** track PIDs in files (`/tmp/user-api-local.pid`) and `kill $(cat ...)` instead.

### 4.3 Nacos `config data not exist` after publishing with stdin
- **Symptom:** POST `/nacos/v1/cs/configs` returned `true` but GET returned `config data not exist`.
- **Cause:** `--data-urlencode "content@/dev/stdin"` with a heredoc produced empty content.
- **Fix:** write content to a file and use `--data-urlencode "content@/path/to/file"` (this is
  what the hook Job does).

### 4.4 Helm pre-install hook could not see Secret/ConfigMap
- **Symptom:** hook Job pod stuck in `CreateContainerConfigError` (conceptual issue caught before
  deployment by inspecting the rendered chart).
- **Cause:** Helm runs pre-install hooks before regular release resources.
- **Fix:** make `user-api-db` Secret and `user-api-nacos-config` ConfigMap pre-install/pre-upgrade
  hooks at weight `-10`, Job at weight `-5`.

### 4.5 Hook Job failed: non-numeric user with `runAsNonRoot`
- **Symptom:** `Error: container has runAsNonRoot and image has non-numeric user (curl_user), cannot verify user is non-root`.
- **Cause:** `curlimages/curl` uses a named user; kubelet cannot prove it is non-root.
- **Fix:** pin numeric IDs on the Job pod securityContext:
  `runAsUser: 100`, `runAsGroup: 101` (the image's uid/gid), keep `runAsNonRoot: true` and
  `readOnlyRootFilesystem: true` with an `emptyDir` at `/tmp`.

### 4.6 Stalled release after killing Helm
- **Symptom:** `helm list` showed `user-api` in `pending-install`; `helm upgrade` refused.
- **Fix:** `helm uninstall user-api -n user-api`, delete leftover hook resources
  (`kubectl -n user-api delete job user-api-nacos-config cm user-api-nacos-config secret user-api-db`),
  then reinstall. Do not kill long-running Helm commands (use adequate tool timeouts).
- Also: leftover pre-install hook resources are not tracked by the release, so `make clean`
  deletes the namespaces (`kubectl delete namespace user-api monitoring nacos`) in addition to
  `helm uninstall`.

### 4.7 Prometheus did not pick up the new ServiceMonitor immediately
- **Symptom:** ServiceMonitor `Accepted=True` and the operator-generated config secret contained
  `job_name: serviceMonitor/user-api/user-api/0`, but `up{job="user-api"}` was empty for ~90s.
- **Cause:** kubelet took ~88s to propagate the updated config secret into the Prometheus pod;
  config-reloader then reloaded and targets appeared.
- **Fix/behaviour:** nothing broken — just wait. `scripts/smoke-test.sh` retries the Prometheus
  check up to 50 × 3s (150s) and the Grafana check up to 30 × 3s.

### 4.8 Grafana restarted twice (`OOMKilled`)
- **Symptom:** `kubectl -n monitoring get pods` showed `monitoring-grafana` with RESTARTS 2;
  `lastState.terminated.reason = OOMKilled`, exit 137. Working set was pinned at ~255MiB against
  a 256MiB limit.
- **Fix:** set Grafana resources to `requests: 100m / 256Mi`, `limits: 500m / 1Gi` in
  `deploy/values/monitoring.yaml`, run `helm upgrade monitoring ...`; new pod uses ~234MiB
  (23% of limit), 0 restarts. Also documented in README troubleshooting.

### 4.9 `kube-prometheus-stack` template error with webhooks disabled
- **Symptom:** `prometheusOperator.tls.enabled is true, but neither the certgen job ... nor cert-manager ... is enabled`.
- **Fix:** add `prometheusOperator.tls.enabled: false` alongside
  `prometheusOperator.admissionWebhooks.enabled: false`.

### 4.10 Docker build failed: go.mod requires Go ≥ 1.26
- **Symptom:** `go: go.mod requires go >= 1.26.0 (running go 1.24.13; GOTOOLCHAIN=local)` in
  the `golang:1.24-alpine` builder.
- **Cause:** `go mod tidy` raised the `go` directive to 1.26.0 (matching dependency requirements).
- **Fix:** builder image `golang:1.26-alpine`.

### 4.11 `helm upgrade user-api` reported config diff after manual restore
- **Symptom:** `diff deploy/nacos-config/user-api.yaml` vs Nacos content showed comments removed.
- **Explanation:** the deployed config is rendered from the chart's `config:` values by the hook
  Job (comments stripped); `deploy/nacos-config/user-api.yaml` is a readable reference copy with
  identical values. After a manual toggle, restore either via the Nacos console, the curl
  commands in README, or `make deploy-api` (which republishes from chart values).

---

## 5. Verification checklist (what "done" looks like)

Run `./scripts/smoke-test.sh` (or `make smoke`); all checks must pass:

- [ ] `GET /healthz` → 200, `GET /readyz` → `{"status":"ready"}` (DB reachable)
- [ ] `GET /api/v1/users` → 5 seed users (alice, bob, carol, dave, erin)
- [ ] POST → 201 with `Location`, GET by id, PUT updates `full_name`/`updated_at`, DELETE → 204
- [ ] `GET /metrics` exposes `user_api_*` series
- [ ] Nacos config `DEFAULT_GROUP/user-api.yaml` exists and contains `name: userdb`
- [ ] Nacos discovery lists 2 healthy `user-api` instances (`GET /nacos/v1/ns/instance/list?serviceName=user-api&groupName=DEFAULT_GROUP`)
- [ ] `up{job="user-api"}` has 2 series, both `1`
- [ ] Grafana dashboard uid `user-api-demo` is loaded with 13 panels
- [ ] Prometheus rules group `user-api.rules` contains `UserApiDown`, `UserApiHighErrorRate`,
      `UserApiHighLatencyP95`
- [ ] `kubectl -n user-api get pods` → 2/2 Running, 0 restarts, one pod per node
- [ ] `kubectl -n monitoring get pods` → Grafana 3/3 (0 restarts), Prometheus 2/2, operator,
      kube-state-metrics, 2 node-exporters running
- [ ] No ERROR logs in user-api (`kubectl -n user-api logs deploy/user-api | grep -c '"level":"ERROR"'` → 0)

Useful manual checks:

```bash
IP=$(minikube ip)
curl -s http://$IP:30080/api/v1/users | python3 -m json.tool
curl -s "http://$IP:30000/nacos/v1/cs/configs?dataId=user-api.yaml&group=DEFAULT_GROUP"
curl -s "http://$IP:30000/nacos/v1/ns/instance/list?serviceName=user-api&groupName=DEFAULT_GROUP" | python3 -m json.tool
curl -s "http://$IP:30090/api/v1/query?query=up%7Bjob%3D%22user-api%22%7D" | python3 -m json.tool
curl -s -u admin:admin123 "http://$IP:30300/api/dashboards/uid/user-api-demo" | python3 -c 'import sys,json;print(json.load(sys.stdin)["dashboard"]["title"])'
kubectl -n user-api logs deploy/user-api --tail=20
kubectl -n user-api logs job/user-api-nacos-config
docker exec postgres psql -U postgres -d userdb -c 'select id, username, email, role from users order by id;'
```

Demo of dynamic config (hot reload, no restart):

```bash
# Toggle via Nacos API; the script preserves every other value (including the DB password)
./scripts/toggle-readonly.sh true
sleep 4
curl -s -X POST http://$(minikube ip):30080/api/v1/users -H 'Content-Type: application/json' \
  -d '{"username":"test1","email":"t1@example.com","full_name":"Test"}'   # -> 503
./scripts/toggle-readonly.sh false
```

---

## 6. Common change workflows

**Change app config (permanent):** edit the `config:` block in `deploy/values/user-api.yaml`
(keep `password` as a placeholder; the real value comes from `.env`), then `make deploy-api`.
The pre-upgrade hook Job republishes Nacos; the Deployment checksum triggers a rollout only if
the rendered ConfigMap template changed.

**Change Go code:** edit `app/`, then:
```bash
make build-image                       # docker build + minikube image load (both nodes)
kubectl -n user-api rollout restart deploy/user-api
make smoke
```
(`make deploy-api` alone will NOT restart pods when the image tag is unchanged.)

**Scale / change ports:** edit `charts/user-api/values.yaml` or `deploy/values/user-api.yaml`
(`replicaCount`, `service.nodePort`) then `make deploy-api`; free NodePorts first.

**Change Grafana/Prometheus settings:** edit `deploy/values/monitoring.yaml`, then
`make deploy-monitoring`.

**Add/modify alerts or dashboard:** edit `charts/user-api/templates/prometheusrule.yaml` or
`charts/user-api/files/user-api-dashboard.json`, then `make deploy-api`. Grafana's sidecar picks
up the ConfigMap automatically (allow ~30s).

**Rebuild everything from zero:**
```bash
make clean                                  # helm uninstall + delete the 3 namespaces
docker exec postgres psql -U postgres -c 'DROP DATABASE IF EXISTS userdb;'
make deploy                                 # db -> image -> nacos -> monitoring -> user-api
make smoke
```

**Debugging quick reference:**

| What | Command |
|---|---|
| App logs | `kubectl -n user-api logs deploy/user-api --tail=50` |
| Config hook Job | `kubectl -n user-api logs job/user-api-nacos-config` |
| Pod details/events | `kubectl -n user-api describe pod -l app.kubernetes.io/name=user-api` |
| Nacos logs | `kubectl -n nacos logs nacos-0 --tail=50` |
| Prometheus targets | `curl -s "http://$(minikube ip):30090/api/v1/targets?state=active"` |
| Prometheus rules | `curl -s "http://$(minikube ip):30090/api/v1/rules"` |
| Grafana sidecar | `kubectl -n monitoring logs deploy/monitoring-grafana -c grafana-sc-dashboard --tail=30` |
| Grafana container | `kubectl -n monitoring logs deploy/monitoring-grafana -c grafana --tail=50` |
| DB rows | `docker exec postgres psql -U postgres -d userdb -c 'select * from users;'` |
| Pod from host network | `kubectl -n user-api run pgtest --rm -it --image=busybox:1.36 --restart=Never -- nc -zv host.minikube.internal 5432` |
| Node CPU/memory capacity | `./scripts/check-resources.sh` — see [`RESOURCE-CAPACITY-CHECK.md`](RESOURCE-CAPACITY-CHECK.md) |

---

## 7. File map (what exists and why)

```
.
├── README.md                          User-facing overview, API docs, monitoring, troubleshooting
├── .env.example                       Template for local secrets; .env itself is gitignored
├── docs/IMPLEMENTATION-GUIDE.md       This file: verified approach + pitfalls + runbook
├── docs/SECRET-MASKING-RECORD.md      Password masking + git history scrub record
├── docs/SHUTDOWN-AND-RESTART.md       Close all services (keep minikube + Postgres) and restart
├── Makefile                           make deploy / urls / test-go / smoke / traffic / clean
├── sql/init.sql                       DB, users table, seed rows (idempotent)
├── scripts/
│   ├── deploy.sh                      db | image | nacos | monitoring | api | urls | all (loads .env)
│   ├── smoke-test.sh                  End-to-end verification incl. Prometheus + Grafana APIs
│   ├── traffic.sh                     Curl loop for dashboard data
│   ├── toggle-readonly.sh             Toggle features.read_only in Nacos config safely
│   ├── shutdown.sh                    Stop Helm releases/namespaces, keep minikube + Postgres
│   └── check-resources.sh             Node CPU/memory/disk capacity check
├── deploy/
│   ├── values/nacos.yaml              Nacos v2.5.5, standalone, embedded, NodePort 30000, JVM opts
│   ├── values/monitoring.yaml         kube-prometheus-stack values (NodePorts, selectors, Grafana 1Gi)
│   ├── values/user-api.yaml           API release values incl. config published to Nacos
│   └── nacos-config/user-api.yaml     Reference copy of the Nacos config (password placeholder)
├── charts/nacos/                      Vendored official nacos-k8s chart (v1.3.0)
├── charts/user-api/
│   ├── Chart.yaml, values.yaml
│   ├── files/user-api-dashboard.json  Grafana dashboard (uid user-api-demo, 13 panels)
│   └── templates/
│       ├── deployment.yaml            Env bootstrap, probes, securityContext, anti-affinity, checksum
│       ├── service.yaml               NodePort 30080, port name "http"
│       ├── secret.yaml                pre-install hook (-10): DB password
│       ├── nacos-config-configmap.yaml pre-install hook (-10): config template with __DB_PASSWORD__
│       ├── nacos-config-job.yaml      pre-install hook (-5): wait Nacos -> render -> POST config
│       ├── servicemonitor.yaml        jobLabel app.kubernetes.io/name, /metrics 15s
│       ├── prometheusrule.yaml        3 alerts
│       └── grafana-dashboard.yaml     ConfigMap labelled grafana_dashboard=1
└── app/
    ├── main.go                        Startup order, retries, watcher, naming, graceful shutdown
    ├── Dockerfile                     golang:1.26-alpine -> alpine:3.20, user 10001, ldflags version
    ├── go.mod / go.sum
    └── internal/
        ├── config/                    Bootstrap env, YAML model, defaults, DSN, atomic Manager + tests
        ├── nacos/                     Config fetch/listen, naming register/deregister
        ├── store/                     pgxpool CRUD, unique-violation mapping
        ├── httpapi/                   Routes, middleware (metrics/logging/recover), validation + tests
        ├── metrics/                   Prometheus metric definitions, DB pool GaugeFuncs
        └── version/                   Version variable set via ldflags
```

---

## 8. Notes if this goes beyond a local demo

- Nacos: external DB (MySQL), persistence/PVC, enable auth (`nacos.auth.enabled=true`, strong
  `NACOS_AUTH_TOKEN`/identity), TLS, 3-node cluster mode; then pass `nacos.username`/`password`
  in `deploy/values/user-api.yaml` (both the app and the config Job already support it).
- Secrets: keep the password out of git as done here (gitignored `.env`), and for production move
  it to an external secret manager (External Secrets/Vault) instead of Helm values; use
  TLS/`sslmode=require` for Postgres. If a password was ever committed/pushed, rotate it and
  rewrite git history before force-pushing.
- Monitoring: enable Alertmanager + routing for the PrometheusRules; persistent volumes for
  Prometheus/Grafana; ServiceMonitor/PrometheusRule namespace selectors can be narrowed once the
  release labels are final.
- Images: publish `user-api` to a registry and reference it by digest instead of
  `minikube image load`; remove `imagePullPolicy: IfNotPresent` assumptions.
