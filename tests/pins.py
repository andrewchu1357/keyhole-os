#!/usr/bin/env python3
"""Whether the kernel's reports about pins get through, on each kind of board.
QEMU's own pins never report changes, so this uses the make-believe pin
controller that comes with Linux. usage: pins.py <workdir> [board ...]"""
import os, shutil, subprocess, sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from radios import kit, modules
from vm import REPO, VM

work, boards = Path(sys.argv[1]), sys.argv[2:] or ["zero", "zero-2-w"]
shutil.rmtree(work, ignore_errors=True)
work.mkdir(parents=True)
env = dict(os.environ, PATH=f"{Path.home()}/.local/go/bin:{os.environ['PATH']}", CGO_ENABLED="0", GOOS="linux", GOARCH="arm", GOARM="6")
subprocess.run(["go", "test", "-c", "-o", work / "pins", "./internal/gpio"], cwd=REPO, env=env, check=True)


def check(i):
    board = boards[i]
    v = VM(board, work / board, 18700 + i, net=False, forward={}, options="debugfs=on")
    d = v.work / "test"
    kit("k7" if board == "zero-2-w" else "k6", d)
    modules("k7" if board == "zero-2-w" else "k6", ["gpio-mockup"], d)
    shutil.copy(work / "pins", d)
    v.put(d)
    v.firmware()
    v.shell(200)
    v.sh("mount -t debugfs none /sys/kernel/debug; ls /dev/gpiochip* > /tmp/had; insmod /boot/test/gpio-mockup.ko gpio_mockup_ranges=-1,40; sleep 1", check=True)
    out = v.sh("chip=$(ls /dev/gpiochip* | grep -vxFf /tmp/had); PINS_CHIP=$chip PINS_LEVELS=/sys/kernel/debug/gpio-mockup/${chip#/dev/} /boot/test/pins -test.v -test.run TestReports 2>&1", 100)
    v.stop()
    return board, out


with ThreadPoolExecutor() as pool:
    good = True
    for board, out in pool.map(check, range(len(boards))):
        good &= "--- PASS: TestReports" in out
        print(f"{board}: {'ok' if '--- PASS: TestReports' in out else 'FAIL'}\n{out}")
sys.exit(not good)
