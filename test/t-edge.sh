#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "edge cases"

sleep 2

info "repeated allow is idempotent"
out=$(nzs allow friend/laptop 2>&1)
expect_contains "allow on an allowed machine is fine" "$out" "done"

info "repeated deny is idempotent"
nzs deny friend/laptop >/dev/null 2>&1
out=$(nzs deny friend/laptop 2>&1)
expect_contains "block a blocked machine is fine" "$out" "done"
nzs allow friend/laptop >/dev/null 2>&1
sleep 1

info "bad target syntax reports clearly"
out=$(nzs allow 2>&1)
expect_contains "missing target reported" "$out" "needs one target"
out=$(nzs allow a b 2>&1)
expect_contains "two targets reported" "$out" "needs one target"
out=$(nzs allow /x 2>&1)
expect_contains "empty user reported" "$out" "no user part"

info "fresh machine gets its address on join"
podman exec nz-node-c sh -c 'cp /cfg/state.json /cfg/state.bak'
podman exec nz-node-c rm -f /cfg/state.json
podman exec nz-node-c sh -c 'echo "{\"mode\":\"node\",\"user\":\"friend\",\"password\":\"friendpw\",\"name\":\"ghost\",\"domain\":\"nz-server\",\"port\":4399}" > /cfg/config.json'
start_node_daemon node-c
wait_registered ghost
ip_ghost=$(machine_ip_by_name ghost)
if [ -n "$ip_ghost" ]; then
	ok "fresh machine has an address"
else
	err "fresh machine has no address"
	FAILS=$((FAILS + 1))
fi
podman exec nz-node-c sh -c 'mv /cfg/state.bak /cfg/state.json'
podman exec nz-node-c sh -c 'echo "{\"mode\":\"node\",\"user\":\"friend\",\"password\":\"friendpw\",\"name\":\"pc\",\"domain\":\"nz-server\",\"port\":4399,\"ip\":7}" > /cfg/config.json'
start_node_daemon node-c
sleep 3

info "duplicate registration keeps one record"
start_node_daemon node-b
sleep 3
out=$(nzs list 2>&1)
count=$(echo "$out" | grep -c "laptop")
if [ "$count" -eq 1 ]; then
	ok "one record per machine"
else
	err "duplicate machine records: $count"
	FAILS=$((FAILS + 1))
fi

finish
