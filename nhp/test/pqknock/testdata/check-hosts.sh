#!/bin/sh
# Run on the isolated agent host with the public files in this directory.
set -eu
if [ "$#" -ne 4 ]; then
    echo 'usage: sh check-hosts.sh GATEWAY1 GATEWAY2 AC1 AC2' >&2
    exit 2
fi
lab=${PQKNOCK_BIN:-pqknock}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

silence() {
    if "$lab" "$@" >"$tmp/out" 2>"$tmp/err"; then
        echo "unexpected success" >&2
        exit 1
    fi
    # A local error or an ICMP refusal does not show that the peer stayed silent.
    if [ -s "$tmp/out" ] || ! grep -q 'i/o timeout' "$tmp/err"; then
        echo "expected a timeout without output" >&2
        exit 1
    fi
}

check_read() {
    gateway=$1
    issuing_ac=$2
    other_ac=$3
    silence request unknown site "$gateway" demo
    silence request device site "$gateway" denied
    op=$("$lab" request device site "$gateway" demo)
    silence fetch other ac "$other_ac" demo "$op"
    "$lab" fetch device ac "$other_ac" demo "$op" >"$tmp/body"
    printf 'authorized test result 52714\n' >"$tmp/expected"
    cmp "$tmp/expected" "$tmp/body"
    silence fetch device ac "$issuing_ac" demo "$op"
    echo "confirmed one cross-replica read via $gateway"
}

check_read "$1" "$3" "$4"
check_read "$2" "$4" "$3"
