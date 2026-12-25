#!/usr/bin/env python3
"""What Keyhole OS costs to run: memory, processor time, processes started and
SD card writes, while nobody is looking. usage: cost.py <workdir> [part ...]

The emulated Zero W runs one instruction every 2 ns, whatever this computer is
doing, so the figures can be compared from one build to the next and are near
what a real one would need. Time in which it has nothing to do is skipped.
IMAGE=<file.img> measures another build. SECS=<n> sets how long to watch.
WAKES=1 also lists what keeps waking the processor up."""
import json, os, re, shlex, shutil, subprocess, sys, time, urllib.request, zlib
from pathlib import Path
from radios import kit
from vm import REPO, VM

work, parts = Path(sys.argv[1]), sys.argv[2:] or ["idle"]
SECS = int(os.environ.get("SECS", 300))
shutil.rmtree(work, ignore_errors=True)
work.mkdir(parents=True)

# Prints one line of counters per process, then the machine's own.
SNAP = r"""cat > /tmp/snap <<'X'
#!/bin/sh
for d in /proc/[0-9]*; do
	read -r s < $d/stat 2>/dev/null || continue
	n=${s#*(}; n=${n%)*}; set -- ${s##*) }
	[ "$2" = 2 ] || [ ${d#/proc/} = 2 ] && { echo "K $((${12} + ${13}))"; continue; }
	pss=0; anon=0; sw=0
	while read -r k v _; do case $k in Pss:) pss=$v ;; Pss_Anon:) anon=$v ;; SwapPss:) sw=$v ;; esac; done < $d/smaps_rollup 2>/dev/null
	echo "P ${d#/proc/} $n $((${12} + ${13} + ${14} + ${15})) $pss $anon $sw"
done
grep -E '^(ctxt|processes|intr|cpu) ' /proc/stat | cut -d' ' -f1-9
cat /proc/uptime
grep -E '^(MemTotal|MemFree|MemAvailable|Cached|Buffers|Shmem|Slab|SReclaimable|SUnreclaim|KernelStack|PageTables|VmallocUsed|Percpu|AnonPages|SwapTotal|SwapFree):' /proc/meminfo
awk '{s += $2} END {print "Modules: " s / 1024}' /proc/modules
grep ' mmcblk0 ' /proc/diskstats
X
chmod +x /tmp/snap"""


def snap(v):
    s = {"p": {}, "m": {}, "kernel": 0}
    for l in v.sh("/tmp/snap", 120).splitlines():
        f = l.split()
        if not f:
            continue
        if f[0] == "K":
            s["kernel"] += int(f[1])
        elif f[0] == "P":
            s["p"][f[1]] = (f[2], int(f[3]), int(f[4]), int(f[5]), int(f[6]))
        elif f[0] in ("ctxt", "processes", "intr"):
            s[f[0]] = int(f[1])
        elif f[0] == "cpu":
            s["cpu"] = [int(x) for x in f[1:]]
        elif f[0].endswith(":"):
            s["m"][f[0][:-1]] = float(f[1])
        elif len(f) == 2:
            s["up"] = float(f[0])
        elif "mmcblk0" in f:
            i = f.index("mmcblk0")
            s["writes"], s["written"], s["read"] = int(f[i + 5]), int(f[i + 7]) // 2, int(f[i + 3]) // 2
    return s


def watch(v, name, secs=None):
    """Compare two moments, with nobody looking in between."""
    secs = secs or SECS
    v.sh("sync; echo 3 > /proc/sys/vm/drop_caches; sleep 25", 120)  # let what came before settle
    v.sh("touch /tmp/mark")
    a = snap(v)
    v.sh(f"sleep {secs}", secs + 60)
    b = snap(v)
    t = b["up"] - a["up"]
    busy = sum(b["cpu"]) - sum(a["cpu"]) - (b["cpu"][3] + b["cpu"][4] - a["cpu"][3] - a["cpu"][4])
    m = b["m"]
    procs = {}
    for pid, (n, ticks, pss, anon, sw) in b["p"].items():
        if n in ("snap", "sh", "sleep") and pid not in a["p"] or n == "sh":
            continue
        was = a["p"].get(pid, (n, 0))[1]
        q = procs.setdefault(n, [0, 0, 0, 0])
        for i, x in enumerate((pss, anon, sw, (ticks - was) * 10 / t * 60)):
            q[i] += x
    r = {
        "part": name, "secs": round(t),
        "used_mb": round((m["MemTotal"] - m["MemAvailable"]) / 1024, 1),
        "unreclaimable_mb": round((m["AnonPages"] + m["SUnreclaim"] + m["KernelStack"] + m["PageTables"] + m["Shmem"] + m["Percpu"] + m["Modules"]) / 1024, 1),
        "anon_mb": round(m["AnonPages"] / 1024, 1), "slab_mb": round(m["SUnreclaim"] / 1024, 1), "modules_mb": round(m["Modules"] / 1024, 1), "shmem_mb": round(m["Shmem"] / 1024, 1),
        "busy_ms_per_min": round(busy * 10 / t * 60), "forks_per_min": round((b["processes"] - a["processes"]) / t * 60, 1),
        "switches_per_s": round((b["ctxt"] - a["ctxt"]) / t, 1), "writes_per_hour": round((b["writes"] - a["writes"]) / t * 3600, 1), "written_kb_per_hour": round((b["written"] - a["written"]) / t * 3600),
        "procs": {n: {"pss_kb": q[0], "anon_kb": q[1], "swap_kb": q[2], "ms_per_min": round(q[3])} for n, q in sorted(procs.items(), key=lambda x: -x[1][0])},
    }
    r["wrote"] = v.sh("find /data -newer /tmp/mark | head -n 12").split()
    print(json.dumps(r), flush=True)
    return r


# What wakes the processor: how often each thread ran and for how long.
WAKES = r"""cat > /tmp/wakes <<'X'
for d in /proc/[0-9]*/task/[0-9]*; do
	n=; v=0; i=0
	while read -r k a _; do case $k in Name:) n=$a ;; voluntary_ctxt_switches:) v=$a ;; nonvoluntary_ctxt_switches:) i=$a ;; esac; done < $d/status 2>/dev/null
	read -r t _ < $d/schedstat 2>/dev/null || t=0
	echo "$d $n $((v + i)) $t"
done
X
cat > /tmp/compare <<'X'
FNR == NR {n[$1] = $3; t[$1] = $4; next}
$3 - n[$1] > 2 {printf "%.2f %.1f %s\\n", ($3 - n[$1]) / S, ($4 - t[$1]) / 1e6 * 60 / S, $2}
X"""


def wakes(v, name):
    v.sh(WAKES.replace("\\\\n", "\\n"))
    out = v.sh(f"sh /tmp/wakes > /tmp/w1; cat /proc/interrupts > /tmp/i1; sleep {SECS}; sh /tmp/wakes > /tmp/w2; cat /proc/interrupts > /tmp/i2; "
               f"awk -v S={SECS} -f /tmp/compare /tmp/w1 /tmp/w2 | sort -rn | head -24; "
               f"awk -v S={SECS} 'NR == FNR {{n[$1] = $2; next}} $2 - n[$1] > 2 {{printf \"%.2f irq %s %s %s\\n\", ($2 - n[$1]) / S, $1, $4, $5}}' /tmp/i1 /tmp/i2", 300)
    print(json.dumps({"part": name + " wakes"}), "\n  per second, ms per minute, thread\n  " + out.replace("\n", "\n  "), flush=True)


OWNER = {"name": "Attic Pi", "tag": "blue", "country": "NL", "ssid": "Attic Pi", "wifiPassword": "seven-green-kettles", "ownerPassword": "open-sesame"}
cookie = ""


def call(v, path, data=None, limit=90):
    post = f"--post-data {shlex.quote(json.dumps(data))} --header 'Content-Type: application/json'" if data is not None else ""
    out = v.sh(f"wget -q -T 60 -O- {post} --header 'Cookie: {cookie}' http://127.0.0.1{path} 2>&1", limit)
    try:
        return json.loads(out[out.index("{"):])
    except ValueError:
        return {"raw": out}


def until(v, what, f, limit=240):
    end = time.time() + limit
    while time.time() < end:
        try:
            r = f()
        except OSError:
            r = None
        if r:
            return r
        time.sleep(0.3)
    print(f"FAIL {what}\n" + v.sh("tail -n 25 /run/keyhole/log"), flush=True)
    sys.exit(1)


def blocklist(v):
    """Leave Keyhole a list of ad servers as if it had fetched one."""
    v.sh("mkdir -p /data/keyhole; cp /boot/test/blocklist /data/keyhole/blocklist; chmod 600 /data/keyhole/blocklist", check=True)


def lists(dest):
    """Real lists, if there are copies in cache/lists: hosts.txt and AdGuard's."""
    src = REPO / "cache/lists"
    if (src / "adguard-filter-1.txt").exists():
        shutil.copy(src / "adguard-filter-1.txt", dest)
    if (src / "hosts.txt").exists():
        prints = set()
        for l in (src / "hosts.txt").read_text().splitlines():
            if l.startswith("0.0.0.0 ") and l != "0.0.0.0 0.0.0.0":
                h = 0xCBF29CE484222325
                for c in l.split()[1].lower().encode():
                    h = (h ^ c) * 0x100000001B3 % 2**64
                prints.add(h)
        d = b"KHBLOCK1" + int(time.time()).to_bytes(8, "little") + b"".join(h.to_bytes(8, "little") for h in sorted(prints))
        (Path(dest) / "blocklist").write_bytes(d + zlib.crc32(d).to_bytes(4, "little"))


def tailnet(v):
    """Join the pretend tailnet from tests/tailnet, never a real one."""
    login, relay, command, tunnel = (v.port + n for n in (5, 6, 7, 8))
    helpers.append(subprocess.Popen([REPO / "cache/tailscale/testnet/testnet", str(work), str(login), str(relay), str(command), str(tunnel)], stderr=open(work / "testnet.log", "w")))
    mine = lambda path: urllib.request.urlopen(f"http://127.0.0.1:{command}{path}", timeout=40).read().decode()
    until(v, "the pretend tailnet", lambda: "desk" in mine("/nodes"))
    for n in (login, relay):
        v.sh(f"/boot/test/peer relay 127.0.0.1:{n} 10.0.2.2:{n} >/dev/null 2>&1 &")
    call(v, "/api/tailnet", {"on": True, "server": f"http://127.0.0.1:{login}"})
    state = lambda: call(v, "/api/tailnet").get("status", {})
    until(v, "a sign-in link", lambda: state().get("url"))
    mine("/approve?url=" + urllib.request.quote(state()["url"], safe=""))
    until(v, "connected", lambda: state().get("state") == "on")


def main():
    global cookie
    radio = not os.environ.get("CABLE")
    v = VM("zero-w" if radio else "zero", work, int(os.environ.get("PORT", 18900)), net=not radio, extra=["-icount", "shift=1,sleep=off"], forward={})
    test = kit("k6", v.work / "test")
    if {"ads", "adguard"} & set(parts):
        lists(test)
    v.put(test)
    v.firmware()
    v.shell(300)
    v.sh(SNAP)
    print(json.dumps({"part": "start", "boot": v.sh("cat /run/keyhole/boot.txt").splitlines(), "log": v.sh("head -n 12 /run/keyhole/log").splitlines()}), flush=True)
    if radio:
        v.sh("sh /boot/test/radios.sh", 120, check=True)
        until(v, "hotspot", lambda: "AP-ENABLED" in v.sh("grep hostapd /run/keyhole/log"))
    until(v, "the page", lambda: "claimed" in call(v, "/api/hello"))
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(OWNER)) + " http://127.0.0.1/api/setup 2>&1", 120)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]
    if radio:
        until(v, "hotspot with its own name", lambda: "Attic Pi" in v.sh("iw dev"))
    for part in parts:
        if part == "idle":
            pass
        elif part == "joined":
            v.sh("router-up 11", check=True)
            call(v, "/api/network/home", {"ssid": "Maple House", "password": "maple-syrup-1"})
            until(v, "joined", lambda: call(v, "/api/status").get("net", {}).get("wifi", {}).get("home") == "joined")
        elif part == "sensors":
            call(v, "/api/sensors", {"i2c": True})
        elif part == "pin-program":
            call(v, "/api/pins/17", {"mode": "in", "pull": "up"})
            call(v, "/api/programs", {"name": "Button", "command": "true", "when": "pin", "pin": 17, "edge": "low"})
        elif part == "ssh":
            v.sh("dropbearkey -t ed25519 -f /tmp/k | grep ^ssh > /tmp/k.pub")
            call(v, "/api/ssh/add", {"key": v.sh("cat /tmp/k.pub")})
            until(v, "ssh", lambda: v.sh("pidof dropbear"))
        elif part == "website":
            call(v, "/api/apps/website", {"on": True})
        elif part == "mosquitto":
            call(v, "/api/apps/mosquitto", {"on": True, "settings": {"password": "long-enough"}})
        elif part == "page":  # what an open home page asks for
            asks = os.environ.get("ASKS") or "4:/api/status?with=programs 55:/api/history"
            v.sh(f"(/boot/test/peer poll 127.0.0.1 '{cookie}' {asks} > /tmp/page 2>&1 &)")
        elif part == "ads":
            blocklist(v)
            call(v, "/api/network/blocking", {"on": True})
            until(v, "the list", lambda: call(v, "/api/network/blocking").get("status", {}).get("names", 0) > 50000)
        elif part == "adguard":
            v.sh("mkdir -p /data/apps/adguard-home/data/filters; cp /boot/test/adguard-filter-1.txt /data/apps/adguard-home/data/filters/1.txt; chown -R 3002:3002 /data/apps/adguard-home; chmod 700 /data/apps/adguard-home")
            call(v, "/api/apps/adguard-home", {"on": True, "settings": {"password": "long-enough"}})
            until(v, "its page", lambda: "Login" in v.sh("wget -q -T 20 -O- http://127.0.0.1:3000/login.html | grep -o '<title>Login' 2>&1"))
            until(v, "it blocks", lambda: "0.0.0.0" in v.sh("nslookup doubleclick.net 127.0.0.1:5335 2>&1"))
        elif part == "tailnet":  # needs CABLE=1, and tests/tailnet/build.sh
            tailnet(v)
        elif part.startswith("terminal"):
            v.sh(f"(/boot/test/peer term 127.0.0.1 '{cookie}' 'true' >/dev/null 2>&1; true)", 60)
        else:
            sys.exit(f"no such part: {part}")
        watch(v, part)
        if os.environ.get("WAKES"):
            wakes(v, part)
    v.stop()


helpers = []
try:
    main()
finally:
    for h in helpers:
        h.kill()
