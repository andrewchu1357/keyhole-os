#!/bin/sh
# The first thing init runs: devices, drivers, and the owner's storage.
# Never let a failure here stop the machine from reaching the web page.
export PATH=/usr/sbin:/usr/bin:/sbin:/bin

mkdir -p /dev/pts /dev/shm
mount -t devpts -o gid=5,mode=620,ptmxmode=666 devpts /dev/pts
mount -t tmpfs -o nosuid,nodev,mode=755 run /run
mount -t tmpfs -o nosuid,nodev,size=96m,mode=1777 tmp /tmp
mkdir -p /run/keyhole
: > /run/keyhole/crash.txt
say() {
	echo "$(cut -d' ' -f1 /proc/uptime) $*" >> /run/keyhole/boot.txt
	echo "keyhole: $*" > /dev/kmsg
}

# The Zero and Zero W run a different kernel from the Zero 2 W, so the image
# carries drivers for both.
mount --bind "/usr/lib/modules-$(uname -m)" /lib/modules || say "no drivers for $(uname -m)"
say "starting"
sysctl -qp /etc/sysctl.conf 2>/dev/null
ip link set lo up

mdev -d
mdev -s
find /sys/devices -name modalias -exec cat {} + 2>/dev/null | sort -u | xargs modprobe -abq 2>/dev/null

say "drivers loaded"

# Decide about the processor's speed ten times a second instead of fifty.
f=/sys/devices/system/cpu/cpufreq/ondemand/sampling_rate
[ -w $f ] && echo 100000 > $f

# Half of RAM as compressed swap.
if modprobe zram 2>/dev/null; then
	kb=$(awk '/^MemTotal/ {print $2}' /proc/meminfo)
	echo zstd > /sys/block/zram0/comp_algorithm 2>/dev/null
	echo "$((kb / 2))K" > /sys/block/zram0/disksize &&
		mkswap /dev/zram0 >/dev/null && swapon -p 10 /dev/zram0
fi

# --- the owner's storage ---------------------------------------------------
disk=/dev/mmcblk0
part=${disk}p2
# Half a minute between commits instead of five seconds. New data that nobody
# asked to have saved at once waits that long anyway.
opts=noatime,nosuid,nodev,commit=30

marker() { # name: is there a file called this (or name.txt) on the boot partition?
	for f in "/boot/$1" "/boot/$1.txt" "/boot/$1.txt.txt"; do [ -e "$f" ] && return 0; done
	return 1
}
unmark() {
	mount -o remount,rw /boot && rm -f "/boot/$1" "/boot/$1.txt" "/boot/$1.txt.txt"
	sync
	mount -o remount,ro /boot
}
format() {
	umount "$part" 2>/dev/null
	# A new card has nothing worth wiping, and wiping a big one is slow. When
	# someone asks for everything to be erased, really erase it.
	wipe=nodiscard
	marker factory-reset && wipe=discard
	# Room for a file per 64 KB, and a small journal: the usual sizes would take
	# 600 MB more of a 32 GB card, and have to be written out first.
	mkfs.ext4 -q -F -L keyhole -m 1 -i 65536 -J size=16 -E $wipe,lazy_itable_init=1,lazy_journal_init=1 "$part" 2>>/run/keyhole/boot.txt
}

if marker new-card || marker factory-reset; then
	if [ ! -b "$part" ]; then
		say "using the rest of the SD card for storage"
		keyholed add-storage "$disk" 2>>/run/keyhole/boot.txt
		n=0
		while [ ! -b "$part" ] && [ $n -lt 20 ]; do sleep 0.25; n=$((n + 1)); done
		if [ ! -b "$part" ]; then
			say "restarting to pick up the new partition"
			sync
			reboot -f
		fi
	fi
	say "preparing storage"
	if format; then
		unmark new-card
		unmark factory-reset
	else
		say "the storage couldn't be prepared"
	fi
fi

mkdir -p /data
e2fsck -p "$part" >>/run/keyhole/boot.txt 2>&1
if ! mount -t ext4 -o $opts "$part" /data 2>>/run/keyhole/boot.txt; then
	say "storage wouldn't open; repairing it"
	e2fsck -fy "$part" >>/run/keyhole/boot.txt 2>&1
	if ! mount -t ext4 -o $opts "$part" /data 2>>/run/keyhole/boot.txt; then
		say "storage is unusable; running from memory"
		mount -t tmpfs -o size=128m,mode=755 data /data
		echo "The storage on the SD card couldn't be opened." > /run/keyhole/storage
	fi
fi
mkdir -p /data/keyhole /data/files
chmod 700 /data/keyhole

if marker reset-password; then
	touch /run/keyhole/reset-password
	unmark reset-password
fi

# Only for testing: a root shell on the serial port.
if grep -qw keyhole.debug /proc/cmdline; then
	setsid sh -c 'while :; do sh -l </dev/console >/dev/console 2>&1; sleep 1; done' &
fi
say "ready"
exit 0
