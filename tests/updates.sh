#!/bin/bash
# Make the two updates tests/system.py uses, from the last build: one that works
# and calls itself 9.9.9, and one that is properly signed but can't start.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH=$HOME/.local/go/bin:$PATH
T=$PWD/cache/vm/updates
rm -rf "$T"; mkdir -p "$T"
PUB=$(go run ./cmd/khpack public keys/update.key)
cp -al build/root "$T/root"
rm "$T/root/usr/sbin/keyholed"
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -trimpath -tags nethttpomithttp2 -o "$T/root/usr/sbin/keyholed" \
  -ldflags "-s -w -X main.Version=9.9.9 -X keyhole/internal/update.PublicKey=$PUB" ./cmd/keyholed
cp -r build/slot "$T/new"
mksquashfs "$T/root" "$T/new/system.sqfs" -noappend -all-root -comp zstd -Xcompression-level 3 -b 64K -no-xattrs -quiet -no-progress
cp -r "$T/new" "$T/broken"
head -c 300000 /dev/urandom > "$T/broken/system.sqfs"
for n in new broken; do
  go run ./cmd/khpack pack -version 9.9.9 -key keys/update.key -dir "$T/$n" -out "$T/$n.khu"
done
ls -l "$T"/*.khu
