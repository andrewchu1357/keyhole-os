#!/usr/bin/env python3
"""Everything apart from the network, on an emulated board.
usage: system.py <board> <workdir> use|restart|recover|update|rollback|broken|upgrade
"upgrade" goes from the image in $OLD to the one just built."""
import json, os, re, shlex, shutil, subprocess, sys, time
from pathlib import Path
from radios import kit
from vm import REPO, VM

board, work, part = sys.argv[1], Path(sys.argv[2]), sys.argv[3]
shutil.rmtree(work, ignore_errors=True)
v = VM(board, work, 0, net=False, mb=512 if part == "recover" else 2048, image=os.environ["OLD"] if part == "upgrade" else None)  # erasing is slow in the emulator
bad, t0, cookie = 0, time.time(), ""


def ok(what, cond, detail=""):
    global bad
    bad += not cond
    print(f"{time.time() - t0:4.0f}s {board} {part}: {'ok  ' if cond else 'FAIL'} {what}" + (f"\n      {str(detail)[:900]}" if detail and not cond else ""), flush=True)


def call(path, data=None, limit=60):
    post = f"--post-data {shlex.quote(json.dumps(data))} --header 'Content-Type: application/json'" if data is not None else ""
    out = v.sh(f"wget -q -T 40 -O- {post} --header 'Cookie: {cookie}' http://127.0.0.1{path} 2>&1", limit)
    try:
        return json.loads(out[out.index("{"):])
    except ValueError:
        return {"raw": out}


def login(path, data):
    global cookie
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(data)) + f" http://127.0.0.1{path} 2>&1", 90)
    m = re.search(r"keyhole=[^;\s]+", r)
    if not m:
        raise RuntimeError(f"{path}: {r}")
    cookie = m[0]


def up():
    """Wait for the shell and the page after a start."""
    v.shell()
    v.poll("wget -qO- http://127.0.0.1/api/hello", r'"claimed"', 60)


def until(what, f, limit=60):
    end = time.time() + limit
    while time.time() < end:
        r = f()
        if r:
            ok(what, True)
            return r
        time.sleep(1)
    ok(what, False, v.sh("tail -n 25 /run/keyhole/log"))


setup = {"name": "Attic Pi", "tag": "blue", "country": "NL", "ssid": "Attic Pi", "wifiPassword": "seven-green-kettles", "ownerPassword": "open-sesame"}


def use():
    out = v.sh(f"/boot/test/peer term 127.0.0.1:80 '{cookie}' 'stty size; id -u; pwd; hostname; vi --help 2>&1 | head -1' | tr -cd '\\11\\12\\15\\40-\\176' | sed 's/You are root/Hello/'", 60)
    ok("terminal: right size, administrator, in the files folder", all(re.search(p, out, re.M) for p in (r"^31 97\r?$", r"^0\r?$", r"^/data/files\r?$", r"^attic-pi\r?$")), repr(out))
    v.sh("echo 'hello there' > /tmp/x")
    up1 = v.sh(f"/boot/test/peer put 'http://127.0.0.1/api/files/upload?path=notes/a%20b.txt' '{cookie}' /tmp/x")
    ok("files: upload, making the folder", up1.startswith("200") and v.sh("cat '/data/files/notes/a b.txt'") == "hello there", up1)
    ok("files: belong to the ordinary account", v.sh("stat -c %u '/data/files/notes/a b.txt'") == "1000")

    script = "id -u; echo made > made.txt; (echo x > /etc/nope) 2>&1; keyhole pin 17 on && keyhole pin 17; keyhole status; sleep 500"
    r = call("/api/programs", {"id": "", "name": "Try things", "command": script, "autostart": True, "admin": False})
    call(f"/api/programs/{r['id']}/start", {})
    log = lambda: call(f"/api/programs/{r['id']}/log").get("text", "")
    t = until("programs: one starts and talks", lambda: (lambda x: x if "sleep" in x or x.count("\n") > 5 else None)(log()), 40) or log()
    ok("programs: run as the ordinary account", t.startswith("1000\n"), t)
    ok("programs: can write to files but not to the system", v.sh("cat /data/files/made.txt") == "made" and re.search(r"nope.*(denied|Read-only)", t, re.I), t)
    ok("programs: can use the pins", re.search(r"^1$", t, re.M), t)
    ok("programs: can ask how Keyhole is", re.search(r"^version +" + re.escape((REPO / "VERSION").read_text().strip()) + "$", t, re.M), t)
    pin = next(p for p in call("/api/pins")["pins"] if p["bcm"] == 17)
    ok("pins: the page sees what the program did", pin["mode"] == "out" and pin["high"], pin)
    ok("pins: and can change it", call("/api/pins/17", {"mode": "out", "high": False}).get("high") is False)
    crash = call("/api/programs", {"id": "", "name": "Crasher", "command": "echo try; exit 3", "autostart": True, "admin": True})["id"]
    call(f"/api/programs/{crash}/start", {})

    # A program started by a pin, which here is an output that a script switches.
    call("/api/pins/22", {"mode": "out", "high": False})
    bell = call("/api/programs", {"id": "", "name": "Bell", "command": "echo ding >> bell.txt", "when": "pin", "pin": 22, "edge": "high", "admin": False})
    ok("pins: a program can wait for one", "id" in bell, bell)
    time.sleep(1)
    v.sh("keyhole pin 22 on")
    until("and runs when it changes", lambda: v.sh("cat /data/files/bell.txt") == "ding", 15)
    v.sh("keyhole pin 22 off"); time.sleep(1); v.sh("keyhole pin 22 on")
    until("each time", lambda: v.sh("cat /data/files/bell.txt").split() == ["ding", "ding"], 15)
    call("/api/system/zone", {"zone": "Asia/Kolkata"})
    # A Pi has no clock of its own. It learns the time from the browser that signs in.
    early = call("/api/programs", {"id": "", "name": "Early", "command": "true", "when": "times", "at": "00:00", "admin": False})
    p = next(p for p in call("/api/programs")["items"] if p["id"] == early["id"])
    ok("times: it says so while it doesn't know the time", "clock" in p.get("problem", "") or "time" in p.get("problem", ""), (p, v.sh("date")))
    v.sh(f"/boot/test/peer del http://127.0.0.1/api/programs/{early['id']} '{cookie}'")
    login("/api/signin", {"password": "open-sesame", "now": 1798000000000})
    now = int(v.sh("date +%s"))
    ok("and then takes it from the browser", now >= 1798000000, now)
    at = time.gmtime(now + 19800 + 60 + (60 if now % 60 > 40 else 0))  # the next minute there
    clock = call("/api/programs", {"id": "", "name": "Clock", "command": "date +%H:%M > clock.txt", "when": "times", "at": time.strftime("%H:%M", at), "admin": False})
    until("times: a program runs at its minute, in the owner's time zone", lambda: v.sh("cat /data/files/clock.txt 2>/dev/null") == time.strftime("%H:%M", at), 130)
    ok("times: once", next(p for p in call("/api/programs")["items"] if p["id"] == clock["id"])["starts"] == 1)
    for x in (bell, clock):
        v.sh(f"/boot/test/peer del http://127.0.0.1/api/programs/{x['id']} '{cookie}'")
    ok("history: it has begun", len(call("/api/history").get("cpu", [])) > 0, call("/api/history"))
    ok("backup: comes without the owner password", call("/api/system/backup").get("settings", {}).get("ownerHash") == "")

    v.bounce()
    until("a crash of Keyhole itself: it comes back", lambda: "claimed" in call("/api/hello"), 40)
    login("/api/signin", {"password": "open-sesame"})
    until("and so do the programs, once each", lambda: v.sh("pgrep -f '^sleep 500' | wc -l") == "1" and call("/api/programs")["items"][0]["running"], 30)
    until("a crashing program is tried again, more slowly each time", lambda: (lambda p: p["starts"] >= 3 and "Trying again" in p["note"])(call("/api/programs")["items"][1]), 40)
    mem = int(v.sh("awk '/MemAvailable/ {print $2}' /proc/meminfo")) // 1024
    total = int(v.sh("awk '/MemTotal/ {print $2}' /proc/meminfo")) // 1024
    ok(f"memory: {total - mem} MB of {total} MB in use", total - mem < 60)


def restart():
    r = call("/api/programs", {"id": "", "name": "Sleeper", "command": "sleep 500", "autostart": True, "admin": False})
    call("/api/programs", {"id": "", "name": "Not me", "command": "sleep 600", "autostart": False, "admin": False})
    call(f"/api/programs/{r['id']}/start", {})
    call("/api/pins/17", {"mode": "out", "high": True})
    call("/api/pins/27", {"mode": "in", "pull": "up"})
    v.sh("echo made > /data/files/made.txt")
    call("/api/system/restart", {})
    v.ended()
    ok("restart from the page", "Restarting system" in v.buf, v.buf[-300:])
    v.firmware()
    up()
    until("programs start again by themselves", lambda: v.sh("pgrep -f 'sleep 500'"), 30)
    ok("but only the ones that should", not v.sh("pgrep -f 'sleep 600'"))
    login("/api/signin", {"password": "open-sesame"})
    pins = {p["bcm"]: p for p in call("/api/pins")["pins"]}
    ok("pins are put back as they were", pins[17]["mode"] == "out" and pins[17]["high"] and pins[27]["mode"] == "in" and pins[27]["pull"] == "up", (pins[17], pins[27]))
    ok("the name, the files and the settings are still there", v.sh("hostname; cat /data/files/made.txt").split() == ["attic-pi", "made"])
    call("/api/system/off", {})
    v.ended()
    ok("turn off from the page", "Power down" in v.buf, v.buf[-300:])


def recover():
    v.sh("echo made > /data/files/made.txt; sync")
    v.stop()
    v.mark("reset-password")
    v.firmware()
    up()
    h = call("/api/hello")
    ok("reset-password on the card: back to setup, files kept", h["claimed"] is False and v.sh("cat /data/files/made.txt") == "made", h)
    ok("and the marker is gone", "reset-password" not in v.sh("ls /boot"))
    login("/api/setup", setup)
    out = v.sh("wget -S -O- --header 'Content-Type: application/json' --header 'Cookie: %s' --post-data '{\"password\":\"wrong\"}' http://127.0.0.1/api/system/erase 2>&1" % cookie)
    ok("erasing needs the password", "403" in out, out)
    call("/api/system/erase", {"password": "open-sesame"})
    v.ended()
    v.firmware()
    up()
    ok("erase: like new", call("/api/hello")["claimed"] is False and v.sh("ls /data/files") == "" and "factory-reset" not in v.sh("ls /boot"), v.sh("ls /data/files /boot"))


def install(name, **how):
    """Upload an update, start it, and do the firmware's part."""
    v.sh("echo keep > /data/files/note")
    out = v.sh(f"/boot/test/peer put http://127.0.0.1/api/system/update '{cookie}' /boot/test/{name}.khu", 200)
    ok("a signed update is accepted", out.startswith("200"), out)
    st = call("/api/status")["update"]["last"]
    ok("and waits to be started", st["state"] == "ready" and st["to"] == "9.9.9", st)
    # On a slow run Keyhole may just be writing its log there, because nobody can reach it.
    for _ in range(20):
        if " ro," in v.sh("grep ' /boot ' /proc/mounts"):
            break
        time.sleep(1)
    ok("the boot partition is read-only again", " ro," in v.sh("grep ' /boot ' /proc/mounts"), v.sh("tail -n 5 /run/keyhole/log"))
    call("/api/system/update/start", {})
    v.ended()
    slot, trying = v.firmware(**how)
    ok("it asks the firmware to try the new copy once", slot == "b" and trying, v.buf[-300:])


def back():
    """The old version should be running again, with everything in place."""
    slot, trying = v.firmware()
    up()
    login("/api/signin", {"password": "open-sesame"})
    s = call("/api/status")
    ok("the old version is back", slot == "a" and not trying and s["version"] != "9.9.9" and s["update"]["last"]["state"] == "failed", s["update"])
    ok("and the owner's files", v.sh("cat /data/files/note") == "keep")


def on_trial():
    up()
    login("/api/signin", {"password": "open-sesame"})
    s = call("/api/status")
    ok("the new version is on trial", s["update"]["trial"] and "slot=b" in v.sh("cat /proc/cmdline") and s["version"] == "9.9.9", s["update"])


def update():
    install("new")
    on_trial()
    v.sh("sh /boot/test/radios.sh", check=True)  # so there is a way to reach it
    until("it is kept once it has been reachable for a minute", lambda: call("/api/status")["update"]["last"]["state"] == "done", 150)
    call("/api/system/restart", {})
    v.ended()
    slot, trying = v.firmware()
    up()
    ok("and is what starts from then on", slot == "b" and not trying and call("/api/hello")["version"] == "9.9.9")
    ok("the owner's files are still there", v.sh("cat /data/files/note") == "keep")


def upgrade():
    """A real update, from the last version people have to this one."""
    want = (REPO / "VERSION").read_text().strip()
    r = call("/api/programs", {"id": "", "name": "Sleeper", "command": "sleep 500", "autostart": True, "admin": False})
    call("/api/programs", {"id": "", "name": "Not me", "command": "sleep 600", "autostart": False, "admin": False})
    call(f"/api/programs/{r['id']}/start", {})
    v.sh("echo keep > /data/files/note")
    out = v.sh(f"/boot/test/peer put http://127.0.0.1/api/system/update '{cookie}' /boot/test/new.khu", 200)
    ok("the old version accepts it", out.startswith("200"), out)
    call("/api/system/update/start", {})
    v.ended()
    v.firmware()
    up()
    login("/api/signin", {"password": "open-sesame"})
    ok(f"{want} starts, and the owner can sign in", call("/api/status")["version"] == want)
    p = {x["name"]: x for x in call("/api/programs")["items"]}
    ok("programs keep when they run", p["Sleeper"]["when"] == "always" and p["Not me"]["when"] == "manual", p)
    until("and the one that should be running is", lambda: v.sh("pgrep -f 'sleep 500'") and not v.sh("pgrep -f 'sleep 600'"), 30)
    ok("the owner's files are still there", v.sh("cat /data/files/note") == "keep")
    v.sh("sh /boot/test/radios.sh", check=True)
    until("it is kept", lambda: call("/api/status")["update"]["last"]["state"] == "done", 150)


def rollback():
    install("new")
    on_trial()
    v.stop()  # someone pulls the plug before the minute is up
    v.buf = ""
    back()


def broken():
    install("broken", debug=False)  # as shipped: no test shell to fall into
    v.ended(90)
    ok("it gives up by itself", True)
    back()
    ok("and left a log on the card", "couldn't start" in v.sh("head -c 300 /boot/keyhole-log.txt"))


try:
    files = kit("k7" if board == "zero-2-w" else "k6", work / "test")
    if part in ("update", "rollback", "broken"):
        name = "broken.khu" if part == "broken" else "new.khu"
        shutil.copy(REPO / "cache/vm/updates" / name, files)
    if part == "upgrade":
        shutil.copy(REPO / f"out/keyhole-os-{(REPO / 'VERSION').read_text().strip()}.khu", files / "new.khu")
    v.put(files)
    v.firmware()
    up()
    login("/api/setup", setup)
    {"use": use, "restart": restart, "recover": recover, "update": update, "rollback": rollback, "broken": broken, "upgrade": upgrade}[part]()
except Exception as e:
    ok(f"{type(e).__name__}: {e}", False)
finally:
    v.stop()
print(f"{board} {part}: {'all good' if not bad else str(bad) + ' failed'} after {time.time() - t0:.0f}s")
sys.exit(bad > 0)
