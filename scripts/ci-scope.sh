#!/usr/bin/env bash
# Read both sides of renames from git diff --no-renames --name-only -z.
set -euo pipefail
sdk=false
server=false
frontend=false
postgres=false
sdk_race=false
server_race=false
full=false
web=cmd/agents-server/internal/web/frontend
internal=cmd/agents-server/internal

case "$#:${1:-}" in
  0:) ;;
  1:--full) full=true; exec </dev/null ;;
  *) echo "usage: $0 [--full]" >&2; exit 2 ;;
esac

while IFS= read -r -d '' path; do
  case "$path" in
    go.mod|go.sum|*/go.mod|*/go.sum) full=true ;;
    docs/reference/configuration.md) server=true ;; # TestConfigurationDocTable
    docs/*|README.md|AGENTS.md|LICENSE|cmd/agents-server/README.md|cmd/agents-server/screenshot.png) ;;
    "$web"/package.json|"$web"/vite.config.*|"$web"/tsconfig*.json|"$web"/.npmrc|"$internal"/web/embed.go)
      full=true ;;
    "$web"/*) frontend=true ;;
    "$internal"/management/*)
      server=true; server_race=true; postgres=true ;;
    "$internal"/store/*|"$internal"/testdb/*)
      server=true; postgres=true ;;
    "$internal"/bridge/*|"$internal"/im/*|"$internal"/server/ws*|"$internal"/server/ratelimit*|\
    "$internal"/handler/ws*|"$internal"/handler/conn_registry*|"$internal"/handler/terminal*)
      server=true; server_race=true ;;
    cmd/agents-server/*.go|"$internal"/docs/swagger.yaml) server=true ;;
    sessions/*|agents/session/*) sdk=true; postgres=true ;;
    agents/tasks/*|agents/run*.go|agents/stream*.go|agents/control*.go|agents/fanout*.go|tracing/*)
      sdk=true; sdk_race=true ;;
    agents/*|examples/*|internal/*|mcp/*|models/*|sandbox/*|skills/*) sdk=true ;;
    *) full=true ;;
  esac
done

if [[ $full == true ]]; then
  sdk=true; frontend=true; postgres=true; sdk_race=true; server_race=true
fi
# The workbench builds against the SDK checkout via its local replace.
if [[ $sdk == true ]]; then server=true; fi
printf '%s\n' "sdk=$sdk" "server=$server" "frontend=$frontend" "postgres=$postgres" \
  "sdk_race=$sdk_race" "server_race=$server_race" "full=$full"
