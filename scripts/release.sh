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
read -r -p "Choice [1]: " CHOICE
case "${CHOICE:-1}" in
  1) VERSION=$NEXT_PATCH ;;
  2) VERSION=$NEXT_MINOR ;;
  3) VERSION=$NEXT_MAJOR ;;
  q|Q) echo "Cancelled."; exit 0 ;;
  *) echo "Invalid choice" >&2; exit 1 ;;
esac

git tag -a "$VERSION" -m "Release $VERSION"
read -r -p "Push ${VERSION} to origin? [Y/n]: " CONFIRM
if [[ "${CONFIRM:-Y}" =~ ^[Yy]$ ]]; then
  git push origin "$VERSION"
  echo "Pushed. GitHub Actions will build and publish the release."
else
  git tag -d "$VERSION" >/dev/null
  echo "Cancelled. Tag removed."
fi
