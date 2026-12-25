#!/usr/bin/env python3
"""Keep an emulated board running, to poke at by hand.
  keep.py <board> <workdir> [new] [radios]    start it (stops by itself after an hour)
  keep.py <workdir> '<command>' [seconds]     run a command on it"""
import sys, time
from pathlib import Path
from radios import kit
from vm import BOARDS, VM

if sys.argv[1] in BOARDS:
    board, work, more = sys.argv[1], sys.argv[2], sys.argv[3:]
    v = VM(board, work, 0, net=False, fresh="new" in more)
    if "new" in more and "radios" in more:
        v.put(kit("k7" if board == "zero-2-w" else "k6", v.work / "test"))
    v.firmware()
    v.shell()
    v.s.close()
    print("ready", flush=True)
    time.sleep(3600)
else:
    v = VM.attach(sys.argv[1])
    print(v.sh(sys.argv[2], int(sys.argv[3]) if len(sys.argv) > 3 else 40))
