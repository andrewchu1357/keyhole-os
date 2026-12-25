"""Give an emulated board a simulated radio, with a phone and a home router in
range. Each lives in its own network namespace, so packets between them really
go over the (simulated) air."""
import json, os, shutil, subprocess
from pathlib import Path
from vm import REPO

PHONE_DHCP = """#!/bin/sh
case "$1" in bound|renew) ;; *) exit 0 ;; esac
ip addr flush dev $interface
ip addr add $ip/$mask dev $interface
[ -n "$router" ] && ip route replace default via $router
echo "nameserver $dns" > /etc/resolv.conf
echo "ip=$ip router=$router dns=$dns" > /tmp/phone.lease
"""
SETUP = """#!/bin/sh
set -e
modprobe -a rfkill cfg80211
# A simulated radio leaves the encryption to the kernel. The Pi's chip does its own.
for m in ctr ccm virtio_ring virtio libarc4 mac80211; do
	[ ! -f /boot/test/$m.ko ] || insmod /boot/test/$m.ko
done
insmod /boot/test/mac80211_hwsim.ko radios=3
for who in phone router; do
	: > /tmp/$who.resolv
	unshare -n -m sh -c "mount --bind /tmp/$who.resolv /etc/resolv.conf; ip link set lo up; echo \\$\\$ > /tmp/$who.pid; exec sleep 100000" >/dev/null 2>&1 &
done
while [ ! -s /tmp/phone.pid ] || [ ! -s /tmp/router.pid ]; do sleep 0.2; done
iw phy phy1 set netns $(cat /tmp/phone.pid)
iw phy phy2 set netns $(cat /tmp/router.pid)
cat > /bin/phone <<'X'
#!/bin/sh
exec nsenter -t $(cat /tmp/phone.pid) -n -m "$@"
X
cat > /bin/router <<'X'
#!/bin/sh
exec nsenter -t $(cat /tmp/router.pid) -n -m "$@"
X
cat > /bin/router-up <<'X'
#!/bin/sh
# router-up <channel> [password] [1 to hide its name], with its address in $ROUTER
[ -s /tmp/router.hostapd.pid ] && kill $(cat /tmp/router.hostapd.pid) 2>/dev/null && sleep 1
printf 'interface=wlan2\\ndriver=nl80211\\nssid=Maple House\\nhw_mode=g\\nchannel=%s\\nwpa=2\\nwpa_key_mgmt=WPA-PSK\\nrsn_pairwise=CCMP\\nwpa_passphrase=%s\\nignore_broadcast_ssid=%s\\nctrl_interface=/run/router\\n' $1 ${2:-maple-syrup-1} ${3:-0} > /tmp/router.conf
router ip link set wlan2 up
router ip addr replace ${ROUTER:-192.168.77.1}/24 dev wlan2
router hostapd -B -P /tmp/router.hostapd.pid /tmp/router.conf >/dev/null
pgrep -f 'peer router' >/dev/null || router /boot/test/peer router wlan2 ${ROUTER:-192.168.77.1} >/dev/null 2>&1 &
X
cat > /bin/phone-join <<'X'
#!/bin/sh
# phone-join <network> <password>: exit status 0 once it has an address
[ -s /tmp/phone.wpa.pid ] && kill $(cat /tmp/phone.wpa.pid) 2>/dev/null && sleep 1
rm -f /tmp/phone.lease
printf 'network={\\n\\tssid="%s"\\n\\tpsk="%s"\\n}\\n' "$1" "$2" > /tmp/phone.conf
phone wpa_supplicant -B -P /tmp/phone.wpa.pid -Dnl80211 -iwlan1 -c/tmp/phone.conf >/dev/null
phone udhcpc -i wlan1 -n -q -t 20 -T 2 -s /boot/test/dhcp.sh -x hostname:Test-Phone >/dev/null 2>&1
cat /tmp/phone.lease
X
chmod +x /bin/phone /bin/router /bin/router-up /bin/phone-join
"""


def peer(dest):
    """Build the helper program that plays phones and routers."""
    env = dict(os.environ, PATH=f"{Path.home()}/.local/go/bin:{os.environ['PATH']}", CGO_ENABLED="0", GOOS="linux", GOARCH="arm", GOARM="6")
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", Path(dest) / "peer", "./tests/peer"], cwd=REPO, env=env, check=True)


def impatient(dest):
    """The service, but trying a refused password again after 20 seconds instead of 10 minutes."""
    src, new = REPO / "internal/netmgr/wifi.go", Path(dest) / "wifi.go.txt"  # not .go, or "go vet ./..." would pick it up
    text = src.read_text()
    assert "10*time.Minute), time.Hour" in text
    new.write_text(text.replace("10*time.Minute), time.Hour", "20*time.Second), time.Hour"))
    (Path(dest) / "overlay.json").write_text(json.dumps({"Replace": {str(src): str(new)}}))
    env = dict(os.environ, PATH=f"{Path.home()}/.local/go/bin:{os.environ['PATH']}", CGO_ENABLED="0", GOOS="linux", GOARCH="arm", GOARM="6")
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-overlay", Path(dest) / "overlay.json", "-o", Path(dest) / "keyholed", "./cmd/keyholed"], cwd=REPO, env=env, check=True)


def modules(kernel, names, dest):
    """Unpack kernel modules the image doesn't have, for insmod."""
    root = next((REPO / f"cache/{kernel}/lib/modules").iterdir())
    for m in names:
        for f in root.rglob(m + ".ko.xz"):
            with open(Path(dest) / (m + ".ko"), "wb") as out:
                subprocess.run(["xz", "-dc", f], stdout=out, check=True)


def kit(kernel, dest):
    """Collect the test files for one kernel ("k6" or "k7") in a folder."""
    dest = Path(dest)
    shutil.rmtree(dest, ignore_errors=True)
    dest.mkdir(parents=True)
    peer(dest)
    modules(kernel, ["ctr", "ccm", "virtio", "virtio_ring", "libarc4", "mac80211", "mac80211_hwsim"], dest)
    (dest / "dhcp.sh").write_text(PHONE_DHCP)
    (dest / "radios.sh").write_text(SETUP)
    return dest
