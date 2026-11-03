#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "a relation opens friend to the admin machine"

ip_desktop=$(machine_ip_by_name desktop)

if ping_vpn node-b "$ip_desktop"; then
	err "friend reached admin without a relation"
	FAILS=$((FAILS + 1))
else
	ok "friend blocked from admin before the relation"
fi

nzs allow friend/laptop --to me/desktop
sleep 1

if ping_vpn node-b "$ip_desktop"; then
	ok "related machine reaches the admin machine"
else
	err "related machine cannot reach the admin machine"
	FAILS=$((FAILS + 1))
fi

nzs deny friend/laptop --to me/desktop
sleep 1

if ping_vpn node-b "$ip_desktop"; then
	err "denied machine still reaches admin"
	FAILS=$((FAILS + 1))
else
	ok "denied machine blocked again"
fi

finish
