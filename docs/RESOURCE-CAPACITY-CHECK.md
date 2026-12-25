# Node Resource Check — Is the minikube cluster big enough?

Companion to [`IMPLEMENTATION-GUIDE.md`](IMPLEMENTATION-GUIDE.md). This file records **how to
check whether the Kubernetes nodes have enough CPU/memory/disk** for the stack, what the
numbers looked like during this session, and what to do if a node gets tight.

## Quick answer (this session)

**Yes — enough for the demo, with ~2 GiB free on the busier node and CPU almost idle.**

| Node | Real memory cap (Docker cgroup) | Memory used | Free | CPU usage | App pods |
|---|---|---|---|---|---|
| `minikube` | 7.71 GiB | 1.14 GiB (**14.8%**) | ~6.6 GiB | ~0.09 cores (8.8% in `docker stats`) | user-api (1), node-exporter |
| `minikube-m02` | 3.86 GiB | 1.72 GiB (**44.7%**) | ~2.1 GiB | ~0.05 cores (5.0% in `docker stats`) | Nacos, Prometheus, Grafana, operator, kube-state-metrics, node-exporter, user-api (1) |

Health signals at the time of measurement:

- `MemoryPressure=False DiskPressure=False PIDPressure=False Ready=True` on both nodes
- 0 restarts (after raising Grafana's memory limit), 0 Pending/Failed/Evicted pods
- no eviction / OOM / scheduling-failure events
- host machine: 30 GiB total, ~14 GiB used, ~16 GiB available; disk 220G/914G used (24%)

Per-pod memory on `minikube-m02` (from Prometheus, values fluctuate):

| Pod | Working set | Request / Limit |
|---|---|---|
| `nacos-0` | ~667 MiB | 768Mi / 1536Mi (43% of limit) |
| Grafana | ~400–440 MiB | 256Mi / 1Gi (23–43%) |
| Prometheus | ~250–290 MiB | 512Mi / 1Gi (21–28%) |
| user-api (on m02) | ~37 MiB | 64Mi / 128Mi (29%) |
| operator / kube-state-metrics / node-exporter | ~65 MiB total | small |
| **App total on m02** | **~1.4–1.5 GiB** | — |

All app pods together use **~0.05 CPU cores** (5m rate).

---

## One-command check

The checks below are wrapped in a script:

```bash
./scripts/check-resources.sh
# or
make check-resources
```

It prints 9 sections: k8s node capacity → scheduled requests/limits → real Docker cgroup limits →
live Docker usage → node conditions → workload placement/restarts → failed/evicted/events →
per-pod memory/CPU from Prometheus → host machine, followed by interpretation hints.

Options: `MINIKUBE_IP=192.168.49.2 ./scripts/check-resources.sh`, or `SKIP_PROM=1` to skip the
Prometheus queries (works even if the monitoring stack is down).

---

## How to check each part manually (and how to read it)

### 1. What Kubernetes thinks the nodes have

```bash
kubectl get nodes -o custom-columns='NAME:.metadata.name,CPU:.status.capacity.cpu,MEMORY:.status.capacity.memory,ALLOC_CPU:.status.allocatable.cpu,ALLOC_MEM:.status.allocatable.memory,PODS:.status.allocatable.pods'
```

On this cluster both nodes report `4 CPU / 32483752Ki (~31 GiB) / 110 pods`.
**Careful:** with the minikube Docker driver, kubelet reads the host's totals, not the Docker
cgroup limit of the node container. The schedulable "capacity" shown here is not the real cap.

### 2. What is already requested/limited per node

```bash
for n in minikube minikube-m02; do
  echo "--- $n ---"
  kubectl describe node "$n" | sed -n '/Allocated resources:/,/Events:/p' | grep -E 'Resource|cpu|memory|ephemeral-storage'
done
```

Observed:

```
minikube:      cpu requests 920m (23%) / limits 600m (15%);   memory requests 316Mi (0%) / limits 476Mi (1%)
minikube-m02:  cpu requests 790m (19%) / limits 3500m (87%);  memory requests 1810Mi (5%) / limits 4402Mi (13%)
```

Reading this:

- `requests` = what the scheduler reserves; `limits` = per-container ceiling, can be overcommitted.
- The memory percentages on `minikube-m02` are misleading: Kubernetes divides by 31 GiB, but the
  real cgroup cap is 3.86 GiB, so `1810Mi requests` is really **~46%** of the node and the
  `4402Mi` of pod limits is **~111%** of the node's real memory cap (fine only because the pods
  do not peak together — actual usage ~1.5 GiB).
- CPU limits on m02 sum to 3.5 of 4 cores (87% on paper); actual CPU usage is ~0.05 cores, so
  CPU is not a concern for this demo.

### 3. The real per-node memory cap (Docker cgroup)

```bash
docker inspect -f '{{.Name}} {{.HostConfig.Memory}} bytes CpuQuota={{.HostConfig.CpuQuota}} CpuPeriod={{.HostConfig.CpuPeriod}}' minikube minikube-m02
# convert bytes -> GiB: value / 1073741824
```

Observed:

```
/minikube:     MemLimit=8283750400 bytes  = 7.71 GiB   CpuQuota=0 (unlimited, 4 host cores)
/minikube-m02: MemLimit=4141875200 bytes  = 3.86 GiB   CpuQuota=0 (unlimited, 4 host cores)
```

This is the **authoritative** per-node memory ceiling. The sum of pod limits on m02 (4.3 GiB)
exceeds it, so if every container on m02 spiked at once the node cgroup would hit the limit and
the kernel would OOM-kill the biggest consumer. Current actual usage leaves ~2.1 GiB headroom.

### 4. Live per-node usage (trust this over node-exporter)

```bash
docker stats --no-stream --format '{{.Name}}: cpu={{.CPUPerc}} mem={{.MemUsage}} ({{.MemPerc}})' minikube minikube-m02
```

Observed:

```
minikube:     cpu=8.8%  mem=1.14GiB / 7.715GiB (14.8%)
minikube-m02: cpu=5.0%  mem=1.72GiB / 3.857GiB (44.7%)
```

`MemUsage / MemLimit` is the real per-node fill level. `docker stats` memory includes page cache
and kube-system containers, so it is slightly higher than the Prometheus app-pod working-set sum.

> **Why not use Grafana's node-exporter memory panel for this?** In minikube's Docker driver the
> node-exporter containers see the host's `/proc/meminfo` and CPU counters. Both node-exporter
> instances reported the same host-wide numbers (~48% memory, ~17.6% host CPU). Those panels show
> the **host machine**, not the node container's cgroup usage. For per-node usage use `docker stats`
> (section 4); for per-pod usage use cAdvisor metrics via Prometheus (section 8).

### 5. Node pressure / readiness conditions

```bash
kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}: {range .status.conditions[*]}{.type}={.status} {end}{"\n"}{end}'
```

Expected for a healthy cluster:

```
minikube: MemoryPressure=False DiskPressure=False PIDPressure=False Ready=True
minikube-m02: MemoryPressure=False DiskPressure=False PIDPressure=False Ready=True
```

Any `True` pressure condition or `Ready=False` means the node is in trouble.

### 6. Pod placement and restarts

```bash
kubectl get pods -A -o wide | grep -E 'NAMESPACE|monitoring|nacos|user-api'
```

Check that:

- every pod is `Running` (or `Completed` for the config hook Job) and `READY` matches its
  containers,
- `RESTARTS` is `0` (a restart with `OOMKilled` means the pod's own memory limit is too low —
  this happened to Grafana with a 256Mi limit; see `IMPLEMENTATION-GUIDE.md` §4.8),
- pods are spread over both nodes (the user-api chart uses preferred pod anti-affinity, so its 2
  replicas land one per node).

### 7. Failures, evictions and OOM events

```bash
kubectl get pods -A | grep -E 'Pending|Failed|Evicted|OOM' || echo none
kubectl get events -A | grep -iE 'evict|oom|preempt|failedscheduling' | tail -10 || echo 'no events'
```

Expected: `none` / no events. `Pending` with `FailedScheduling` = requests cannot fit on any
node; `Evicted` / `The node was low on resource: memory` = node-level memory pressure.

### 8. Per-pod memory and CPU from Prometheus (cAdvisor metrics)

Prometheus is at `http://$(minikube ip):30090`. Use `curl` + `python3` for readability:

```bash
IP=$(minikube ip)
# Memory per pod (MiB)
Q='sum by(namespace,pod,node) (container_memory_working_set_bytes{namespace=~"monitoring|nacos|user-api",container!="",container!="POD"}) / 1024 / 1024'
curl -s --get --data-urlencode "query=$Q" "http://$IP:30090/api/v1/query" | python3 -c '
import sys, json
d = json.load(sys.stdin)
for r in sorted(d["data"]["result"], key=lambda x: -float(x["value"][1])):
    m = r["metric"]
    print("  %s/%s [%s] = %.0f MiB" % (m.get("namespace"), m.get("pod"), m.get("node"), float(r["value"][1])))
'

# CPU cores per pod (5m rate)
Q='sum by(namespace,pod,node) (rate(container_cpu_usage_seconds_total{namespace=~"monitoring|nacos|user-api",container!="",container!="POD"}[5m]))'
curl -s --get --data-urlencode "query=$Q" "http://$IP:30090/api/v1/query" | python3 -c '
import sys, json
d = json.load(sys.stdin)
for r in sorted(d["data"]["result"], key=lambda x: -float(x["value"][1])):
    m = r["metric"]
    print("  %s/%s [%s] = %.3f cores" % (m.get("namespace"), m.get("pod"), m.get("node"), float(r["value"][1])))
'

# Memory working set per node (MiB)
Q='sum by(node) (container_memory_working_set_bytes{namespace=~"monitoring|nacos|user-api",container!="",container!="POD"}) / 1024 / 1024'
curl -s --get --data-urlencode "query=$Q" "http://$IP:30090/api/v1/query" | python3 -m json.tool

# How close each pod is to its memory limit (%)
Q='container_memory_working_set_bytes{namespace=~"monitoring|nacos|user-api",container!="",container!="POD"} / on(namespace,pod,container) group_left kube_pod_container_resource_limits{namespace=~"monitoring|nacos|user-api",resource="memory"} * 100'
curl -s --get --data-urlencode "query=$Q" "http://$IP:30090/api/v1/query" | python3 -m json.tool
```

The script `scripts/check-resources.sh` runs the first three queries with clean output. Note the
namespace filter only covers this project's namespaces; drop it (and `sum by(...)`) to see
kube-system too, or use `kubectl describe node` for the scheduler view.

### 9. Host machine

```bash
free -h
df -h /
```

Observed: 30 GiB RAM total, ~14 GiB used, ~16 GiB available; root disk 914G total, 220G used
(24%). With ~11.6 GiB of Docker memory limits across the two minikube nodes, the host has plenty
of room even if both nodes filled up.

### Optional: `kubectl top` (requires metrics-server)

The `metrics-server` addon is not enabled in this cluster, so `kubectl top nodes/pods` will fail
with `Metrics API not available`. Either use the checks above, or enable it:
`minikube addons enable metrics-server`.

---

## How to interpret the numbers — practical thresholds

| Signal | Healthy | Getting tight | Action needed |
|---|---|---|---|
| Node memory usage (`docker stats` `MemPerc`) | < 60% | 60–80% | > 80% |
| Pod memory vs its limit (`working_set / limit`) | < 60% | 60–85% | > 85% — raise limit or lower load |
| Pod restarts with `OOMKilled` in `lastState` | none | occasional | any recurring — raise limit/request |
| Node conditions | all `False`, `Ready=True` | – | any `True`/`NotReady` |
| `Pending` pods / `FailedScheduling` events | none | – | exists — not enough allocatable CPU/memory |
| Eviction / OOM events | none | – | exists — node under pressure |
| CPU per pod vs limit (5m rate) | < 50% | 50–80% | sustained > 80% |

How to read requests vs limits vs actual:

- **actual ≤ request** → well sized for normal operation; limit is burst headroom.
- **actual > request** → scheduler under-reserves (fine but not ideal). Example here: Grafana
  request 256Mi vs actual ~400–440 MiB after browsing dashboards → raise the request to 512Mi.
- **actual near limit** → risk of OOMKill (Grafana at 256Mi limit was exactly this).
- **sum of limits > real node cap** → acceptable only if pods rarely peak together; know which
  pod is the biggest consumer (here Nacos ~667 MiB, then Grafana ~440 MiB).

---

## What to do if a node is not enough

1. **Rebalance across the two nodes** (cheapest, no data loss):
   - Nacos is the largest pod (~667 MiB) and currently lands on the smaller `minikube-m02`.
     Add a node affinity/selector to put it on `minikube` (7.71 GiB), e.g. in the Nacos release
     values:
     ```yaml
     nodeSelector:
       kubernetes.io/hostname: minikube
     ```
     (the vendored chart supports `nodeSelector`), or lower Nacos `JVM_XMX`.
   - Add pod anti-affinity for Prometheus/Grafana or pin them to the larger node if you add more
     workloads to m02.
2. **Give `minikube-m02` more memory** (it was created with 4 GiB). Either add another node or
   recreate it:
   ```bash
   minikube node delete minikube-m02
   minikube node add --memory=6144     # or 8192
   ```
   When the node is removed, its pods are rescheduled, so check everything comes back:
   `kubectl get pods -A -o wide`. Nacos uses embedded non-persistent storage, Prometheus/Grafana
   also have no PVC, so after node recreation run `make deploy-api` (the hook Job re-publishes
   `user-api.yaml` to Nacos) and optionally `make traffic`. The user-api Deployment recreates its
   pods automatically.
3. **Right-size requests/limits** in `deploy/values/*.yaml`:
   - Grafana request 256Mi → 512Mi (matches real usage), keep limit 1Gi.
   - Lower Prometheus `retention` (6h → 2h) if you don't need long history.
   - Keep each pod's limit ≥ 1.5× its observed peak.
4. **Bound memory overcommit on m02**: sum of pod memory limits there is ~4.4 GiB vs 3.86 GiB
   real cap. If you want hard guarantees, lower limits so the sum fits (e.g. Nacos 1200Mi,
   Prometheus 768Mi, Grafana 1Gi), or move one component to the larger node.

---

## When this was checked / how to refresh the baseline

The numbers in this file are a snapshot from the session on 2026-12-25 with the stack in its
current state. Re-run:

```bash
make check-resources
```

and compare against the "Quick answer" table above. Values will drift as Prometheus fills its TSDB
(retention 6h), Grafana caches dashboards, and traffic is generated (`make traffic`).
