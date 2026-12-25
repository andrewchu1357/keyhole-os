#!/usr/bin/env python3
"""Write internal/zones/zones.txt: every time zone and its current rule.

A full time zone database is megabytes of history. Keyhole only needs to know
what time it is now, and that is one short line per place. Run this again now
and then on an up-to-date computer, because governments change the rules.
usage: zones.py [/usr/share/zoneinfo] [output]"""
import os, sys

src = sys.argv[1] if len(sys.argv) > 1 else '/usr/share/zoneinfo'
dst = sys.argv[2] if len(sys.argv) > 2 else os.path.join(os.path.dirname(__file__), '../internal/zones/zones.txt')
out = {}
for top, dirs, names in os.walk(src):
    dirs[:] = [d for d in dirs if d not in ('posix', 'right')]
    for n in names:
        p = os.path.join(top, n)
        z = os.path.relpath(p, src)
        if z in ('localtime', 'posixrules', 'Factory'):
            continue
        b = open(p, 'rb').read()
        if b[:4] == b'TZif' and b[4:5] >= b'2':
            rule = b.rstrip(b'\n').rsplit(b'\n', 1)[1].decode()
            if rule:
                out[z] = rule
# Browsers still use some old names. "L Asia/Kolkata Asia/Calcutta" links one to its place.
OLD = {'Asia/Calcutta': 'Asia/Kolkata', 'Asia/Saigon': 'Asia/Ho_Chi_Minh', 'Asia/Katmandu': 'Asia/Kathmandu', 'Asia/Rangoon': 'Asia/Yangon',
       'Europe/Kiev': 'Europe/Kyiv', 'America/Buenos_Aires': 'America/Argentina/Buenos_Aires', 'America/Indianapolis': 'America/Indiana/Indianapolis',
       'America/Louisville': 'America/Kentucky/Louisville', 'America/Catamarca': 'America/Argentina/Catamarca', 'America/Cordoba': 'America/Argentina/Cordoba',
       'America/Jujuy': 'America/Argentina/Jujuy', 'America/Mendoza': 'America/Argentina/Mendoza', 'America/Godthab': 'America/Nuuk',
       'America/Coral_Harbour': 'America/Atikokan', 'Atlantic/Faeroe': 'Atlantic/Faroe', 'Africa/Asmera': 'Africa/Asmara', 'Pacific/Truk': 'Pacific/Chuuk',
       'Pacific/Ponape': 'Pacific/Pohnpei', 'Pacific/Enderbury': 'Pacific/Kanton', 'Asia/Dacca': 'Asia/Dhaka', 'Asia/Macao': 'Asia/Macau'}
links = [l.split()[1:3] for l in open(os.path.join(src, 'tzdata.zi')) if l.startswith('L ')] if os.path.exists(os.path.join(src, 'tzdata.zi')) else []
for old, new in [(b, a) for a, b in links] + list(OLD.items()):
    if old not in out and new in out:
        out[old] = out[new]
with open(dst, 'w') as f:
    f.writelines(f'{z} {r}\n' for z, r in sorted(out.items()))
print(len(out), 'time zones')
