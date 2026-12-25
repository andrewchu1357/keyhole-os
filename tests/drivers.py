#!/usr/bin/env python3
"""Look for drivers the real boards need that the image doesn't have.

The emulator can't show this: it lacks most of a Pi's hardware. So read each
board's hardware description, work out which driver the kernel would want for
every device in it, and check that the built image has it.
"""
import fnmatch, struct, subprocess, sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
BOARDS = [("k6", "armv6l", "bcm2708-rpi-zero"), ("k6", "armv6l", "bcm2708-rpi-zero-w"),
          ("k7", "armv7l", "bcm2710-rpi-zero-2"), ("k7", "armv7l", "bcm2710-rpi-zero-2-w")]
# Things programs ask the kernel for by name while running.
ASKED = ["net-pf-17", "nfnetlink-subsys-10", "nft-chain-2-nat", "nft-expr-masq", "nft-expr-ct", "nft-expr-nat",
         "nft-expr-limit", "fs-squashfs", "fs-overlay", "fs-vfat", "fs-ext4", "fs-configfs", "usbfunc:ncm", "usbfunc:ecm", "usbfunc:acm",
         "usbfunc:hid", "usbfunc:mass_storage", "devname:net/tun",
         "of:Ni2cT(null)Cbrcm,bcm2835-i2c", "of:NonewireT(null)Cw1-gpio",
         "devname:rfkill",
         "of:NusbT(null)Cbrcm,bcm2835-usb",  # what the dwc2 overlay turns the USB port into
         "sdio:c00v02D0dA9A6"]  # the Wi-Fi chip, as it introduces itself
# Left out on purpose: screen, camera, sound, Bluetooth, and graphics memory.
SKIP = ("snd", "vc4", "v3d", "drm", "bcm2835_codec", "bcm2835_isp", "bcm2835_v4l2", "bcm2835_unicam", "hci_uart", "bcm2835_mmal", "vc_sm_cma",
        "gpu", "rpivid", "raspberrypi_fb", "bcm2708_fb", "btbcm")


def nodes(blob):
    """Walk a compiled device tree: (path, properties) of every node."""
    _, _, off_s, off_str = struct.unpack(">4I", blob[:16])
    i, path, stack = off_s, [], []
    while True:
        (t,) = struct.unpack_from(">I", blob, i)
        i += 4
        if t == 1:
            e = blob.index(0, i)
            path.append(blob[i:e].decode())
            stack.append({})
            i = (e + 4) & ~3
        elif t == 2:
            yield "/".join(path) or "/", stack.pop()
            path.pop()
        elif t == 3:
            n, o = struct.unpack_from(">2I", blob, i)
            name = blob[off_str + o : blob.index(0, off_str + o)].decode()
            stack[-1][name] = blob[i + 8 : i + 8 + n]
            i = (i + 8 + n + 3) & ~3
        elif t == 9:
            return


bad = 0
for k, arch, board in BOARDS:
    (full,) = (REPO / f"cache/{k}/lib/modules").iterdir()
    (have,) = (REPO / f"build/root/usr/lib/modules-{arch}").iterdir()
    norm = lambda p: Path(p.split(":")[0]).name.split(".ko")[0].replace("-", "_")
    built = {norm(x) for x in (full / "modules.builtin").read_text().split()}
    shipped = {norm(x) for x in (have / "modules.dep").read_text().splitlines()}
    inside = [t.split("alias=", 1)[1] for t in (full / "modules.builtin.modinfo").read_bytes().decode().split("\0") if ".alias=" in t]
    alias = [l.split()[1:3] for l in (full / "modules.alias").read_text().splitlines() if l.startswith("alias ")]
    off = {p for p, v in nodes((REPO / f"build/slot/{board}.dtb").read_bytes()) if v.get("status", b"okay\0") not in (b"okay\0", b"ok\0")}
    n, idle = 0, []
    for path, prop in nodes((REPO / f"build/slot/{board}.dtb").read_bytes()):
        if "compatible" not in prop or any(path == o or path.startswith(o + "/") for o in off):
            continue
        n += 1
        name = path.rsplit("/", 1)[-1].split("@")[0]
        want = f"of:N{name}T(null)" + "".join("C" + c for c in prop["compatible"].decode().strip("\0").split("\0"))
        mods = {m for a, m in alias if a.startswith("of:") and fnmatch.fnmatchcase(want.replace("(null)", "null"), a.replace("(null)", "null"))}
        if not mods and not any(fnmatch.fnmatchcase(want.replace("(null)", "null"), a.replace("(null)", "null")) for a in inside):
            idle.append(prop["compatible"].decode().split("\0")[0])
        for m in sorted(mods):
            if m not in shipped and m not in built:
                left_out = m.startswith(SKIP)
                bad += not left_out
                print(f"{board}: {'left out' if left_out else 'MISSING '} {m:24} for {path.split('/')[-1]} ({prop['compatible'].decode().split(chr(0))[0]})")
    for a in ASKED:
        mods = {m for x, m in alias if fnmatch.fnmatchcase(a, x) or x == a}
        if not mods and not any(fnmatch.fnmatchcase(a, x) or x == a for x in inside):
            bad += 1
            print(f"{board}: MISSING  nothing in this kernel answers to {a}")
        gone = [m for m in mods if m not in shipped and m not in built]
        if gone:
            bad += 1
            print(f"{board}: MISSING  {gone[0]:24} asked for as {a}")
    print(f"{board}: {n} devices checked; set up by the kernel core, or unused: {', '.join(sorted(set(idle)))}")
# The sensors are switched on with overlays that point at labels in the board's
# own description, and the emulator uses only one of these.
for board in [b[2] for b in BOARDS]:
    here = dict(nodes((REPO / f"build/slot/{board}.dtb").read_bytes()))
    labels = here.get("/__symbols__") or {}
    for part in ("i2c1", "w1"):
        there = dict(nodes((REPO / f"build/root/usr/share/keyhole/overlays/{part}.dtbo").read_bytes()))
        want = set(there.get("/__fixups__") or {})
        gone = sorted(x for x in want if x not in labels or labels[x].rstrip(b"\0").decode() not in here)
        bad += bool(gone) or not want
        print(f"{board}: {part} overlay {'MISSING ' + ', '.join(gone) if gone or not want else 'fits, using ' + ', '.join(sorted(want))}")
    pins = here.get((labels.get("i2c1_pins") or b"?").rstrip(b"\0").decode()) or {}
    right = pins.get("brcm,pins") == struct.pack(">2I", 2, 3)
    bad += not right
    print(f"{board}: i2c1 is {'on GPIO 2 and 3' if right else 'MISSING or on the wrong pins'}")
sys.exit(bad > 0)
