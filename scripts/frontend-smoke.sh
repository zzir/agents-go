#!/usr/bin/env bash
# Exercise both local build paths offline. Install hooks must stay off and
# postbuild must still run to compress the embedded assets.
set -euo pipefail
cd "$(dirname "$0")/../cmd/agents-server"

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
