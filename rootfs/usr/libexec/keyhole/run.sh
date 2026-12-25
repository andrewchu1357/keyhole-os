#!/bin/sh
# init runs this again whenever Keyhole stops.
n=$(cat /run/keyhole/starts 2>/dev/null || echo 0)
n=$((n + 1))
echo $n > /run/keyhole/starts
if [ $n -gt 3 ]; then
	sleep 3
fi
if [ $n -eq 6 ]; then
	mount -o remount,rw /boot &&
		/usr/libexec/keyhole/report.sh "Keyhole keeps stopping" > /boot/keyhole-log.txt
	sync
	mount -o remount,ro /boot
fi
if [ $n -ge 8 ]; then
	# If this is a new version on trial, a restart brings the old one back.
	slot=$(sed -n 's/.*keyhole\.slot=\([ab]\).*/\1/p' /proc/cmdline)
	if [ -n "$slot" ] && ! grep -q "^os_prefix=$slot/" /boot/config.txt; then
		sync
		reboot -f
	fi
fi
exec /usr/sbin/keyholed >>/run/keyhole/crash.txt 2>&1
