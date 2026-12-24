#!/usr/bin/env bash
# Test the published SDK through the module proxy in fresh consumer modules
# with no workspace or replace directives.
#
#   ./scripts/consumer-smoke.sh vX.Y.Z      # after pushing the root tag
#
# Check a new install, an upgrade from the last split release, and the
# documented install commands. Allow the proxy time to pick up a fresh tag.
# SMOKE_ATTEMPTS=1 disables retries.
set -euo pipefail
cd "$(dirname "$0")/.."
OWN='github.com/zzir/agents-go'
former=(mcp models/anthropic sandbox/docker sessions skills)
packages=("$OWN/agents" "$OWN/models/openai")
for pkg in "${former[@]}"; do
  # Drop the retired adapter's old requirement on upgrade, but never import it.
  if [ "$pkg" != models/anthropic ]; then packages+=("$OWN/$pkg"); fi
done
version="${1:-}"
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-.+)?$ ]]; then
  echo "usage: $0 vX.Y.Z" >&2
  exit 2
fi

export GOWORK=off GOFLAGS=-mod=mod
attempts="${SMOKE_ATTEMPTS:-5}"
repo=$PWD
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT

# get <module[@version]>...: `go get`, retried while the proxy catches up.
get() {
  local n
  for ((n = 1; n <= attempts; n++)); do
    if go get "$@"; then return 0; fi
    if [ "$n" -lt "$attempts" ]; then sleep 60; fi
  done
  return 1
}

# The root directory has no package. Exercise agents for a bare module path.
write_main() {
  local m
  {
    echo 'package main'
    for m in "$@"; do
      if [ "$m" = "$OWN" ]; then m="$OWN/agents"; fi
      echo "import _ \"$m\""
    done
    echo 'func main() {}'
  } >main.go
}

build() {
  go mod tidy && go build -mod=readonly -o /dev/null .
}

install_sdk() {
  local selected
  get "$OWN@$version" || return 1
  write_main "${packages[@]}" && build || return 1
  # Missing packages could silently resolve to historical submodule tags.
  selected=$(go list -f '{{.Module.Path}}@{{.Module.Version}}' "${packages[@]}" | sort -u) || return 1
  if [ "$selected" != "$OWN@$version" ]; then
    echo "expected all SDK packages from $OWN@$version, got $selected" >&2
    return 1
  fi
}

upgrade() {
  local m old=("$OWN@v0.6.0")
  for m in "${former[@]}"; do old+=("$OWN/$m@v0.6.0"); done
  get "${old[@]}" || return 1
  # Keep the caller's existing imports in place throughout the migration.
  write_main "${packages[@]}" && go list -deps . >/dev/null || return 1
  for m in "${former[@]}"; do
    go mod edit -droprequire="$OWN/$m" || return 1
  done
  install_sdk
}

# page <file>: its `go get` commands as printed, in order, then one build over
# every module they named.
page() {
  local cmd target named=()
  while read -r cmd; do
    target="${cmd#go get }"
    get "$target" || return 1
    named+=("${target%@*}")
  done < <(grep -oE "go get ${OWN//./\\.}[a-z/]*(@[A-Za-z0-9._-]+)?" "$repo/$1")
  # shellcheck disable=SC2046
  write_main $(printf '%s\n' "${named[@]}" | sort -u) && build
}

# attempt <label> <command>...: runs it in a fresh module and keeps a failure
# for the report, so one run shows everything that is broken.
count=0
failed=""
attempt() {
  local label="$1" dir
  shift
  count=$((count + 1))
  dir="$tmp/$count"
  mkdir "$dir"
  if (cd "$dir" && go mod init smoke >/dev/null 2>&1 && "$@") >"$dir.log" 2>&1; then
    echo "ok    $label"
  else
    echo "FAIL  $label"
    failed+="--- $label"$'\n'"$(tail -n 4 "$dir.log")"$'\n'
  fi
}

attempt "SDK packages from $OWN@$version" install_sdk
attempt "upgrade from v0.6.0 to $version" upgrade
while read -r file; do
  attempt "the go get commands of $file" page "$file"
done < <(grep -rlE "go get ${OWN//./\\.}" README.md docs | sort)

if [ -n "$failed" ]; then
  echo "$version is not go-gettable as released and documented:" >&2
  printf '%s' "$failed" >&2
  exit 1
fi
echo "SDK $version passed the consumer checks."
