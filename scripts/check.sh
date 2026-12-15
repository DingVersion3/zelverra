#!/usr/bin/env bash
# Runs the checks CI runs, so a push doesn't fail there. Run it from the
# repo root before every push:
#
#   scripts/check.sh
#
# It regenerates sqlc output and the TypeScript bindings and fails if
# either changed, like CI does. It skips the secret scan and the
# three-platform app builds; gitleaks runs here when it is installed.
set -euo pipefail
cd "$(dirname "$0")/.."

step() { printf '\n== %s\n' "$1"; }

step "gofmt"
unformatted=$(gofmt -l $(git ls-files '*.go'))
if [ -n "$unformatted" ]; then
  echo "These files need gofmt:"; echo "$unformatted"; exit 1
fi

step "sqlc output is up to date"
sqlc diff

# main.go embeds frontend/dist, so vet needs the folder to exist.
made_dist=""
if [ ! -d frontend/dist ]; then
  mkdir -p frontend/dist && touch frontend/dist/.keep && made_dist=1
fi
cleanup() { if [ -n "$made_dist" ]; then rm -rf frontend/dist; fi; }
trap cleanup EXIT

step "go vet"
go vet ./...

step "go test"
go test -race ./internal/... ./tools/...

step "bindings match the services"
wails3 task common:generate:bindings >/dev/null
git diff --exit-code -- frontend/bindings

step "frontend build"
npm --prefix frontend run build

if command -v actionlint >/dev/null; then
  step "workflows"
  actionlint
fi

if command -v gitleaks >/dev/null; then
  step "secret scan"
  gitleaks git --no-banner .
fi

printf '\nAll checks passed.\n'
