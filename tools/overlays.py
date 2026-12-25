#!/usr/bin/env python3
"""Prepare Raspberry Pi's overlays for loading while the system runs.

usage: overlays.py <in.dtbo> <out.dtbo> [<in.dtbo> <out.dtbo>...]

These files carry options, and parts that only some options wake up. The Pi's
firmware sorts that out at the start, but the kernel refuses a file with labels
on sleeping parts, so everything that isn't used by default is left out here."""
import struct, sys
from pathlib import Path

BEGIN, END, PROP, NOP, DONE = 1, 2, 3, 4, 9


def load(b):
    magic, _, off, strings, _, version = struct.unpack(">6I", b[:24])
    assert magic == 0xD00DFEED and version >= 16, "not a compiled device tree"
    text = lambda o: b[o : b.index(b"\0", o)].decode()
    stack, i = [("", [], [])], off
    while True:
        (tag,) = struct.unpack(">I", b[i : i + 4])
        i += 4
        if tag == BEGIN:
            name = text(i)
            i += (len(name) + 4) // 4 * 4
            stack.append((name, [], []))
        elif tag == END:
            node = stack.pop()
            stack[-1][2].append(node)
        elif tag == PROP:
            size, at = struct.unpack(">2I", b[i : i + 8])
            stack[-1][1].append((text(strings + at), b[i + 8 : i + 8 + size]))
            i += 8 + (size + 3) // 4 * 4
        elif tag == DONE:
            return stack[0][2][0]
        else:
            assert tag == NOP


def save(root):
    strings, where, out = b"", {}, b""

    def put(node):
        nonlocal strings, out
        name, props, children = node
        n = name.encode() + b"\0"
        out += struct.pack(">I", BEGIN) + n + b"\0" * (-len(n) % 4)
        for key, value in props:
            if key not in where:
                where[key] = len(strings)
                strings += key.encode() + b"\0"
            out += struct.pack(">3I", PROP, len(value), where[key]) + value + b"\0" * (-len(value) % 4)
        for c in children:
            put(c)
        out += struct.pack(">I", END)

    put(root)
    out += struct.pack(">I", DONE)
    head = 40 + 16  # the header and an empty list of reserved memory
    total = head + len(out) + len(strings)
    return struct.pack(">10I", 0xD00DFEED, total, head, head + len(out), 40, 17, 16, 0, len(strings), len(out)) + b"\0" * 16 + out + strings


def trim(root):
    name, props, children = root
    asleep = {c[0] for c in children if any(x[0] == "__dormant__" for x in c[2])}
    keep = [c for c in children if c[0] not in asleep and c[0] not in ("__symbols__", "__overrides__")]
    for k, (n, p, c) in enumerate(keep):
        if n == "__fixups__":  # who refers to labels in the main description
            fixed = []
            for label, value in p:
                left = [v for v in value.rstrip(b"\0").split(b"\0") if v.decode().split("/")[1].split(":")[0] not in asleep]
                if left:
                    fixed.append((label, b"\0".join(left) + b"\0"))
            keep[k] = (n, fixed, c)
        elif n == "__local_fixups__":
            keep[k] = (n, p, [x for x in c if x[0] not in asleep and x[0] != "__overrides__"])
    return name, props, keep


if __name__ == "__main__":
    for a, b in zip(sys.argv[1::2], sys.argv[2::2]):
        out = save(trim(load(Path(a).read_bytes())))
        assert load(out) == trim(load(Path(a).read_bytes()))
        Path(b).parent.mkdir(parents=True, exist_ok=True)
        Path(b).write_bytes(out)
