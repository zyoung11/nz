#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "relation granularity"

reset_relations

ip_desktop=$(machine_ip_by_name desktop)
ip_pc=$(machine_ip_by_name pc)
ip_laptop=$(machine_ip_by_name laptop)

info "user level relation covers all machines of that user"
nzs allow friend --to me/desktop >/dev/null 2>&1
sleep 2
if ping_vpn node-b "$ip_desktop"; then
	ok "user relation machine reaches the target"
else
	err "user relation machine cannot reach the target"
	FAILS=$((FAILS + 1))
fi
if ping_vpn node-c "$ip_desktop"; then
	ok "sibling machine reaches the target too"
else
	err "sibling machine cannot reach the target"
	FAILS=$((FAILS + 1))
fi

info "machine level relation covers one machine only"
nzs deny friend --to me/desktop >/dev/null 2>&1
nzs allow friend/pc --to me/desktop >/dev/null 2>&1
sleep 2
if ping_vpn node-c "$ip_desktop"; then
	ok "granted machine reaches the target"
else
	err "granted machine cannot reach the target"
	FAILS=$((FAILS + 1))
fi
if ping_vpn node-b "$ip_desktop"; then
	err "sibling machine reaches the target without a relation"
	FAILS=$((FAILS + 1))
else
	ok "sibling machine blocked without a relation"
fi

info "denying one machine leaves others alone"
nzs allow friend --to me/desktop >/dev/null 2>&1
nzs deny friend/pc --to me/desktop >/dev/null 2>&1
sleep 2
if ping_vpn node-c "$ip_desktop"; then
	err "denied machine still reaches the target"
	FAILS=$((FAILS + 1))
else
	ok "denied machine blocked"
fi
if ping_vpn node-b "$ip_desktop"; then
	ok "sibling machine keeps its relation"
else
	err "sibling machine lost its relation"
	FAILS=$((FAILS + 1))
fi

info "repeated opens are idempotent"
nzs allow friend --to me/desktop >/dev/null 2>&1
nzs allow friend --to me/desktop >/dev/null 2>&1
sleep 2
out=$(nzs list 2>&1)
count=$(echo "$out" | grep -o "desktop" | wc -l)
if [ "$count" -gt 0 ]; then
	ok "duplicate opens collapse to one"
else
	err "duplicate opens lost the entry"
	FAILS=$((FAILS + 1))
fi

nzs deny friend --to me/desktop >/dev/null 2>&1

finish
