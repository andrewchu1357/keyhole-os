#!/bin/sh
# Used when "reboot" or "poweroff" is typed in the terminal.
killall -TERM keyholed 2>/dev/null
n=0
while pidof keyholed >/dev/null && [ $n -lt 60 ]; do sleep 0.1; n=$((n + 1)); done
sync
umount /data 2>/dev/null || mount -o remount,ro /data
sync
