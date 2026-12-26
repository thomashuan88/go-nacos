# Go Nacos User API on Minikube

A complete local demo of a Go REST API deployed on Kubernetes (minikube) that:

- gets its configuration from **Nacos** (config published to Nacos by a Helm hook Job),
- registers itself in **Nacos service discovery** (naming),
- stores demo users in **PostgreSQL** running in Docker on the host,
- is monitored by **Prometheus + Grafana** (kube-prometheus-stack),
- deploys **both Nacos and the Go API with Helm**.

```
host machine (Docker)                        minikube (Kubernetes)
┌─────────────────────────┐                  ┌───────────────────────────────────────────────┐
│ postgres:latest         │                  │ ns nacos                                       │
│ 0.0.0.0:5432 -> 5432    │◄── 5432 ─────────│  nacos-cs (8848/9848)  NodePort 30000          │
│ db: userdb              │ host.minikube    │    ▲ config user-api.yaml + service registration│
└─────────────────────────┘ .internal        │    │                                           │
                                             │ ns user-api                                    │
                                             │  user-api Deployment (2 pods) :8080            │
                                             │    NodePort 30080      /metrics                │
                                             │    │                                           │
                                             │ ns monitoring                                  │
                                             │  Prometheus :9090  NodePort 30090  ◄───────────┘
                                             │  Grafana    :80    NodePort 30300  (ServiceMonitor)
                                             └───────────────────────────────────────────────┘
```

## Prerequisites

- minikube cluster running (`minikube status`), kubectl and Helm v3
- Docker (for building the API image and running PostgreSQL)
- `python3` (used by the smoke-test JSON checks) and Go (only for `make test-go`)
- Internet access for images (`nacos/nacos-server:v2.5.5`, `user-api:1.0.0` is loaded locally,
  Prometheus/Grafana images, `curlimages/curl`)
- Jenkins running in Docker at `http://localhost:8081` for the CI/CD pipeline (see
  [`docs/CI-CD.md`](docs/CI-CD.md))

Secrets: tracked files only contain placeholders (`change-me` / `__DB_PASSWORD__`). Copy
`.env.example` to `.env` (gitignored) and set `DB_PASSWORD` to the real PostgreSQL password.
`scripts/deploy.sh` loads `.env` automatically and injects it at deploy time via
`--set-string config.database.password="$DB_PASSWORD"`.

PostgreSQL connection expected by the demo:

| Setting | Value |
|---|---|
| Host (from host) | `localhost:5432` |
| Host (from pods) | `host.minikube.internal:5432` (resolves to the host gateway) |
| User / password | `postgres` / `$DB_PASSWORD` (from gitignored `.env`) |
| Database | `userdb` (created by `sql/init.sql`) |

## Quick start

```bash
cp .env.example .env   # then edit DB_PASSWORD=... (the .env file is gitignored)
make deploy      # DB init + build/load image + Nacos + monitoring + user-api
make smoke       # end-to-end checks (API CRUD, Nacos config & discovery, Prometheus, Grafana)
make traffic     # optional: generate load so the Grafana dashboard has data
make urls        # print access URLs
```

`make deploy` is idempotent and runs:

1. `scripts/deploy.sh db` – creates `userdb`, the `users` table and 5 demo rows via `sql/init.sql`.
2. `scripts/deploy.sh image` – `docker build -t user-api:1.0.0 app`, then `minikube image load`.
3. `scripts/deploy.sh nacos` – installs `charts/nacos` (official Nacos chart, v2.5.5, standalone,
   embedded storage) with `deploy/values/nacos.yaml` into namespace `nacos`.
4. `scripts/deploy.sh monitoring` – installs `kube-prometheus-stack` with
   `deploy/values/monitoring.yaml` into namespace `monitoring`.
5. `scripts/deploy.sh api` – installs `charts/user-api` with `deploy/values/user-api.yaml` and
   `--set-string config.database.password="$DB_PASSWORD"` into namespace `user-api`. A Helm
   pre-install/pre-upgrade hook Job publishes `user-api.yaml` to Nacos before the API pods start.

Individual steps can be re-run, e.g. `make deploy-api` after changing values or config.

## Access

Replace `$(minikube ip)` (typically `192.168.49.2`) with your node IP.

| Component | URL | Credentials |
|---|---|---|
| Nacos console | http://$(minikube ip):30000/nacos/ | auth disabled in this local demo |
| User API | http://$(minikube ip):30080/ | – |
| Prometheus | http://$(minikube ip):30090/ | – |
| Grafana | http://$(minikube ip):30300/ | `admin` / `admin123` |

Grafana automatically loads the dashboard **“User API — Go / Nacos / PostgreSQL”**
(ConfigMap `user-api-grafana-dashboard`, label `grafana_dashboard=1`, picked up by the
kube-prometheus-stack Grafana sidecar configured with `searchNamespace: ALL`).

> Full implementation record, verified decisions, exact command order and every pitfall fixed
> during the build: [`docs/IMPLEMENTATION-GUIDE.md`](docs/IMPLEMENTATION-GUIDE.md).
> Node capacity check runbook and current baseline: [`docs/RESOURCE-CAPACITY-CHECK.md`](docs/RESOURCE-CAPACITY-CHECK.md)
> (`make check-resources`).
> Secret masking and git-history scrub record: [`docs/SECRET-MASKING-RECORD.md`](docs/SECRET-MASKING-RECORD.md).
> Closing all services (keeping minikube + Postgres) and restarting: [`docs/SHUTDOWN-AND-RESTART.md`](docs/SHUTDOWN-AND-RESTART.md)
> (`make shutdown`).

## Repository layout

```
.
├── app/                         Go API source
│   ├── main.go                  startup: Nacos config -> DB -> Nacos naming -> HTTP server
│   ├── Dockerfile               multi-stage build (alpine, non-root, read-only rootfs)
│   └── internal/
│       ├── config/              bootstrap env + Nacos YAML config model & atomic manager
│       ├── nacos/               Nacos SDK wrapper (config fetch/watch, service register)
│       ├── store/               PostgreSQL (pgxpool) user repository
│       ├── httpapi/             REST handlers, validation, metrics middleware, probes
│       ├── metrics/             Prometheus counters/histograms/gauges
│       └── version/             build version injected via ldflags
├── charts/
│   ├── nacos/                   official nacos-k8s Helm chart (v1.3.0, app v2.5.5 override)
│   └── user-api/                Go API chart (Deployment, Service, Secret, ConfigMap,
│                                Nacos config publish Job, ServiceMonitor, PrometheusRule,
│                                Grafana dashboard ConfigMap)
├── deploy/
│   ├── values/nacos.yaml        Nacos release values
│   ├── values/monitoring.yaml   kube-prometheus-stack values
│   ├── values/user-api.yaml     API release values (incl. the config published to Nacos)
│   └── nacos-config/user-api.yaml  reference copy of the Nacos config (password placeholder)
├── scripts/                     deploy.sh, shutdown.sh, smoke-test.sh, traffic.sh, toggle-readonly.sh, check-resources.sh
├── sql/init.sql                 database, table and seed data
├── Jenkinsfile                  CI/CD pipeline: test -> build image -> Helm deploy -> smoke test
├── ci/jenkins/
│   ├── Dockerfile               Jenkins image with Go, Docker CLI/buildx, kubectl, Helm, minikube
│   ├── init.groovy.d/           startup hook: creates db-password credential + pipeline job
│   └── job-config.xml           Pipeline-from-SCM job definition (go-nacos-cicd)
├── docs/IMPLEMENTATION-GUIDE.md verified approach, pitfalls, runbook
├── docs/RESOURCE-CAPACITY-CHECK.md how to check node CPU/memory/disk capacity
├── docs/CI-CD.md                Jenkins pipeline setup, triggers and troubleshooting
├── docs/SECRET-MASKING-RECORD.md  password masking + git history scrub + rotation steps
├── docs/SHUTDOWN-AND-RESTART.md   steps to stop all services (keep minikube + Postgres) and restart
└── Makefile
```

## CI/CD with Jenkins

Jenkins (Docker, `http://localhost:8081`) runs the pipeline in [`Jenkinsfile`](Jenkinsfile):

1. **Test** – `go vet ./...` and `go test ./...` in `app/`.
2. **Build image** – `docker build` with an immutable tag `user-api:1.0.<BUILD_NUMBER>` and
   `minikube image load`.
3. **Deploy** (only `main`) – `scripts/deploy.sh api` via Helm with the new image tag and the
   `db-password` Jenkins credential injected into the Nacos config publish hook.
4. **Smoke test** (only `main`) – `scripts/smoke-test.sh`.

The pipeline job **go-nacos-cicd** and the `db-password` credential are provisioned automatically by
`ci/jenkins/init.groovy.d/01-bootstrap.groovy`; the Jenkins container runs the custom toolchain
image from `ci/jenkins/Dockerfile` with host networking, the host Docker socket and the minikube /
kubeconfig mounts. Full setup, triggers and troubleshooting: [`docs/CI-CD.md`](docs/CI-CD.md).

## How Nacos is used

### 1. Configuration (config)

Bootstrap settings (where Nacos is, which dataId to read, service name) come from environment
variables set by the Helm chart. Everything else is read from Nacos at startup by
`nacos-sdk-go/v2`:

- dataId: `user-api.yaml`
- group: `DEFAULT_GROUP`
- namespace: public (`""`)

The ConfigMap `user-api-nacos-config` holds the config template rendered from
`deploy/values/user-api.yaml` (`config:` block). The Helm hook Job
`user-api-nacos-config` waits for Nacos, substitutes `__DB_PASSWORD__` from the Secret
`user-api-db` (populated from `DB_PASSWORD` in the gitignored `.env` at deploy time), and POSTs
the document to `/nacos/v1/cs/configs`. You can view it in the Nacos console (**Configuration Management →
Configuration**) or with:

```bash
curl "http://$(minikube ip):30000/nacos/v1/cs/configs?dataId=user-api.yaml&group=DEFAULT_GROUP"
```

The API subscribes to config changes with `ListenConfig`. `features.read_only` is hot-reloadable:
set it to `true` in the Nacos console (or via the API below) and write endpoints immediately
return `503 {"error":"service is in read-only mode ..."}`, without restarting pods. Changes to
`server` or `database` are logged as requiring a restart.

```bash
# toggle features.read_only through Nacos (preserves all other config, incl. the password)
./scripts/toggle-readonly.sh true

curl -X POST http://$(minikube ip):30080/api/v1/users -H 'Content-Type: application/json' \
  -d '{"username":"test1","email":"t1@example.com","full_name":"Test"}'   # -> 503

./scripts/toggle-readonly.sh false
```

### 2. Service discovery (naming)

Each pod registers itself (`POD_IP` from the downward API, port 8080) as an ephemeral instance of
service `user-api` in group `DEFAULT_GROUP`, and deregisters on graceful shutdown. Check it in
the Nacos console (**Service Management → Services**) or:

```bash
curl "http://$(minikube ip):30000/nacos/v1/ns/instance/list?serviceName=user-api&groupName=DEFAULT_GROUP"
```

## API

Base URL: `http://$(minikube ip):30080`

| Method | Path | Description |
|---|---|---|
| GET | `/` | Service info and endpoint list |
| GET | `/healthz` | Liveness probe |
| GET | `/readyz` | Readiness probe (pings PostgreSQL) |
| GET | `/metrics` | Prometheus metrics |
| GET | `/api/v1/users` | List users → `{"total": n, "items": [...]}` |
| POST | `/api/v1/users` | Create user (201) |
| GET | `/api/v1/users/{id}` | Get user |
| PUT | `/api/v1/users/{id}` | Update user |
| DELETE | `/api/v1/users/{id}` | Delete user (204) |

Create/update body:

```json
{"username": "frank", "email": "frank@example.com", "full_name": "Frank Foo", "role": "user"}
```

- `username`: 3–64 chars, `a-z 0-9 . _ -` (lower-cased automatically)
- `email`: valid address, unique
- `full_name`: required, ≤ 128 chars
- `role`: `user` (default), `editor` or `admin`

Errors are returned as `{"error": "..."}` with `400` (validation), `404`, `409` (duplicate
username/email), `500`, or `503` (read-only mode).

Examples:

```bash
BASE=http://$(minikube ip):30080
curl $BASE/api/v1/users
curl $BASE/api/v1/users/1
curl -X POST $BASE/api/v1/users -H 'Content-Type: application/json' \
  -d '{"username":"frank","email":"frank@example.com","full_name":"Frank Foo","role":"editor"}'
curl -X PUT $BASE/api/v1/users/6 -H 'Content-Type: application/json' \
  -d '{"username":"frank","email":"frank@example.com","full_name":"Frank Updated","role":"admin"}'
curl -X DELETE $BASE/api/v1/users/6
```

## Monitoring

`deploy/values/monitoring.yaml` installs kube-prometheus-stack (Prometheus Operator, Prometheus,
Grafana, node-exporter, kube-state-metrics) with Alertmanager and unreachable minikube control-plane
targets disabled. Prometheus selects all ServiceMonitors and PrometheusRules across namespaces.

The `charts/user-api` chart adds:

- **ServiceMonitor** `user-api` – scrapes `http` port `/metrics` every 15s (`job="user-api"`).
- **PrometheusRule** `user-api` – alerts `UserApiDown`, `UserApiHighErrorRate`,
  `UserApiHighLatencyP95`.
- **Grafana dashboard ConfigMap** – “User API — Go / Nacos / PostgreSQL”.

Application metrics (`/metrics`):

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `user_api_http_requests_total` | counter | `method`, `route`, `status` | HTTP requests |
| `user_api_http_request_duration_seconds` | histogram | `method`, `route`, `status` | Request latency |
| `user_api_http_requests_in_flight` | gauge | – | Active requests |
| `user_api_users_total` | gauge | – | Rows in `users` table (refreshed every 15s) |
| `user_api_db_pool_acquired_connections` | gauge | – | pgxpool acquired connections |
| `user_api_db_pool_idle_connections` | gauge | – | pgxpool idle connections |
| `user_api_db_pool_total_connections` | gauge | – | pgxpool total open connections |
| `user_api_db_pool_max_connections` | gauge | – | pgxpool max connections |
| `user_api_info` | gauge | `version` | Build info |
| `go_*`, `process_*` | standard | – | Go runtime / process collectors |

Useful PromQL:

```promql
sum(rate(user_api_http_requests_total[1m]))                                   # req/s
100 * sum(rate(user_api_http_requests_total{status=~"5.."}[5m]))
  / clamp_min(sum(rate(user_api_http_requests_total[5m])), 1e-9)              # % 5xx
histogram_quantile(0.95, sum by (le) (rate(user_api_http_request_duration_seconds_bucket[5m])))
up{job="user-api"}                                                            # target health
```

```bash
# check from the CLI
curl -s 'http://'$(minikube ip)':30090/api/v1/query?query=up{job="user-api"}' | python3 -m json.tool
```

## Troubleshooting

**API pods CrashLoopBackOff with Nacos connection errors**
Check that the pre-install Job published the config:
`kubectl -n user-api logs job/user-api-nacos-config`. If Nacos was still starting, the Job waits up
to 3 minutes; re-run `make deploy-api`. Also confirm Nacos: `kubectl -n nacos get pods`.

**`/readyz` returns 503 / database unreachable**
- PostgreSQL must publish port 5432 on the host (`docker ps` shows `0.0.0.0:5432->5432/tcp`).
- From a pod, `host.minikube.internal:5432` must be reachable. Test:
  ```bash
  kubectl -n user-api run pgtest --rm -it --image=busybox:1.36 --restart=Never -- \
    nc -zv host.minikube.internal 5432
  ```
- Check credentials/database: `docker exec postgres psql -U postgres -d userdb -c 'select count(*) from users;'`.
- If Postgres uses a restrictive `pg_hba.conf`, allow host connections from the Docker bridge
  (`host all all all scram-sha-256`).

**Nacos config / SDK gRPC issues**
The Nacos 2.x SDK needs both the HTTP port (8848) and the gRPC port (9848 = 8848 + 1000).
Inside the cluster `nacos-cs.nacos.svc.cluster.local:8848` exposes both. When running the API
locally against Nacos, port-forward both:
`kubectl -n nacos port-forward svc/nacos-cs 8848:8848 9848:9848` and set
`NACOS_SERVER=127.0.0.1:8848`. The NodePort 30000 alone is enough for curl/console but not for
the SDK's gRPC connection.

**Prometheus target for user-api is down**
Check the ServiceMonitor exists (`kubectl get servicemonitor -A`) and that the monitoring values
keep `serviceMonitorSelectorNilUsesHelmValues: false` and `serviceMonitorNamespaceSelector: {}`;
then inspect Prometheus → Status → Targets.

**Grafana dashboard missing**
The sidecar only loads ConfigMaps labelled `grafana_dashboard=1`; confirm
`kubectl -n user-api get cm user-api-grafana-dashboard --show-labels` and check
`kubectl -n monitoring logs deploy/monitoring-grafana -c grafana-sc-dashboard`.

**Grafana pod shows restarts (OOMKilled)**
Grafana 13 with the provisioned dashboards uses ~250-400MiB of memory. `deploy/values/monitoring.yaml`
sets a 256Mi request and 1Gi limit; if you lower the limit you may see `OOMKilled` restarts
(`kubectl -n monitoring describe pod -l app.kubernetes.io/name=grafana`). Keep the limit at 1Gi or
disable unused default dashboards.

**Image changes not picked up**
`minikube image load` updates nodes, but pods keep the old image until restarted:
```bash
make build-image
kubectl -n user-api rollout restart deploy/user-api
```

**Go toolchain mismatch on this workstation**
`/usr/local/go/bin/go` is 1.27.0 while its `GOROOT` (`/usr/lib/golang`) is 1.27.5. Use the
consistent toolchain: `export PATH=/usr/lib/golang/bin:$PATH` or `make test-go GO=/usr/lib/golang/bin/go`.
The Docker build is unaffected.

## Cleanup

```bash
make clean        # helm uninstall releases and delete the user-api/monitoring/nacos namespaces
docker exec postgres psql -U postgres -c 'DROP DATABASE IF EXISTS userdb;'
```

## Notes for a real deployment

This is a local demo. For production you would typically:

- run Nacos with an external MySQL/PostgreSQL-backed config store, persistence and auth enabled
  (`nacos.auth.enabled=true`, strong `NACOS_AUTH_TOKEN` / identity, TLS);
- store database credentials in an external secret manager (External Secrets / Vault) instead of
  Helm values, and use TLS for PostgreSQL;
- keep `imagePullPolicy: IfNotPresent` only with a local registry or build pipeline;
- enable Alertmanager and route the PrometheusRule alerts;
- use persistent storage for Prometheus/Grafana and set resource requests/limits from real usage.
