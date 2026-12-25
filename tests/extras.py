#!/usr/bin/env python3
"""The parts that are switched off at first: SSH, sensors and MQTT, ad
blocking, the add-on apps, and Tailscale (with a pretend tailnet, never a real
one), and messages to a phone. usage: extras.py <board> <workdir> ssh|sensors|ads|apps|tailnet|alerts"""
import http.server, json, os, re, shutil, socket, struct, subprocess, sys, threading, time, urllib.error, urllib.request
from pathlib import Path
from radios import kit
from vm import REPO, VM

board, work, part = sys.argv[1], Path(sys.argv[2]), sys.argv[3]
shutil.rmtree(work, ignore_errors=True)
work.mkdir(parents=True)
P = 18200 + 40 * ["ssh", "sensors", "ads", "apps", "tailnet", "alerts"].index(part) + 20 * (board == "zero-2-w") + (10 if board == "zero-w" else 0)
SSH, MQTT, ADS, WEB = P + 1, P + 2, P + 3, P + 4
extra = ["-device", "tmp105,bus=i2c-bus.1,address=0x48,id=t1", "-device", "ds1338,bus=i2c-bus.1,address=0x68", "-qmp", f"unix:{work}/qmp.sock,server=on,wait=off"] if part == "sensors" else []
v = VM(board, work, P, forward={SSH: 22, MQTT: 1883, ADS: 3000, WEB: 8000}, extra=extra)
bad, t0, cookie = 0, time.time(), ""
helpers = []


def ok(what, cond, detail=""):
    global bad
    bad += not cond
    print(f"{time.time() - t0:4.0f}s {board} {part}: {'ok  ' if cond else 'FAIL'} {what}" + (f"\n      {str(detail)[:900]}" if detail and not cond else ""), flush=True)
    return cond


def ask(method, path, data=None, limit=60):
    global cookie
    q = urllib.request.Request(f"http://127.0.0.1:{P}{path}", None if data is None else json.dumps(data).encode(), {"Content-Type": "application/json", "Cookie": cookie}, method=method)
    try:
        with urllib.request.urlopen(q, timeout=limit) as r:
            cookie = (r.headers["Set-Cookie"] or cookie).split(";")[0]
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")


get = lambda path: ask("GET", path)[1]


def post(path, data):
    code, r = ask("POST", path, data)
    if code != 200:
        raise RuntimeError(f"{path}: {code} {r}")
    return r


def until(what, f, limit=60, every=1.0):
    end, r = time.time() + limit, None
    while time.time() < end:
        try:
            r = f()
        except (OSError, ValueError) as e:
            r = None
        if r:
            ok(what, True)
            return r
        time.sleep(every)
    ok(what, False, v.sh("tail -n 30 /run/keyhole/log"))


def bounce():
    """Kill Keyhole and sign in again: who is signed in is only kept in memory."""
    v.bounce()
    v.http(limit=60)
    assert ask("POST", "/api/signin", {"password": "open-sesame"})[0] == 200


def used():
    """Memory in use, in MB."""
    m = v.sh("awk '/MemTotal|MemAvailable/ {print $2}' /proc/meminfo").split()
    return (int(m[0]) - int(m[1])) // 1024


def rss(name):
    return int(v.sh(f"awk '/VmRSS/ {{print $2}}' /proc/$(pidof {name} | cut -d' ' -f1)/status") or 0) // 1024


def secure(port, *cmd, key="key", tool="ssh"):
    """This computer's own ssh, without its owner's keys, settings or list of known computers."""
    o = ["-F", "/dev/null", "-i", str(work / key), "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", f"UserKnownHostsFile={work}/known", "-o", "StrictHostKeyChecking=accept-new",
         "-o", "BatchMode=yes", "-o", "ConnectTimeout=30", "-o", "GlobalKnownHostsFile=/dev/null"]
    head = [tool, *o, "-p", str(port), "root@127.0.0.1", *cmd] if tool == "ssh" else [tool, *o, "-P", str(port), *cmd]
    quiet, hold = os.pipe()  # nobody types anything, but the input isn't closed: that would end a terminal
    try:
        return subprocess.run(head, capture_output=True, text=True, timeout=90, stdin=quiet)
    finally:
        os.close(quiet)
        os.close(hold)


def newkey(name):
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", f"{name}@desk", "-f", work / name], check=True)
    return (work / f"{name}.pub").read_text()


def ssh():
    pub = newkey("key")
    newkey("other")
    shut = lambda: secure(SSH, "true").returncode == 255
    ok("ssh: off at first", shut() and not v.sh("pidof dropbear"))
    code, r = ask("POST", "/api/ssh", {"on": True})
    ok("ssh: needs a key first", code == 400, r)
    post("/api/ssh/add", {"key": pub})
    until("ssh: the first key switches it on", lambda: get("/api/ssh")["running"], 60, 0.2)
    r = secure(SSH, "id -u; hostname; echo $KEYHOLE_NAME; tty")
    ok("ssh: a command runs, as the administrator", r.stdout.split()[:2] == ["0", "attic-pi"], r)
    r = secure(SSH, "-tt", "tty; ps w | grep -c '[d]ropbear'")
    ok("ssh: it can have a terminal", r.returncode == 0 and "/dev/pts/" in r.stdout, r)
    ok("ssh: it says so when somebody else tries", secure(SSH, "true", key="other").returncode == 255 and "Permission denied" in secure(SSH, "true", key="other").stderr)
    r = subprocess.run(["ssh", "-F", "/dev/null", "-o", "PubkeyAuthentication=no", "-o", f"UserKnownHostsFile={work}/known", "-o", "IdentityAgent=none", "-v", "-p", str(SSH), "root@127.0.0.1", "true"], capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=60)
    ok("ssh: passwords aren't even offered", "Permission denied (publickey)" in r.stderr, r.stderr[-300:])
    print_ = get("/api/ssh")["host"]
    known = subprocess.run(["ssh-keygen", "-l", "-f", work / "known"], capture_output=True, text=True).stdout
    ok("ssh: the page shows the right fingerprint", print_ and print_ in known, (print_, known))
    (work / "there.txt").write_text("carried over\n" * 5000)
    (work / "batch").write_text(f"put {work}/there.txt /data/files/there.txt\nget /data/files/there.txt {work}/back.txt\n")
    r = secure(SSH, "-b", str(work / "batch"), "root@127.0.0.1", tool="sftp")
    ok("ssh: files can be copied both ways", r.returncode == 0 and (work / "back.txt").read_text() == (work / "there.txt").read_text(), r)
    ok("ssh: memory", True, print(f"      dropbear {rss('dropbear')} MB, all {used()} MB"))
    bounce()
    until("ssh: comes back with the same key after a crash of Keyhole", lambda: secure(SSH, "echo hi").stdout == "hi\n", 60)
    ok("ssh: only one server", v.sh("pgrep -f 'dropbear -F' | wc -l") == "1", v.sh("ps w | grep dropbear"))
    k = get("/api/ssh")["keys"][0]
    post("/api/ssh/remove", {"print": k["print"]})
    until("ssh: without keys it goes off", lambda: not v.sh("pidof dropbear") and shut(), 30)


def qmp(cmd, **args):
    s = socket.socket(socket.AF_UNIX)
    s.connect(str(work / "qmp.sock"))
    f = s.makefile("rw")
    f.readline()
    for c in ({"execute": "qmp_capabilities"}, {"execute": cmd, "arguments": args}):
        f.write(json.dumps(c) + "\n")
        f.flush()
        while "event" in (r := json.loads(f.readline())):
            pass
    s.close()
    return r


class Broker:
    """Just enough of an MQTT client to listen in."""

    def __init__(self, port, user=None, password=None):
        self.s = socket.create_connection(("127.0.0.1", port), 20)
        t = lambda x: struct.pack(">H", len(x)) + x.encode()
        body = t("MQTT") + bytes([4, 2 | (0xC0 if user else 0)]) + struct.pack(">H", 600) + t(f"listener{id(self)}") + (t(user) + t(password) if user else b"")
        self.send(0x10, body)
        self.b, self.got = b"", {}
        k, r = self.packet()
        self.code = r[1]
        if self.code == 0:
            self.send(0x82, b"\0\1" + t("#") + b"\0")

    def send(self, kind, body):
        n, size = len(body), b""
        while True:
            n, d = n >> 7, n & 127
            size += bytes([d | (128 if n else 0)])
            if not n:
                break
        self.s.sendall(bytes([kind]) + size + body)

    def packet(self):
        def take(n):
            while len(self.b) < n:
                d = self.s.recv(65536)
                if not d:
                    raise OSError("closed")
                self.b += d
            r, self.b = self.b[:n], self.b[n:]
            return r
        kind, n, shift = take(1)[0], 0, 0
        while True:
            d = take(1)[0]
            n |= (d & 127) << shift
            shift += 7
            if d < 128:
                return kind, take(n)

    def listen(self, secs):
        end = time.time() + secs
        while time.time() < end:
            self.s.settimeout(max(0.1, end - time.time()))
            try:
                k, r = self.packet()
            except (TimeoutError, socket.timeout):
                break
            if k >> 4 == 3:
                n = struct.unpack(">H", r[:2])[0]
                self.got[r[2:2 + n].decode()] = r[2 + n:].decode()
        return self.got

    def say(self, topic, text):
        self.send(0x30, struct.pack(">H", len(topic)) + topic.encode() + text.encode())


def sensors():
    qmp("qom-set", path="/machine/peripheral/t1", property="temperature", value=21500)
    ok("i2c: off until it is asked for", not v.sh("ls /dev/i2c-1 2>/dev/null"))
    post("/api/sensors", {"i2c": True})
    find = lambda: next((r for r in get("/api/sensors")["readings"] if r["id"] == "i2c-48-temperature"), None)
    r = until("i2c: switched on without a restart, and the thermometer is found", find, 60) or {}
    ok(f"i2c: it reads {r.get('value')} {r.get('unit')}", abs(r.get("value", 0) - 21.5) < 0.6, get("/api/sensors"))
    code, x = ask("POST", "/api/pins/2", {"mode": "out"})
    ok("pins: GPIO 2 can't be used for something else meanwhile", code == 400 and "I2C" in x["error"], x)
    p = post("/api/programs", {"id": "", "name": "Fan", "command": "echo $KEYHOLE_READING >> fan.txt", "when": "reading", "reading": "i2c-48-temperature", "edge": "above", "limit": 30, "admin": False})
    time.sleep(12)
    ok("limit: nothing happens below it", not v.sh("cat /data/files/fan.txt 2>/dev/null"))
    qmp("qom-set", path="/machine/peripheral/t1", property="temperature", value=35000)
    until("limit: the program runs once it is passed", lambda: v.sh("cat /data/files/fan.txt 2>/dev/null").startswith("35"), 40)
    v.sh("keyhole log 'Water tank' 73.5 %; su keyhole -s /bin/sh -c 'keyhole log Visitors 12'")
    ok("log: a script's numbers are kept, also from the ordinary account", v.sh("keyhole read 'water tank'; keyhole read Visitors").split() == ["73.5", "12"], v.sh("keyhole readings"))
    ok("log: nonsense is refused", "isn't a number" in v.sh("keyhole log a b 2>&1") and "no reading" in v.sh("keyhole read nope 2>&1"))
    # MQTT, through the Mosquitto app on the same board.
    post("/api/pins/17", {"mode": "out", "high": False})
    post("/api/apps/mosquitto", {"on": True, "settings": {"user": "pi", "password": "hush-hush"}})
    until("mosquitto: it runs", lambda: Broker(MQTT, "pi", "hush-hush").code == 0, 60)
    ok("mosquitto: refuses strangers", Broker(MQTT).code == 5 and Broker(MQTT, "pi", "wrong").code == 5)
    post("/api/sensors/mqtt", {"on": True, "host": "127.0.0.1", "port": 1883, "user": "pi", "password": "hush-hush", "topic": "keyhole"})
    until("mqtt: Keyhole connects", lambda: get("/api/sensors")["mqtt"]["state"] == "on", 40)
    b = Broker(MQTT, "pi", "hush-hush")
    got = b.listen(14)
    ok("mqtt: readings arrive", got.get("keyhole/attic-pi/i2c-48-temperature", "").startswith("35"), sorted(got))
    ok("mqtt: it says that it is there", got.get("keyhole/attic-pi/status") == "online", sorted(got))
    conf = [json.loads(x) for t, x in got.items() if t.startswith("homeassistant/")]
    ok("mqtt: Home Assistant would find it", any(c.get("unit_of_measurement") == "°C" for c in conf) and any("command_topic" in c for c in conf), conf[:2])
    b.say("keyhole/attic-pi/gpio17/set", "ON")
    until("mqtt: a pin can be switched from the other end", lambda: v.sh("keyhole pin 17") == "1", 20)
    # It all has to survive a restart.
    time.sleep(1)
    post("/api/system/restart", {})
    v.ended()
    v.firmware()
    v.shell()
    v.http(limit=90)
    ask("POST", "/api/signin", {"password": "open-sesame"})
    until("after a restart: the sensor is read again", lambda: (lambda r: r and not r["old"])(find()), 60)
    names = [r["name"] for r in get("/api/sensors")["readings"]]
    ok("after a restart: the other readings are remembered", "Water tank" in names, names)
    day = [x for x in get("/api/readings/log-water-tank")["day"] if x is not None]
    ok("after a restart: with their history", 73.5 in day, day)
    until("after a restart: Mosquitto is back", lambda: Broker(MQTT, "pi", "hush-hush").code == 0, 60)
    # A clock module is all a board without internet has to go by after a power cut.
    until("clock: the module is found", lambda: get("/api/status")["clockModule"] == "DS1307", 60)
    v.sh("ip route add prohibit 0.0.0.0/1; ip route add prohibit 128.0.0.0/1")
    v.sh("killall -STOP keyholed; date -s '2026-02-03 04:05:06'; touch /data/keyhole/clock")
    bounce()
    until("clock: without internet the time comes from the module", lambda: abs(int(v.sh("date +%s")) - time.time()) < 4, 40)
    ok("clock: and the log says so", "set from the DS1307" in v.sh("cat /run/keyhole/log"), v.sh("grep clock /run/keyhole/log"))
    v.sh("ip route del prohibit 0.0.0.0/1; ip route del prohibit 128.0.0.0/1")
    post("/api/sensors", {"oneWire": True})
    until("1-wire: its driver starts too", lambda: v.sh("ls /sys/bus/w1/devices 2>/dev/null"), 40)
    print("      log:", v.sh("grep -E 'sensors|mqtt|apps' /run/keyhole/log | tail -n 12"))


def ads():
    v.sh("sh /boot/test/radios.sh 2>&1", 90)
    bounce()
    v.poll("ip -4 addr show wlan0", r"10\.55\.0\.1", 60)
    ask("POST", "/api/network/options", {"allowLAN": True})
    look = lambda name: v.sh(f"nslookup {name} 10.55.0.1 2>&1 | tail -n +3")
    until("online", lambda: get("/api/status")["net"]["online"], 60)
    ok("ads: looked up like anything else at first", "0.0.0.0" not in look("doubleclick.net"), look("doubleclick.net"))
    before = used()
    post("/api/network/blocking", {"on": True})
    s = until("ads: the list is fetched", lambda: (lambda s: s["names"] > 50000 and s)(get("/api/network/blocking")["status"]), 60) or {}
    print(f"      {s.get('names')} names, {used() - before} MB more memory, keyholed {rss('keyholed')} MB")
    ok("ads: refused now", "0.0.0.0" in look("doubleclick.net") and "0.0.0.0" in look("ad.doubleclick.net"), look("doubleclick.net"))
    r = look("example.com")
    ok("ads: others still work", re.search(r"Address.*\d+\.\d+\.\d+\.\d+", r) and "0.0.0.0" not in r, r)
    post("/api/network/blocking", {"allow": ["doubleclick.net"], "block": ["example.com"]})
    ok("ads: exceptions count at once", "0.0.0.0" not in look("ad.doubleclick.net") and "0.0.0.0" in look("www.example.com"), (look("ad.doubleclick.net"), look("www.example.com")))
    q = get("/api/network/blocking")
    ok("ads: the page says what was blocked", any(x["name"] == "www.example.com" for x in q["lately"]) and q["status"]["blocked"] >= 3, q)
    bounce()
    until("ads: still on after a crash, from the stored list", lambda: get("/api/network/blocking")["status"]["names"] > 50000, 40)
    ok("ads: and it isn't fetched again", v.sh("grep -c 'ad blocking' /run/keyhole/log") in ("0", "1"), v.sh("grep 'ad blocking' /run/keyhole/log"))
    # The bigger one: every lookup passes through the app first.
    post("/api/network/blocking", {"on": False, "allow": [], "block": []})
    free = used()
    post("/api/apps/adguard-home", {"on": True, "settings": {"password": "long-enough"}})
    until("adguard: its page opens", lambda: b"<title>Login" in urllib.request.urlopen(f"http://127.0.0.1:{ADS}/login.html", timeout=20).read(), 90)
    print("      how it started:", "\n        ".join(get("/api/apps/adguard-home/log")["text"].splitlines()[:40]))
    ok("adguard: the page knew when it was ready", next(a for a in get("/api/apps")["items"] if a["id"] == "adguard-home")["ready"])
    r = urllib.request.Request(f"http://127.0.0.1:{ADS}/control/login", b'{"name":"admin","password":"long-enough"}', {"Content-Type": "application/json"})
    with urllib.request.urlopen(r, timeout=60) as x:
        agh = x.headers["Set-Cookie"].split(";")[0]
    ok("adguard: the password works", agh.startswith("agh_session="))
    api = lambda p: json.loads(urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{ADS}{p}", headers={"Cookie": agh}), timeout=30).read())
    if not until("adguard: it has its list", lambda: any(f["rules_count"] > 1000 for f in api("/control/filtering/status")["filters"]), 360):  # the emulator's network is slow
        print(get("/api/apps/adguard-home/log")["text"][-3000:], api("/control/filtering/status"), v.sh("free -m; ls -la /data/apps/adguard-home/data /data/apps/adguard-home/data/filters; nslookup adguardteam.github.io 127.0.0.1:5335; nslookup adguardteam.github.io 10.55.0.1"))
    until("adguard: blocks through Keyhole", lambda: "0.0.0.0" in look("doubleclick.net"), 90)
    ok("adguard: and lets the rest through", re.search(r"Address.*\d+\.\d+\.\d+\.\d+", look("example.org")), look("example.org"))
    log = api("/control/querylog?limit=20")["data"]
    ok("adguard: it can tell devices apart", any(x["client"].startswith("127.55.0.") for x in log), [x.get("client") for x in log])
    print(f"      memory: adguardhome {rss('adguardhome')} MB, {used() - free} MB more in all, {used()} MB used")
    v.sh("kill -STOP $(pidof adguardhome)")
    r = look("example.net")
    ok("adguard: lookups go on when it hangs", re.search(r"Address.*\d+\.\d+\.\d+\.\d+", r), r)
    v.sh("kill -CONT $(pidof adguardhome)")
    post("/api/apps/adguard-home", {"on": False})
    until("adguard: off again", lambda: not v.sh("pidof adguardhome"), 30)
    ok("adguard: nothing of it stays mounted", "adguard" not in v.sh("mount"))
    post("/api/apps/adguard-home", {"on": True})
    def signs_in():
        with urllib.request.urlopen(r, timeout=60) as x:
            return x.status == 200
    r = urllib.request.Request(f"http://127.0.0.1:{ADS}/control/login", b'{"name":"admin","password":"long-enough"}', {"Content-Type": "application/json"})
    until("adguard: the same password works after switching it off and on", signs_in, 60)


def apps():
    ok("apps: three come with it", [a["id"] for a in get("/api/apps")["items"]] == ["adguard-home", "mosquitto", "website"], get("/api/apps"))
    ok("apps: they are not even opened while off", "/run/keyhole/apps" not in v.sh("mount"))
    post("/api/apps/website", {"on": True})
    page = lambda path="/": urllib.request.urlopen(f"http://127.0.0.1:{WEB}{path}", timeout=20).read().decode()
    until("website: answers", lambda: "<html" in page().lower(), 40)
    v.sh("echo '<h1>Hello from the shed</h1>' > /data/files/Website/index.html; echo secret > /data/files/private.txt; ln -s ../private.txt /data/files/Website/x; ln -s /data/keyhole/config.json /data/files/Website/y")
    ok("website: shows what is in the folder", "Hello from the shed" in page(), page())
    for path in ("/../private.txt", "/%2e%2e/private.txt", "/y"):
        try:
            ok(f"website: nothing else, {path}", "secret" not in page(path) and "ownerHash" not in page(path))
        except urllib.error.HTTPError as e:
            ok(f"website: nothing else, {path}", e.code in (400, 403, 404), e.code)
    ps = v.sh("ps -o user,pid,args | grep '[d]arkhttpd'")
    ok("website: runs under an account of its own", ps.split()[0] in ("3003", "website"), ps)
    v.sh("kill -9 $(pidof darkhttpd)")
    until("website: comes back when it dies", lambda: "Hello" in page(), 30)
    post("/api/apps/mosquitto", {"on": True})
    until("mosquitto: open to everyone without a password set", lambda: Broker(MQTT).code == 0, 60)
    b = Broker(MQTT)
    Broker(MQTT).say("greenhouse/door", "open")
    ok("mosquitto: passes messages on", b.listen(3).get("greenhouse/door") == "open", b.got)
    print(f"      memory: mosquitto {rss('mosquitto')} MB, darkhttpd {rss('darkhttpd')} MB, {used()} MB used in all")
    post("/api/apps/mosquitto", {"on": True, "settings": {"bridge": "10.0.2.2:18999", "user": "", "password": ""}})
    until("mosquitto: keeps running with a bridge to nowhere", lambda: Broker(MQTT).code == 0, 40)
    ok("mosquitto: the bridge is set up", "address 10.0.2.2:18999" in v.sh("cat /data/apps/mosquitto/mosquitto.conf"))
    code, r = ask("DELETE", "/api/apps/mosquitto")
    ok("apps: can't be wiped while on", code == 400, r)
    post("/api/apps/mosquitto", {"on": False})
    until("mosquitto: stops", lambda: not v.sh("pidof mosquitto"), 30)
    ask("DELETE", "/api/apps/mosquitto")
    ok("apps: wiped", v.sh("echo /data/apps/*") == "/data/apps/website", v.sh("echo /data/apps/*"))
    bounce()
    until("after a crash of Keyhole: one website, still there", lambda: "Hello" in page() and v.sh("pidof darkhttpd | wc -w") == "1", 40)


def alerts():
    """Messages to the owner's phone, and waking computers."""
    got, up = [], [True]

    class Bell(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            text = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
            if up[0]:
                got.append((self.headers.get("Title"), text))
            self.send_response(200 if up[0] else 503)
            self.end_headers()

        def log_message(self, *a):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", P + 5), Bell)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    ok("alerts: nothing to send to at first", "Notifications" in v.sh("keyhole notify hello 2>&1; echo $?"), v.sh("keyhole notify hello 2>&1; echo $?"))
    post("/api/notify", {"url": f"http://10.0.2.2:{P + 5}/bell", "programs": True, "board": True})
    post("/api/notify/test", {})
    ok("alerts: the test arrives, with the name of the board", len(got) == 1 and got[0][0] == "Attic Pi", got)
    v.sh("su keyhole -s /bin/sh -c 'keyhole notify \"The door is open\"'")
    until("alerts: a script can send one", lambda: "The door is open" in [t for _, t in got], 20)
    p = post("/api/programs", {"id": "", "name": "Backup", "command": "sleep 1; exit 3", "when": "manual", "admin": False})
    post(f"/api/programs/{p['id']}/start", {})
    until("alerts: a program that fails says so", lambda: any("Backup" in t for _, t in got), 30)
    # The driver that watches the supply, with a dip acted out.
    volt = v.sh("dirname $(grep -l rpi_volt /sys/class/hwmon/hwmon*/name)")
    ok("power: its driver is there, and says all is well", v.sh(f"cat {volt}/in0_lcrit_alarm") == "0", v.sh("cat /sys/class/hwmon/hwmon*/name; lsmod | grep hwmon"))
    ok("power: so does the page", not get("/api/status")["health"]["hadWeak"])
    v.sh("echo 'hwmon hwmon1: Undervoltage detected!' > /dev/kmsg")  # what the driver says
    until("power: a dip shows on the page", lambda: get("/api/status")["health"]["weakPower"], 15)
    v.sh("echo 'hwmon hwmon1: Voltage normalised' > /dev/kmsg")
    until("power: which remembers it afterwards", lambda: (lambda h: h["hadWeak"] and not h["weakPower"])(get("/api/status")["health"]), 20)
    until("power: and there is a message about it", lambda: any("power supply" in t for _, t in got), 50)
    up[0] = False
    v.sh("keyhole notify 'Sent while nobody listened'")
    until("alerts: the page says it is waiting", lambda: get("/api/notify")["waiting"] == 1 and get("/api/notify")["error"], 20)
    up[0] = True
    until("alerts: and it arrives later", lambda: any("nobody listened" in t for _, t in got), 90)
    ok("alerts: nothing came twice", len(set(got)) == len(got), got)
    v.sh("nc -u -l -p 9 > /tmp/magic 2>/dev/null &")
    post("/api/machines", {"name": "Desk", "mac": "3C-52-82-AA-BB-CC"})
    v.sh("keyhole wake desk")
    until("wake: the packet that wakes it is on the network", lambda: v.sh("hexdump -v -e '1/1 \"%02x\"' /tmp/magic").startswith("ff" * 6 + "3c5282aabbcc" * 16), 10)
    ok("wake: a name nobody knows is refused", "no computer with that name" in v.sh("keyhole wake toaster 2>&1"), v.sh("keyhole wake toaster 2>&1"))

    # Every example that the page offers has to work as it stands.
    js = f"import('{REPO}/web/src/pages/examples.js').then((m) => console.log(JSON.stringify(m.default)))"
    have = {}
    for x in json.loads(subprocess.run(["node", "-e", js], capture_output=True, text=True, check=True).stdout):
        q = {"id": "", "admin": False, **{k: w for k, w in x.items() if k != "note"}}
        q["command"] = q["command"].replace("1.1.1.1", "10.0.2.2")
        have[x["name"]] = post("/api/programs", q)["id"]
    run = lambda name, what="start": post(f"/api/programs/{have[name]}/{what}", {})
    said = lambda name: get(f"/api/programs/{have[name]}/log")["text"]
    run("Blink a light")
    until("example: a light blinks", lambda: v.sh("for i in 1 2 3 4 5 6 7 8; do keyhole pin 17; sleep 0.3; done | sort -u").split() == ["0", "1"], 20)
    run("Blink a light", "stop")
    v.sh("keyhole pin 17 on")
    run("Button for a light")
    until("example: a button switches it off", lambda: v.sh("keyhole pin 17") == "0", 15)
    run("Button for a light")
    until("example: and on again", lambda: v.sh("keyhole pin 17") == "1", 15)
    run("Light off at night")
    until("example: a light goes off at night", lambda: v.sh("keyhole pin 17") == "0", 15)
    run("Doorbell")
    until("example: the doorbell reaches a phone", lambda: any("at the door" in t for _, t in got), 20)
    v.sh("killall nc; nc -u -l -p 9 > /tmp/magic2 2>/dev/null &")
    run("Wake my computer")
    until("example: a computer is woken", lambda: v.sh("wc -c < /tmp/magic2") not in ("", "0"), 15)
    run("Chart the internet delay")
    until("example: the internet delay is charted", lambda: re.fullmatch(r"[\d.]+", v.sh("keyhole read 'Internet delay' 2>/dev/null")), 25) or print("     ", said("Chart the internet delay"))
    srv.shutdown()
    run("Power button")
    v.ended()
    ok("example: the power button turns it off", True)


def tailnet():
    login, relay, command, tunnel = P + 5, P + 6, P + 7, P + 8
    helpers.append(subprocess.Popen([REPO / "cache/tailscale/testnet/testnet", str(work), str(login), str(relay), str(command), str(tunnel)], stderr=open(work / "testnet.log", "w")))
    mine = lambda path: urllib.request.urlopen(f"http://127.0.0.1:{command}{path}", timeout=40).read().decode()
    until("(the pretend tailnet is up)", lambda: "desk" in mine("/nodes"), 40)
    for n in (login, relay):
        v.sh(f"/boot/test/peer relay 127.0.0.1:{n} 10.0.2.2:{n} >/dev/null 2>&1 &")
    ok("tailscale: isn't running at first", not v.sh("pidof tailscaled"))
    before = used()
    post("/api/tailnet", {"on": True, "server": f"http://127.0.0.1:{login}"})
    st = lambda: get("/api/tailnet")["status"]
    s = until("tailscale: asks to sign in, with a link", lambda: (lambda s: s["state"] == "signin" and s.get("url") and s)(st()), 120)
    ok("tailscale: the link is from the right server", s and s["url"].startswith(f"http://127.0.0.1:{login}/"), s)
    mine("/approve?url=" + urllib.request.quote(s["url"], safe=""))
    s = until("tailscale: connected after signing in", lambda: (lambda s: s["state"] == "on" and s)(st()), 60) or st()
    ok(f"tailscale: has a name and an address, {s.get('host')} {s.get('address')}", s.get("host", "").startswith("attic-pi.") and s.get("address", "").startswith("100."), s)
    until("tailscale: sees the other computer", lambda: [p["name"] for p in get("/api/tailnet")["peers"]] == ["desk"], 30)
    until("tailscale: the page opens from there", lambda: '"claimed"' in mine("/fetch?path=/api/hello"), 60)
    ok("tailscale: scripts can use names", "hello from desk" in v.sh("wget -T 20 -qO- http://desk/ 2>&1"), v.sh("cat /etc/hosts"))
    print(f"      memory: tailscaled {rss('tailscaled')} MB, {used() - before} MB more in all, {used()} MB used")
    # The network behind the board, which here is this computer at 10.0.2.2.
    behind = "/through?url=" + urllib.request.quote(f"http://10.0.2.2:{command}/nodes", safe="")
    try:
        ok("tailscale: nothing behind the board can be reached at first", "desk" not in mine(behind))
    except urllib.error.HTTPError as e:
        ok("tailscale: nothing behind the board can be reached at first", e.code == 502)
    post("/api/tailnet", {"routes": True, "exit": True})
    ways = until("tailscale: offers the networks it is on", lambda: st().get("ways"), 40) or []
    ok("tailscale: and says they aren't approved yet", {w["to"] for w in ways} >= {"10.0.2.0/24", "internet"} and not any(w["approved"] for w in ways), ways)
    time.sleep(3)
    offers = json.loads(mine("/agree"))
    ok("tailscale: the login server hears about them", {"10.0.2.0/24", "0.0.0.0/0", "::/0"} <= set(offers["offers"] or []), offers)
    until("tailscale: the page sees the approval", lambda: all(w["approved"] for w in st().get("ways", [])), 40)
    until("tailscale: then the others get through to them", lambda: "desk" in mine(behind), 60)
    post("/api/tailnet", {"routes": False, "exit": False})
    # Also while the board is busy with a radio that doesn't work, as here on those that have one.
    until("tailscale: and no longer once that is off", lambda: "100.64.0.0" not in v.sh("nft list ruleset"), 12)
    until("tailscale: the page agrees", lambda: not st().get("ways"), 30)
    post("/api/ssh/add", {"key": newkey("key")})
    until("tailscale: ssh works through it", lambda: secure(tunnel, "hostname").stdout == "attic-pi\n", 60)
    ok("tailscale: the log is short", int(v.sh("grep -c tailscale /run/keyhole/log")) < 12, v.sh("grep tailscale /run/keyhole/log"))
    bounce()
    until("tailscale: back after a crash of Keyhole", lambda: '"claimed"' in mine("/fetch?path=/api/hello"), 90)
    ok("tailscale: only one of it", v.sh("pidof tailscaled | wc -w") == "1")
    post("/api/tailnet", {"on": False})
    until("tailscale: turned off", lambda: not v.sh("pidof tailscaled") and not v.sh("ip link show tailscale0 2>/dev/null"), 30)
    ok("tailscale: the page says so", st()["state"] == "off", st())
    post("/api/tailnet", {"on": True})
    until("tailscale: on again without signing in", lambda: st()["state"] == "on", 90)
    post("/api/tailnet/leave", {})
    ok("tailscale: leaving forgets who it was", not v.sh("ls /data/keyhole/tailscale 2>/dev/null") and st()["state"] == "off", v.sh("ls /data/keyhole/tailscale"))


try:
    files = kit("k7" if board == "zero-2-w" else "k6", work / "test")
    v.put(files)
    v.firmware()
    v.shell()
    owner = {"name": "Attic Pi", "tag": "blue", "ownerPassword": "open-sesame", "now": int(time.time() * 1000), "country": "NL", "ssid": "Attic Pi", "wifiPassword": "seven-green-kettles"}
    if board == "zero":
        v.http(limit=90)
        post("/api/setup", owner)
    else:  # its own Wi-Fi is the only way in, until the owner opens the page to other networks
        v.poll("wget -qO- http://127.0.0.1/api/hello", '"claimed"', 90)
        inside = lambda path, data: v.sh(f"wget -S -T 60 -O- --header 'Content-Type: application/json' --header \"Cookie: $(cat /tmp/c 2>/dev/null)\" --post-data '{json.dumps(data)}' http://127.0.0.1{path} 2>&1 | tee /tmp/r; sed -n 's/.*\\(keyhole=[^; ]*\\).*/\\1/p' /tmp/r > /tmp/c", 90)
        inside("/api/setup", owner)
        inside("/api/network/options", {"allowLAN": True})
        v.http(limit=60)
        assert ask("POST", "/api/signin", {"password": "open-sesame"})[0] == 200
    {"ssh": ssh, "sensors": sensors, "ads": ads, "apps": apps, "tailnet": tailnet, "alerts": alerts}[part]()
except Exception as e:
    ok(f"{type(e).__name__}: {e}", False)
    try:
        print(v.sh("tail -n 40 /run/keyhole/log; tail -n 20 /run/keyhole/crash.txt; dmesg | tail -n 15", 20))
    except Exception as e2:
        print("no more from the board:", e2)
finally:
    v.stop()
    for p in helpers:
        p.terminate()
print(f"{board} {part}: {'all good' if not bad else str(bad) + ' failed'} after {time.time() - t0:.0f}s")
sys.exit(bad > 0)
