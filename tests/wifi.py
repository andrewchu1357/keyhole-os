#!/usr/bin/env python3
"""The hotspot, end to end: a phone finds a new Keyhole, sets it up over the
air, and gets online through it.
usage: wifi.py <board> <workdir> setup|trouble|retry|always"""
import os, json, re, shlex, shutil, sys, time
from radios import impatient, kit
from vm import VM

board, work, part = sys.argv[1:4]
shutil.rmtree(work, ignore_errors=True)
v = VM(board, work, 0, net=False, image=os.environ.get("IMAGE"))  # another image, to see a fault from before its fix
files = kit("k7" if board == "zero-2-w" else "k6", v.work / "test")
if part == "retry":
    impatient(files)
v.put(files)
bad = 0
t0 = time.time()


def ok(what, cond, detail=""):
    global bad
    bad += not cond
    print(f"{time.time() - t0:4.0f}s {board} {part}: {'ok  ' if cond else 'FAIL'} {what}" + (f"\n      {detail}" if detail and not cond else ""), flush=True)


cookie = ""


def call(path, data=None, who="", host="127.0.0.1", limit=60):
    """Use the page's API, from Keyhole itself or as the phone."""
    post = f"--post-data {shlex.quote(json.dumps(data))} --header 'Content-Type: application/json'" if data is not None else ""
    out = v.sh(f"{who} wget -q -T 40 -O- {post} --header 'Cookie: {cookie}' http://{host}{path} 2>&1", limit)
    try:
        return json.loads(out[out.index("{"):])
    except ValueError:
        return {"raw": out}


def wifi():
    return call("/api/status").get("net", {}).get("wifi", {})


def until(what, f, limit=90):
    end = time.time() + limit
    last = None
    while time.time() < end:
        last = f()
        if last:
            ok(what, True)
            return last
        time.sleep(1.5)
    ok(what, False, json.dumps(wifi())[:600] + "\n" + v.sh("tail -n 25 /run/keyhole/log"))
    return None


OWNER = {"name": "Attic Pi", "tag": "blue", "country": "NL", "ssid": "Attic Pi", "wifiPassword": "seven-green-kettles", "ownerPassword": "open-sesame"}


def setup():
    global cookie
    ssid = call("/api/hello")["wifi"]["hotspot"]
    ok(f"its name says what it is ({ssid})", re.fullmatch(r"Keyhole-[0-9A-F]{4}", ssid))
    until("Look again finds the home network, with the hotspot on", lambda: [n["ssid"] for n in call("/api/setup/scan", {}).get("networks", [])] == ["Maple House"], 30)
    lease = v.sh(f"phone-join {ssid} keyhole-setup", 90)
    ok(f"a phone joins and gets an address ({lease})", "ip=10.55.0." in lease and "router=10.55.0.1" in lease)
    ok("the phone's internet check leads to the setup page", "<title>Keyhole" in v.sh("phone wget -q -T 20 -O- http://connectivitycheck.gstatic.com/generate_204 2>&1"))
    ok("nothing private answers before setup", "401" in v.sh("phone wget -T 20 -O- http://10.55.0.1/api/status 2>&1"))

    r = v.sh("phone wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(
        OWNER | {"home": {"ssid": "Maple House", "password": "maple-syrup-1"}, "now": 1798000000000})) + " http://10.55.0.1/api/setup 2>&1", 90)
    m = re.search(r"keyhole=[^;\s]+", r)
    ok("setup is accepted over the air", bool(m) and '"attic-pi.local"' in r, r)
    cookie = m[0]
    until("Keyhole joins the home network", lambda: wifi().get("home") == "joined", 120)
    w = wifi()
    ok(f"with its own hotspot still on, on the router's channel ({w['channel']}), address {w['homeIp']}", w["hotspot"] == "on" and w["channel"] == 11 and w["homeIp"].startswith("192.168.77."), w)
    until("notices within seconds that it is online", lambda: call("/api/status").get("net", {}).get("online"), 20)
    ok("and sets its clock from the internet", v.sh("date -u +%Y-%m-%d") == "2027-03-04", v.sh("date -u"))
    lease = v.sh("phone-join 'Attic Pi' seven-green-kettles", 90)
    ok("the phone rejoins with the new name and password", "ip=10.55.0." in lease, lease)
    ok("the old name and password are gone", "keyhole-setup" not in v.sh("cat /data/keyhole/config.json"))
    n = v.sh("grep -c 'hotspot \"Attic Pi\" is on' /run/keyhole/log")
    ok(f"its own network started just once under the new name ({n})", n == "1", v.sh("grep wifi: /run/keyhole/log"))
    out = v.sh("phone wget -q -T 20 -O- http://example.com/ 2>&1")
    ok("the phone gets online through it", "hello from the internet, example.com" in out, out)
    ok("the phone finds it as attic-pi.local", v.sh("phone /boot/test/peer mdns wlan1 attic-pi.local 2>&1") == "10.55.0.1")
    names = [c["name"] for c in until("connected devices are listed", lambda: call("/api/status")["net"]["clients"], 30) or []]
    ok("by name", names == ["Test-Phone"], names)

    home = w["homeIp"]
    out = v.sh(f"router wget -q -T 6 -O- http://{home}/api/hello 2>&1")
    ok("the home network can't open the page", '"claimed"' not in out, out)
    call("/api/network/options", {"allowLAN": True})
    out = v.sh(f"sleep 1; router wget -q -T 20 -O- http://{home}/api/hello 2>&1")
    ok("until the owner allows it", '"claimed":true' in out, out)
    ok("and then finds it by name", v.sh("router /boot/test/peer mdns wlan2 attic-pi.local 2>&1") == home)
    call("/api/network/options", {"allowLAN": False})


def trouble():
    global cookie
    ok("the name chosen in keyhole.txt is used", call("/api/hello")["wifi"]["hotspot"] == "My Shed", call("/api/hello"))
    lease = v.sh("phone-join 'My Shed' open-the-shed", 90)
    ok("and the password", "ip=10.55.0." in lease, lease)
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(OWNER)) + " http://127.0.0.1/api/setup 2>&1", 90)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]
    until("the hotspot changes to the owner's name", lambda: wifi().get("hotspot") == "on" and "Attic Pi" in v.sh("grep 'hotspot .* is on' /run/keyhole/log"), 60)
    lease = v.sh("phone-join 'Attic Pi' seven-green-kettles", 90)
    ok("the phone joins it", "ip=10.55.0." in lease, lease)
    call("/api/network/home", {"ssid": "Maple House", "password": "not-the-password"})
    until("a wrong password is noticed", lambda: wifi().get("home") == "wrong-password", 90)
    ok("and the hotspot stays on", wifi().get("hotspot") == "on", wifi())
    call("/api/network/home", {"ssid": "Nowhere", "password": "whatever-1"})
    until("a network that isn't there is noticed", lambda: wifi().get("home") == "not-found", 90)
    until("and the hotspot is back on its own", lambda: wifi().get("hotspot") == "on", 20)
    v.sh("router-up 11 maple-syrup-1 1", check=True)
    call("/api/network/home", {"ssid": "Maple House", "password": "maple-syrup-1"})
    until("a home network that hides its name is joined", lambda: wifi().get("home") == "joined", 120)
    until("with the hotspot still on", lambda: wifi().get("hotspot") == "on", 20)
    n = v.sh("pgrep -f keyhole/hostapd.conf")
    v.sh(f"kill -9 {n}")
    until("the hotspot comes back after its program dies", lambda: (lambda p: p and p != n)(v.sh("pgrep -f keyhole/hostapd.conf")) and wifi().get("hotspot") == "on", 60)
    until("and the phone gets back on by itself", lambda: '"claimed":true' in v.sh("phone wget -q -T 5 -O- http://10.55.0.1/api/hello 2>&1"), 60)


def retry():
    """The router refuses the right password for a while, then changes its mind."""
    global cookie
    v.sh("cp /boot/test/keyholed /tmp/keyholed && chmod 755 /tmp/keyholed && mount --bind /tmp/keyholed /usr/sbin/keyholed", check=True)
    v.bounce()
    until("the impatient copy runs", lambda: "claimed" in call("/api/hello"), 60)
    v.sh("router-up 11 something-else", check=True)
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(OWNER | {"home": {"ssid": "Maple House", "password": "maple-syrup-1"}})) + " http://127.0.0.1/api/setup 2>&1", 90)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]
    until("the password is refused", lambda: wifi().get("home") == "wrong-password", 120)
    until("the hotspot is on", lambda: wifi().get("hotspot") == "on", 30)
    pid = v.sh("pgrep -f keyhole/hostapd.conf")
    v.sh("router-up 11", check=True)
    until("it tries again by itself, and gets in", lambda: wifi().get("home") == "joined", 150)
    ok("without restarting the hotspot", v.sh("pgrep -f keyhole/hostapd.conf") == pid)


def always():
    """Whatever happens to the other network, Keyhole's own stays on the air."""
    global cookie
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(OWNER)) + " http://127.0.0.1/api/setup 2>&1", 90)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]
    until("the hotspot is on", lambda: wifi().get("hotspot") == "on" and "Attic Pi" in v.sh("iw dev"), 60)
    ok("the phone joins it", "ip=10.55.0." in v.sh("phone-join 'Attic Pi' seven-green-kettles", 90))
    # Note every moment it isn't being broadcast, a few times a second.
    v.sh("""cat > /tmp/watch <<'X'
#!/bin/sh
while :; do
	read up _ < /proc/uptime
	iw dev | grep -q 'ssid Attic Pi' && s=on || s=off
	[ "$s" = "$was" ] || echo "$up $s" >> /tmp/air
	was=$s
	usleep 200000
done
X
chmod +x /tmp/watch; /tmp/watch >/dev/null 2>&1 &""")

    def gaps():
        """Seconds it was off, each time, since last asked."""
        out, off = [], None
        for line in v.sh("cat /tmp/air; : > /tmp/air").splitlines():
            t, s = line.split()
            if s == "off":
                off = float(t)
            elif off is not None:
                out.append(round(float(t) - off, 1))
                off = None
        return out + (["still off"] if off is not None else [])

    def pid():
        return v.sh("pgrep -f keyhole/hostapd.conf")

    time.sleep(2)
    gaps()
    call("/api/network/home", {"ssid": "Maple House", "password": "not-the-password"})
    until("a wrong password is noticed", lambda: wifi().get("home") == "wrong-password", 90)
    g = gaps()
    ok(f"connecting the first time interrupts it once at most, briefly {g}", len(g) <= 1 and all(isinstance(x, float) and x < 15 for x in g), g)
    p = pid()
    call("/api/network/home", {"ssid": "Nowhere", "password": "whatever-1"})
    until("a missing network is noticed", lambda: wifi().get("home") == "not-found", 60)
    call("/api/network/home", {"ssid": "Maple House", "password": "maple-syrup-1"})
    until("the right password works", lambda: wifi().get("home") == "joined", 90)
    ip = wifi()["homeIp"]
    until("the phone gets online through it", lambda: "hello from the internet" in v.sh("phone wget -q -T 5 -O- http://example.com/ 2>&1"), 60)
    v.sh("router kill $(cat /tmp/router.hostapd.pid)")
    until("the other network vanishing is noticed", lambda: wifi().get("home") != "joined", 60)
    until("and given up on", lambda: wifi().get("home") in ("failed", "not-found"), 240)
    ok("its old address is dropped", ip not in v.sh("ip addr"), v.sh("ip addr"))
    ok("the phone can still open the page", '"claimed":true' in v.sh("phone wget -q -T 10 -O- http://10.55.0.1/api/hello 2>&1"))
    call("/api/network/scan", {})
    g = gaps()
    ok("through all of that its own network never went off", not g and pid() == p, (g, p, pid()))
    v.sh("router-up 6", check=True)
    until("it finds the network again on another channel", lambda: wifi().get("home") == "joined", 200)
    g = gaps()
    ok(f"moving channel interrupts it once, briefly {g}", wifi()["channel"] == 6 and len(g) <= 1 and all(isinstance(x, float) and x < 6 for x in g), (g, wifi()))
    p = pid()
    v.poll("phone wget -q -T 5 -O- http://10.55.0.1/api/hello 2>&1", r'"claimed":true', 60)
    ok("the phone follows by itself", True)
    v.sh(f"/boot/test/peer del http://127.0.0.1/api/network/home '{cookie}'")
    until("the network is forgotten", lambda: not wifi().get("home"), 20)
    time.sleep(5)
    ok("forgetting it doesn't interrupt anything", not gaps() and pid() == p and wifi()["hotspot"] == "on")


def twin():
    """The other network is another Keyhole's hotspot, which uses the same addresses."""
    global cookie
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data " + shlex.quote(json.dumps(OWNER)) + " http://127.0.0.1/api/setup 2>&1", 90)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]
    until("the hotspot is on", lambda: wifi().get("hotspot") == "on" and "Attic Pi" in v.sh("iw dev"), 60)
    ok("the phone joins it", "ip=10.55.0." in v.sh("phone-join 'Attic Pi' seven-green-kettles", 90))
    call("/api/network/home", {"ssid": "Maple House", "password": "maple-syrup-1"})
    until("another Keyhole's network is turned down, and the page says why", lambda: (lambda w: w.get("home") == "failed" and "same addresses" in w.get("homeNote", ""))(wifi()), 120)
    ok("none of its addresses were taken", v.sh("ip -4 -o addr | grep -c ' 10.55.0.'") == "1", v.sh("ip addr; ip route"))
    until("the phone can still open the page", lambda: "<title>Keyhole" in v.sh("phone wget -q -T 10 -O- http://10.55.0.1/ 2>&1"), 60)
    ok("and is told where names lead", "10.55.0.1" in v.sh("phone nslookup attic-pi.local 10.55.0.1 2>&1 | tail -n 3"), v.sh("phone nslookup attic-pi.local 10.55.0.1 2>&1"))
    ok("its own network is on", wifi()["hotspot"] == "on")
    v.sh(f"/boot/test/peer del http://127.0.0.1/api/network/home '{cookie}'")
    until("and the other one can be forgotten", lambda: not wifi().get("home"), 30)


try:
    if part == "trouble":  # this owner picked a name and password on the card
        v.mark("keyhole.txt", "# My settings\r\nwifi_name = My Shed\r\nwifi_password = open-the-shed\r\n#country =\r\n")
    v.firmware()
    v.shell()
    v.sh("sh /boot/test/radios.sh", check=True)
    v.sh(("ROUTER=10.55.0.1 " if part == "twin" else "") + "router-up 11", check=True)
    until("hotspot starts by itself on a new card", lambda: "AP-ENABLED" in v.sh("grep hostapd /run/keyhole/log"))
    {"setup": setup, "trouble": trouble, "retry": retry, "always": always, "twin": twin}[part]()
except Exception as e:
    ok(f"{type(e).__name__}: {e}", False)
    try:
        v.shell_ok = v.sh("tail -n 60 /run/keyhole/log; cat /run/keyhole/crash.txt | tail -n 20", 20)
        print(v.shell_ok)
    except Exception as e2:
        print("no more from the board:", e2)
finally:
    v.stop()
print(f"{board} {part}: {'all good' if not bad else str(bad) + ' failed'} after {time.time() - t0:.0f}s")
sys.exit(bad > 0)
