#!/usr/bin/env bash
# Generates some demo traffic against the user API so Grafana has data.
# Usage: ./scripts/traffic.sh [seconds]
set -euo pipefail

IP="${MINIKUBE_IP:-$(minikube ip)}"
API="http://${IP}:30080"
DURATION="${1:-60}"

echo "Sending traffic to ${API} for ${DURATION}s (Ctrl-C to stop)..."
end=$((SECONDS + DURATION))
while [ "$SECONDS" -lt "$end" ]; do
  curl -s -o /dev/null "${API}/api/v1/users"
  curl -s -o /dev/null "${API}/api/v1/users/1"
  curl -s -o /dev/null "${API}/api/v1/users/999999"
  curl -s -o /dev/null "${API}/api/v1/users/not-a-number"
  sleep 0.3
done
echo "Done."
