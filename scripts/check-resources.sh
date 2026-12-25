#!/usr/bin/env bash
# Checks whether the minikube nodes have enough CPU/memory/disk for this stack.
# Prints Kubernetes capacity, real Docker cgroup limits per node, pod
# requests/limits, live per-pod usage from Prometheus, and health signals.
set -uo pipefail

IP="${MINIKUBE_IP:-$(minikube ip 2>/dev/null || true)}"
PROM="http://${IP}:30090"
NS_REGEX='monitoring|nacos|user-api'

section() { printf '\n\033[1;34m== %s ==\033[0m\n' "$*"; }
prom_query() {
  # $1 = PromQL, prints "<name> = <value>" lines via the python snippet in caller
  local enc
  enc=$(python3 -c "import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))" "$1")
  curl -fsS -m 8 "${PROM}/api/v1/query?query=${enc}" 2>/dev/null
}

section "1. Kubernetes node capacity (what the scheduler sees)"
kubectl get nodes -o custom-columns='NAME:.metadata.name,CPU:.status.capacity.cpu,MEMORY:.status.capacity.memory,ALLOC_CPU:.status.allocatable.cpu,ALLOC_MEM:.status.allocatable.memory,PODS:.status.allocatable.pods' 2>/dev/null || echo "kubectl failed"

section "2. Kubernetes scheduled requests / limits per node"
for n in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}' 2>/dev/null); do
  echo "--- $n ---"
  kubectl describe node "$n" 2>/dev/null | sed -n '/Allocated resources:/,/Events:/p' | grep -E "Resource|cpu|memory|ephemeral-storage" || true
done

section "3. Real Docker cgroup limits of the minikube node containers"
for n in minikube minikube-m02; do
  docker inspect -f '{{.Name}} {{.HostConfig.Memory}} {{.HostConfig.CpuQuota}} {{.HostConfig.CpuPeriod}}' "$n" 2>/dev/null \
    | awk '{printf "%s: MemLimit=%.2f GiB (%s bytes) CpuQuota=%s CpuPeriod=%s\n", $1, $2/1073741824, $2, $3, $4}'
done
if ! docker inspect minikube >/dev/null 2>&1; then echo "docker inspect failed (node names may differ)"; fi

section "4. Live Docker usage of the node containers (real per-node usage)"
docker stats --no-stream --format '{{.Name}}: cpu={{.CPUPerc}} mem={{.MemUsage}} ({{.MemPerc}})' minikube minikube-m02 2>/dev/null || echo "docker stats failed"

section "5. Node conditions (pressure / readiness)"
kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}: {range .status.conditions[*]}{.type}={.status} {end}{"\n"}{end}' 2>/dev/null || true

section "6. Workload placement and restarts"
kubectl get pods -A -o wide 2>/dev/null | awk 'NR==1 || ($1 ~ /^(monitoring|nacos|user-api)$/ && $4 != "Completed")' || true

section "7. Pending / failed / evicted pods and eviction/OOM events"
BAD=$(kubectl get pods -A --no-headers 2>/dev/null | grep -E "Pending|Failed|Evicted|OOM" || true)
if [ -n "$BAD" ]; then echo "$BAD"; else echo "none"; fi
EV=$(kubectl get events -A 2>/dev/null | grep -iE "evict|oom|preempt|failedscheduling" | tail -10 || true)
if [ -n "$EV" ]; then echo "$EV"; else echo "no eviction/OOM/scheduling-failure events"; fi

section "8. Per-pod memory (MiB) and CPU (cores) from Prometheus"
if [ -n "$IP" ] && [ "${SKIP_PROM:-0}" != "1" ]; then
  MEMQ="sum by(namespace,pod,node) (container_memory_working_set_bytes{namespace=~\"${NS_REGEX}\",container!=\"\",container!=\"POD\"}) / 1024 / 1024"
  CPUQ="sum by(namespace,pod,node) (rate(container_cpu_usage_seconds_total{namespace=~\"${NS_REGEX}\",container!=\"\",container!=\"POD\"}[5m]))"
  echo "-- memory (MiB) --"
  prom_query "$MEMQ" | python3 -c '
import sys, json
d = json.load(sys.stdin)
rows = [(r["metric"].get("namespace"), r["metric"].get("pod"), r["metric"].get("node"), float(r["value"][1])) for r in d["data"]["result"]]
for ns, pod, node, v in sorted(rows, key=lambda x: -x[3]):
    print(f"  {ns}/{pod} [{node}] = {v:.0f} MiB")
' 2>/dev/null || echo "  Prometheus not reachable at ${PROM} (set SKIP_PROM=1 to skip)"
  echo "-- CPU (cores, 5m rate) --"
  prom_query "$CPUQ" | python3 -c '
import sys, json
d = json.load(sys.stdin)
rows = [(r["metric"].get("namespace"), r["metric"].get("pod"), r["metric"].get("node"), float(r["value"][1])) for r in d["data"]["result"]]
for ns, pod, node, v in sorted(rows, key=lambda x: -x[3]):
    print(f"  {ns}/{pod} [{node}] = {v:.3f}")
' 2>/dev/null || true
  echo "-- memory working set per node (MiB, app namespaces incl. kube-system not counted) --"
  prom_query "sum by(node) (container_memory_working_set_bytes{namespace=~\"${NS_REGEX}\",container!=\"\",container!=\"POD\"}) / 1024 / 1024" | python3 -c '
import sys, json
d = json.load(sys.stdin)
for r in d["data"]["result"]:
    node = r["metric"].get("node")
    val = float(r["value"][1])
    print("  %s = %.0f MiB" % (node, val))
' 2>/dev/null || true
else
  echo "skipped (no minikube IP or SKIP_PROM=1)"
fi

section "9. Host machine"
free -h 2>/dev/null | head -2 || true
df -h / 2>/dev/null | tail -1 || true

section "Summary hints"
cat <<'HINTS'
  - If a node's real memory usage from "docker stats" is above ~75% or pods are
    OOMKilled/Evicted, the node is tight.
  - kubelet reports the host's CPU/memory (4 CPU / 32GiB) while Docker cgroup
    limits (section 3) are the real per-node caps; trust docker stats.
  - CPU usage is low when per-pod CPU cores (section 8) are well below limits.
HINTS
