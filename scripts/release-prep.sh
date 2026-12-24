#!/usr/bin/env bash
# A release has one SDK tag. The server records that version in go.mod and
# continues to build against the adjacent SDK checkout (decisions §5.7).
#
#   ./scripts/release-prep.sh vX.Y.Z           # update the server's SDK requirement
#   ./scripts/release-prep.sh --check          # check module layout and wiring (CI)
#   ./scripts/release-prep.sh --verify vX.Y.Z  # also check the version (release.yml)
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off

sdk=github.com/zzir/agents-go
server=cmd/agents-server

usage() {
  echo "usage: $0 vX.Y.Z | --check | --verify vX.Y.Z" >&2
  exit 2
}

case "${1:-}" in
  --check)  [ "$#" -eq 1 ] || usage ;;
  --verify) [ "$#" -eq 2 ] || usage; version=$2 ;;
  v*)       [ "$#" -eq 1 ] || usage; version=$1 ;;
  *)        usage ;;
esac
if [ "$1" != --check ]; then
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

case "$1" in
  --check)
    echo "$server requires $sdk $current and builds against the local SDK."
    ;;
  --verify)
    if [ "$current" != "$version" ]; then
      echo "$server/go.mod requires $sdk $current, expected $version" >&2
      exit 1
    fi
    echo "Server SDK requirement matches $version."
    ;;
  *)
    ./scripts/release-check.sh "$version"
    (cd "$server" && go mod edit -require="$sdk@$version")
    cat <<EOF

$server/go.mod now requires $sdk $version. Next:

  ./scripts/ci.sh --strict
  git commit -am "chore(release): $version"
  git tag $version
  git push origin main $version
EOF
    ;;
esac
