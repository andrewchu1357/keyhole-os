#!/usr/bin/env python3
"""Put the system together: only the programs Keyhole uses and the libraries
those need. usage: rootfs.py <repo> <destination>"""
import os, re, shutil, subprocess, sys
from pathlib import Path

repo, dest = Path(sys.argv[1]), Path(sys.argv[2])
base, fw, extra = repo / "cache/base", repo / "cache/fw", repo / "cache/extra"

PROGRAMS = """bin/busybox usr/sbin/hostapd sbin/wpa_supplicant usr/sbin/iw usr/sbin/nft
sbin/mke2fs sbin/e2fsck usr/bin/ssl_client
usr/sbin/dropbear usr/bin/dropbearkey usr/lib/ssh/sftp-server""".split()


def locate(name):
    """Returns the package folder something is in, and its place there."""
    for r in (base, extra):
        for d in ("bin", "sbin", "usr/bin", "usr/sbin", "usr/lib/ssh"):
            if (r / d / name).exists():
                return r, f"{d}/{name}"
    raise SystemExit(f"rootfs.py: {name} isn't in the base packages")


def needed(path):
    out = subprocess.run(["readelf", "-d", path], capture_output=True, text=True, check=True).stdout
    return re.findall(r"\(NEEDED\).*\[(.+?)\]", out)


def copy(src, rel):
    to = dest / rel
    to.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src, to)
    to.chmod(to.stat().st_mode | 0o200)


for d in "bin sbin lib usr/bin usr/sbin usr/lib usr/local/bin etc proc sys dev run tmp boot data root var/log mnt lib/modules".split():
    (dest / d).mkdir(parents=True, exist_ok=True)

# Programs, then libraries until nothing is missing.
queue, have = [], set()
for p in PROGRAMS:
    r, rel = locate(Path(p).name)
    copy(r / rel, rel)
    queue.append(r / rel)
while queue:
    for lib in needed(queue.pop()):
        if lib in have:
            continue
        have.add(lib)
        for r, d in ((base, "lib"), (base, "usr/lib"), (extra, "lib"), (extra, "usr/lib")):
            src = r / d / lib
            if src.exists():
                real = src.resolve()
                copy(real, f"{d}/{lib}")
                queue.append(real)
                break
        else:
            raise SystemExit(f"rootfs.py: nothing provides {lib}")
if not (dest / "lib/ld-musl-armhf.so.1").exists():
    copy((base / "lib/ld-musl-armhf.so.1").resolve(), "lib/ld-musl-armhf.so.1")

# Busybox is many small tools in one file, under many names.
taken = {p.name for p in dest.rglob("*bin/*")}
for line in (base / "etc/busybox-paths.d/busybox").read_text().split():
    rel = line.lstrip("/")
    if Path(rel).name in taken:
        continue
    to = dest / rel
    to.parent.mkdir(parents=True, exist_ok=True)
    if not to.is_symlink():
        to.symlink_to("/bin/busybox")
for link, to in {"sbin/mkfs.ext4": "mke2fs", "usr/bin/keyhole": "../sbin/keyholed", "usr/bin/tailscale": "../sbin/tailscaled", "var/run": "/run"}.items():
    if not (dest / link).exists() and not (dest / link).is_symlink():
        (dest / link).symlink_to(to)

copy(repo / "cache/tailscale/tailscaled", "usr/sbin/tailscaled")
(dest / "usr/sbin/tailscaled").chmod(0o755)

# Settings that come with those packages.
for rel in ("etc/ssl/certs/ca-certificates.crt", "etc/mke2fs.conf", "etc/services", "etc/protocols"):
    if (base / rel).exists():
        copy(base / rel, rel)
(dest / "etc/ssl/cert.pem").symlink_to("certs/ca-certificates.crt")
for f in (fw / "etc/modprobe.d").glob("*.conf"):
    copy(f, f"etc/modprobe.d/{f.name}")

# Wi-Fi firmware for the chips on the Zero W and Zero 2 W only.
n = 0
firm = dest / "lib/firmware"
for f in sorted((fw / "lib/firmware/brcm").iterdir()):
    name = f.name.removesuffix(".zst")
    if not re.match(r"brcmfmac4343(0|6|6s)(a0|b0)?-sdio\.", name):
        continue
    if not (re.search(r"raspberrypi,(model-zero-(w|2-w)|0-compute-module)\.", name) or re.match(r"[^.]+\.(bin|clm_blob|txt)$", name)):
        continue
    to = firm / "brcm" / name
    to.parent.mkdir(parents=True, exist_ok=True)
    real = f.resolve(strict=True)
    if real.name.endswith(".zst"):
        subprocess.run(["zstd", "-dqf", real, "-o", to], check=True)
    else:
        shutil.copy2(real, to)
    n += 1
for f in (base / "lib/firmware").glob("regulatory.db*"):
    copy(f, f"lib/firmware/{f.name}")
print(f"  {len(PROGRAMS)} programs, {len(have)} libraries, {n} Wi-Fi firmware files")

# Keyhole's own files go on top.
shutil.copytree(repo / "rootfs", dest, dirs_exist_ok=True, symlinks=True)

# Hardware descriptions that Keyhole loads itself, for sensors.
for name, out in {"i2c1": "i2c1", "w1-gpio": "w1"}.items():
    subprocess.run([sys.executable, repo / "tools/overlays.py", repo / f"cache/k6/boot/overlays/{name}.dtbo", dest / f"usr/share/keyhole/overlays/{out}.dtbo"], check=True)
