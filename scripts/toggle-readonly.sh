#!/usr/bin/env bash
# Toggles features.read_only in the Nacos config while preserving every other
# value (including the DB password). Usage: ./scripts/toggle-readonly.sh true|false
set -euo pipefail

VALUE="${1:-}"
case "$VALUE" in
  true|false) ;;
  *) echo "Usage: $0 true|false" >&2; exit 1 ;;
esac

IP="${MINIKUBE_IP:-$(minikube ip)}"
NACOS="http://${IP}:30000"
DATA_ID="${NACOS_DATA_ID:-user-api.yaml}"
GROUP="${NACOS_GROUP:-DEFAULT_GROUP}"
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

curl -fsS -m 10 --get "${NACOS}/nacos/v1/cs/configs" \
  --data-urlencode "dataId=${DATA_ID}" --data-urlencode "group=${GROUP}" > "$TMP"

if ! grep -qE '^[[:space:]]*read_only:' "$TMP"; then
  echo "ERROR: features.read_only not found in Nacos config ${GROUP}/${DATA_ID}" >&2
  exit 1
fi

sed -i -E "s/^([[:space:]]*read_only:[[:space:]]*).*/\\1${VALUE}/" "$TMP"

curl -fsS -m 10 -X POST "${NACOS}/nacos/v1/cs/configs" \
  --data-urlencode "dataId=${DATA_ID}" \
  --data-urlencode "group=${GROUP}" \
  --data-urlencode "type=yaml" \
  --data-urlencode "content@${TMP}"
echo
echo "features.read_only=${VALUE} published to Nacos ${GROUP}/${DATA_ID}"
