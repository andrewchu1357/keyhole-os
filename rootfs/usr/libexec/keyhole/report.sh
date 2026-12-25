#!/bin/sh
# Prints everything useful for working out what went wrong. Leaves out
# passwords and the contents of the owner's files.
part() { echo; echo "=== $* ==="; }
echo "Keyhole OS report: $1"
. /etc/os-release
echo "version $VERSION_ID, $(tr -d '\0' < /proc/device-tree/model), $(uname -rm)"
echo "up $(cut -d. -f1 /proc/uptime) seconds, started $(cat /run/keyhole/starts 2>/dev/null) time(s)"
part start-up; cat /run/keyhole/boot.txt 2>/dev/null
part Keyhole; tail -n 400 /run/keyhole/log 2>/dev/null
part crashes; tail -c 8000 /run/keyhole/crash.txt 2>/dev/null
part networks; ip addr 2>&1; ip route 2>&1; iw dev 2>&1; iw reg get 2>&1 | head -n 12
part memory and storage; free -m; df -h /data /boot /; ps -o pid,ppid,rss,comm
part drivers; lsmod
part kernel; dmesg | tail -n 300
