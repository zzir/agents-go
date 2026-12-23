#!/usr/bin/env bash
# Run all checks locally, or just the stages shared with GitHub Actions.
#   ./scripts/ci.sh [frontend|generated]
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off

# Keep the ordinary race suites on SQLite. An explicit SDK DSN takes priority.
PG_DSN="${AGENTS_PG_TEST_DSN:-}"
SDK_PG_DSN="${AGENTS_TEST_PG_DSN:-$PG_DSN}"
unset AGENTS_PG_TEST_DSN AGENTS_TEST_PG_DSN

step() { printf '\n\033[1m== %s ==\033[0m\n' "$*"; }

# Exercise both local entry points without fetching packages. An install hook
# must never run, while postbuild must still compress the assets.
frontend_smoke() (
  cd cmd/agents-server
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  mkdir -p "$tmp/internal/web/frontend"
  cp Makefile "$tmp/"
  cp internal/web/embed.go "$tmp/internal/web/"
  cd "$tmp"
  export npm_config_offline=true
  cat > internal/web/frontend/package.json <<'EOF'
{
  "private": true,
  "scripts": {
    "postinstall": "echo 'unexpected install hook' >&2 && exit 1",
    "build": "touch index.html",
    "postbuild": "gzip index.html"
  }
}
EOF

  make frontend
  gzip -d internal/web/frontend/index.html.gz
  go generate internal/web/embed.go
  gzip -t internal/web/frontend/index.html.gz
)

check_frontend() (
  step "Frontend build commands (offline)"
  frontend_smoke

  step "Frontend build"
  cd cmd/agents-server/internal/web/frontend
  npm install --ignore-scripts
  npm run lint
  npm run build
  gzip -t dist/index.html.gz

  step "Frontend audit"
  # Retry only a registry endpoint failure. A high advisory fails immediately.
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

check_generated() (
  step "OpenAPI spec and frontend types"
  cd cmd/agents-server
  check_output internal/docs/swagger.yaml go tool swag init --v3.1 -g main.go \
    --parseDependency --parseInternal -o internal/docs --outputTypes yaml --quiet
  cd internal/web/frontend
  check_output src/lib/apiTypes.gen.ts npm run --silent gen:api
)

if [ "$#" -gt 0 ]; then
  case "$#:$1" in
    1:frontend) check_frontend ;;
    1:generated) check_generated ;;
    *) echo "usage: $0 [frontend|generated]" >&2; exit 2 ;;
  esac
  exit 0
fi

step "Release wiring"
./scripts/release.sh check

step "Vet SDK"
go vet ./...

step "Build SDK and examples"
go build ./...

step "Test SDK (race)"
go test -race ./...

check_frontend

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

check_generated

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
