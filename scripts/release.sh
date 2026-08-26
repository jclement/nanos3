#!/usr/bin/env bash
# Interactive release: pick a bump, tag it, push it. CI does the rest.
set -euo pipefail
cd "$(dirname "$0")/.."

if [ -n "$(git status --porcelain)" ]; then
  echo "working tree is dirty — commit or stash first" >&2
  exit 1
fi

CURRENT=$(git describe --tags --abbrev=0 2>/dev/null || echo "v0.0.0")
IFS='.' read -r MAJOR MINOR PATCH <<<"${CURRENT#v}"
NEXT_PATCH="v${MAJOR}.${MINOR}.$((PATCH + 1))"
NEXT_MINOR="v${MAJOR}.$((MINOR + 1)).0"
NEXT_MAJOR="v$((MAJOR + 1)).0.0"

echo "Current version: ${CURRENT}"
echo
echo "  1) patch  -> ${NEXT_PATCH}"
echo "  2) minor  -> ${NEXT_MINOR}"
echo "  3) major  -> ${NEXT_MAJOR}"
echo "  q) quit"
echo
# `read` returns non-zero on EOF and zero on a bare Enter, and the difference
# matters: piping this script input (or running it from something with no tty)
# used to fall through to the defaults and push a tag nobody asked for. Pressing
# Enter still means "patch"; reaching EOF now means stop.
if ! read -r -p "Choice [1]: " CHOICE; then
  echo >&2
  echo "no input (stdin closed) — refusing to pick a version on your behalf" >&2
  exit 1
fi
case "${CHOICE:-1}" in
  1) VERSION=$NEXT_PATCH ;;
  2) VERSION=$NEXT_MINOR ;;
  3) VERSION=$NEXT_MAJOR ;;
  q|Q) echo "Cancelled."; exit 0 ;;
  *) echo "Invalid choice" >&2; exit 1 ;;
esac

git tag -a "$VERSION" -m "Release $VERSION"
if ! read -r -p "Push ${VERSION} to origin? [Y/n]: " CONFIRM; then
  echo >&2
  echo "no input (stdin closed) — not pushing ${VERSION}" >&2
  git tag -d "$VERSION" >/dev/null
  exit 1
fi
if [[ "${CONFIRM:-Y}" =~ ^[Yy]$ ]]; then
  git push origin "$VERSION"
  echo "Pushed. GitHub Actions will build and publish the release."
else
  git tag -d "$VERSION" >/dev/null
  echo "Cancelled. Tag removed."
fi
