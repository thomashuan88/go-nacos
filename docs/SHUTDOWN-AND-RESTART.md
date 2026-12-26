# Shutdown & Restart — Close All Services, Keep Kubernetes and PostgreSQL Running

This record documents how the demo stack was shut down while **keeping minikube and the Docker
PostgreSQL container running**, what was removed, what was intentionally kept, how it was
verified, and how to bring everything back up.

Quick command:

```bash
make shutdown        # or: ./scripts/shutdown.sh
make deploy          # bring everything back
make smoke           # verify
```

---

## 1. What is stopped vs kept

| Component | Action | Result |
|---|---|---|
| `user-api` Helm release + namespace | Removed | Deployment, Service (NodePort 30080), ServiceMonitor, PrometheusRule, Grafana dashboard ConfigMap, hook Job/Secret/ConfigMap gone |
| `monitoring` Helm release + namespace | Removed | Prometheus, Grafana, Prometheus Operator, kube-state-metrics, node-exporters gone; NodePorts 30090/30300 gone |
| `nacos` Helm release + namespace | Removed | Nacos 2.5.5 StatefulSet/pod, NodePort 30000 gone; embedded config/store gone (non-persistent) |
| **minikube cluster** | **Kept running** | Both nodes `Ready`; `kube-system` pods untouched |
| **Docker `postgres` container** | **Kept running** | `0.0.0.0:5432->5432/tcp`; `userdb` database + 5 seed rows retained |
| Monitoring CRDs (`*.monitoring.coreos.com`) | Kept | Cluster-scoped; no workloads, makes redeploy faster. Optional removal below |
| `user-api:1.0.0` image on minikube nodes | Kept (cached) | Faster redeploy. Optional removal below |
| Repo files, `.env` (gitignored), charts, scripts | Kept | Redeploy needs `.env` with `DB_PASSWORD` |

> Why keep the database? `userdb` survives so no data is lost and `sql/init.sql` is idempotent
> anyway. Postgres was never stopped.

---

## 2. Steps executed (in order)

### Step 0 — Pre-check (cluster reachable, Postgres up)

At the time of this shutdown the host had been idle for a long time and minikube had stopped
(`minikube status` → `Stopped`, Docker node containers `Exited (130)`), so it was started again
first. PostgreSQL was still `Up`.

```bash
minikube status                 # if Stopped / unreachable: start it
minikube start
docker ps --format '{{.Names}}\t{{.Status}}\t{{.Ports}}' | grep -E 'postgres|minikube'
# if postgres is not running: docker start postgres

kubectl get nodes               # both Ready
helm list -A                    # nacos, monitoring, user-api present
kubectl get ns | grep -E 'nacos|monitoring|user-api'
```

### Step 1 — Uninstall Helm releases in reverse order

```bash
cd /home/thomas/projects/golang/go-nacos

helm uninstall user-api   -n user-api       # API + its ServiceMonitor/PrometheusRule/dashboard CM
helm uninstall monitoring -n monitoring     # Prometheus Operator, Prometheus, Grafana, exporters
helm uninstall nacos      -n nacos          # Nacos StatefulSet/Service
```

Expected output: `release "<name>" uninstalled` for each.

### Step 2 — Delete the three namespaces

Helm does not remove pre-install hook resources (the config-publish Job, Secret, ConfigMap) or
everything else the release created in the namespace; deleting the namespaces cleans them.

```bash
kubectl delete namespace user-api monitoring nacos --ignore-not-found --wait=false
```

`user-api` and `nacos` terminated immediately. **`monitoring` hung in `Terminating`** — see step 3.

### Step 3 — (Needed this time) Clear the stuck Prometheus CR finalizer

`kubectl get ns monitoring` showed:

```
NamespaceContentRemaining=True    Some resources are remaining: prometheuses.monitoring.coreos.com has 1 resource instances
NamespaceFinalizersRemaining=True Some content in the namespace has finalizers remaining: monitoring.coreos.com/status-cleanup in 1 resource instances
```

The leftover `Prometheus` CR `monitoring-kube-prometheus-prometheus` has the operator finalizer
`monitoring.coreos.com/status-cleanup`. The operator that normally removes it was already
uninstalled in step 1, so nobody clears it and the namespace stays forever. Fix: remove the
finalizer manually:

```bash
kubectl -n monitoring patch prometheus monitoring-kube-prometheus-prometheus \
  --type merge -p '{"metadata":{"finalizers":[]}}'

# namespace then finishes deleting within seconds
kubectl get ns
```

Generally, if a kube-prometheus-stack namespace hangs on `Terminating`, patch `finalizers: []`
on the remaining `prometheuses` / `alertmanagers` / `thanosrulers` CRs in that namespace.

`scripts/shutdown.sh` automates this: it waits for namespace deletion and, if a namespace is
still terminating, patches those three CR types automatically.

### Step 4 — Verify the kept components and the cleanup

```bash
kubectl get ns
# default, kube-node-lease, kube-public, kube-system only

kubectl get nodes
# minikube       Ready control-plane
# minikube-m02   Ready

kubectl get pods -A | grep -v '^kube-system '
# none

kubectl get svc -A | grep NodePort
# none

helm list -A
# empty

docker ps --format '{{.Names}}\t{{.Status}}\t{{.Ports}}' | grep -E 'postgres|minikube'
# postgres      Up ...  0.0.0.0:5432->5432/tcp
# minikube      Up ...  127.0.0.1:...->8443/tcp
# minikube-m02  Up ...  127.0.0.1:...->8443/tcp

docker exec postgres psql -U postgres -d userdb -tAc 'select count(*) from users;'
# 5   (userdb and seed data retained)
```

Measured after shutdown:

| Item | Before | After |
|---|---|---|
| Namespaces with app workloads | 3 (`user-api`, `monitoring`, `nacos`) | 0 (only `default`, `kube-*`) |
| NodePort services | 30000, 30080, 30090, 30300 (+ internal) | none |
| Helm releases | 3 | 0 |
| `minikube` memory (`docker stats`) | ~1.14 GiB (14.8%) | ~883 MiB (11.2%) |
| `minikube-m02` memory (`docker stats`) | ~1.72 GiB (44.7%) | ~176 MiB (4.5%) |
| Minikube nodes | Ready | **Ready (kept running)** |
| Docker Postgres + `userdb` | Up + 5 users | **Up + 5 users (kept)** |
| Monitoring CRDs | 10 | 10 (kept, cluster-scoped) |
| `user-api:1.0.0` image on nodes | loaded | cached (kept) |

---

## 3. Restart (bring everything back)

Prerequisites: `.env` present with `DB_PASSWORD` (gitignored; see `.env.example`). If the
machine was restarted, start infrastructure first:

```bash
minikube start            # only if minikube status is Stopped
docker start postgres     # only if the postgres container is stopped
minikube status           # nodes Running
```

Then:

```bash
cd /home/thomas/projects/golang/go-nacos
make deploy               # db init (idempotent) -> image -> nacos -> monitoring -> user-api
make smoke                # all checks should pass
make urls                 # access URLs
```

Notes for the restart:

- `make deploy` = `./scripts/deploy.sh all`: re-creates the `userdb` schema/seed if missing
  (existing data untouched), builds/loads the image into both minikube nodes, installs Nacos,
  kube-prometheus-stack, then user-api.
- Nacos embedded storage is **not persistent**: after the namespace was deleted, the config
  `DEFAULT_GROUP/user-api.yaml` is republished automatically by the `user-api` chart's
  pre-install hook Job using `deploy/values/user-api.yaml` + `DB_PASSWORD` from `.env`.
  Service instances re-register themselves when the API pods start.
- Prometheus metrics history and Grafana state from before the shutdown are gone (no PVCs by
  design for this demo). Dashboards are reloaded from the ConfigMap by the Grafana sidecar.
- The `monitoring.coreos.com` CRDs are still installed, so the monitoring install has no CRD
  changes to apply (faster). If they had been removed, `helm install monitoring` re-installs them.
- First scrape after restart can take ~1–2 minutes to appear in Prometheus (config secret
  propagation); `make smoke` retries long enough. Run `make traffic` to populate Grafana panels.

---

## 4. Optional deeper cleanup (not done by `shutdown.sh`)

If you want to remove everything except the bare cluster and Postgres:

```bash
# 1. Remove the leftover monitoring CRDs (also deletes any CRs of those kinds)
kubectl get crd -o name | grep 'monitoring.coreos.com' | xargs -r kubectl delete

# 2. Remove the cached API image from both minikube nodes
for n in minikube minikube-m02; do
  minikube ssh -n "$n" -- sudo crictl rmi docker.io/library/user-api:1.0.0 || true
done

# 3. Drop the demo database (Postgres itself keeps running)
docker exec postgres psql -U postgres -c 'DROP DATABASE IF EXISTS userdb;'

# 4. Remove build artifacts in the repo (optional)
docker rmi user-api:1.0.0

# Only if you really want to stop the infrastructure too (NOT done here):
# minikube stop
# docker stop postgres
```

`make clean` is equivalent to uninstalling the releases and deleting the three namespaces (no
finalizer handling, no verification). Prefer `make shutdown` for routine "close all services"
because it also handles the stuck Prometheus finalizer and prints the verification summary.

---

## 5. One-command reference

```bash
make shutdown            # close all services, keep minikube + Postgres running
./scripts/shutdown.sh    # same, idempotent (safe to run when already stopped)
make deploy              # rebuild + redeploy everything
make smoke               # verify API, Nacos config/discovery, Prometheus, Grafana
make urls                # print access URLs
make check-resources     # node capacity / memory check (see RESOURCE-CAPACITY-CHECK.md)
```
