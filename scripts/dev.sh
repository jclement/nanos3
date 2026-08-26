#!/usr/bin/env bash
# Development with hot reload on both halves.
#
#   Vite  (5173)  serves the dashboard, hot-reloading React on save, and proxies
#                 /api through to the Go process — same origin, so the session
#                 cookie works exactly as it does in production and there is no
#                 CORS anywhere.
#   air   (9000)  rebuilds and restarts the Go binary whenever a .go file
#                 changes.
#
# Open the Vite URL, not the Go one: the Go process serves whatever bundle was
# last built into web/dist, which during development is stale by design.
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${NANOS3_DEV_DATA:-./tmp/data}
PORT=${NANOS3_DEV_PORT:-9000}
UI_PORT=${NANOS3_DEV_UI_PORT:-5173}
mkdir -p "$DATA" bin

if [ ! -d web/node_modules ]; then
	echo "installing web dependencies…"
	(cd web && bun install)
fi

# One process group, so Ctrl-C takes both down and neither is left holding a
# port on the next run.
pids=()
cleanup() {
	trap - INT TERM EXIT
	for pid in "${pids[@]:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

echo "nanos3 dev"
echo "  dashboard  http://localhost:${UI_PORT}/admin   (hot reload)"
echo "  api        http://localhost:${PORT}"
echo "  data       ${DATA}"
echo

(cd web && bun run dev --port "$UI_PORT" --strictPort) &
pids+=($!)

# air watches .go files; the build command mirrors `mise run build` minus the
# frontend, which Vite is serving instead.
air \
	--build.cmd "go build -o bin/nanos3 ." \
	--build.bin "./bin/nanos3" \
	--build.args_bin "--data,${DATA},--listen,:${PORT},--metrics,--log-level,debug" \
	--build.include_ext "go" \
	--build.exclude_dir "web,bin,tmp,dist,node_modules" \
	--build.stop_on_error "false" \
	--misc.clean_on_exit "false" &
pids+=($!)

wait
