#!/usr/bin/env bash
#   ./scripts/release.sh check [vX.Y.Z]  # module wiring and optional SDK API check
#   ./scripts/release.sh prepare vX.Y.Z  # run both checks, then update the server pin
#   ./scripts/release.sh verify vX.Y.Z   # check module wiring and the server pin
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off

sdk=github.com/zzir/agents-go
server=cmd/agents-server

usage() {
  echo "usage: $0 check [vX.Y.Z] | prepare vX.Y.Z | verify vX.Y.Z" >&2
  exit 2
}

case "${1:-}" in
  check) [ "$#" -le 2 ] || usage ;;
  prepare|verify) [ "$#" -eq 2 ] || usage ;;
  *) usage ;;
esac
version=${2:-}
if [ "$#" -eq 2 ]; then
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || usage
fi

# A stray go.mod silently removes the packages below it from SDK tests and
# from the module zip. Walk the tree so this also works in a mounted checkout.
found=$(find . \( -name node_modules -o -name '.?*' \) -prune -o -name go.mod -print | LC_ALL=C sort)
if [ "$found" != "$(printf './%s/go.mod\n./go.mod' "$server")" ]; then
  echo "expected only go.mod and $server/go.mod, found:" >&2
  echo "$found" >&2
  exit 1
fi

# The two modules have a single dependency edge. In particular, a leftover
# requirement on a former library module can make a package ambiguous.
if grep -E '^[[:space:]]*((require|replace)[[:space:]]+)?github\.com/zzir/agents-go/' go.mod "$server/go.mod"; then
  echo "remove obsolete in-repo submodule references" >&2
  exit 1
fi
if [ "$(go list -m)" != "$sdk" ] || [ "$(cd "$server" && go list -m)" != "$sdk/$server" ]; then
  echo "unexpected SDK or server module path" >&2
  exit 1
fi
if ! pin=$(cd "$server" && GOPROXY=off go list -m -f '{{.Version}} {{with .Replace}}{{.Path}}{{end}}' "$sdk") ||
   [[ "$pin" != v*" ../.." ]]; then
  echo "$server/go.mod must require $sdk and replace it with ../.." >&2
  exit 1
fi
current=${pin%% *}

# A patch must keep the previous root tag's exported API (decisions §5.8).
# The subshell removes the temporary worktree before prepare edits go.mod.
check_api() (
  if [[ "${version%%-*}" == *.0 ]]; then
    echo "$version may break the exported API (decisions §5.8)."
    exit 0
  fi

  # Ignore historical library tags and the release tag itself.
  prev="${PREV_TAG:-}"
  if [ -z "$prev" ]; then
    from=HEAD
    if [ "$(git rev-parse -q --verify "refs/tags/$version^{commit}" || true)" = "$(git rev-parse HEAD)" ]; then
      from="HEAD^"
    fi
    prev=$(git describe --tags --abbrev=0 --match 'v[0-9]*' "$from")
  fi

  # The old root module excluded the separate libraries. Comparing only that
  # root would miss the breaking change for callers that require those modules.
  if git ls-tree -r --name-only "$prev" | grep '/go\.mod$' | grep -v '^cmd/agents-server/go\.mod$' >/dev/null; then
    echo "Merging SDK modules after $prev requires a minor release (decisions §5.8)." >&2
    exit 1
  fi

  APIDIFF='golang.org/x/exp/cmd/apidiff@v0.0.0-20260908205506-85c1c2202aba'
  work=$(mktemp -d)
  base=$work/base
  trap 'git worktree remove --force "$base" >/dev/null 2>&1 || true; rm -rf "${work:?}"' EXIT
  git worktree add --detach "$base" "$prev" >"$work/log" 2>&1 || { cat "$work/log" >&2; exit 2; }

  # apidiff exits 0 whatever it finds, so a failure is the tool's own: it stops
  # the check instead of passing for "no difference".
  if ! (cd "$base" && go run "$APIDIFF" -m -w "$work/export" .) >"$work/log" 2>&1; then
    echo "cannot read the exported SDK API at $prev:" >&2
    cat "$work/log" >&2
    exit 2
  fi
  if ! go run "$APIDIFF" -m -incompatible "$work/export" . >"$work/diff" 2>"$work/log"; then
    echo "cannot compare the exported SDK API with $prev:" >&2
    cat "$work/log" >&2
    exit 2
  fi
  broken=$(grep '^- ' "$work/diff" | grep -v ': value changed from ' || true)
  values=$(grep '^- .*: value changed from ' "$work/diff" || true)

  if [ -n "$values" ]; then
    echo "Constants whose value changed since $prev (not an API break; say so in the release notes):"
    printf '%s\n' "$values"
  fi
  if [ -n "$broken" ]; then
    echo "$version is a patch release, and its exported API breaks $prev:" >&2
    printf '%s\n' "$broken" >&2
    echo "Tag the next minor instead, or take the break out (decisions §5.8)." >&2
    exit 1
  fi
  echo "$version keeps the exported API of $prev."
)

case "$1" in
  check)
    echo "$server requires $sdk $current and builds against the local SDK."
    if [ -n "$version" ]; then
      check_api
    fi
    ;;
  prepare)
    check_api
    (cd "$server" && go mod edit -require="$sdk@$version")
    echo "$server/go.mod now requires $sdk $version. Run ./scripts/release.sh verify $version and ./scripts/ci.sh before committing."
    ;;
  verify)
    if [ "$current" != "$version" ]; then
      echo "$server/go.mod requires $sdk $current, expected $version" >&2
      exit 1
    fi
    echo "Server SDK requirement matches $version."
    ;;
esac
