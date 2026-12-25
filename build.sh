#!/bin/bash
# Build Keyhole OS: a flashable SD card image and an update file.
# Needs no root access. Results go in out/.
#   ./build.sh
set -euo pipefail
cd "$(dirname "$0")"
export PATH=$HOME/.local/go/bin:$PATH
VERSION=$(<VERSION)
B=$PWD/build C=$PWD/cache OUT=$PWD/out
STAMP=${SOURCE_DATE_EPOCH:-$(date +%s)}
PIDS=()
bg() { "$@" & PIDS+=($!); }
join() { local p; for p in "${PIDS[@]}"; do wait "$p" || { echo "build failed" >&2; exit 1; }; done; PIDS=(); }

tools/fetch.sh
tools/tailscale.sh
rm -rf "$B"; mkdir -p "$B" "$OUT" keys; chmod 700 keys

echo "drivers"
bg tools/modules.py "$C/k6" "$B/mod6"
bg tools/modules.py "$C/k7" "$B/mod7"
echo "system"
bg tools/rootfs.py "$PWD" "$B/root"
join

echo "web page"
rm -rf web/dist; mkdir -p web/dist
edition=$(cd web/src && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12)
printf %s "$edition" > web/dist/edition
(cd web/src && find . -type f ! -name '*.md' ! -name 'LICENSE*' -print0 | while IFS= read -r -d '' f; do
  mkdir -p "../dist/$(dirname "$f")"
  case $f in ./index.html) by="s,\(href\|src\)=\"/,&v/$edition/," ;; *) by='/^\/\/# sourceMappingURL=/d' ;; esac
  sed "$by" "$f" | gzip -9n > "../dist/$f.gz"
done)
[ "$(zcat web/dist/index.html.gz | grep -c "=\"/v/$edition/")" = 5 ] || { echo "index.html doesn't point at the versioned files" >&2; exit 1; }
tools/apps.py "$PWD" "$B/root" "$B/apps"
tools/credits.py "$PWD" "$B/root" "$(go env GOROOT)/LICENSE" "$(go list -m -f '{{.Dir}}' golang.org/x/net)/LICENSE" | gzip -9n > web/dist/credits.txt.gz

echo "keyholed $VERSION"
[ -f keys/update.key ] || go run ./cmd/khpack keygen keys/update.key
PUB=$(go run ./cmd/khpack public keys/update.key)
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -trimpath -tags nethttpomithttp2 -o "$B/keyholed" \
  -ldflags "-s -w -X main.Version=$VERSION -X keyhole/internal/update.PublicKey=$PUB" ./cmd/keyholed

mkdir -p "$B/root/usr/lib"
mv "$B/mod6/lib/modules" "$B/root/usr/lib/modules-armv6l"
mv "$B/mod7/lib/modules" "$B/root/usr/lib/modules-armv7l"
install -m755 "$B/keyholed" "$B/root/usr/sbin/keyholed"
cat > "$B/root/etc/os-release" <<EOF
NAME="Keyhole OS"
ID=keyhole
PRETTY_NAME="Keyhole OS $VERSION"
VERSION_ID=$VERSION
EOF
chmod 600 "$B/root/etc/shadow"

SLOT=$B/slot; mkdir -p "$SLOT/overlays"
initramfs() { # alpine-root output-name
  local d=$B/initramfs-$1
  mkdir -p "$d/bin" "$d/modules" "$d/dev"
  cp "$C/static/bin/busybox.static" "$d/bin/busybox"
  install -m755 boot/init "$d/init"
  tools/modules.py "$C/$1" "$d/modules" --boot squashfs overlay
  (cd "$d" && find . | LC_ALL=C sort | cpio --quiet -o -H newc -R 0:0 --reproducible) | zstd -19 -q > "$SLOT/$2"
}
bg initramfs k6 initramfs
bg initramfs k7 initramfs7
# Opening one of these takes about eight blocks' worth of memory for as long as
# it is in use, so the blocks are small although bigger ones pack better.
pack() { mksquashfs "$1" "$2" -b "$3" -all-root -comp zstd -Xcompression-level 19 -no-xattrs -quiet -no-progress -mkfs-time "$STAMP"; }
bg pack "$B/root" "$SLOT/system.sqfs" 64K
mkdir -p "$SLOT/apps"; cp "$B"/apps/*.json "$SLOT/apps/"
for a in "$B"/apps/*/; do
  size=$(du -sk "$a" | cut -f1)
  bg pack "$a" "$SLOT/apps/$(basename "$a").sqfs" $((size > 16384 ? 64 : size > 1024 ? 32 : 4))K
done
cp "$C/k6/boot/vmlinuz-rpi" "$SLOT/kernel.img"
cp "$C/k7/boot/vmlinuz-rpi" "$SLOT/kernel7.img"
cp "$C"/k6/boot/bcm2708-rpi-zero{,-w}.dtb "$C"/k7/boot/bcm2710-rpi-zero-2{,-w}.dtb "$SLOT/"
for o in dwc2 disable-bt i2c-rtc w1-gpio gpio-shutdown gpio-fan; do cp "$C/k6/boot/overlays/$o.dtbo" "$SLOT/overlays/"; done
cp "$C/k6/boot/overlays/overlay_map.dtb" "$SLOT/overlays/"
# The firmware only looks in this folder if it finds a file with this name.
echo "Hardware descriptions the Pi's firmware can apply from config.txt." > "$SLOT/overlays/README"
cp boot/cmdline.txt "$SLOT/"
join

echo "SD card image"
IMG=$B/card.img
FAT_MB=256 START=8192 # sectors
CARD=$B/card; mkdir -p "$CARD/a"
cp "$C"/fw/boot/{bootcode.bin,start.elf,fixup.dat,start_cd.elf,fixup_cd.dat} boot/config.txt "$CARD/"
sed 's/$/\r/' boot/keyhole.txt > "$CARD/keyhole.txt" # so Notepad shows it properly
echo "Keyhole prepares this card for storage the first time it starts, then deletes this file." > "$CARD/new-card"
cp -r "$SLOT/." "$CARD/a/"
sed -i 's/@SLOT@/a/' "$CARD/a/cmdline.txt"
rm -f "$B/fat.img"; truncate -s ${FAT_MB}M "$B/fat.img"
mkfs.vfat -F 32 -s 2 -n KEYHOLE --invariant "$B/fat.img" >/dev/null
export MTOOLS_SKIP_CHECK=1
"$(command -v mcopy || echo "$C/tools/usr/bin/mcopy")" -Q -s -m -i "$B/fat.img" "$CARD"/* ::/
rm -f "$IMG"; truncate -s $(((START * 512) + (FAT_MB << 20) + (1 << 20))) "$IMG"
printf 'label: dos\nlabel-id: 0x4b455948\nstart=%s, size=%s, type=c, bootable\n' $START $((FAT_MB * 2048)) | sfdisk -q "$IMG"
dd if="$B/fat.img" of="$IMG" bs=1M seek=$((START / 2048)) conv=notrunc,sparse status=none
# In one go, for whoever is using the previous one.
mv -f "$IMG" "$OUT/keyhole-os-$VERSION.img"; IMG=$OUT/keyhole-os-$VERSION.img

# QUICK=1 skips the slow final compression, for testing.
[ -n "${QUICK:-}" ] || bg xz -T0 -6 -kf "$IMG"
bg go run ./cmd/khpack pack -version "$VERSION" -key keys/update.key -dir "$SLOT" -out "$OUT/keyhole-os-$VERSION.khu"
join
[ -n "${QUICK:-}" ] || (cd "$OUT" && sha256sum "keyhole-os-$VERSION.img.xz" "keyhole-os-$VERSION.khu" > "keyhole-os-$VERSION.sha256")
echo; du -h --apparent-size "$SLOT/system.sqfs" "$SLOT"/initramfs* "$SLOT"/kernel*.img "$SLOT"/apps/*.sqfs "$OUT"/*"$VERSION"* | sed "s,$PWD/,,"
