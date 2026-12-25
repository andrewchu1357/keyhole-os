#!/usr/bin/env python3
"""Reaching a Keyhole by cable, which is the only way into a plain Zero.
usage: usb.py <board> <workdir> cable|modes|adapter

cable: the Pi plugged into a computer. The emulator can't play a USB device, so
this uses the kernel's own pretend device port and pretend computer.
modes: the same cable, with a keyboard and a drive on it too.
adapter: an Ethernet adapter plugged into the Pi."""
import json, re, shutil, sys, time, urllib.request
from pathlib import Path
from radios import PHONE_DHCP, modules, peer
from vm import VM

board, work, part = sys.argv[1], Path(sys.argv[2]), sys.argv[3]
shutil.rmtree(work, ignore_errors=True)
port = 18100 + (board == "zero-2-w")
v = VM(board, work, port, net=part == "adapter")
bad, t0, cookie = 0, time.time(), ""


def ok(what, cond, detail=""):
    global bad
    bad += not cond
    print(f"{time.time() - t0:4.0f}s {board} {part}: {'ok  ' if cond else 'FAIL'} {what}" + (f"\n      {str(detail)[:900]}" if detail and not cond else ""), flush=True)


FIND = "for d in /sys/class/net/*/device; do case $(readlink -f $d) in *vhci*) i=${d%/device}; echo ${i##*/};; esac; done"


def modes():
    global cookie
    v.sh("cd /boot/test && insmod ./usbip-core.ko && insmod ./usbip-vudc.ko && insmod ./vhci-hcd.ko; cd /", check=True)
    v.bounce("TERM")
    v.poll("ip -4 addr show usb0 2>&1", r"inet 10\.55\.1\.1/24", 40)
    v.poll("wget -T 5 -qO- http://127.0.0.1/api/hello 2>&1", "claimed", 40)
    r = v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data '" + json.dumps({"name": "Shed Pi", "tag": "red", "ownerPassword": "open-sesame", "now": 1798000000000, "country": "NL", "ssid": "Shed Pi", "wifiPassword": "seven-green-kettles"}) + "' http://127.0.0.1/api/setup 2>&1", 90)
    cookie = re.search(r"keyhole=[^;\s]+", r)[0]

    def ask(path, data=None):
        post = f"--header 'Content-Type: application/json' --post-data '{json.dumps(data)}'" if data is not None else ""
        out = v.sh(f"wget -q -T 60 -O- {post} --header 'Cookie: {cookie}' http://127.0.0.1{path} 2>&1", 90)
        try:
            return json.loads(out[out.index("{"):])
        except ValueError:
            return {"raw": out}

    v.sh("unshare -n sh -c 'echo $$ > /tmp/laptop.pid; exec sleep 100000' >/dev/null 2>&1 &")

    def plug(net=True):
        """Plug the cable in again, as a computer sees it after the parts change."""
        if v.sh("cat /sys/devices/platform/usbip-vudc.0/usbip_status") == "2":
            return  # it never left
        for _ in range(15):
            out = v.sh("/boot/test/peer cable 2>&1")
            if not out:
                break
            time.sleep(1)
        else:
            raise RuntimeError("the cable couldn't be plugged in: " + out)
        nic = v.poll(FIND + "", r"^\w+", 30).split()[0] if net else ""
        if net:  # out of Keyhole's sight, as it would be
            v.sh(f"ip link set {nic} netns $(cat /tmp/laptop.pid)")

    def change(data, path="/api/usb", net=True):
        r = ask(path, data)
        time.sleep(3.5)
        plug(net)
        return r

    tree = lambda: v.sh("cat /sys/bus/usb/devices/*:1.*/bInterfaceClass | sort | grep -v 09 | tr '\\n' ' '")  # without the port itself
    plug()
    ok("at first only a network adapter", tree().split() == ["02", "0a"], tree())
    r = change({"keyboard": True})
    ok("a keyboard is added", "03" in tree() and "02" in tree(), (r, tree(), v.sh("tail /run/keyhole/log")))
    ok("Keyhole keeps its address on it", "10.55.1.1/24" in v.sh("ip -4 addr show usb0"), v.sh("ip addr show usb0"))
    # The "computer" is this same board, so nothing may be typed that means something to it, like Ctrl+Alt+Del.
    v.sh("(timeout 20 dd if=/dev/hidraw0 of=/tmp/keys bs=8 count=8) >/dev/null 2>&1 &")
    time.sleep(1)
    out = v.sh("keyhole type 'aB!' 2>&1; keyhole key ctrl+shift+esc 2>&1; sleep 1")
    got = re.findall("(?:.. ){7}..", v.sh("od -An -v -tx1 -w8 /tmp/keys"))
    up = "00 00 00 00 00 00 00 00"
    ok("it types", got == ["00 00 04 00 00 00 00 00", up, "02 00 05 00 00 00 00 00", up, "02 00 1e 00 00 00 00 00", up, "03 00 29 00 00 00 00 00", up], (out, got))
    r = ask("/api/usb/type", {"text": "日"})
    ok("letters that no key has are refused", "keyboard" in v.sh("keyhole type 日 2>&1"), r)

    disk = "for d in /sys/block/sd*; do [ -e $d ] && echo ${d##*/}; done"
    r = change({"size": 128 << 20}, "/api/usb/drive")
    d = v.poll(disk, r"^sd\w", 40)
    v.sh(f"while [ $(cat /sys/block/{d}/size) = 0 ]; do sleep 0.5; done", 20)
    ok("a drive is added", {"02", "03", "08"} <= set(tree().split()), (r, tree(), v.sh("tail /run/keyhole/log")))
    ok("of the right size", v.sh(f"cat /sys/block/{d}/size") == str((128 << 20) // 512), v.sh(f"cat /sys/block/{d}/size"))
    ok("the computer can use it", v.sh(f"mkdir -p /tmp/m && mount -t vfat /dev/{d} /tmp/m && echo 'from the computer' > /tmp/m/a.txt && sync && umount /tmp/m; echo $?") == "0")
    r = ask("/api/usb", {"here": True})
    time.sleep(2)
    ok("it can be opened in Files", v.sh("cat '/data/files/USB drive/a.txt'") == "from the computer", (r, v.sh("ls /data/files; tail -n 5 /run/keyhole/log")))
    ok("the ordinary account can write there", v.sh("su keyhole -s /bin/sh -c \"echo 'from Keyhole' > '/data/files/USB drive/b.txt'\"; echo $?") == "0")
    ok("the page lists it", any(f["name"] == "a.txt" for f in ask("/api/files?path=USB%20drive").get("items", [])), ask("/api/files?path=USB%20drive"))
    ok("meanwhile the computer sees an empty slot", v.sh(f"dd if=/dev/{d} of=/dev/null bs=512 count=1 2>&1 | grep -c -i medium") == "1", v.sh(f"dd if=/dev/{d} of=/dev/null bs=512 count=1 2>&1"))
    v.sh("(cd '/data/files/USB drive'; sleep 30) >/dev/null 2>&1 &")
    time.sleep(0.5)
    r = ask("/api/usb", {"here": False})
    ok("it isn't torn away while something uses it", "still using" in v.sh(f"wget -q -T 60 -O- --header 'Content-Type: application/json' --post-data '{{\"here\":false}}' --header 'Cookie: {cookie}' http://127.0.0.1/api/usb 2>&1; tail -n 3 /run/keyhole/log") or ask("/api/usb")["here"] is True, r)
    v.sh("kill $(pgrep -f '^sleep 30')")
    time.sleep(0.5)
    ask("/api/usb", {"here": False})
    time.sleep(2)
    ok("and handed back", v.sh(f"dd if=/dev/{d} of=/dev/null bs=512 count=1 2>/dev/null; mount -t vfat /dev/{d} /tmp/m && cat /tmp/m/a.txt /tmp/m/b.txt; umount /tmp/m") == "from the computer\nfrom Keyhole", v.sh("dmesg | tail -n 8"))
    ok("its folder has gone from Files", "USB drive" not in v.sh("ls /data/files"))

    v.sh("cd /data/files && mkdir -p img && dd if=/dev/zero of=img/tool.iso bs=1M count=3 2>/dev/null && cp img/tool.iso img/stick.iso && printf '\\125\\252' | dd of=img/stick.iso bs=1 seek=510 conv=notrunc 2>/dev/null; cd /")
    kinds = lambda: v.sh("cat /sys/bus/scsi/devices/*:*/type | tr '\\n' ' '").split()
    r = change({"drive": "image", "image": "img/stick.iso"})
    time.sleep(2)
    d = v.poll(disk, r"^sd\w", 40)
    v.poll(f"dd if=/dev/{d} of=/dev/null bs=512 count=1 2>/dev/null; cat /sys/block/{d}/size", "^6144$", 20)  # looking is what makes a computer notice
    ok("a disk image is shown as a stick that can't be written to", v.sh(f"cat /sys/block/{d}/ro") == "1" and kinds() == ["0"], (r, kinds(), v.sh(f"cat /sys/block/{d}/ro")))
    r = change({"drive": "image", "image": "img/tool.iso"})
    time.sleep(2)
    ok("one that isn't made for sticks as a CD", kinds() == ["5"], (r, kinds(), v.sh("tail -n 5 /run/keyhole/log")))
    v.bounce()
    ok("after a crash of Keyhole nothing was unplugged", kinds() == ["5"] and "03" in tree(), (kinds(), tree()))
    v.poll("wget -qO- http://127.0.0.1/api/hello", '"claimed"', 40)
    cookie = re.search(r"keyhole=[^;\s]+", v.sh("wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data '{\"password\":\"open-sesame\"}' http://127.0.0.1/api/signin 2>&1", 90))[0]
    r = change({"keyboard": False, "drive": "", "network": False}, net=board == "zero") if board == "zero" else (ask("/api/usb", {"keyboard": False, "drive": "", "network": False}), time.sleep(3))
    v.sh("sleep 1")
    ok("everything off again" + (", except the only way in" if board == "zero" else ""), "03" not in tree() and "08" not in tree() and ("02" in tree()) == (board == "zero"), (r, tree()))
    ok("nothing went wrong meanwhile", not v.sh("grep -E '\\] usb:' /run/keyhole/log | grep -vE 'ready|still using|busy'"), v.sh("grep usb: /run/keyhole/log"))


def cable():
    # A real board has its USB port from the start; this one gets it now.
    v.sh("cd /boot/test && insmod ./usbip-core.ko && insmod ./usbip-vudc.ko && insmod ./vhci-hcd.ko; cd /", check=True)
    v.bounce("TERM")
    v.poll("ip -4 addr show usb0 2>&1", r"inet 10\.55\.1\.1/24", 40)
    ok("the USB network adapter is made", True)
    ok("nothing went wrong making it", not v.sh("grep -E '\\] usb:' /run/keyhole/log | grep -v ready"), v.sh("tail /run/keyhole/log"))
    v.sh("""cat > /bin/laptop <<'X'
#!/bin/sh
exec nsenter -t $(cat /tmp/laptop.pid) -n -m "$@"
X
chmod +x /bin/laptop; : > /tmp/laptop.resolv
unshare -n -m sh -c 'mount --bind /tmp/laptop.resolv /etc/resolv.conf; ip link set lo up; echo $$ > /tmp/laptop.pid; exec sleep 100000' >/dev/null 2>&1 &
while [ ! -s /tmp/laptop.pid ]; do sleep 0.2; done""")
    print(v.sh("/boot/test/peer cable 2>&1"))
    find = "for d in /sys/class/net/*/device; do case $(readlink -f $d) in *vhci*) i=${d%/device}; echo ${i##*/};; esac; done"
    nic = v.poll(find, r"^\w+$", 40)
    v.sh(f"ip link set {nic} netns $(cat /tmp/laptop.pid)", check=True)
    ok(f"a computer recognizes it as a network adapter ({nic}, {v.sh('lsmod | grep -o ^cdc_ncm')})", True)
    v.sh(f"sed -i s/phone/laptop/ /tmp/dhcp.sh; laptop ip link set {nic} up; laptop udhcpc -i {nic} -n -q -t 15 -T 2 -s /tmp/dhcp.sh -x hostname:Old-Laptop >/dev/null 2>&1", 60)
    lease = v.sh("cat /tmp/laptop.lease")
    ok(f"and gets an address ({lease})", "ip=10.55.1." in lease, lease)
    ok("the page opens at 10.55.1.1", "<title>Keyhole" in v.sh("laptop wget -q -T 20 -O- http://10.55.1.1/ 2>&1"))
    ok("and at keyhole.local", v.sh(f"laptop /boot/test/peer mdns {nic} keyhole.local 2>&1") == "10.55.1.1")
    hello = json.loads(v.sh("laptop wget -q -T 20 -O- http://10.55.1.1/api/hello"))
    ok("it knows what it's running on", hello["board"]["kind"] == board, hello["board"])
    owner = {"name": "Shed Pi", "tag": "red", "ownerPassword": "open-sesame", "now": 1798000000000}
    if board != "zero":
        owner |= {"country": "NL", "ssid": "Shed Pi", "wifiPassword": "seven-green-kettles"}
    r = v.sh("laptop wget -S -T 60 -O- --header 'Content-Type: application/json' --post-data '" + json.dumps(owner) + "' http://10.55.1.1/api/setup 2>&1", 90)
    m = re.search(r"keyhole=[^;\s]+", r)
    ok("setup works over the cable", bool(m) and '"shed-pi.local"' in r, r)
    st = lambda: json.loads(v.sh(f"laptop wget -q -T 20 -O- --header 'Cookie: {m[0]}' http://10.55.1.1/api/status"))
    net = {}
    for _ in range(10):
        net = st()["net"]
        if net["usb"]["connected"] and net["clients"]:
            break
        time.sleep(1)
    ok("the page shows the cable and the computer", net["usb"]["connected"] and [c["name"] for c in net["clients"]] == ["Old-Laptop"] and net["clients"][0]["via"] == "usb", net)
    v.bounce()
    ok("it still answers after Keyhole restarts", '"claimed":true' in v.poll("laptop wget -q -T 5 -O- http://10.55.1.1/api/hello 2>&1", '"claimed"', 40))


def adapter():
    hello = json.loads(v.http(limit=90))
    ok("a plain Zero can be set up through an Ethernet adapter", hello["claimed"] is False, hello)
    r = urllib.request.Request(f"http://127.0.0.1:{port}/api/setup", json.dumps({"name": "Shed Pi", "tag": "red", "ownerPassword": "open-sesame"}).encode(),
                               {"Content-Type": "application/json"})
    r = urllib.request.urlopen(r, timeout=60)
    cookie = r.headers["Set-Cookie"].split(";")[0]
    ok("setup works", cookie.startswith("keyhole="))
    q = urllib.request.Request(f"http://127.0.0.1:{port}/api/status", headers={"Cookie": cookie})
    for _ in range(10):  # it looks at adapters every four seconds
        net = json.loads(urllib.request.urlopen(q, timeout=30).read())["net"]
        if net["wired"] and net["wired"][0]["ip"]:
            break
        time.sleep(1)
    ok("the page shows the adapter", net["wired"] and net["wired"][0]["connected"] and net["wired"][0]["ip"], net)
    time.sleep(5)
    ok("and stays reachable, as it's the only way in", json.loads(v.http())["claimed"] is True)


try:
    kit = work / "test"
    kit.mkdir()
    peer(kit)
    modules("k7" if board == "zero-2-w" else "k6", ["usbip-core", "usbip-vudc", "vhci-hcd"], kit)
    (kit / "dhcp.sh").write_text(PHONE_DHCP)
    v.put(kit)
    v.firmware()
    v.shell()
    v.sh("cp /boot/test/dhcp.sh /tmp/dhcp.sh; chmod +x /tmp/dhcp.sh")
    {"cable": cable, "modes": modes, "adapter": adapter}[part]()
except Exception as e:
    ok(f"{type(e).__name__}: {e}", False)
    try:
        print(v.sh("tail -n 40 /run/keyhole/log; tail -n 20 /run/keyhole/crash.txt; dmesg | tail -n 15", 20))
    except Exception as e2:
        print("no more from the board:", e2)
finally:
    v.stop()
print(f"{board} {part}: {'all good' if not bad else str(bad) + ' failed'} after {time.time() - t0:.0f}s")
sys.exit(bad > 0)
