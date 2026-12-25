#!/usr/bin/env python3
"""Copy the kernel drivers a Pi Zero can use, and whatever they depend on.

usage: modules.py <alpine root> <destination> [--boot name...]
With --boot, copies just those modules flat, numbered in loading order.

Leave out anything that needs ipv6: Keyhole only speaks IPv4, and once that
driver is there the kernel loads it, for 700 KB of memory.
"""
import lzma, os, subprocess, sys
from pathlib import Path

WANT = """
brcmfmac brcmfmac-wcc brcmfmac-cyw brcmfmac-bca af_packet
raspberrypi-gpiomem fixed
dwc2 libcomposite usb_f_ncm usb_f_ecm usb_f_acm usb_f_mass_storage usb_f_hid
cdc_ether cdc_ncm cdc_subset rndis_host asix ax88179_178a r8152 smsc75xx smsc95xx lan78xx dm9601
usb-storage uas ftdi_sio cp210x ch341 pl2303 cdc-acm
nf_tables nft_ct nft_masq nft_chain_nat
squashfs overlay exfat nls_iso8859-1 nls_utf8
zram zstd zstd_compress lz4 lz4_compress lzo-rle
i2c-dev i2c-gpio spi-bcm2835 spidev w1-gpio w1_therm raspberrypi-hwmon pwm-bcm2835
rtc-ds1307 rtc-pcf8523 rtc-pcf85063 tun ledtrig-heartbeat ledtrig-timer
""".split()


def main():
    root, dest = Path(sys.argv[1]), Path(sys.argv[2])
    boot = sys.argv[4:] if len(sys.argv) > 3 and sys.argv[3] == "--boot" else None
    (base,) = (root / "lib/modules").iterdir()
    deps, by_name = {}, {}
    for line in (base / "modules.dep").read_text().splitlines():
        mod, _, need = line.partition(":")
        deps[mod] = need.split()
        by_name[Path(mod).name.split(".ko")[0].replace("-", "_")] = mod
    builtin = {Path(p).stem.replace("-", "_") for p in (base / "modules.builtin").read_text().split()}

    order, seen = [], set()

    def add(mod):
        if mod in seen:
            return
        seen.add(mod)
        for d in reversed(deps[mod]):
            add(d)
        order.append(mod)

    absent = []
    for name in boot or WANT:
        key = name.replace("-", "_")
        if key in by_name:
            add(by_name[key])
        elif key not in builtin:
            absent.append(name)
    if absent and boot:
        sys.exit(f"modules.py: not in this kernel: {' '.join(absent)}")

    def unpack(mod, to):
        to.parent.mkdir(parents=True, exist_ok=True)
        data = (base / mod).read_bytes()
        to.write_bytes(lzma.decompress(data) if mod.endswith(".xz") else data)

    if boot:
        for i, mod in enumerate(order):
            unpack(mod, dest / f"{i:02d}-{Path(mod).name.removesuffix('.xz')}")
        return
    if any(Path(m).name.startswith("ipv6.ko") for m in order):
        sys.exit("modules.py: one of these needs ipv6")
    out = dest / "lib/modules" / base.name
    for mod in order:
        unpack(mod, out / mod.removesuffix(".xz"))
    for f in ("modules.builtin", "modules.builtin.modinfo", "modules.order"):
        (out / f).write_bytes((base / f).read_bytes())
    subprocess.run(["depmod", "-b", str(dest), base.name], check=True)
    size = sum(p.stat().st_size for p in out.rglob("*.ko"))
    print(f"  {root.name}: {len(order)} drivers, {size >> 20} MB" + (f" (not in this kernel: {' '.join(absent)})" if absent else ""))


main()
