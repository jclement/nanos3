#!/usr/bin/env bash
# Give a running dev instance some buckets, keys and traffic, so the dashboard
# has real numbers on it. Assumes `mise run dev` is already up.
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${NANOS3_DEV_DATA:-./tmp/data}
PORT=${NANOS3_DEV_PORT:-9000}
BASE="http://localhost:${PORT}"
API="${BASE}/admin/api/v1"
JAR=$(mktemp)
TMP=$(mktemp -d)
trap 'rm -rf "$TMP" "$JAR"' EXIT

if ! PASSWORD=$(cat "${DATA}/.nanos3/admin-password" 2>/dev/null); then
	echo "no admin password at ${DATA}/.nanos3 — is 'mise run dev' running?" >&2
	exit 1
fi

json() { # method, path, body
	curl -sf -b "$JAR" -c "$JAR" -X "$1" \
		-H "Origin: ${BASE}" -H "Content-Type: application/json" \
		${3:+--data "$3"} "${API}$2"
}

json POST /session "{\"password\":\"${PASSWORD}\"}" >/dev/null

echo "creating buckets…"
json POST /buckets '{"name":"photos","maxSize":"200GB","retain":"30d"}' >/dev/null
json POST /buckets '{"name":"backups","maxSize":"1TiB","retain":"90d","appendOnly":true}' >/dev/null
json POST /buckets '{"name":"scratch","maxSize":"0","retain":"0"}' >/dev/null

# Buckets no longer come with credentials, so mint them here — one per role, so
# the dashboard shows all three.
echo "minting keys…"
RW=$(json POST /buckets/photos/keys '{"role":"rw","label":"the laptop"}')
json POST /buckets/photos/keys '{"role":"ro","label":"the dashboard TV"}' >/dev/null
json POST /buckets/backups/keys '{"role":"append","label":"the backup box"}' >/dev/null

KEY=$(sed -n 's/.*"id":"\([^"]*\)".*/\1/p' <<<"$RW")
SECRET=$(sed -n 's/.*"secret":"\([^"]*\)".*/\1/p' <<<"$RW")

if ! command -v rclone >/dev/null; then
	echo "rclone not installed — buckets and keys created, but no traffic generated."
	exit 0
fi

echo "uploading sample objects…"
for i in $(seq 1 14); do head -c $((RANDOM * 300 + 4096)) /dev/urandom >"$TMP/file-$i.bin"; done
rclone --s3-provider Other --s3-endpoint "$BASE" --s3-force-path-style --s3-region earth-1 \
	--s3-access-key-id "$KEY" --s3-secret-access-key "$SECRET" \
	copy "$TMP" :s3:photos/2026/ 2>&1 | grep -v NOTICE || true

echo
echo "done — open the Vite URL from 'mise run dev'  (password: ${PASSWORD})"
