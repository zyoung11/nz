#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"

info "remote management from an admin node"

podman exec nz-server nz deny friend/pc >/dev/null 2>&1
sleep 1

out=$(podman exec nz-node-a nz list 2>&1)
expect_contains "admin node reads the user table" "$out" "friend"

out=$(podman exec nz-node-a nz allow friend/pc 2>&1)
expect_contains "admin node allows a machine" "$out" "done"
sleep 3
out=$(podman exec nz-server nz list 2>&1)
expect_contains "allow took effect on the server" "$out" "pc"

out=$(podman exec nz-node-a nz deny friend/pc 2>&1)
expect_contains "admin node denies a machine" "$out" "done"
sleep 1
out=$(podman exec nz-server nz list 2>&1)
expect_contains "deny took effect on the server" "$out" "deny"

out=$(podman exec nz-node-a nz allow friend/pc 2>&1)
expect_contains "admin node lifts the deny" "$out" "done"

out=$(podman exec nz-node-b nz allow me/desktop 2>&1)
expect_contains "plain node cannot manage other users" "$out" "only the admin"

finish
