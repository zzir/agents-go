#!/usr/bin/env bash
# Exercise local CI and its standalone stages without touching a real database.
set -Eeuo pipefail
cd "$(dirname "$0")/.."
internal=$PWD/cmd/agents-server/internal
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
  "docker run "*'127.0.0.1::5432 '*'postgres:16-alpine')
    if [[ ${FAIL_START:-0} == 1 ]]; then exit 1; fi
    echo temporary-db ;;
  "docker exec temporary-db pg_isready -h 127.0.0.1 "*)
    if [[ ${CANCEL_START:-0} == 1 ]]; then kill -TERM "$PPID"; fi
    exit "${NOT_READY:-0}" ;;
  "docker port temporary-db 5432/tcp") echo 127.0.0.1:49152 ;;
  "go test -race ./...") exit "${FAIL_RACE:-0}" ;;
  "go test -count=1 "*"./internal/store "*) exit "${FAIL_PG:-0}" ;;
  "npm run lint") exit "${FAIL_LINT:-0}" ;;
esac
STUB
chmod +x bin/stub
for tool in docker go npm git gzip sleep make; do ln -s stub "bin/$tool"; done
ln -s ../bin/stub scripts/release-prep.sh
ln -s ../bin/stub scripts/binary-size.sh

run_ci() {
  : > "$TRACE"
  PATH="$tmp/bin" ./scripts/ci.sh "$@" >output 2>&1
}

assert_postgres_cleanup() {
  # Remove only the container we started and its anonymous data volume, once.
  test "$(grep -E '^docker (rm|volume|system) ' "$TRACE")" = 'docker rm -fv temporary-db'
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
pattern=$(awk '$1 == "go" && $4 == "-run" {print $5}' "$TRACE")
focused="go test -count=1 -run $pattern ./internal/store ./internal/bridge ./internal/handler ./internal/management ./internal/im"
full="go test -count=1 ./internal/store ./internal/bridge ./internal/handler ./internal/management ./internal/im/..."
grep -Fxq "go test -count=1 ./sessions sdk=$dsn" "$TRACE"
grep -Fxq "$focused pg=$dsn" "$TRACE"
assert_postgres_cleanup

# go test accepts a pattern that matches nothing. Catch renamed shared cases.
[[ TestPGNewCase =~ $pattern && TestPostgresNewCase =~ $pattern ]]
sed -nE 's/^func (Test[[:alnum:]_]+)\(.*/\1/p' "$internal"/{store,bridge,handler,im}/*_test.go |
  grep -E "$pattern" | grep -Ev '^Test(PG|Postgres)' > shared
test "$(wc -l < shared)" -eq 14
for name in TestApplyImportSkipsOneDocAndLandsTheRest TestSavePartialTurn_IgnoresASupersededGeneration \
  TestMalformedReferenceNamesNothing TestSocketToThreadWithTwoInstallations; do
  grep -Fxq "$name" shared
done

if FAIL_RACE=1 run_ci --strict; then exit 1; fi
assert_postgres_cleanup
if NOT_READY=1 run_ci --strict; then exit 1; fi
grep -q 'did not become ready' output
assert_postgres_cleanup
if CANCEL_START=1 run_ci --strict; then exit 1; else test "$?" -eq 143; fi
assert_postgres_cleanup
if FAIL_START=1 run_ci --strict; then exit 1; fi
test "$(wc -l < "$TRACE")" -eq 1
grep -q '^docker run ' "$TRACE"

AGENTS_PG_TEST_DSN=server AGENTS_TEST_PG_DSN=sdk run_ci --strict
grep -Fxq 'go test -race ./...' "$TRACE"
grep -Fxq 'go test -count=1 ./sessions sdk=sdk' "$TRACE"
grep -Fxq "$focused pg=server" "$TRACE"
if grep -q '^docker ' "$TRACE"; then exit 1; fi

for stage in postgres postgres-full; do
  AGENTS_PG_TEST_DSN=server run_ci "$stage"
  grep -Fxq 'go test -count=1 ./sessions sdk=server' "$TRACE"
  expected=$focused
  if [[ $stage == postgres-full ]]; then expected=$full; fi
  grep -Fxq "$expected pg=server" "$TRACE"
  test "$(wc -l < "$TRACE")" -eq 2
  run_ci "$stage"
  assert_postgres_cleanup
  if FAIL_PG=1 run_ci "$stage"; then exit 1; fi
  assert_postgres_cleanup
done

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
    openapi) grep -q '^make openapi-generate' "$TRACE" ;;
    types) grep -Fxq 'npm run --silent gen:api -- --check' "$TRACE" ;;
    generated) grep -q '^make openapi-generate' "$TRACE"; grep -Fxq 'npm run --silent gen:api -- --check' "$TRACE" ;;
  esac
done
if FAIL_LINT=1 run_ci frontend; then exit 1; fi
if run_ci --strict frontend; then exit 1; fi
test ! -s "$TRACE"
