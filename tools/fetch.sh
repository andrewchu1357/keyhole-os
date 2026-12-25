#!/bin/bash
# Fetch the third-party pieces Keyhole OS is assembled from: Alpine Linux
# packages (signature-checked by apk against Alpine's published keys).
# Usage: tools/fetch.sh            uses whatever is cached
#        tools/fetch.sh --refresh  re-resolves to the newest packages
set -euo pipefail
cd "$(dirname "$0")/.."
REL=v3.25
MIRROR=https://dl-cdn.alpinelinux.org/alpine/$REL
C=$PWD/cache
[ "${1:-}" = --refresh ] && rm -rf "$C"/{k6,k7,base,fw,extra}

apk_root() { # arch dir packages...
  local arch=$1 dir=$2; shift 2
  [ -e "$C/$dir/.done" ] && return 0
  rm -rf "${C:?}/$dir"; mkdir -p "$C/apkcache-$arch"
  echo "fetching $dir ($arch): $*"
  "$C/apkstatic/sbin/apk.static" --quiet --arch "$arch" --root "$C/$dir" --initdb --usermode --no-scripts \
    --keys-dir "$C/keys/usr/share/apk/keys/$arch" -X "$MIRROR/main" -X "$MIRROR/community" \
    --cache-dir "$C/apkcache-$arch" add "$@"
  touch "$C/$dir/.done"
}

if [ ! -x "$C/apkstatic/sbin/apk.static" ]; then
  mkdir -p "$C/apkstatic" "$C/keys"
  idx=$(curl -fsS "$MIRROR/main/x86_64/")
  curl -fsS "$MIRROR/main/x86_64/$(grep -oE 'apk-tools-static-[0-9][^"<>]*apk' <<<"$idx" | head -1)" | tar xz -C "$C/apkstatic" 2>/dev/null
  curl -fsS "$MIRROR/main/x86_64/$(grep -oE 'alpine-keys-[0-9][^"<>]*apk' <<<"$idx" | head -1)" | tar xz -C "$C/keys" 2>/dev/null
fi

apk_root armhf k6 linux-rpi                       # Zero, Zero W  (ARMv6)
apk_root armv7 k7 linux-rpi                       # Zero 2 W      (ARMv7)
apk_root armhf fw raspberrypi-bootloader raspberrypi-bootloader-cutdown \
  linux-firmware-brcm linux-firmware-cypress raspberrypi-firmware-nonfree-brcmfmac-conf
apk_root armhf base busybox musl hostapd wpa_supplicant iw nftables e2fsprogs \
  wireless-regdb ca-certificates-bundle ssl_client
apk_root armhf static busybox-static
# SSH, and the programs in the add-on apps.
apk_root armhf extra dropbear openssh-sftp-server mosquitto mosquitto-clients adguardhome darkhttpd

# mtools writes the card image without needing root. If this computer doesn't
# have it, unpack a copy here instead of installing it.
if ! command -v mcopy >/dev/null && [ ! -x "$C/tools/usr/bin/mcopy" ]; then
  echo "fetching mtools"
  mkdir -p "$C/debs" "$C/tools"
  (cd "$C/debs" && apt-get download -q mtools && dpkg -x mtools_*.deb "$C/tools")
fi
