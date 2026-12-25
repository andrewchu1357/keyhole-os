#!/usr/bin/env python3
"""First start of a new card, or a restart of the same one.
usage: boot.py <board> <workdir> first|again|silent|card
card: a card that isn't found at first, which has to be looked for again.
silent: a first start with no serial console, as when the firmware leaves the
port off. The only sign of life is the page, over an Ethernet adapter."""
import json, shutil, sys, time
from vm import VM

board, work, stage = sys.argv[1:4]
if stage != "again":
    shutil.rmtree(work, ignore_errors=True)
v = VM(board, work, 18110 + (stage == "card"), fresh=stage != "again", net=stage == "silent",  # USB emulation is slow
       options="keyhole.boot=/dev/mmcblk0p9" if stage == "card" else "")
v.firmware(console="ttyS7" if stage == "silent" else "ttyAMA0")
bad = 0


def ok(what, cond, detail=""):
    global bad
    bad += not cond
    print(f"{board} {stage}: {'ok  ' if cond else 'FAIL'} {what}" + (f"\n      {detail}" if detail and not cond else ""), flush=True)


try:
    if stage == "silent":
        hello = json.loads(v.http(limit=100))
        ok(f"starts with nothing to print on ({time.time() - v.t0:.0f}s emulated)", hello["claimed"] is False and v.buf == "", hello)
        v.stop()
        sys.exit(bad > 0)
    if stage == "card":  # it waits for a part of the card that doesn't exist, and ends up in a shell
        v.expect(r"job control turned off", 120)
        v.s.sendall(b"stty -echo; PS1=; PS2=; dmesg -n 1; echo quiet''now\n")
        v.expect(r"quietnow\n", 30)
        log = v.sh("dmesg | grep -E 'mmcblk0:|looking for the SD|mmc0: (new|card)'")
        ok("the kernel looked for the card once, and again each time it was asked", log.count("looking for the SD card again") == 3 and log.count("mmcblk0: p1 p2") + log.count("mmcblk0: p1\n") == 4, log)
        ok("and it works after that", "keyhole" in v.sh("mount -t vfat -o ro /dev/mmcblk0p1 /boot && cat /boot/a/cmdline.txt"), v.sh("ls /dev/mmc* /boot"))
        ok("nobody checks on it every second", "non-removable" in v.sh("ls /proc/device-tree/soc/mmc@7e202000"))
        v.stop()
        sys.exit(bad > 0)
    v.shell()
    boot = v.sh("cat /run/keyhole/boot.txt")
    mb = int(v.sh("df -m /data | awk 'END {print $2}'"))
    ok(f"storage is on the card ({mb} MB)", mb > 1500 and "mmcblk0p2 /data ext4" in v.sh("grep /data /proc/mounts"), boot)
    ok("boot partition is read-only", " ro," in v.sh("grep ' /boot ' /proc/mounts"))
    hello = json.loads(v.poll("wget -qO- http://127.0.0.1/api/hello", r"^\{.*\}$", 60))
    ok("web page answers", hello["claimed"] is False and "<title>" in v.sh("wget -qO- http://127.0.0.1/"), hello)
    print(f"{board} {stage}: page after {time.time() - v.t0:.0f}s emulated; {hello['board']}", flush=True)
    if stage == "first":
        ok("storage was made", "preparing storage" in boot, boot)
        ok("first-start marker cleared", "new-card" not in v.sh("ls /boot"))
        v.sh("echo keep > /data/files/note; sync")
    else:
        ok("files survived", v.sh("cat /data/files/note") == "keep")
        ok("storage left alone", "preparing" not in boot, boot)
    print(v.sh("free -m; ps -o rss,comm | sort -rn | head -5; cat /run/keyhole/boot.txt /run/keyhole/log /run/keyhole/crash.txt; uname -rm"), flush=True)
    v.sh("sync")
except Exception as e:
    ok(f"{type(e).__name__}: {e}", False)
finally:
    v.stop()
sys.exit(bad > 0)
