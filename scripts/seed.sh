#!/usr/bin/env bash
# Give a running dev instance some buckets, keys and traffic, so the dashboard
# has real numbers on it. Assumes `mise run dev` is already up.
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${NANOS3_DEV_DATA:-./tmp/data}
PORT=${NANOS3_DEV_PORT:-9000}
BASE="http://localhost:${PORT}"
JAR=$(mktemp)
trap 'rm -f "$JAR"' EXIT

if ! PASSWORD=$(cat "${DATA}/.nanos3/admin-password" 2>/dev/null); then
  echo "no admin password at ${DATA}/.nanos3 — is 'mise run dev' running?" >&2
  exit 1
fi

curl -sf -c "$JAR" -X POST -H "Origin: ${BASE}" \
  --data-urlencode "password=${PASSWORD}" "${BASE}/admin/login" -o /dev/null

create() { # name, maxSize, retain, appendOnly
  curl -s -b "$JAR" -X POST -H "Origin: ${BASE}" \
    -d "name=$1&maxSize=$2&retain=$3${4:+&appendOnly=1}" "${BASE}/admin/buckets"
}

echo "creating buckets…"
OUT=$(create photos 200GB 30d)
create backups 1TiB 90d yes >/dev/null
create scratch 0 0 >/dev/null

KEY=$(grep -oE 'NANO[A-Z2-7]{16}' <<<"$OUT" | head -1)
SECRET=$(grep -oE 'data-copy="[A-Za-z0-9_-]{40}"' <<<"$OUT" | head -1 | sed 's/data-copy="//;s/"//')

if ! command -v rclone >/dev/null; then
  echo "rclone not installed — buckets created, but no traffic generated."
  exit 0
fi

echo "uploading sample objects…"
TMP=$(mktemp -d); trap 'rm -rf "$TMP"; rm -f "$JAR"' EXIT
for i in $(seq 1 14); do head -c $((RANDOM * 300 + 4096)) /dev/urandom > "$TMP/file-$i.bin"; done
rclone --s3-provider Other --s3-endpoint "$BASE" --s3-force-path-style --s3-region us-east-1 \
  --s3-access-key-id "$KEY" --s3-secret-access-key "$SECRET" \
  copy "$TMP" :s3:photos/2026/ 2>&1 | grep -v NOTICE || true

echo
echo "done — open ${BASE}/admin  (password: ${PASSWORD})"
