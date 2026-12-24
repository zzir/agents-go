#!/usr/bin/env bash
# Exercise local CI and its standalone stages without touching a real database.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp"/{bin,scripts,cmd/agents-server/internal/web/frontend}
cp scripts/ci.sh "$tmp/scripts/"
cd "$tmp"
unset AGENTS_PG_TEST_DSN AGENTS_TEST_PG_DSN
export TRACE="$tmp/trace"

# Isolate PATH so installed tools cannot satisfy a missing prerequisite.
ln -s /bin/bash bin/bash
ln -s "$(command -v dirname)" bin/dirname
cat > bin/stub <<'STUB'
#!/bin/bash
set -eu
tool=${0##*/}
echo "$tool $*${AGENTS_PG_TEST_DSN:+ pg=$AGENTS_PG_TEST_DSN}${AGENTS_TEST_PG_DSN:+ sdk=$AGENTS_TEST_PG_DSN}" >> "$TRACE"
case "$tool $*" in
  "docker run "*'127.0.0.1::5432 '*'postgres:16-alpine') echo temporary-db ;;
  "docker exec temporary-db pg_isready -h 127.0.0.1 "*) exit "${NOT_READY:-0}" ;;
  "docker port temporary-db 5432/tcp") echo 127.0.0.1:49152 ;;
  "go test -race ./...") exit "${FAIL_RACE:-0}" ;;
  "npm run lint") exit "${FAIL_LINT:-0}" ;;
esac
STUB
chmod +x bin/stub
for tool in docker go npm git gzip sleep; do ln -s stub "bin/$tool"; done
ln -s ../bin/stub scripts/release-prep.sh
ln -s ../bin/stub scripts/binary-size.sh

run_ci() {
  : > "$TRACE"
  PATH="$tmp/bin" ./scripts/ci.sh "$@" >output 2>&1
}

trap 'cat output "$TRACE" >&2' ERR
for tool in govulncheck golangci-lint; do
  if run_ci --strict; then exit 1; fi
  grep -q "requires $tool" output
  test ! -s "$TRACE"
  ln -s stub "bin/$tool"
done

run_ci --strict
dsn='postgres://postgres:test@127.0.0.1:49152/agents_test?sslmode=disable'
grep -Fxq "go test -count=1 ./sessions sdk=$dsn" "$TRACE"
grep -Fxq "go test -count=1 ./internal/store ./internal/bridge ./internal/handler ./internal/im/... pg=$dsn" "$TRACE"
grep -Fxq 'docker rm -f temporary-db' "$TRACE"

if FAIL_RACE=1 run_ci --strict; then exit 1; fi
grep -Fxq 'docker rm -f temporary-db' "$TRACE"
if NOT_READY=1 run_ci --strict; then exit 1; fi
grep -q 'did not become ready' output
grep -Fxq 'docker rm -f temporary-db' "$TRACE"

AGENTS_PG_TEST_DSN=server AGENTS_TEST_PG_DSN=sdk run_ci --strict
grep -Fxq 'go test -race ./...' "$TRACE"
grep -Fxq 'go test -count=1 ./sessions sdk=sdk' "$TRACE"
grep -Fxq 'go test -count=1 ./internal/store ./internal/bridge ./internal/handler ./internal/im/... pg=server' "$TRACE"
if grep -q '^docker ' "$TRACE"; then exit 1; fi

run_ci
if grep -Eq '^docker |^go test -count=1' "$TRACE"; then exit 1; fi
for stage in frontend frontend-check assets openapi types generated; do
  run_ci "$stage"
  if grep -Eq '^release-prep|^go test |^docker ' "$TRACE"; then exit 1; fi
  case "$stage" in
    frontend)
      grep -Fxq 'npm run build' "$TRACE"
      grep -Fxq 'gzip -t dist/index.html.gz' "$TRACE"
      grep -Fxq 'npm audit --omit=dev --audit-level=high' "$TRACE"
      ;;
    frontend-check)
      grep -Fxq 'npm run check' "$TRACE"
      if grep -Eq '^npm (audit|run build)' "$TRACE"; then exit 1; fi
      ;;
    assets)
      grep -Fxq 'npm run bundle' "$TRACE"
      grep -Fxq 'npm run postbuild' "$TRACE"
      grep -Fxq 'gzip -t dist/index.html.gz' "$TRACE"
      grep -Fxq 'npm audit --omit=dev --audit-level=high' "$TRACE"
      if grep -Eq '^npm run (check|lint|build)$' "$TRACE"; then exit 1; fi
      ;;
    openapi) grep -q '^go tool swag ' "$TRACE" ;;
    types) grep -Fxq 'npm run --silent gen:api' "$TRACE" ;;
    generated) grep -q '^go tool swag ' "$TRACE"; grep -Fxq 'npm run --silent gen:api' "$TRACE" ;;
  esac
done
if FAIL_LINT=1 run_ci frontend; then exit 1; fi
if run_ci --strict frontend; then exit 1; fi
test ! -s "$TRACE"
