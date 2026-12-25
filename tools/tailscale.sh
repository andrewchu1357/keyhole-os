#!/bin/bash
# Build Tailscale from its source code, leaving out what a Zero has no use for
# (tools/tailscale.tags). One program does both jobs: it is tailscaled, and
# also tailscale when called by that name. The result goes in cache/tailscale.
set -euo pipefail
cd "$(dirname "$0")/.."
V=1.104.7
D=$PWD/cache/tailscale TAGS=$(<tools/tailscale.tags)
key="$V $(sha256sum tools/tailscale.tags | cut -c1-16)"
[ "$(cat "$D/built" 2>/dev/null)" = "$key" ] && exit 0
echo "building Tailscale $V"
mkdir -p "$D"; cd "$D"
[ -f go.mod ] || go mod init keyhole-tailscale
export GOFLAGS=-mod=mod CGO_ENABLED=0
go get "tailscale.com/cmd/tailscaled@v$V"
export GOOS=linux GOARCH=arm GOARM=6
go build -trimpath -tags "$TAGS" -o tailscaled \
  -ldflags "-s -w -X tailscale.com/version.longStamp=$V-keyhole -X tailscale.com/version.shortStamp=$V" tailscale.com/cmd/tailscaled
# Everything that ended up in it, and where its license is.
go list -deps -tags "$TAGS" -f '{{with .Module}}{{.Path}} {{.Version}} {{.Dir}}{{end}}' tailscale.com/cmd/tailscaled | sort -u > modules.txt
echo "$key" > built
