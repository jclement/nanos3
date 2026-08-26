#!/usr/bin/env bash
# Run nanos3 against a throwaway data directory, so a dev instance is never one
# typo away from a real one.
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${NANOS3_DEV_DATA:-./tmp/data}
PORT=${NANOS3_DEV_PORT:-9000}
mkdir -p "$DATA"

go build -o bin/nanos3 .
echo "nanos3 dev  ->  http://localhost:${PORT}/admin   (data: ${DATA})"
exec ./bin/nanos3 --data "$DATA" --listen ":${PORT}" --metrics --log-level debug "$@"
