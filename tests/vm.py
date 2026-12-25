"""Boot a built Keyhole OS image in QEMU and drive it over the serial port.

QEMU has no Pi firmware, so it starts the kernel directly: config.txt, overlays
and tryboot are not exercised here. It also has no Pi Wi-Fi chip; the Wi-Fi
tests use the kernel's radio simulator instead.
"""
import ctypes, os, re, shutil, signal, socket, struct, subprocess, time, urllib.request
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
TOOLS = REPO / "cache/tools/usr"
QLIB = Path.home() / ".local/qemu/usr/lib/x86_64-linux-gnu"
ZERO = b"Raspberry Pi Zero"


def tool(name):
    """An installed program, or the copy kept with the build files."""
    return shutil.which(name) or str(TOOLS / "bin" / name)


BOARDS = {
    "zero": ("raspi0", "bcm2708-rpi-zero.dtb", "kernel.img", "initramfs", (ZERO, ZERO)),
    "zero-w": ("raspi0", "bcm2708-rpi-zero.dtb", "kernel.img", "initramfs", (ZERO, ZERO + b" W")),
    "zero-2-w": ("raspi2b", None, "kernel7.img", "initramfs7", (b"Raspberry Pi 2 Model B", ZERO + b" 2 W")),
}
# What the boards' own descriptions tell the kernel, before cmdline.txt.
BOARD_OPTIONS = "coherent_pool=1M 8250.nr_uarts=1 snd_bcm2835.enable_headphones=0 cgroup_disable=memory"


def rename(dtb, old, new):
    """Change the model name inside a compiled device tree."""
    old, new = old + b"\0", new + b"\0"
    i = dtb.index(old)
    room = -(-len(old) // 4) * 4
    assert dtb[i - 12 : i - 4] == (3).to_bytes(4) + len(old).to_bytes(4) and len(new) <= room
    return dtb[: i - 8] + len(new).to_bytes(4) + dtb[i - 4 : i] + new.ljust(room, b"\0") + dtb[i + room :]


def flag(dtb, path, name):
    """Add an empty property to a node of a compiled device tree."""
    head = list(struct.unpack(">10I", dtb[:40]))
    at, names = head[2], head[3]
    body, strings, words = dtb[at : at + head[9]], dtb[names : names + head[8]], name.encode() + b"\0"
    where = strings.find(b"\0" + words) + 1
    if not where:
        where, strings = len(strings), strings + words
    i, here = 0, []
    while True:
        kind = int.from_bytes(body[i : i + 4])
        i += 4
        if kind == 1:  # a node begins
            end = body.index(b"\0", i)
            here.append(body[i:end].decode())
            i = -(-(end + 1) // 4) * 4
            if "/".join(here) == path:
                break
        elif kind == 2:
            here.pop()
        elif kind == 3:
            i += 8 + -(-int.from_bytes(body[i : i + 4]) // 4) * 4
        elif kind != 4:
            raise KeyError(path)
    body = body[:i] + struct.pack(">3I", 3, 0, where) + body[i:]
    head[1], head[3], head[8], head[9] = at + len(body) + len(strings), at + len(body), len(strings), len(body)
    assert names > at and dtb[head[4] : at]
    return struct.pack(">10I", *head) + dtb[40:at] + body + strings


def die_with_parent():
    """Never leave an emulator running after its test is gone."""
    ctypes.CDLL(None).prctl(1, signal.SIGKILL)


class VM:
    def __init__(self, board, work, port, image=None, slot="a", net=True, fresh=True, mb=2048, forward=None, extra=(), options=""):
        self.board, self.work, self.port, self.slot, self.net = board, Path(work), port, slot, net
        self.options = options  # more for the kernel's command line
        self.conf = (REPO / "boot/config.txt").read_text()
        self.forward, self.extra = {port: 80, **(forward or {})}, list(extra)  # ports here -> ports there, more QEMU arguments
        self.work.mkdir(parents=True, exist_ok=True)
        self.sd, self.log = self.work / "sd.img", self.work / "serial.log"
        if fresh:
            version = (REPO / "VERSION").read_text().strip()
            subprocess.run(["cp", "--sparse=always", image or os.environ.get("IMAGE") or REPO / f"out/keyhole-os-{version}.img", self.sd], check=True)
            os.truncate(self.sd, mb << 20)  # the emulator wants a power of two
        self.buf, self.proc, self.s = "", None, None

    @classmethod
    def attach(cls, work):
        """Talk to a board that another process keeps running."""
        v = cls.__new__(cls)
        v.work, v.proc, v.buf = Path(work), None, ""
        v.log, v.s = v.work / "serial.log", socket.socket(socket.AF_UNIX)
        v.s.connect(str(v.work / "serial.sock"))
        v.s.settimeout(0.2)
        cls.n = int(time.time() * 10) % 10**8  # unlike anyone else's markers
        return v

    def put(self, folder):
        """Copy a folder of test files onto the card, as /boot/test."""
        r = self._mtool("mcopy", "-Q", "-s", str(folder), "::/test")
        assert r.returncode == 0, r.stderr

    def _mtool(self, name, *args):
        env = dict(os.environ, MTOOLS_SKIP_CHECK="1")
        return subprocess.run([tool(name), "-i", f"{self.sd}@@4194304", *args], env=env, capture_output=True)

    def card(self, name):
        """Read a file from the boot partition, or None. Only while it is off."""
        r = self._mtool("mtype", "::/" + name)
        return r.stdout.decode(errors="replace") if r.returncode == 0 else None

    def mark(self, name, text=""):
        """Put a file on the boot partition, like the owner would."""
        (self.work / name).write_text(text, newline="")
        r = self._mtool("mcopy", "-o", str(self.work / name), "::/" + name)
        assert r.returncode == 0, r.stderr

    def firmware(self, debug=True, console="ttyAMA0"):
        """Do what the Pi's firmware does at a restart: read config.txt (or
        tryboot.txt once, when asked to) and start the copy it points at."""
        trying = "with command '0 tryboot'" in self.buf
        conf = self.card("tryboot.txt") if trying else self.card("config.txt")
        if trying and conf is None:
            conf, trying = self.card("config.txt"), False
        self.conf = conf
        slot = re.search(r"^os_prefix=(\w)/", conf, re.M)[1]
        d = self.work / "loaded"
        subprocess.run(["rm", "-rf", d], check=True)
        d.mkdir()
        r = self._mtool("mcopy", "-s", f"::/{slot}/*", str(d))
        assert r.returncode == 0, r.stderr
        found = re.search(r"keyhole\.slot=(\w)", (d / "cmdline.txt").read_text())
        assert found and found[1] == slot, "cmdline.txt names the wrong copy"
        self.slot = slot
        self.start(d, debug, console)
        return slot, trying

    def ended(self, limit=60):
        """Wait for the machine to restart or switch off."""
        end = time.time() + limit
        while self.proc.poll() is None:
            if time.time() > end:
                raise TimeoutError("it never restarted; last output:\n" + self.buf[-800:])
            try:
                self.pump()
            except (RuntimeError, OSError):
                time.sleep(0.2)
        for _ in range(20):  # whatever was still on the wire
            try:
                self.pump()
            except (RuntimeError, OSError):
                break
        self.s.close()

    def start(self, slotdir=None, debug=True, console="ttyAMA0"):
        machine, dtb, kernel, initrd, names = BOARDS[self.board]
        d = Path(slotdir or REPO / "build/slot")
        # QEMU has neither a Pi Zero 2 W nor a Zero W's radio, so start from the
        # nearest board it does have and change the name.
        source = d / dtb if dtb else REPO / "cache/k7/boot/bcm2709-rpi-2-b.dtb"
        dtb = self.work / "board.dtb"
        tree = rename(source.read_bytes(), *names)
        if re.search(r"^dtparam=sd_poll_once", self.conf, re.M):
            tree = flag(tree, "/soc/mmc@7e202000", "non-removable")
        dtb.write_bytes(tree)
        sock = self.work / "serial.sock"
        sock.unlink(missing_ok=True)
        # The firmware puts the options from the board's description first.
        own = (d / "cmdline.txt").read_text().strip().replace("@SLOT@", self.slot)
        cmdline = BOARD_OPTIONS + " " + own.replace("console=serial0", f"console={console}").replace("quiet ", "")
        cmdline += f"{' keyhole.debug' if debug else ''} panic=5 dwc_otg.fiq_enable=0 dwc_otg.fiq_fsm_enable=0 dwc_otg.lpm_enable=0"
        if machine == "raspi0":  # touches registers QEMU doesn't have
            cmdline += " initcall_blacklist=bcm2835_power_driver_init"
        cmdline += " " + self.options
        qemu = tool("qemu-system-arm")
        cmd = [qemu, "-M", machine, "-kernel", d / kernel, "-dtb", dtb, "-initrd", d / initrd,
               "-append", cmdline, "-drive", f"file={self.sd},if=sd,format=raw", "-display", "none", "-no-reboot",
               "-serial", f"unix:{sock},server=on,wait=off"]
        env = dict(os.environ)
        if qemu.startswith(str(TOOLS)):
            cmd += ["-L", TOOLS / "share/qemu"]
            env["LD_LIBRARY_PATH"] = f"{QLIB}:{TOOLS}/lib/x86_64-linux-gnu"
        if self.net:
            cmd += ["-device", "usb-net,netdev=n0", "-netdev", "user,id=n0" + "".join(f",hostfwd=tcp:127.0.0.1:{a}-:{b}" for a, b in self.forward.items())]
        cmd += self.extra
        self.t0 = time.time()
        self.proc = subprocess.Popen(cmd, env=env, stdin=subprocess.DEVNULL, stdout=open(self.work / "qemu.log", "w"), stderr=subprocess.STDOUT, preexec_fn=die_with_parent)
        for _ in range(100):
            if sock.exists():
                break
            if self.proc.poll() is not None:
                raise RuntimeError((self.work / "qemu.log").read_text())
            time.sleep(0.05)
        self.s = socket.socket(socket.AF_UNIX)
        self.s.connect(str(sock))
        self.s.settimeout(0.2)
        self.buf = ""
        return self

    def pump(self):
        try:
            d = self.s.recv(65536)
        except (TimeoutError, socket.timeout):
            return
        if not d:
            raise RuntimeError("the machine stopped")
        t = d.decode("utf-8", "replace").replace("\r", "")
        self.buf += t
        with open(self.log, "a") as f:
            f.write(t)

    def expect(self, pattern, limit=90):
        end = time.time() + limit
        while time.time() < end:
            m = re.search(pattern, self.buf)
            if m:
                self.buf = self.buf[m.end():]
                return m
            self.pump()
        raise TimeoutError(f"never saw {pattern!r}; last output:\n{self.buf[-1500:]}")

    n = 0

    def sh(self, cmd, limit=60, check=False):
        """Run a command in the guest and return its output."""
        VM.n += 1
        tag = f"@{VM.n}@"
        self.buf = ""
        self.s.sendall(f"{{ {cmd}\n}}; echo '{tag[:-1]}''@'$?.\n".encode())
        end = time.time() + limit
        while True:
            m = re.search(re.escape(tag) + r"(\d+)\.\n", self.buf)
            if m:
                break
            if "You are root." in self.buf:
                raise RuntimeError(f"the machine or its shell restarted during {cmd!r}")
            if time.time() > end:
                raise TimeoutError(f"{cmd!r} didn't finish; output:\n{self.buf[-1500:]}")
            self.pump()
        text = self.buf[:m.start()].strip()
        if check and m[1] != "0":
            raise RuntimeError(f"{cmd!r} failed ({m[1]}): {text}")
        return text

    def shell(self, limit=150):
        """Wait for the test shell."""
        self.expect(r"You are root\.", limit)
        self.s.sendall(b"stty -echo; PS1=; PS2=; dmesg -n 1; echo quiet''now\n")
        self.expect(r"quietnow\n", 30)
        return self

    def bounce(self, sig="KILL"):
        """Kill keyholed and wait until init has started it again. Init resets
        the serial line when it does, so echo has to be turned off afresh."""
        old = self.sh("pidof keyholed")
        self.sh(f"kill -{sig} {old}; while p=$(pidof keyholed); [ -z \"$p\" ] || [ \"$p\" = {old} ]; do sleep 0.3; done; stty -echo", 60)
        self.sh("stty -echo")
        new = self.sh("pidof keyholed")
        assert new and new != old, (old, new)

    def poll(self, cmd, pattern, limit=60, every=1.0):
        end = time.time() + limit
        while True:
            out = self.sh(cmd)
            if re.search(pattern, out):
                return out
            if time.time() > end:
                raise TimeoutError(f"{cmd!r} never matched {pattern!r}; last: {out}")
            time.sleep(every)

    def http(self, path="/api/hello", limit=60):
        end = time.time() + limit
        while True:
            try:
                return urllib.request.urlopen(f"http://127.0.0.1:{self.port}{path}", timeout=10).read().decode()
            except OSError:
                if time.time() > end:
                    raise
                time.sleep(0.5)

    def stop(self):
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
        if self.s:
            self.s.close()
