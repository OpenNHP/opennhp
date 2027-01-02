#!/bin/sh
# Run in the private agent directory before and after a store restart.
set -eu
umask 077
if [ "$#" -ne 3 ]; then
    echo 'usage: sh check-restart.sh before|after GATEWAY AC' >&2
    exit 2
fi
lab=${PQKNOCK_BIN:-pqknock}
state=restart-check
request() {
    "$lab" request device site "$1" demo
}
read_once() {
    "$lab" fetch device ac "$1" demo "$2" >"$state/result"
    cmp "$state/expected" "$state/result"
}

case "$1" in
    before)
        mkdir "$state"
        printf 'authorized test result 52714\n' >"$state/expected"
        request "$2" >"$state/pending"
        request "$2" >"$state/used"
        read_once "$3" "$(cat "$state/used")"
        echo 'One used grant and one pending grant. Restart now.'
        ;;
    after)
        # Confirm the gateway, controller, store and service are ready.
        op=$(request "$2")
        read_once "$3" "$op"
        if "$lab" fetch device ac "$3" demo "$(cat "$state/used")" >"$state/result" 2>"$state/error"; then
            echo 'used grant accepted twice' >&2
            exit 1
        fi
        if [ -s "$state/result" ] || ! grep -q 'i/o timeout' "$state/error"; then
            echo 'expected a timeout without output for the used grant' >&2
            exit 1
        fi
        # This older grant must still work to rule out expiry or a lost cluster.
        read_once "$3" "$(cat "$state/pending")"
        echo 'Pending and fresh grants worked. The used grant timed out.'
        ;;
    *)
        exit 2
        ;;
esac
