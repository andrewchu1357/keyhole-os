# Keyhole OS

A very small Linux for the Raspberry Pi Zero family. It has no screen output at
all. Switch the Pi on, join the Wi-Fi network it makes, and do everything from
a web page.

| Board | How you reach it |
|---|---|
| Zero W, Zero WH, Zero 2 W | its own Wi-Fi network, or a USB cable |
| Zero (no Wi-Fi) | a USB cable |

One image works on all of them.

**It hasn't been tried on a real Pi yet.** So far it has only run on emulated
boards, which can't show whether the Pi's own start-up, radio, USB port and
status light do what they should.

## Put it on a card

You need a microSD card of 1 GB or more. Everything on it will be erased.

1. Download `keyhole-os-0.5.0.img.xz` from the [releases](../../releases), or
   [build it yourself](#build-it).
2. Open Raspberry Pi Imager and choose your board.
3. Under operating system, choose **Use custom** and pick that file.
4. If it offers to customize settings, say no. Those are for Raspberry Pi OS.

## The first start

1. Put the card in the Pi and plug it in. The first start takes longer than
   later ones, because it prepares the card.
2. Join the Wi-Fi network called **Keyhole-** and four characters. The password
   is **keyhole-setup**.
3. The setup page opens by itself. If it doesn't, go to <http://10.55.0.1>. On a
   phone, you may have to turn off mobile data first.

By cable: plug a USB data cable into the Pi's inner USB port (marked *USB*, not
*PWR*) and into a computer, then go to <http://10.55.1.1>. Windows 11, macOS and
Linux see it as a network adapter. Windows 10 may not.

Setup asks for a name, a new Wi-Fi password and an owner password. You can also
give it your home Wi-Fi. The Pi then joins that as well, keeps its own network
on, and passes the internet along.

Until you finish setup, anyone nearby who knows the password above could set the
Pi up before you do. To rule that out, open `keyhole.txt` on the card and choose
your own name and password before the first start.

## What the page does

- **Hotspot**: join another Wi-Fi network and share its internet, see who is
  connected, block ads for everyone on it
- **Network**: what the USB cable does, Tailscale, SSH, waking other computers,
  and who may open this page
- **Files**: upload files or whole folders, download, search, move, copy, edit
  text, look at pictures, play sound and video
- **Programs**: keep a script running, or run it at set times, when a pin
  changes, when a sensor passes a limit, or by hand. Read what it prints. There
  are examples to start from, such as a doorbell and a power button
- **Pins**: see and change each GPIO pin
- **Sensors**: live readings and a month of history
- **Apps**: a website, an MQTT broker (Mosquitto) and AdGuard Home
- **Terminal**: up to four root shells, which keep running when you close the page
- **System**: a day of temperature, processor and memory, notifications, updates,
  backup, time zone, light or dark, log, restart, erase

Tailscale, SSH, sensors, ad blocking, notifications and the apps are off until you
turn them on.

**Hotspot** takes the name and password of another Wi-Fi network, joins it, and
passes its internet on through Keyhole's own network. That one is always on: it
doesn't matter if the other network is missing, refuses the password or goes away.
A Pi Zero has a single radio, though, so both have to be on the same channel. The
first time you connect, and whenever the other network is on a different channel,
Keyhole's own drops for a few seconds and devices rejoin by themselves. The page
also shows a QR code that a phone's camera can join with.

**Backup** on the System page saves your settings, including your Wi-Fi
passwords, so keep that file private. It leaves out the owner password. *Save all
files* downloads everything in Files as a zip.

Programs that run at a time of day need the right time. A Pi Zero has no clock of
its own, so it asks the internet, or the browser that signs in. A clock module on
the I2C pins (DS3231, DS1307, PCF8523 or PCF8563) keeps the time through a power
cut. Turn on I2C on the Sensors page and Keyhole finds it.

### Tailscale

*Turn on* shows a link and a QR code to sign in with, or takes an auth key. The
page, SSH and anything else on the board can then be reached from your other
Tailscale devices, and nothing is opened to the rest of the internet. Your own
Headscale server works too. Three switches go further:

- Keyhole's Wi-Fi and cable can use your tailnet.
- Your other devices can reach the networks Keyhole is on.
- Your other devices can go online through it, as an exit node.

The last two have to be approved in the Tailscale admin console, and the page says
so until they are.

### The USB cable

To the computer at the other end, a Pi Zero can be a network adapter (on from the
start), a keyboard, and a USB stick or CD drive, all at once. The keyboard types
what you enter on the page or what a script says. The stick is a file on the SD
card. Only one side can use it at a time, so *Open it in Files* takes it away from
the computer first.

### Sensors

I2C (GPIO 2 and 3) finds these by itself: BME280, BMP280, SHT3x, SHT4x, AHT20,
Si7021, MCP9808, TMP102 and LM75, BH1750, SCD40 and SCD41, ADS1115 and INA219.
1-Wire (GPIO 4) reads the DS18B20, and any free pin can have a DHT11 or DHT22.
Readings can go to an MQTT broker, where Home Assistant finds them by itself.

### Notifications

Keyhole can message your phone through the ntfy app, or post to Discord, Slack or
any address that takes plain text. It does so when a program fails, and when the
board is in trouble: the power supply is too weak, it is too hot, the card is
nearly full, a sensor stops answering or Tailscale needs you to sign in again.
Messages wait while it is offline. With ntfy.sh, anyone who knows the name of
your topic can read them. Keyhole makes one up that is hard to guess.

### Scripts

```sh
keyhole pin 17                  # read a pin
keyhole pin 17 on               # set it
keyhole log "Water tank" 73 %   # chart a number on the Sensors page
keyhole read "Water tank"       # and get it back
keyhole notify "The door is open"
keyhole wake desk               # a computer you added on the Network page
keyhole type "hello"            # on the computer at the end of the USB cable
keyhole status
```

A program that a limit starts finds the number in `$KEYHOLE_READING`.

Scripts are written for BusyBox `sh`. Python and a package manager aren't
included. Programs built for ARMv6 with no outside libraries (Go, Rust with
musl, static C) run on every board.

Only `/data` is kept. The Files page shows `/data/files`. Anything you change
elsewhere is gone after a restart.

SSH takes keys only, never a password. Sign in as `root`.

## If you get locked out

Put the card in a computer and add an empty file to the drive that appears:

- `reset-password` goes back to the setup page and keeps your files.
- `factory-reset` erases everything.

A name ending in `.txt` works too, if your computer insists on one.

If it doesn't start at all, look for `keyhole-log.txt` on the same drive.

## What it uses

A Pi Zero has 512 MB of memory and one slow processor, so Keyhole leaves nearly
all of that to you. These were measured on the emulated boards, with nobody
looking at the page unless it says so:

| | Memory in use | Processor |
|---|---|---|
| Nothing but its own network | 25 MB | 0.1% |
| The same with the page open | 27 MB | 0.2% |
| Joined to another network | 28 MB | 0.1% |
| Ad blocking, SSH, the website, or a program that waits for a button | 25 MB | 0.1% |
| Mosquitto | 26 MB | 0.1% |
| Tailscale (on a plain Zero) | 27 MB | 0.3% |
| AdGuard Home | 55 MB | 0.3% |

While nothing happens, it writes to the card once an hour: the time, and the
sensor readings if there are any. It mostly waits to be told that something
changed instead of checking all the time. When you change the code,
`tests/cost.py` shows whether that is still so.

A card keeps the way its storage was set up and its own `config.txt` when it is
updated. So the smaller bookkeeping and the power settings that came with 0.5.0
are only on cards written with 0.5.0 or later.

## Updates

Upload a `.khu` file on the System page. It is checked against the signing key
the image was built with, and written next to the running system. The Pi then
tries it once. If you can't reach the new version, or it doesn't start, the next
start uses the old one.

The updates among the releases are for cards made from the images there. An image
you build yourself only takes updates that you built too: the first build makes a
key of your own, `keys/update.key`, and signs with it. **Back it up and keep it
private.** Without it you can't make updates for cards you have already written,
and anyone who has it can.

## Build it

```sh
./build.sh          # no root needed; results go in out/
```

It needs Go (on the path or in `~/.local/go`), Python 3, and the usual
`mksquashfs`, `mkfs.vfat`, `sfdisk`, `cpio`, `zstd`, `xz` and `depmod`. The first
build downloads Alpine Linux packages and Raspberry Pi firmware into `cache/`.
Later builds use the same ones, until `tools/fetch.sh --refresh` gets the newest.
The number in `VERSION` goes on the result.

| | |
|---|---|
| `boot/` | firmware settings and the first program to run |
| `rootfs/` | start-up scripts and settings |
| `cmd/keyholed`, `internal/` | the one service: Wi-Fi, DHCP, DNS, web server, programs, pins, updates |
| `web/src/` | the web page |
| `cmd/khpack` | makes update files |
| `tests/` | tests on emulated boards and in a browser |
| `licenses/` | the terms of the parts other people made |

## Tests

Build first, because the program includes the finished web page.

```sh
go vet ./... && go test ./...
tests/drivers.py                          # are any drivers missing for real boards?
tests/run.sh boot:zero:first boot:zero-2-w:first boot:zero:silent
tests/updates.sh                          # makes the updates used below
tests/run.sh wifi:zero-w:setup wifi:zero-w:always system:zero-w:use system:zero-w:rollback
tests/run.sh usb:zero:modes extras:zero:sensors extras:zero:alerts extras:zero-2-w:apps
tests/pins.py cache/vm/pins               # do the kernel's reports about pins get through?
OLD=<an older image> tests/run.sh system:zero-w:upgrade
tools/zones.py                            # refresh the time zone rules
```

`tests/cost.py` measures instead of testing: how much memory, processor time and
SD card writing a build takes while nobody is looking, by itself and with a
feature switched on. The emulated Zero W runs at a fixed speed for this, so two
builds can be compared.

```sh
tests/cost.py cache/vm/cost idle sensors website
IMAGE=<another image> tests/cost.py cache/vm/cost-other idle
```

The board tests need `qemu-system-arm`, and the page tests Node and Chromium.
The emulator (QEMU) has no Raspberry Pi firmware and no Pi Wi-Fi chip. The Wi-Fi
tests use the kernel's simulated radios, and the update tests act out the
firmware's part. That leaves `config.txt`, the real radio, the real USB port, the
status light and the watchdog, which need a real board. Version 0.5.0 hasn't been
run on one yet.

## Other people's work

Keyhole is a thin layer over Alpine Linux, the Raspberry Pi kernel and firmware,
BusyBox, hostapd, Tailscale, AdGuard Home, Mosquitto and many more. The page
lists all of them under System, with their versions, terms and home pages.

Their source code is published by the people who made them:

- The Alpine packages, with how each was built:
  <https://gitlab.alpinelinux.org/alpine/aports/-/tree/3.25-stable>
- The kernel: <https://github.com/raspberrypi/linux>
- Tailscale: <https://github.com/tailscale/tailscale>, built by `tools/tailscale.sh`
- AdGuard Home: <https://github.com/AdguardTeam/AdGuardHome>

The firmware for the Pi and its Wi-Fi chips comes as finished files, and may only
be used with that hardware. Its terms are in `licenses/`.
