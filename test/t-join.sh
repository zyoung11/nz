#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "join flow"

out=$(nzs list 2>&1)
expect_contains "friend laptop registered" "$out" "laptop"
expect_contains "friend pc registered" "$out" "pc"
expect_contains "admin machine registered" "$out" "desktop"

wait_joined node-b 10
logs=$(container_log node-b)
expect_contains "node-b joined" "$logs" "joined as"

ip_laptop=$(machine_ip_by_name laptop)
if [ -n "$ip_laptop" ]; then
	ok "machine got its address on join"
else
	err "machine got no address on join"
	FAILS=$((FAILS + 1))
fi

out=$(nzs list 2>&1)
expect_contains "fresh machine is allowed" "$out" "allow"

finish
