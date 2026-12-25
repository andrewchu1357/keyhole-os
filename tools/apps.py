#!/usr/bin/env python3
"""Put the add-on apps together: each app's programs and the libraries that the
system itself doesn't have. usage: apps.py <repo> <built root> <destination>"""
import json, re, shutil, subprocess, sys
from pathlib import Path

repo, root, dest = map(Path, sys.argv[1:4])
extra = repo / "cache/extra"
versions = {}
for block in (extra / "lib/apk/db/installed").read_text().split("\n\n"):
    f = dict(l.split(":", 1) for l in block.splitlines() if l[1:2] == ":" and l[0] in "PV")
    if "P" in f:
        versions[f["P"]] = f["V"].rsplit("-r", 1)[0]


def needed(path):
    out = subprocess.run(["readelf", "-d", path], capture_output=True, text=True, check=True).stdout
    return re.findall(r"\(NEEDED\).*\[(.+?)\]", out)


def find(name, folders):
    for d in folders:
        p = extra / d / name
        if p.exists():
            return p.resolve()
    raise SystemExit(f"apps.py: {name} isn't in the packages")


for conf in sorted((repo / "apps").glob("*/app.json")):
    app = json.loads(conf.read_text())
    ident, d = app["id"], dest / app["id"]
    assert ident == conf.parent.name, conf
    (d / "bin").mkdir(parents=True)
    (d / "lib").mkdir()
    queue, have = [], set()
    for name in app.pop("programs"):
        src = find(name, ("usr/bin", "usr/sbin", "bin", "sbin"))
        shutil.copy2(src, d / "bin" / name)
        (d / "bin" / name).chmod(0o755)  # apps have accounts of their own
        queue.append(src)
    while queue:
        for lib in needed(queue.pop()):
            if lib in have:
                continue
            have.add(lib)
            src = find(lib, ("lib", "usr/lib"))
            queue.append(src)
            if not (root / "lib" / lib).exists() and not (root / "usr/lib" / lib).exists():
                shutil.copy2(src, d / "lib" / lib)
    shutil.copy2(conf.parent / "start", d / "start")
    app["version"] = versions[app.pop("package")]
    (dest / f"{ident}.json").write_text(json.dumps(app, ensure_ascii=False))
    print(f"  {app['name']} {app['version']}: {len(list((d / 'lib').iterdir()))} libraries of its own")
