#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "multi user management"

reset_relations

podman exec nz-node-c sh -c 'cp /cfg/state.json /cfg/state.bak'
podman exec nz-node-c rm -f /cfg/state.json
podman exec nz-node-c sh -c 'echo "{\"mode\":\"node\",\"user\":\"bob\",\"password\":\"bobpw\",\"name\":\"bobpc\",\"domain\":\"nz-server\",\"port\":4399}" > /cfg/config.json'
start_node_daemon node-c
wait_registered bob
wait_registered bobpc

info "a new user joins without approval"
sleep 6
out=$(nzs list 2>&1)
expect_contains "new user listed" "$out" "bob"
expect_contains "new machine listed" "$out" "bobpc"

info "users are isolated by default"
ip_pc=$(machine_ip_by_name bobpc)
ip_laptop=$(machine_ip_by_name laptop)
if ping_vpn node-b "$ip_pc"; then
	err "friend machine reached bob machine without a relation"
	FAILS=$((FAILS + 1))
else
	ok "friend machine blocked from bob machine"
fi
if ping_vpn node-c "$ip_laptop"; then
	err "bob machine reached friend machine without a relation"
	FAILS=$((FAILS + 1))
else
	ok "bob machine blocked from friend machine"
fi

info "admin machines follow the same default"
if ping_vpn node-a "$ip_pc"; then
	err "admin machine reached bob machine without a relation"
	FAILS=$((FAILS + 1))
else
	ok "admin machine blocked from bob machine"
fi

info "a relation opens the path to the admin machine"
ip_desktop=$(machine_ip_by_name desktop)
nzs allow friend --to me/desktop >/dev/null 2>&1
nzs allow bob --to me/desktop >/dev/null 2>&1
sleep 2
if ping_vpn node-c "$ip_desktop"; then
	ok "granted bob machine reaches the admin machine"
else
	err "granted bob machine cannot reach the admin machine"
	FAILS=$((FAILS + 1))
fi
if ping_vpn node-b "$ip_desktop"; then
	ok "friend machine reaches the admin machine via its own relation"
else
	err "friend machine lost its own relation"
	FAILS=$((FAILS + 1))
fi

info "deny closes the path again"
nzs deny bob --to me/desktop >/dev/null 2>&1
sleep 2
if ping_vpn node-c "$ip_desktop"; then
	err "denied bob machine still reaches the admin machine"
	FAILS=$((FAILS + 1))
else
	ok "denied path closed"
fi

info "restoring pc for later suites"
nzs deny friend --to me/desktop >/dev/null 2>&1
nzs deny bob >/dev/null 2>&1
podman exec nz-node-c sh -c 'mv /cfg/state.bak /cfg/state.json'
podman exec nz-node-c sh -c 'echo "{\"mode\":\"node\",\"user\":\"friend\",\"password\":\"friendpw\",\"name\":\"pc\",\"domain\":\"nz-server\",\"port\":4399,\"ip\":7}" > /cfg/config.json'
start_node_daemon node-c
sleep 3

finish
