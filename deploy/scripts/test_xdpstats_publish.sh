#!/bin/bash
# test_xdpstats_publish.sh
#
# Script-level test for deploy/scripts/xdpstats-publish.sh. It runs entirely
# offline: the "remote" is a local bare repository reached over file://, so
# nothing touches github.com and no deploy key is needed.
#
# It covers the properties the publisher is trusted for:
#   * a completed day is published exactly once, and a re-run adds no commit;
#   * today's (still open) log is never published;
#   * a day whose log the exporter refuses publishes nothing, leaves the
#     publish.failed marker, and does not stop the days after it;
#   * a removal request removes the address from an already-published day, and
#     the removal list is only ever read from a private path, never from the
#     public dataset clone;
#   * --backfill covers every completed day in the cache;
#   * a PASS event never reaches a published file;
#   * every published line is one JSON object (the .jsonl.gz name promises
#     JSON Lines, and the exporter's own second pass refuses anything else);
#   * --stage-only prints no sanitized line, keeps the staged day, and
#     --staged-day answers only while one is staged.
#
# Usage: deploy/scripts/test_xdpstats_publish.sh   (from the repo root)

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SCRIPT="$REPO_ROOT/deploy/scripts/xdpstats-publish.sh"
T="$(mktemp -d -t xdpstats_publish_test.XXXXXX)"
trap 'rm -rf "$T"' EXIT

pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1" >&2; exit 1; }

date_shift() {
  local day="$1" delta="$2" sign="" n
  n="$delta"
  if date -u -d "$day $delta day" +%Y-%m-%d 2>/dev/null; then return 0; fi
  case "$delta" in
    -*) sign="-"; n="${delta#-}" ;;
    +*) n="${delta#+}" ;;
  esac
  if [ -n "$sign" ]; then
    date -u -j -v-"${n}"d -f "%Y-%m-%d" "$day" +%Y-%m-%d
  else
    # -v+Nd, not -vNd: the latter sets the day-of-month to N.
    date -u -j -v+"${n}"d -f "%Y-%m-%d" "$day" +%Y-%m-%d
  fi
}

TODAY="$(date -u +%Y-%m-%d)"
D1="$(date_shift "$TODAY" -5)"
D2="$(date_shift "$TODAY" -4)"
D3="$(date_shift "$TODAY" -3)"

echo "== building xdplog-report =="
( cd "$REPO_ROOT/endpoints" && go build -o "$T/xdplog-report" ./xdplog-report )

# ---- fixture: a bare "nhp-dataset" -------------------------------------------
git init -q --bare -b main "$T/remote.git"
git init -q -b main "$T/seed"
mkdir -p "$T/seed/data/opennhp"
: >"$T/seed/data/opennhp/.gitkeep"
printf '# removal requests, one IP or CIDR per line\n' >"$T/seed/removals.txt"
(
  cd "$T/seed"
  git add -A
  git -c user.name=seed -c user.email=seed@example.invalid commit -q -m "seed"
  git remote add origin "$T/remote.git"
  git push -q origin main
)

# ---- fixture: the relay's raw cache and deny list ----------------------------
RAW="$T/raw/server"
mkdir -p "$RAW"
cat >"$T/deny.txt" <<'EOF'
# our own infrastructure
203.0.113.10  10.0.1.10
169.254.0.0/16
host:.opennhp.org
re:\bi-[0-9a-f]{17}\b
EOF

write_day() {
  local day="$1" extra="${2:-}"
  {
    echo "00:00:01 server.opennhp.org [NHP-DROP] REASON=TCP_SYN_SCAN SRC=198.51.100.77 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=44001 DPT=443 RELAY=0"
    echo "00:00:02 server.opennhp.org [NHP-DROP] REASON=UDP_OTHER SRC=192.0.2.55 DST=203.0.113.10 LEN=40 PROTO=UDP SPT=53 DPT=53 RELAY=0"
    echo "00:00:03 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=203.0.113.10 DST=203.0.113.10 LEN=40 PROTO=TCP SPT=1 DPT=2 RELAY=0"
    echo "00:01:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_SYN_SCAN WINDOW=60s PKTS=120 LOGGED=12 TOTAL=1000"
    # A knock from somebody who legitimately uses the demo: allowed traffic,
    # and never something the dataset may publish.
    echo "00:02:00 server.opennhp.org [NHP-PASS] REASON=NHP_DEFAULT SRC=192.0.2.99 DST=203.0.113.10 LEN=128 PROTO=UDP SPT=62201 DPT=62206 RELAY=0"
    if [ -n "$extra" ]; then echo "$extra"; fi
  } | gzip -c >"$RAW/nhp_server_xdp-$day.log.gz"
}

write_day "$D1"
# D2 starts out with a line the exporter must refuse (an unknown key). It is
# deliberately NOT the newest day: the property under test is that a refused
# day does not stop the newer, valid days after it.
write_day "$D2" "00:00:09 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=192.0.2.56 PAYLOAD=secret"
write_day "$D3"
write_day "$TODAY"

run_publish() {
  XDPSTATS_DIR="$T" \
  XDPSTATS_RAW_DIR="$RAW" \
  XDPSTATS_WORK_DIR="$T/dataset" \
  XDPSTATS_STAGE_DIR="$T/export" \
  XDPSTATS_PUBLISH_LOG="$T/publish.log" \
  XDPSTATS_PUBLISH_LOCK="$T/.publish.lock" \
  XDPSTATS_PUBLISH_FAILED="$T/publish.failed" \
  XDPSTATS_DATASET_DENY="$T/deny.txt" \
  XDPSTATS_DATASET_REMOVALS="${TEST_REMOVALS:-$T/removals.txt}" \
  XDPSTATS_DATASET_REMOTE="file://$T/remote.git" \
  XDPSTATS_DATASET_NO_SSH=1 \
  XDPSTATS_REPORT_BIN="$T/xdplog-report" \
  XDPSTATS_DATASET_PUBLISH=1 \
  XDPSTATS_DATASET_SINCE=2026-10-16 \
  bash "$SCRIPT" "$@"
}

commits() { git --git-dir="$T/remote.git" rev-list --count main; }
published() { git --git-dir="$T/remote.git" ls-tree -r --name-only main -- data/opennhp; }

echo "== a day the exporter refuses publishes nothing and blocks nothing else =="
if run_publish; then
  fail "the run should have exited non-zero on the refused $D2"
fi
[ -f "$T/publish.failed" ] || fail "publish.failed marker missing after a refused day"
grep -q "$D2" "$T/publish.failed" || fail "publish.failed does not name the refused day $D2"
if published | grep -q "$D2"; then
  fail "$D2 was published despite the refusal"
fi
published | grep -q "data/opennhp/${D1:0:4}/${D1:5:2}/$D1.jsonl.gz" || fail "$D1 missing: a refused day blocked an older valid day"
published | grep -q "data/opennhp/${D3:0:4}/${D3:5:2}/$D3.jsonl.gz" || fail "$D3 missing: a refused day blocked a newer valid day"
pass "refused day published nothing, left the failure marker, and the days around it were published"

echo "== daily run publishes the finished days, not today =="
# Repair D2 the way an operator would, then run again.
write_day "$D2"
run_publish
published | grep -q "data/opennhp/${D1:0:4}/${D1:5:2}/$D1.jsonl.gz" || fail "$D1 missing"
published | grep -q "data/opennhp/${D2:0:4}/${D2:5:2}/$D2.jsonl.gz" || fail "$D2 missing"
published | grep -q "data/opennhp/${D3:0:4}/${D3:5:2}/$D3.jsonl.gz" || fail "$D3 missing"
if published | grep -q "$TODAY"; then
  fail "today's open log was published"
fi
if [ -f "$T/publish.failed" ]; then fail "publish.failed survived a clean run"; fi
pass "three completed days published, today skipped, marker cleared"

echo "== re-running is a no-op =="
BEFORE="$(commits)"
run_publish
[ "$(commits)" = "$BEFORE" ] || fail "a second run added commits ($BEFORE -> $(commits))"
pass "second run added no commits"

echo "== the published file keeps third-party sources and no own address =="
BODY="$(git --git-dir="$T/remote.git" show "main:data/opennhp/${D1:0:4}/${D1:5:2}/$D1.jsonl.gz" | gzip -dc)"
printf '%s' "$BODY" | grep -q '"SRC":"198.51.100.77"' || fail "third-party source address was lost"
if printf '%s' "$BODY" | grep -qE "203\.0\.113\.10|opennhp\.org|\"DST\""; then
  fail "own address, hostname or DST survived into the published file"
fi
pass "source addresses kept verbatim, own identifiers gone"

echo "== every published line is one JSON object =="
TOTAL_LINES="$(printf '%s\n' "$BODY" | grep -c .)"
NOT_JSON="$(printf '%s\n' "$BODY" | grep -cvE '^\{.*\}$' || true)"
[ "$TOTAL_LINES" -gt 0 ] || fail "the published day has no lines"
[ "$NOT_JSON" = 0 ] || fail "$NOT_JSON of $TOTAL_LINES published lines are not JSON objects"
printf '%s\n' "$BODY" | grep -q '"time":"00:00:01"' || fail "a published record has no time"
printf '%s\n' "$BODY" | grep -q '"component":"nhp-server"' || fail "a published record has no component"
printf '%s\n' "$BODY" | grep -q '"event":"DROP"' || fail "a published record has no event"
pass "the .jsonl.gz file holds JSON Lines"

echo "== a PASS event is never published =="
if printf '%s' "$BODY" | grep -qE '"event":"PASS"|"SRC":"192\.0\.2\.99"'; then
  fail "a PASS event (or its source address) reached the published file"
fi
pass "PASS events are dropped from the published day"

echo "== a removal request removes an address from a published day =="
# The list is private to the relay: it is never read out of the dataset clone,
# whose history is public and permanent.
printf '# removal requests, one IP or CIDR per line\n198.51.100.77\n' >"$T/removals.txt"
chmod 0600 "$T/removals.txt"
run_publish --re-export "$D1"
BODY="$(git --git-dir="$T/remote.git" show "main:data/opennhp/${D1:0:4}/${D1:5:2}/$D1.jsonl.gz" | gzip -dc)"
if printf '%s' "$BODY" | grep -q "198.51.100.77"; then
  fail "the removed address is still in the published day"
fi
printf '%s' "$BODY" | grep -q '"SRC":"192.0.2.55"' || fail "re-export dropped an unrelated line"
pass "re-export removed the address and kept the rest"

echo "== backfill covers every completed day in the cache =="
rm -rf "$T/dataset" "$T/export"
rm -f "$T/publish.failed"
run_publish --backfill
for d in "$D1" "$D2" "$D3"; do
  published | grep -q "data/opennhp/${d:0:4}/${d:5:2}/$d.jsonl.gz" || fail "backfill lost $d"
done
pass "backfill republished every completed day"

echo "== --staged-day refuses before anything is staged =="
if run_publish --staged-day >/dev/null 2>&1; then
  fail "--staged-day succeeded with nothing staged"
fi
pass "--staged-day fails when no day has been staged"

echo "== --stage-only prints no sanitized line and keeps the staged day =="
STAGE_OUT="$(run_publish --stage-only)"
if printf '%s' "$STAGE_OUT" | grep -qE '"SRC"|"event":"DROP"|"event":"PASS"'; then
  fail "--stage-only printed sanitized lines (they carry third-party source addresses)"
fi
printf '%s' "$STAGE_OUT" | grep -q "manifest" || fail "--stage-only did not print the manifest"
STAGED="$(run_publish --staged-day)"
[ "$STAGED" = "$D3" ] || fail "--staged-day printed '$STAGED', want $D3"
[ -r "$T/export/$D3/$D3.jsonl.gz" ] || fail "the staged day was not kept for review"
pass "stage-only printed only the manifest and counts, and the staged day is kept"

echo "== a publish run retires the staged day =="
run_publish
if run_publish --staged-day >/dev/null 2>&1; then
  fail "--staged-day succeeded after the staging directory was wiped"
fi
pass "--staged-day fails again once a publish run has wiped the staging directory"

echo "== removal requests committed to the public dataset clone are refused =="
git clone -q "$T/remote.git" "$T/inrepo"
printf '192.0.2.55\n' >>"$T/inrepo/removals.txt"
(
  cd "$T/inrepo"
  git add removals.txt
  git -c user.name=maintainer -c user.email=maintainer@example.invalid commit -q -m "in-repo removal request"
  git push -q origin main
)
BEFORE="$(commits)"
if run_publish; then
  fail "the publisher ran with removal requests committed to the public dataset clone"
fi
[ "$(commits)" = "$BEFORE" ] || fail "the refused run still published something"
grep -q "removals.txt" "$T/publish.failed" || fail "the refusal was not recorded in the failure marker"
pass "an in-repo removal list stops the run before anything is published"

echo "== a removals path inside the clone is refused =="
# Back to a clone whose own removals.txt carries nothing but a comment.
(
  cd "$T/inrepo"
  git rm -q removals.txt
  printf '# removal requests, one IP or CIDR per line\n' >removals.txt
  git add removals.txt
  git -c user.name=maintainer -c user.email=maintainer@example.invalid commit -q -m "restore comment-only removals.txt"
  git push -q origin main
)
if TEST_REMOVALS="$T/dataset/removals.txt" run_publish; then
  fail "the publisher read a removal list from inside the dataset clone"
fi
pass "a removal list inside the clone is refused even when configured explicitly"

echo
echo "all xdpstats-publish tests passed"
