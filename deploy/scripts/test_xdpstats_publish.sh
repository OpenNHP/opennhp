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
#   * a removal list that exists but cannot be read stops the run, the
#     --staged-day gate and any publication (it must not be silently dropped);
#   * --backfill covers every completed day in the cache;
#   * a day whose cached copy was never confirmed against the server after
#     the day ended (the 00:20 pull did not land, no sidecar, a two-field
#     sidecar whose cache file does not show a pull after the day ended) is
#     not published at all — not by a daily run, not by --re-export —
#     unless --allow-unfinal is passed, which publishes it labelled partial;
#     and a re-export of the published file, which makes no claim about the
#     raw cache, is not held to that gate — it inherits HEAD's coverage
#     label, so a published partial day stays partial and adds no commit
#     once its raw cache has aged out;
#   * a day whose sidecar was written by a collector that recorded no
#     verification time (two fields) is published as complete when the
#     cache file's own ctime — the moment of the pull that produced it — is
#     at or after the end of the day, so the days cached before that field
#     existed are not lost;
#   * COVERAGE.md gives the true reason for every missing day: absent from
#     the relay's cache, cached but not confirmed as the whole day, or
#     cached and confirmed but refused;
#   * a PASS event never reaches a published file;
#   * every published line is one JSON object (the .jsonl.gz name promises
#     JSON Lines, and the exporter's own second pass refuses anything else);
#   * --stage-only prints no sanitized line, keeps the staged day, and
#     --staged-day answers only while one is staged;
#   * a rebase conflict aborts the rebase it failed on, and a clone left in
#     the middle of a rebase by an earlier run recovers on the next one
#     (otherwise every later run pushes a stale branch and fails the same
#     way, with nothing watching the unit).
#
# Usage: deploy/scripts/test_xdpstats_publish.sh   (from the repo root)

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SCRIPT="$REPO_ROOT/deploy/scripts/xdpstats-publish.sh"
T="$(mktemp -d -t xdpstats_publish_test.XXXXXX)"
trap 'rm -rf "$T"' EXIT

pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1" >&2; exit 1; }

# epoch_of "YYYY-MM-DD HH:MM:SS" prints that UTC instant as epoch seconds
# (GNU date first, BSD date second, like the script's own date_shift).
epoch_of() {
  date -u -d "$1" +%s 2>/dev/null || date -u -j -f "%Y-%m-%d %H:%M:%S" "$1" +%s
}

# pin_mtime <epoch> <file> sets the file's mtime to <epoch> the way the
# collector pins a cache file's mtime to the remote log's mtime. touch -d
# @<epoch> is GNU; BSD touch takes -t with a UTC timestamp, hence TZ=UTC.
pin_mtime() {
  local epoch="$1" f="$2" stamp
  if touch -d "@$epoch" "$f" 2>/dev/null; then return 0; fi
  stamp="$(date -u -r "$epoch" +%Y%m%d%H%M.%S 2>/dev/null \
           || date -u -d "@$epoch" +%Y%m%d%H%M.%S)"
  TZ=UTC touch -t "$stamp" "$f"
}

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
  # The collector's sidecar, as it looks for a day whose cache has been
  # confirmed against the server after the day ended: the publisher refuses
  # to publish anything else from the raw cache.
  stamp_meta "$day" "$(date -u +%s)"
}

# stamp_meta writes a sidecar for <day> with verification time <epoch>.
stamp_meta() {
  printf '1000\t2000\t%s\n' "$2" >"$RAW/nhp_server_xdp-$1.log.gz.meta"
}

# manifest_of prints a published day's manifest.
manifest_of() {
  git --git-dir="$T/remote.git" show "main:data/opennhp/${1:0:4}/${1:5:2}/$1.manifest.json"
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

echo "== a removal list that exists but cannot be read stops the run =="
# The one list that carries an explicit request from a third party must not
# fail open: with the list present but unreadable (root-owned after a sudo
# edit, restored with the wrong owner) the day would otherwise be exported
# without -removals, and neither the sanitizer nor the post-copy -check pass
# would see the request at all.
if [ "$(id -u)" = "0" ]; then
  echo "skip: running as root, which can read a mode-000 file; cannot exercise an unreadable removal list"
else
  BEFORE="$(commits)"
  chmod 000 "$T/removals.txt"
  if [ -r "$T/removals.txt" ]; then
    chmod 0600 "$T/removals.txt"
    echo "skip: this user can read a mode-000 file; cannot exercise an unreadable removal list"
  else
    if run_publish; then
      chmod 0600 "$T/removals.txt"
      fail "the publisher ran with a removal list it cannot read"
    fi
    [ "$(commits)" = "$BEFORE" ] || fail "the run published something with an unreadable removal list"
    grep -q "removals.txt" "$T/publish.failed" || fail "the refusal was not recorded in the failure marker"

    # The --staged-day gate re-validates against the lists as they are now, so
    # a list that became unreadable after staging must stop the enable too.
    chmod 0600 "$T/removals.txt"
    run_publish --stage-only >/dev/null
    chmod 000 "$T/removals.txt"
    if run_publish --staged-day >/dev/null 2>&1; then
      chmod 0600 "$T/removals.txt"
      fail "--staged-day validated the staged day against a removal list it cannot read"
    fi
    chmod 0600 "$T/removals.txt"
    [ "$(run_publish --staged-day)" = "$D3" ] || fail "--staged-day did not recover once the removal list was readable again"
    run_publish
    pass "an unreadable removal list stops the run, the enable gate and any publication"
  fi
fi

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

echo "== a clone left in the middle of a rebase recovers on the next run =="
# A run that died on a rebase conflict leaves .git/rebase-merge behind, with
# HEAD detached and the local branch still at the pre-rebase commit. A
# reset --hard does not clear that: the next run's commits land on the
# detached HEAD, `git push origin main` then pushes a stale local main and is
# rejected, and the pull --rebase fails because the rebase is still "in
# progress" — forever, until somebody repairs the clone by hand.
D4="$(date_shift "$TODAY" -2)"
write_day "$D4"
(
  cd "$T/dataset"
  git fetch -q origin main
  git reset -q --hard origin/main
  printf 'local side\n' >data/opennhp/COVERAGE.md
  git add data/opennhp/COVERAGE.md
  git -c user.name=relay -c user.email=relay@example.invalid commit -q -m "local coverage edit"
)
(
  cd "$T/inrepo"
  git fetch -q origin main
  git reset -q --hard origin/main
  printf 'remote side\n' >data/opennhp/COVERAGE.md
  git add data/opennhp/COVERAGE.md
  git -c user.name=maintainer -c user.email=maintainer@example.invalid commit -q -m "remote coverage edit"
  git push -q origin main
)
( cd "$T/dataset" && git pull --rebase origin main >/dev/null 2>&1 ) || true
[ -d "$T/dataset/.git/rebase-merge" ] || fail "fixture: the clone is not in the middle of a rebase"
if ! run_publish; then
  fail "the publisher did not recover from a rebase left in progress by an earlier run"
fi
[ ! -d "$T/dataset/.git/rebase-merge" ] || fail "the rebase is still in progress after a run"
[ "$(git -C "$T/dataset" symbolic-ref --short HEAD)" = main ] || fail "the clone is not on main after a run"
published | grep -q "data/opennhp/${D4:0:4}/${D4:5:2}/$D4.jsonl.gz" || fail "$D4 was not published after the recovery"
pass "a leftover rebase is cleared, the clone is back on main, and the new day is published"

echo "== a rebase conflict aborts the rebase it failed on =="
# The same state from the other side: a conflict *during* a run must not
# leave the clone in the middle of a rebase either. A `git` shim on PATH
# plays the dataset's aggregate bot: just before the publisher's first push
# it lands a commit on the remote's main that touches the very manifest the
# publisher is pushing, so the push is rejected and the rebase onto it
# conflicts. Once. (A hook cannot do this: ref updates are forbidden inside
# a pre-receive hook's quarantine environment.)
D5="$(date_shift "$TODAY" -1)"
write_day "$D5"
rm -f "$T/bot_ran"
mkdir -p "$T/bin"
REAL_GIT="$(command -v git)"
cat >"$T/bin/git" <<SHIM
#!/bin/bash
# Test shim: passes every call through to the real git, except that the
# first push is preceded by the bot's conflicting commit on main.
sub=""
args=("\$@")
i=0
while [ "\$i" -lt "\${#args[@]}" ]; do
  case "\${args[\$i]}" in
    -c|-C) i=\$((i+2)); continue ;;
    -*)    i=\$((i+1)); continue ;;
    *)     sub="\${args[\$i]}"; break ;;
  esac
done
if [ "\$sub" = push ] && [ ! -e "$T/bot_ran" ]; then
  : >"$T/bot_ran"
  export GIT_AUTHOR_NAME=bot GIT_AUTHOR_EMAIL=bot@example.invalid
  export GIT_COMMITTER_NAME=bot GIT_COMMITTER_EMAIL=bot@example.invalid
  repo="$T/remote.git"
  head="\$("$REAL_GIT" --git-dir="\$repo" rev-parse refs/heads/main)"
  path="\$("$REAL_GIT" -C "$T/dataset" diff-tree --no-commit-id --name-only -r HEAD | grep 'manifest.json\$' | head -1)"
  if [ -n "\$path" ]; then
    blob="\$(printf '{"bot":"conflicting manifest"}\n' | "$REAL_GIT" --git-dir="\$repo" hash-object -w --stdin)"
    idx="\$(mktemp)"
    GIT_INDEX_FILE="\$idx" "$REAL_GIT" --git-dir="\$repo" read-tree "\$head"
    GIT_INDEX_FILE="\$idx" "$REAL_GIT" --git-dir="\$repo" update-index --add --cacheinfo 100644,"\$blob","\$path"
    tree="\$(GIT_INDEX_FILE="\$idx" "$REAL_GIT" --git-dir="\$repo" write-tree)"
    rm -f "\$idx"
    commit="\$("$REAL_GIT" --git-dir="\$repo" commit-tree "\$tree" -p "\$head" -m 'bot: conflicting change')"
    "$REAL_GIT" --git-dir="\$repo" update-ref refs/heads/main "\$commit"
  fi
fi
exec "$REAL_GIT" "\$@"
SHIM
chmod +x "$T/bin/git"
if PATH="$T/bin:$PATH" run_publish; then
  fail "the run should have failed on a rebase conflict"
fi
grep -q "rebase onto origin/main failed" "$T/publish.failed" || fail "the conflict was not recorded as a failed rebase"
[ ! -d "$T/dataset/.git/rebase-merge" ] || fail "a failed rebase was left in progress in the clone"
[ -e "$T/bot_ran" ] || fail "fixture: the bot never moved main, so no conflict was produced"
# The conflict is a real failure, so it takes a second run; that run must
# start from a clean clone and publish the day the first one could not push.
run_publish
[ ! -d "$T/dataset/.git/rebase-merge" ] || fail "the rebase is still in progress after the second run"
published | grep -q "data/opennhp/${D5:0:4}/${D5:5:2}/$D5.jsonl.gz" || fail "$D5 was not published by the run after the conflict"
pass "a failed rebase is aborted, and the next run publishes the day"

echo "== a day whose cache was never confirmed after the day ended is not published =="
# The 00:20 pull did not land (the server was mid-deploy, the SSH pull
# failed, the collector lost its lock): the cache still holds the 23:20 copy,
# which is missing the day's last 40 minutes, and nothing in the log text
# shows it. Publishing it would put a truncated day into the dataset's
# history labelled "coverage": "complete", for ever.
D6="$(date_shift "$TODAY" -7)"
D7="$(date_shift "$TODAY" -6)"
D8="$(date_shift "$TODAY" -8)"
D9="$(date_shift "$TODAY" -9)"
D10="$(date_shift "$TODAY" -10)"
for d in "$D6" "$D7" "$D8" "$D9" "$D10"; do write_day "$d"; done
stamp_meta "$D6" "$(epoch_of "$D6 23:20:00")"
# D7's sidecar was written by a collector that recorded no verification
# time: two fields, the size and mtime the server reported at the pull. The
# server has long since dropped the day, so no later collector run can
# confirm it — but the cache file itself still says when it was pulled (its
# ctime), and that pull happened after D7 ended. The day is the finished day
# and must be published as such; otherwise every day cached before the
# verification field existed could never be published as complete and would
# age out of the relay's 90-day cache unpublished.
printf '1000\t2000\n' >"$RAW/nhp_server_xdp-$D7.log.gz.meta"
pin_mtime 2000 "$RAW/nhp_server_xdp-$D7.log.gz"
# D8 has no sidecar at all (the collector died between the rename and the
# sidecar write): nothing ties the bytes to a pull.
rm -f "$RAW/nhp_server_xdp-$D8.log.gz.meta"
# D9's two-field sidecar does not describe the cache file beside it: the
# mtime it recorded for the remote log is not the mtime pinned on the .gz.
printf '1000\t2000\n' >"$RAW/nhp_server_xdp-$D9.log.gz.meta"
# D10's two-field sidecar does, but the pull behind it happened at 23:20,
# before the day ended. ctime cannot be set from the shell, so a stat shim
# on PATH reports it; every other stat call goes to the real stat.
printf '1000\t2000\n' >"$RAW/nhp_server_xdp-$D10.log.gz.meta"
pin_mtime 2000 "$RAW/nhp_server_xdp-$D10.log.gz"
mkdir -p "$T/statbin"
REAL_STAT="$(command -v stat)"
D10_CTIME="$(epoch_of "$D10 23:20:00")"
cat >"$T/statbin/stat" <<SHIM
#!/bin/bash
# Test shim: the ctime of $D10's cache file is the moment of a 23:20 pull.
for a in "\$@"; do
  case "\$a" in
    *nhp_server_xdp-$D10.log.gz)
      case "\$*" in
        *%Z*|*%c*) printf '%s\n' "$D10_CTIME"; exit 0 ;;
      esac
      ;;
  esac
done
exec "$REAL_STAT" "\$@"
SHIM
chmod +x "$T/statbin/stat"
run_publish_shimmed() { PATH="$T/statbin:$PATH" run_publish "$@"; }

BEFORE="$(commits)"
run_publish_shimmed
for d in "$D6" "$D8" "$D9" "$D10"; do
  if published | grep -q "/$d.jsonl.gz"; then
    fail "$d was published although its cache was never confirmed after the day ended"
  fi
  grep -q "skipping $d" "$T/publish.log" || fail "the log does not say why $d was skipped"
done
[ ! -f "$T/publish.failed" ] || fail "an unfinished day was recorded as a failure; it is a 'not yet', not a refusal"
published | grep -q "data/opennhp/${D7:0:4}/${D7:5:2}/$D7.jsonl.gz" \
  || fail "$D7 was not published although its two-field sidecar describes a cache file pulled after the day ended"
manifest_of "$D7" | grep -q '"coverage": "complete"' || fail "$D7 was not published as complete coverage"
grep -q "$D7: sidecar .* written by an older collector" "$T/publish.log" \
  || fail "the log does not record how $D7 was judged to be the finished day"
pass "a truncated day is skipped, with the reason logged and no failure marker; a two-field sidecar whose cache file was pulled after the day ended is published as complete"

echo "== COVERAGE.md gives the true reason for every missing day =="
# The published COVERAGE.md used to give one reason for every gap: that the
# raw log had aged out of the relay's cache or was never pulled. That is
# false for a day the relay still has and merely cannot confirm, and the
# dataset stated it. Each reason is now given per day, and the three are not
# interchangeable.
DA="$(date_shift "$TODAY" -14)"
DB="$(date_shift "$TODAY" -13)"
DC="$(date_shift "$TODAY" -12)"
DD="$(date_shift "$TODAY" -11)"
# DA widens the range COVERAGE.md covers: it starts at the first published
# day. DB is never put in the relay's cache at all.
write_day "$DA"
run_publish_shimmed --re-export "$DA"
# DC is in the cache and confirmed, but the exporter refuses it.
write_day "$DC" "00:00:09 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=192.0.2.56 PAYLOAD=secret"
# DD is in the cache, but its sidecar confirms it before the day ended.
write_day "$DD"
stamp_meta "$DD" "$(epoch_of "$DD 23:20:00")"
if run_publish_shimmed; then
  fail "the run should have exited non-zero on the refused $DC"
fi
COV="$(git --git-dir="$T/remote.git" show "main:data/opennhp/COVERAGE.md")"
printf '%s' "$COV" | grep -q "^- $DB — not in the relay's raw cache$" \
  || fail "COVERAGE.md does not report $DB as absent from the relay's cache"
printf '%s' "$COV" | grep -q "^- $DC — cached and confirmed, not published$" \
  || fail "COVERAGE.md does not report $DC as cached and confirmed"
printf '%s' "$COV" | grep -q "^- $DD — cached, not confirmed as the whole day$" \
  || fail "COVERAGE.md does not report $DD as cached but unconfirmed"
if printf '%s' "$COV" | grep -q "^- $D7 — "; then
  fail "COVERAGE.md lists the published $D7 as missing"
fi
if printf '%s' "$COV" | grep -qE "^/home/|xdpstats/raw"; then
  fail "COVERAGE.md leaks a relay path"
fi
# Repair DC so the rest of the test runs against a clean cache.
write_day "$DC"
rm -f "$T/publish.failed"
pass "every missing day in COVERAGE.md carries its own true reason"

echo "== re-export refuses the same raw cache =="
if run_publish_shimmed --re-export "$D6"; then
  fail "--re-export published a day from a cache that is not known to be final"
fi
grep -q "$D6" "$T/publish.failed" || fail "the re-export refusal was not recorded in the failure marker"
if published | grep -q "/$D6.jsonl.gz"; then
  fail "$D6 was published by a refused re-export"
fi
pass "an explicit re-export is held to the same gate"

echo "== --allow-unfinal publishes it, labelled partial =="
run_publish_shimmed --allow-unfinal
for d in "$D6" "$D8" "$D9" "$D10" "$DD"; do
  published | grep -q "data/opennhp/${d:0:4}/${d:5:2}/$d.jsonl.gz" || fail "--allow-unfinal did not publish $d"
  manifest_of "$d" | grep -q '"coverage": "partial"' || fail "$d was published as complete coverage"
  manifest_of "$d" | grep -q '"partial"' || fail "$d's manifest carries no partial flag"
done
BEFORE="$(commits)"
run_publish_shimmed
[ "$(commits)" = "$BEFORE" ] || fail "an ordinary run republished a day that --allow-unfinal already published"
pass "--allow-unfinal publishes the day as partial, and an ordinary run leaves it alone"

echo "== confirming the cache after the day ended publishes the day as complete =="
# The next collector run finds the remote unchanged and stamps the sidecar;
# from then on the day is the finished day and is published normally.
for d in "$D6" "$D8" "$D9" "$D10" "$DD"; do stamp_meta "$d" "$(date -u +%s)"; done
run_publish
# Those days were published by --allow-unfinal with the very bytes the cache
# still holds, so there is nothing to add to the data — but the label was
# "partial" only because the cache was not known to be final, and it now is.
# Identical bytes must not pin a stale label: the run upgrades it.
for d in "$D6" "$D8" "$D9" "$D10" "$DD"; do
  manifest_of "$d" | grep -q '"coverage": "complete"' || fail "$d's coverage label was not upgraded once its cache was confirmed"
done
BEFORE="$(commits)"
for d in "$D6" "$D7" "$D8" "$D9" "$D10" "$DD"; do
  run_publish --re-export "$d"
done
[ "$(commits)" = "$BEFORE" ] || fail "re-exporting a confirmed, already-complete day added commits"
pass "a confirmed day is published as complete coverage, and re-exporting it is a no-op"

echo "== re-exporting the published file needs no cache confirmation =="
# The raw cache has aged out: the day is redone from the published,
# already-sanitized file, which makes no claim about the raw cache.
rm -f "$RAW/nhp_server_xdp-$D6.log.gz" "$RAW/nhp_server_xdp-$D6.log.gz.meta"
run_publish --re-export "$D6"
manifest_of "$D6" | grep -q '"coverage": "complete"' || fail "re-exporting the published file downgraded the coverage label"
pass "a re-export from the published file keeps its coverage label"

echo "== re-exporting a published partial day after its raw cache aged out keeps partial =="
# A day published by --allow-unfinal only because its cache was never
# confirmed, with no restart or budget marker in its records. Once the raw
# cache ages out, a re-export must inherit HEAD's partial label: re-deriving
# coverage from the text would promote the truncated day to complete.
DE="$(date_shift "$TODAY" -15)"
write_day "$DE"
stamp_meta "$DE" "$(epoch_of "$DE 23:20:00")"
run_publish --re-export "$DE" --allow-unfinal
manifest_of "$DE" | grep -q '"coverage": "partial"' || fail "$DE was not published as partial by --allow-unfinal"
manifest_of "$DE" | grep -q '"partial"' || fail "$DE's manifest carries no partial flag"
rm -f "$RAW/nhp_server_xdp-$DE.log.gz" "$RAW/nhp_server_xdp-$DE.log.gz.meta"
BEFORE="$(commits)"
run_publish --re-export "$DE"
manifest_of "$DE" | grep -q '"coverage": "partial"' \
  || fail "re-exporting the published partial $DE promoted it to complete"
[ "$(commits)" = "$BEFORE" ] || fail "re-exporting the published partial $DE added a commit"
grep -q "$DE is already published with identical content; skipping" "$T/publish.log" \
  || fail "the log does not say why $DE was skipped"
pass "a partial day re-exported from the published file keeps partial and adds no commit"

echo
echo "all xdpstats-publish tests passed"
