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
# The PostgreSQL DSN reaches the PostgreSQL step only: every other step runs the
# suites on SQLite, as CI does (testdb.New switches on the variable).
PG_DSN="${AGENTS_PG_TEST_DSN:-}"
unset AGENTS_PG_TEST_DSN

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

# CI runs the store, bridge and handler suites on PostgreSQL too (a service
# container); a test whose fixture is SQLite-shaped skips itself there
# (testdb.SkipOnPostgres). Locally it takes a server: set AGENTS_PG_TEST_DSN
# to run it, else the step is skipped.
#   docker run -d -e POSTGRES_PASSWORD=test -e POSTGRES_DB=agents_test -p 54329:5432 postgres:16-alpine
#   AGENTS_PG_TEST_DSN='postgres://postgres:test@localhost:54329/agents_test?sslmode=disable' ./scripts/ci.sh
if [ -n "$PG_DSN" ]; then
  step "Test agents-server store, bridge and handler on PostgreSQL"
  (cd cmd/agents-server && AGENTS_PG_TEST_DSN="$PG_DSN" go test ./internal/store/ ./internal/bridge/ ./internal/handler/)
else
  step "Test agents-server on PostgreSQL (skipped: AGENTS_PG_TEST_DSN unset)"
fi

step "govulncheck"
if command -v govulncheck >/dev/null; then
  govulncheck ./...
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
  golangci-lint run
  (cd cmd/agents-server && golangci-lint run)
else
  echo "golangci-lint not installed; skipping lint AND format checks (CI runs them)." >&2
  echo "Install: brew install golangci-lint" >&2
fi

printf '\n\033[1;32mAll CI checks passed.\033[0m\n'
