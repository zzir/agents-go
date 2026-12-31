#!/usr/bin/env bash
# Run local CI or a single stage shared with GitHub Actions.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off

# Keep the ordinary race suites on SQLite.
PG_DSN="${AGENTS_PG_TEST_DSN:-}"
SDK_PG_DSN="${AGENTS_TEST_PG_DSN:-}"
unset AGENTS_PG_TEST_DSN AGENTS_TEST_PG_DSN

step() { printf '\n\033[1m== %s ==\033[0m\n' "$*"; }

check_frontend() (
  step "Frontend $1"
  cd cmd/agents-server/internal/web/frontend
  npm install --ignore-scripts
  case "$1" in
    build) npm run lint; npm run build ;;
    check) npm run lint; npm run check; exit 0 ;;
    assets) npm run bundle; npm run postbuild ;;
  esac
  gzip -t dist/index.html.gz

  # Audit the same dependency tree that produced the embedded files.
  step "Frontend audit"
  # Retry only registry endpoint failures. A high advisory fails immediately.
  for attempt in 1 2 3; do
    if out=$(npm audit --omit=dev --audit-level=high 2>&1); then
      printf '%s\n' "$out"
      exit 0
    fi
    printf '%s\n' "$out" >&2
    [[ "$out" == *"audit endpoint returned an error"* ]] || exit 1
    if [ "$attempt" -lt 3 ]; then
      echo "npm audit endpoint failed (attempt $attempt/3), retrying" >&2
      sleep $((attempt * 5))
    fi
  done
  echo "npm audit could not reach the advisory endpoint after 3 attempts" >&2
  exit 1
)

# Compare before and after regeneration so a correct uncommitted file passes.
check_output() {
  local file=$1 before after
  shift
  before=$(git hash-object "$file")
  "$@"
  after=$(git hash-object "$file")
  if [ "$before" != "$after" ]; then
    echo "$file is stale. Run '$*' and commit the result." >&2
    git diff -- "$file"
    exit 1
  fi
}

check_openapi() (
  step "OpenAPI spec up to date"
  cd cmd/agents-server
  check_output internal/docs/swagger.yaml go tool swag init --v3.1 -g main.go \
    --parseDependency --parseInternal -o internal/docs --outputTypes yaml --quiet
)

check_types() (
  step "Frontend API types up to date"
  cd cmd/agents-server/internal/web/frontend
  check_output src/lib/apiTypes.gen.ts npm run --silent gen:api
)

start_postgres() {
  step "Start disposable PostgreSQL"
  pg_container=$(docker run --rm -d -p 127.0.0.1::5432 \
    -e POSTGRES_PASSWORD=test -e POSTGRES_DB=agents_test postgres:16-alpine)
  # A forced removal needs -v to delete the image's anonymous data volume.
  trap 'docker rm -fv "$pg_container" >/dev/null' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  # The entrypoint starts a socket-only server during initialization.
  local attempt address
  for ((attempt=0; attempt<60; attempt++)); do
    if docker exec "$pg_container" pg_isready -h 127.0.0.1 -U postgres -d agents_test >/dev/null; then
      address=$(docker port "$pg_container" 5432/tcp)
      PG_DSN="postgres://postgres:test@$address/agents_test?sslmode=disable"
      return
    fi
    sleep 1
  done
  echo "PostgreSQL did not become ready within 60 attempts." >&2
  exit 1
}

check_postgres() (
  local sdk_dsn=${SDK_PG_DSN:-$PG_DSN}
  if [ -n "$sdk_dsn" ]; then
    step "Test SDK sessions on PostgreSQL"
    AGENTS_TEST_PG_DSN="$sdk_dsn" go test -count=1 ./sessions
  else
    step "Test SDK sessions on PostgreSQL (skipped: no test DSN)"
  fi

  if [ -z "$PG_DSN" ]; then
    step "Test agents-server on PostgreSQL (skipped: AGENTS_PG_TEST_DSN unset)"
    return
  fi
  cd cmd/agents-server
  export AGENTS_PG_TEST_DSN="$PG_DSN"
  if [ "$1" = postgres-full ]; then
    step "Test all workbench PostgreSQL suites"
    go test -count=1 ./internal/store ./internal/bridge ./internal/handler ./internal/management ./internal/im/...
    return
  fi

  step "Test PostgreSQL contracts and workbench integration"
  # Include new PostgreSQL-specific tests automatically, plus shared cases
  # for SQL semantics, concurrent writes and one path through each caller.
  local tests=(
    'TestPG.*' 'TestPostgres.*'
    TestCreateSchemaAddsAnIndexToAnOlderDatabase
    TestCreateSchemaFailsOnStaleUniqueIndex
    TestVerifyIndexesAcceptsTheCurrentShapes
    TestApplyImportSkipsOneDocAndLandsTheRest
    TestLookupByMalformedIDIsNotFound
    TestResolveOAuthLoginAdminRules
    TestSearchHistoryQueryShapes
    TestProviderUpdateSerializesConcurrentEdits
    TestTriggerDeliveryAcrossConcurrentEdits
    TestIMDurableQueueAndFragmentRecovery
    TestIMApprovalClaimAndStaleClick
    TestSavePartialTurn_IgnoresASupersededGeneration
    TestMalformedReferenceNamesNothing
    TestSocketToThreadWithTwoInstallations
  )
  local IFS='|'
  go test -count=1 -run "^(${tests[*]})$" ./internal/store ./internal/bridge ./internal/handler ./internal/management ./internal/im
)

case "$#:${1:-}" in
  0:) ;;
  1:--strict)
    for tool in govulncheck golangci-lint; do
      if ! command -v "$tool" >/dev/null; then
        echo "Strict CI requires $tool on PATH." >&2
        exit 1
      fi
    done
    if [ -z "$PG_DSN" ]; then start_postgres; fi
    ;;
  1:postgres|1:postgres-full)
    if [ -z "$PG_DSN" ]; then start_postgres; fi
    check_postgres "$1"
    exit 0
    ;;
  1:frontend) check_frontend build; exit 0 ;;
  1:frontend-check) check_frontend check; exit 0 ;;
  1:assets) check_frontend assets; exit 0 ;;
  1:openapi) check_openapi; exit 0 ;;
  1:types) check_types; exit 0 ;;
  1:generated) check_openapi; check_types; exit 0 ;;
  *) echo "usage: $0 [--strict|postgres|postgres-full|frontend|frontend-check|assets|openapi|types|generated]" >&2; exit 2 ;;
esac

step "Release wiring"
./scripts/release-prep.sh --check

step "Vet SDK"
go vet ./...

step "Build SDK and examples"
go build ./...

step "Test SDK (race)"
go test -race ./...

check_frontend build

step "Vet and test agents-server (race)"
(cd cmd/agents-server && go vet ./... && go test -race ./...)

step "Release binary size"
./scripts/binary-size.sh

check_postgres postgres

step "govulncheck (SDK and agents-server)"
if command -v govulncheck >/dev/null; then
  govulncheck ./...
  (cd cmd/agents-server && govulncheck ./...)
else
  echo "govulncheck not installed; skipping (CI runs it)." >&2
  echo "Install: go install golang.org/x/vuln/cmd/govulncheck@latest" >&2
fi

check_openapi
check_types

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
