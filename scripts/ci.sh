#!/usr/bin/env bash
# Run the same checks as .github/workflows/ci.yml locally.
#
#   ./scripts/ci.sh
#
# Two things make local runs differ from CI unless handled:
#   1. go.work (gitignored) — CI builds each module standalone, so we disable it.
#   2. CI runs on Linux — for a faithful OS match, run this script inside the
#      golang image:  docker run --rm -v "$PWD":/src -w /src golang:1.27 ./scripts/ci.sh
set -euo pipefail
cd "$(dirname "$0")/.."

export GOWORK=off
# Keep the ordinary race suites on SQLite. An explicit SDK DSN takes priority.
PG_DSN="${AGENTS_PG_TEST_DSN:-}"
SDK_PG_DSN="${AGENTS_TEST_PG_DSN:-$PG_DSN}"
unset AGENTS_PG_TEST_DSN AGENTS_TEST_PG_DSN

step() { printf '\n\033[1m== %s ==\033[0m\n' "$*"; }

step "Release wiring"
./scripts/release-prep.sh --check

step "Vet SDK"
go vet ./...

step "Build SDK and examples"
go build ./...

step "Test SDK (race)"
go test -race ./...

step "Frontend build"
(cd cmd/agents-server/internal/web/frontend && npm install --ignore-scripts && npm run lint && npm run build)

step "Frontend audit"
# The lockfile is deliberately not committed, so the installed tree is what
# gets audited — high and above fails, here as in CI. `npm audit` calls the
# registry's bulk advisory endpoint; a transient failure there makes npm retry
# the retired *quick* endpoint, which 400s with "Invalid package tree" whatever
# the tree holds — so retry to ride out a blip. A real high+ advisory carries no
# endpoint error and fails at once.
(
  cd cmd/agents-server/internal/web/frontend
  for attempt in 1 2 3; do
    if out=$(npm audit --omit=dev --audit-level=high 2>&1); then
      printf '%s\n' "$out"; exit 0
    fi
    printf '%s\n' "$out"
    if printf '%s\n' "$out" | grep -q 'audit endpoint returned an error'; then
      echo "npm audit bulk endpoint failed (attempt ${attempt}/3); retrying" >&2
      sleep $((attempt * 5)); continue
    fi
    exit 1
  done
  echo "npm audit could not reach the bulk advisory endpoint after 3 attempts" >&2
  exit 1
)

step "Vet and test agents-server (race)"
(cd cmd/agents-server && go vet ./... && go test -race ./...)

step "Release binary size"
./scripts/binary-size.sh

# Point both suites at a disposable database with schema creation privileges.
#   docker run -d -e POSTGRES_PASSWORD=test -e POSTGRES_DB=agents_test -p 54329:5432 postgres:16-alpine
#   AGENTS_PG_TEST_DSN='postgres://postgres:test@localhost:54329/agents_test?sslmode=disable' ./scripts/ci.sh
if [ -n "$SDK_PG_DSN" ]; then
  step "Test SDK sessions on PostgreSQL"
  AGENTS_TEST_PG_DSN="$SDK_PG_DSN" go test -count=1 ./sessions
else
  step "Test SDK sessions on PostgreSQL (skipped: no test DSN)"
fi

if [ -n "$PG_DSN" ]; then
  step "Test agents-server store, bridge, handler and IM on PostgreSQL"
  (cd cmd/agents-server && AGENTS_PG_TEST_DSN="$PG_DSN" go test -count=1 ./internal/store ./internal/bridge ./internal/handler ./internal/im/...)
else
  step "Test agents-server on PostgreSQL (skipped: AGENTS_PG_TEST_DSN unset)"
fi

step "govulncheck (SDK and agents-server)"
if command -v govulncheck >/dev/null; then
  govulncheck ./...
  (cd cmd/agents-server && govulncheck ./...)
else
  echo "govulncheck not installed; skipping (CI runs it)." >&2
  echo "Install: go install golang.org/x/vuln/cmd/govulncheck@latest" >&2
fi

step "OpenAPI spec up to date"
# Stale means "regenerating changes the file" — compared by content (not by
# `git diff`, which would also fail on a fresh regeneration that simply is not
# committed yet), so this passes on a dirty tree whose spec is current.
(cd cmd/agents-server \
  && before=$(git hash-object internal/docs/swagger.yaml) \
  && go tool swag init --v3.1 -g main.go --parseDependency --parseInternal -o internal/docs --outputTypes yaml --quiet \
  && after=$(git hash-object internal/docs/swagger.yaml) \
  && [ "$before" = "$after" ]) || {
  echo "internal/docs is stale — run 'make openapi' in cmd/agents-server and commit the result." >&2
  exit 1
}

# The frontend's generated API types must match that spec, by the same
# hash-compare rule.
(cd cmd/agents-server/internal/web/frontend \
  && before=$(git hash-object src/lib/apiTypes.gen.ts) \
  && npm run --silent gen:api \
  && after=$(git hash-object src/lib/apiTypes.gen.ts) \
  && [ "$before" = "$after" ]) || {
  echo "src/lib/apiTypes.gen.ts is stale — run 'npm run gen:api' in the frontend and commit the result." >&2
  exit 1
}

step "golangci-lint (lint + gofmt/goimports)"
if command -v golangci-lint >/dev/null; then
  # Other worktrees share the same linter lock. Wait for it without disabling it.
  golangci-lint run --allow-serial-runners
  (cd cmd/agents-server && golangci-lint run --allow-serial-runners)
else
  echo "golangci-lint not installed; skipping lint AND format checks (CI runs them)." >&2
  echo "Install: brew install golangci-lint" >&2
fi

printf '\n\033[1;32mAll CI checks passed.\033[0m\n'
