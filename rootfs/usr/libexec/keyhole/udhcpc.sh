#!/bin/sh
# Called by udhcpc when a router gives us an address, or takes it back.
lease=/run/keyhole/lease.$interface
clash=/run/keyhole/clash.$interface

# The hotspot of another Keyhole uses the same addresses as this one's. Taking
# one would send answers to this board's own visitors the wrong way.
taken() {
	case " $ip $router " in
	*" 10.55.0."*) ls -d /sys/class/net/*/phy80211 >/dev/null 2>&1 && return 0 ;; # it may only be about to start
	*" 10.55.1."*) ip -4 -o addr show | grep -v " $interface " | grep -q " 10.55.1.1/" && return 0 ;;
	esac
	return 1
}

case "$1" in
deconfig)
	rm -f "$lease" "$clash"
	ip addr flush dev "$interface"
	ip link set dev "$interface" up
	;;
bound | renew)
	if taken; then
		echo "$ip" > "$clash"
		exit 0
	fi
	if [ "$1" = bound ] || ! grep -qx "ip=$ip" "$lease" 2>/dev/null; then
		ip addr flush dev "$interface"
		ip addr add "$ip/${mask:-24}" broadcast "${broadcast:-+}" dev "$interface"
	fi
	set -- $router
	if [ -n "$1" ]; then
		# Prefer a cable over Wi-Fi when both are there.
		metric=300
		[ -d "/sys/class/net/$interface/phy80211" ] && metric=600
		while ip route del default dev "$interface" 2>/dev/null; do :; done
		ip route add default via "$1" dev "$interface" metric $metric
	fi
	printf 'ip=%s\nmask=%s\nrouter=%s\ndns=%s\n' "$ip" "${mask:-24}" "$1" "${dns:-$1}" > "$lease.new"
	mv "$lease.new" "$lease"
	;;
esac
exit 0
