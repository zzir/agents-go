#!/usr/bin/env bash
# Keep the fast paths narrow and expensive checks additive across changed paths.
set -euo pipefail
cd "$(dirname "$0")/.."
all="sdk server frontend postgres sdk_race server_race full"

check_scope() {
  local expected=$1 actual key value
  shift
  actual=$(printf '%s\0' "$@" | ./scripts/ci-scope.sh)
  for key in $all; do
    value=false
    if [[ " $expected " == *" $key "* ]]; then value=true; fi
    if ! grep -Fxq "$key=$value" <<< "$actual"; then
      printf 'Expected %s=%s for %s, got:\n%s\n' "$key" "$value" "$*" "$actual" >&2
      exit 1
    fi
  done
}

internal=cmd/agents-server/internal
web=$internal/web/frontend
check_scope "" AGENTS.md docs/tutorial/workbench.md README.md
check_scope "server" docs/reference/configuration.md
check_scope "frontend" "$web/src/app.tsx" "$web/src/generated/api/sdk.gen.ts" docs/README.md
check_scope "frontend" "$web/src/a file"$'\n'"with whitespace.ts"
check_scope "server" "$internal/handler/provider.go" "$internal/docs/swagger.yaml"
check_scope "server postgres" "$internal/store/models.go"
check_scope "server postgres server_race" "$internal/management/operation.go"
check_scope "server server_race" "$internal/server/ws.go"
check_scope "sdk server" models/openai/convert.go
check_scope "sdk server postgres" sessions/sql.go
check_scope "sdk server sdk_race" agents/tasks/task.go
check_scope "sdk server frontend postgres sdk_race server_race" \
  agents/run.go "$web/src/app.tsx" "$internal/bridge/runner.go" "$internal/testdb/testdb.go"
# A rename contributes both the deleted and added path, even across scopes.
check_scope "server frontend postgres" "$internal/store/deleted.go" "$web/src/added.ts"
for path in .github/workflows/ci.yml scripts/ci.sh cmd/agents-server/Makefile \
  "$internal/web/embed.go" "$web/package.json" go.mod cmd/agents-server/go.sum \
  "$web/stray/go.mod" unknown; do
  check_scope "$all" "$path"
done
test "$(./scripts/ci-scope.sh --full)" = "$(printf 'unknown\0' | ./scripts/ci-scope.sh)"
