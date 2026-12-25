#!/usr/bin/env python3
"""Write the credits page: every package whose files are in the image, and the
license texts that have to travel with it.
usage: credits.py <repo> <built root> <Go's license file> <a license file of Go's own modules>"""
import re, sys
from pathlib import Path

repo, root = Path(sys.argv[1]), Path(sys.argv[2])


def packages(db):
    """Read an Alpine package database: (name, fields, files) for each package."""
    for block in (repo / "cache" / db / "lib/apk/db/installed").read_text().split("\n\n"):
        info, files, folder = {}, set(), ""
        for line in block.splitlines():
            k, _, v = line.partition(":")
            if k == "F":
                folder = v
            elif k == "R":
                files.add(f"{folder}/{v}".lstrip("/"))
            elif k in "PVLU":
                info[k] = v
        if "P" in info:
            yield info["P"], info, files


here = {str(p.relative_to(root)) for p in root.rglob("*") if p.is_file() and not p.is_symlink()}
flat = {f.removeprefix("usr/") for f in here}  # /lib and /usr/lib are one folder
used = {}
names = {re.sub(r"\.so[.0-9]*$", "", p.name) for p in (root.parent / "apps").rglob("*") if p.is_file()}  # apps keep their files elsewhere
for name, info, files in packages("extra"):
    if any(re.sub(r"\.so[.0-9]*$", "", Path(f).name) in names for f in files if "/bin/" in f"/{f}" or "/sbin/" in f"/{f}" or ".so" in f):
        used[name] = info
for db in ("base", "fw", "extra"):
    for name, info, files in packages(db):
        if name.startswith("raspberrypi-bootloader") or any(f.removeprefix("usr/") in flat for f in files):
            used[name] = info
for db in ("k6", "k7"):  # the kernel sits next to the system, not in it
    for name, info, files in packages(db):
        if name.startswith("linux-"):
            used[name] = info

assert {"mosquitto", "adguardhome", "darkhttpd", "dropbear", "openssh-sftp-server"} <= used.keys(), used.keys()
assert {"busybox", "musl", "hostapd", "wpa_supplicant", "linux-rpi"} <= used.keys(), used.keys()
# Which texts in licenses/ go with a package. Many share the ones in COMMON.
COMMON = {"GPL-2.0": "GPL-2.0", "GPL-3.0": "GPL-3.0", "LGPL-2.0": "LGPL-2.1", "LGPL-2.1": "LGPL-2.1", "LGPL-3.0": "LGPL-3.0",
          "MPL-2.0": "MPL-2.0", "EPL-2.0": "EPL-2.0", "Apache-2.0": "Apache-2.0"}
OWN = {"wpa_supplicant": "hostapd", "brotli-libs": "brotli", "libncursesw": "ncurses", "openssh-sftp-server": "openssh", "pcsc-lite-libs": "pcsc-lite",
       "skalibs-libs": "skalibs", "utmps-libs": "utmps", "zstd-libs": "zstd", "e2fsprogs-libs": "e2fsprogs", "libcom_err": "e2fsprogs",
       "raspberrypi-bootloader": "firmware-raspberrypi", "raspberrypi-bootloader-common": "firmware-raspberrypi",
       "raspberrypi-bootloader-cutdown": "firmware-raspberrypi", "linux-firmware-cypress": "firmware-cypress",
       "linux-firmware-brcm": "firmware-broadcom firmware-synaptics", "linux-firmware-synaptics": "firmware-synaptics"}
have = {p.stem for p in (repo / "licenses").glob("*.txt")}
needs = {}
for name, info in used.items():
    texts = OWN.get(name, name if name in have else "").split()
    for part in info["L"].split(" AND "):
        shared = [COMMON[c] for c in (re.sub("-(only|or-later)$", "", o) for o in part.split(" OR ")) if c in COMMON]
        assert shared or texts or name == "ca-certificates-bundle", f"credits.py: {name} is under {part}, and licenses/ doesn't have that text"
        texts += shared
    for t in texts:
        needs.setdefault(t, set()).add(name)
assert needs.keys() == have, f"licenses/ and what is needed differ: {needs.keys() ^ have}"

print("""Keyhole OS is mostly other people's work, given away for anyone to use.
Thank you to all of them.

These packages come from Alpine Linux 3.25, which publishes the source code and
build instructions for each one:
https://gitlab.alpinelinux.org/alpine/aports/-/tree/3.25-stable
""")
for name in sorted(used):
    i = used[name]
    print(f"{name} {i['V'].rsplit('-r', 1)[0]}\n    {i['L']}\n    {i['U']}")
print("""tailscale 1.104.7
    BSD-3-Clause
    https://github.com/tailscale/tailscale, built with tools/tailscale.tags

The names of advertisers to block come from https://github.com/StevenBlack/hosts
(MIT) and AdGuard's DNS filter (GPL-3.0), and are fetched when you turn that on.""")
for title, path in (("The Go programming language and its network library", Path(sys.argv[3])), ("", Path(sys.argv[4])),
                    ("xterm.js, the terminal on the web page", repo / "web/src/vendor/LICENSE.xterm"),
                    ("Routed Gothic, the font of the headings", repo / "web/src/fonts/LICENSE.md")):
    text = path.read_text().strip()
    if title:
        print(f"\n\n{'=' * 72}\n{title}\n{'=' * 72}\n")
    elif text == Path(sys.argv[3]).read_text().strip():
        continue
    print(text)

print(f"\n\n{'=' * 72}\nThe packages from Alpine Linux\n{'=' * 72}")
for t in sorted(needs, key=lambda t: (t in COMMON.values(), t)):
    print("\n" + ", ".join(sorted(needs[t])) + f"\n{'-' * 40}\n" + (repo / f"licenses/{t}.txt").read_text().strip())

# What Tailscale is made of. Texts that several share are printed once.
texts = {}
for line in (repo / "cache/tailscale/modules.txt").read_text().splitlines():
    name, version, folder = line.split(" ", 2)
    if name == "keyhole-tailscale" or not folder or not version:
        continue
    files = [f for f in sorted(Path(folder).iterdir()) if re.match(r"(LICEN[CS]E|COPYING|NOTICE)", f.name, re.I) and f.is_file()]
    assert files, f"no license for {name}"
    text = "\n\n".join(f.read_text(errors="replace").strip() for f in files)
    texts.setdefault(text, []).append(f"{name} {version}")
print(f"\n\n{'=' * 72}\nTailscale, and the Go modules it is made of\n{'=' * 72}")
for text, who in sorted(texts.items(), key=lambda x: x[1]):
    print("\n" + "\n".join(who) + f"\n{'-' * 40}\n" + text)
