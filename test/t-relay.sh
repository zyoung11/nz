#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "relay direction on one way relation"

ip_desktop=$(machine_ip_by_name desktop)
ip_laptop=$(machine_ip_by_name laptop)
info "desktop=$ip_desktop laptop=$ip_laptop"

nzs allow me/desktop --to friend/laptop >/dev/null 2>&1
sleep 2

if ping_vpn node-a "$ip_laptop"; then
	ok "relation holder reaches the target"
else
	err "relation holder cannot reach the target"
	FAILS=$((FAILS + 1))
fi

if ping_vpn node-b "$ip_desktop"; then
	err "target reached back through a one way relation"
	FAILS=$((FAILS + 1))
else
	ok "one way relation blocks the return direction"
fi

nzs deny me/desktop --to friend/laptop >/dev/null 2>&1

finish
