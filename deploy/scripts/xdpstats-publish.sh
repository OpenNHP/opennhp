#!/bin/bash
# xdpstats-publish.sh
#
# Publishes the nhp-server XDP event logs to OpenNHP/nhp-dataset, keeping the
# full source addresses and removing only our own infrastructure identifiers.
#
# Driven by xdpstats-publish.timer on the relay host (OnCalendar=*-*-* 01:10:00
# UTC, Persistent=true), i.e. after the collector's 00:20 tick has pulled the
# finished day into the raw cache. It is deliberately NOT part of
# xdpstats-collect.sh: a publishing failure must not stop the stats site from
# being rebuilt, and this script needs network and git credentials the
# collector's sandbox does not have.
#
# This script contains no sanitization logic. All of it lives in
# `xdplog-report export`, which sanitizes, writes the manifest, and then
# re-validates the file on disk against the deny lists before anything is
# copied into the clone. A refusal there is final: nothing is committed.
#
# A published day is `<day>.jsonl.gz`: one JSON object per line, every value a
# string (`{"time":"00:00:01","component":"nhp-server","event":"DROP",
# "REASON":"TCP_SYN_SCAN","SRC":"198.51.100.77",...}`). That is what the file
# name promises and what nhp-dataset's v1.0 schema names
# (`files[0].name` must be `YYYY-MM-DD.jsonl.gz`); `export -check` refuses a
# file whose lines are not records.
#
# A day is published only once its cached copy is known to be the *whole*
# day, not merely a day in the past. The collector pulls hourly, so
# yesterday's cache file is normally the copy taken at 23:20 and only becomes
# final after the 00:20 run; when that run does not land (the server is
# mid-deploy, the SSH pull fails, the collector lost its lock) a publisher run
# at 01:10 — or at any hour, since the timer is Persistent=true and fires
# immediately on a catch-up or a first enable — would otherwise export a day
# missing its last minutes with a manifest that says "coverage": "complete",
# because nothing in the log text shows a missing tail. The dataset's history
# would keep that truncated version for ever, mislabelled, with the full day
# committed on top of it later. So every day published from the raw cache
# must carry, in its collector sidecar, a verification time at or after the
# end of that day (see day_finality); a day that does not is skipped, with
# the reason logged, and published by a later run. --allow-unfinal publishes
# such a day anyway, labelled partial.
#
# A sidecar written by a collector that predates that field has two fields
# and can never be confirmed by a later collector run once the server has
# aged the day out of its own retention, so those days are judged from the
# cache file's own ctime — the time of the pull that produced it — instead
# (see legacy_sidecar_finality). A day whose cache file cannot show a pull
# at or after the end of the day is skipped like any other unconfirmed day.
#
# Modes:
#   (default)          every completed UTC day in the raw cache, one commit each
#   --backfill         the same, pushing once per month instead of once per day
#   --re-export <day>  redo one published day (raw cache if it still has it,
#                      otherwise the published, already-sanitized file). <day>
#                      must be a YYYY-MM-DD date; anything else is refused at
#                      parse time, before the staging path is built from it.
#   --re-export-all    redo every published day
#   --allow-unfinal    also publish days whose cached copy was never
#                      confirmed against the server after the day ended,
#                      labelled partial (-incomplete). Off by default; a
#                      flag rather than an environment setting so it is
#                      never inherited from /etc/nhp-xdpstats-dataset.
#   --stage-only       sanitize into the staging directory and stop: no commit,
#                      no push. This is the first-day human review, and it is
#                      the one mode that runs even when publishing is off. It
#                      prints the manifest and the record count, never the
#                      sanitized lines: those carry full third-party source
#                      addresses and must not end up in a CI transcript. The
#                      staged day is left on disk for review on the host.
#   --staged-day       print the day the last --stage-only run staged, after
#                      re-validating it against the current deny lists; fail
#                      when nothing is staged. The deploy enables the timer
#                      only when this succeeds, so enabling is a separate run
#                      from the one that staged the day for review.
#
# Publishing is off unless /etc/nhp-xdpstats-dataset sets
# XDPSTATS_DATASET_PUBLISH=1 (deploy-xdpstats writes it; the workflow's
# dataset_publish input is "keep" by default, which leaves the relay's
# publishing state alone, "yes" to make sure it is on, and "disable" to stop
# it). The timer is a second switch: staging a day never enables it, because a
# Persistent=true timer that has never run fires immediately and would publish
# the whole raw cache seconds after the review output. The two are written
# together: a dataset_publish=yes run leaves the switch at 0 until it enables
# the timer (after the key, sign-off and staged-day gates), so a run that
# fails a gate, and the stage-for-review run, never leave this switch on.
#
# A refusal is per day. When the exporter refuses one day, that day is not
# published, the refusal is recorded in the publish.failed marker, and the run
# carries on with the days after it — an old day with one unparseable line
# must not stop every newer, valid day from being published while those days
# age towards the raw cache's 90-day prune. The run still exits non-zero.
# Only an infrastructure failure (git, a missing binary, a missing deny list)
# aborts the whole run, because the days after it would fail the same way.
#
# The removal-request list is private to the relay (XDPSTATS_DATASET_REMOVALS,
# default ~/xdpstats/removals.txt). It is never read out of the dataset clone:
# a removal request names an address somebody asked to be left out, and
# committing it to the public dataset repository — whose history is never
# purged — would publish the requester's address permanently, labelled as
# someone who asked to be removed.
#
# A removal list that exists but cannot be read (root-owned after a `sudo`
# edit, restored from a backup with the wrong owner) stops the whole run: an
# unreadable removal request is still a removal request, and exporting the day
# without it would publish the address with neither the sanitizer nor the
# post-copy check ever seeing the list.

set -euo pipefail

# ---- paths ------------------------------------------------------------------
XDPSTATS_DIR="${XDPSTATS_DIR:-/home/ec2-user/xdpstats}"
RAW_DIR="${XDPSTATS_RAW_DIR:-$XDPSTATS_DIR/raw/server}"
WORK_DIR="${XDPSTATS_WORK_DIR:-$XDPSTATS_DIR/dataset}"
STAGE_DIR="${XDPSTATS_STAGE_DIR:-$XDPSTATS_DIR/export}"
LOG_FILE="${XDPSTATS_PUBLISH_LOG:-$XDPSTATS_DIR/publish.log}"
LOCK_FILE="${XDPSTATS_PUBLISH_LOCK:-$XDPSTATS_DIR/.publish.lock}"
FAILED_MARKER="${XDPSTATS_PUBLISH_FAILED:-$XDPSTATS_DIR/publish.failed}"
DENY_FILE="${XDPSTATS_DATASET_DENY:-$XDPSTATS_DIR/deny.txt}"
# The removal-request list. Private to the relay by default; see the header.
REMOVALS_FILE="${XDPSTATS_DATASET_REMOVALS:-$XDPSTATS_DIR/removals.txt}"
REPORT_BIN="${XDPSTATS_REPORT_BIN:-/usr/local/bin/xdplog-report}"
SSH_KEY="${XDPSTATS_DATASET_KEY:-$HOME/.ssh/nhp_dataset_key}"
KNOWN_HOSTS="${XDPSTATS_DATASET_KNOWN_HOSTS:-$HOME/.ssh/known_hosts_dataset}"
REMOTE="${XDPSTATS_DATASET_REMOTE:-git@github.com:OpenNHP/nhp-dataset.git}"
BRANCH="${XDPSTATS_DATASET_BRANCH:-main}"
VENDOR="${XDPSTATS_DATASET_VENDOR:-opennhp}"
COMPONENT="${XDPSTATS_DATASET_COMPONENT:-nhp-server}"
# The first day the public site counts; earlier days are a partial record and
# are not published. Same constant as xdplog-report's defaultSiteSince.
SINCE="${XDPSTATS_DATASET_SINCE:-2026-10-16}"
COMMIT_NAME="${XDPSTATS_DATASET_COMMIT_NAME:-opennhp-xdpstats-publisher}"
COMMIT_EMAIL="${XDPSTATS_DATASET_COMMIT_EMAIL:-xdpstats-publisher@opennhp.org}"
TODAY="$(date -u +%Y-%m-%d)"

# ---- flags ------------------------------------------------------------------
MODE="daily"
REEXPORT_DAY=""
STAGE_ONLY=0
PRINT_STAGED=0
# --allow-unfinal lifts the finished-day gate (see day_finality): a day whose
# raw cache was never confirmed against the server after the day ended is
# published anyway, labelled partial by the exporter's -incomplete. It is a
# flag and not an environment setting on purpose: it must be typed by a human
# for one run, never inherited from /etc/nhp-xdpstats-dataset.
ALLOW_UNFINAL=0
while [ $# -gt 0 ]; do
  case "$1" in
    --backfill)      MODE="backfill" ;;
    --allow-unfinal) ALLOW_UNFINAL=1 ;;
    --re-export-all) MODE="re-export-all" ;;
    --stage-only)    STAGE_ONLY=1 ;;
    --staged-day)    PRINT_STAGED=1 ;;
    -h|--help)       sed -n '2,42p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    --re-export)
      MODE="re-export"
      REEXPORT_DAY="${2:-}"
      if [ -z "$REEXPORT_DAY" ]; then
        echo "xdpstats-publish: --re-export needs a YYYY-MM-DD argument" >&2
        exit 64
      fi
      # The day is interpolated into "$STAGE_DIR/$day", which publish_day
      # rm -rf's before the exporter ever validates it: an unvalidated value
      # such as ".." would remove $STAGE_DIR/.. and with it the raw cache,
      # state.json, facts/ and the clone. Refuse anything that is not a date
      # here, at parse time, with the same pattern cached_days and
      # --staged-day use.
      case "$REEXPORT_DAY" in
        [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
        *) echo "xdpstats-publish: --re-export needs a YYYY-MM-DD argument, got: $REEXPORT_DAY" >&2
           exit 64 ;;
      esac
      shift
      ;;
    *) echo "xdpstats-publish: unknown argument: $1" >&2; exit 64 ;;
  esac
  shift
done

log() {
  printf '%s [%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${1:-info}" "${2:-}" >>"$LOG_FILE"
}

fail() {
  log "error" "$*"
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >"$FAILED_MARKER"
  echo "xdpstats-publish: $*" >&2
  exit 1
}

# refuse_day records a *per-day* refusal: that day is not published, the run
# carries on with the days after it, and the run as a whole ends non-zero with
# the marker written. Only the exporter's own refusals go through here (the
# fail-closed property is per day and stays intact); an infrastructure failure
# still aborts through fail().
REFUSED_DAYS=""
refuse_day() {
  local day="$1"
  shift
  log "error" "$*"
  REFUSED_DAYS="${REFUSED_DAYS}${day} "
  return 0
}

write_failed_marker() {
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" >"$FAILED_MARKER"
}

# removals_file prints the configured removal-request list path.
removals_file() { printf '%s' "$REMOVALS_FILE"; }

# require_removals_usable fails when the removal-request list exists but
# cannot be read as a file by this run. A list nobody can read is still a list
# somebody asked to be honoured: passing the day to the exporter without
# -removals would publish the requester's address to a repository whose
# history is never rewritten, and neither the sanitizer nor the post-copy
# -check pass would ever see the request, because neither ever sees the list.
# Every other privacy control here fails closed (an empty deny list is
# refused, an unknown token is refused, an in-clone removals.txt is refused),
# so this one must too. A path that does not exist at all is fine: a relay
# with no removal requests configured keeps working exactly as before. A
# dangling symlink counts as existing and unreadable.
require_removals_usable() {
  local p
  p="$(removals_file)"
  [ -e "$p" ] || [ -L "$p" ] || return 0
  if [ ! -f "$p" ]; then
    fail "removal list $p exists but is not a regular file; refusing to publish anything until it is repaired"
  fi
  if [ ! -r "$p" ]; then
    fail "removal list $p exists but is not readable by $(id -un 2>/dev/null || echo "this user"); refusing to publish anything until it is readable (an unreadable removal request is still a removal request)"
  fi
}

# check_removals refuses a removal list that lives inside the dataset clone,
# and refuses to run at all when the clone still carries removal requests of
# its own: those requests would silently stop being applied, and a removal
# somebody asked for is not something to drop quietly.
check_removals() {
  local p inrepo
  p="$(removals_file)"
  case "$p" in
    "$WORK_DIR"|"$WORK_DIR"/*)
      fail "refusing to read the removal list from inside the dataset clone ($p): a removal request must stay private; use XDPSTATS_DATASET_REMOVALS or $XDPSTATS_DIR/removals.txt"
      ;;
  esac
  inrepo="$WORK_DIR/removals.txt"
  [ -e "$inrepo" ] || return 0
  if grep -qE '^[[:space:]]*[^#[:space:]]' "$inrepo" 2>/dev/null; then
    fail "$inrepo carries removal requests inside the public dataset clone; move every entry to $(removals_file), delete the in-repo file, then re-run"
  fi
  log "warn" "ignoring the comment-only removals.txt in the dataset clone"
}

mkdir -p "$STAGE_DIR"
chmod 0700 "$STAGE_DIR"
touch "$LOG_FILE"

# The day the last --stage-only run staged, and nothing else. This is the
# gate the deploy's enable step asks: it must succeed on the strength of a
# *previous* run's staging, so it deliberately stages nothing itself and
# needs neither the clone nor the publish switch.
STAGED_MARKER="$STAGE_DIR/staged-day"
if [ "$PRINT_STAGED" -eq 1 ]; then
  if [ ! -r "$STAGED_MARKER" ]; then
    echo "xdpstats-publish: no day is staged for review on this host; run --stage-only first" >&2
    exit 1
  fi
  staged_day="$(cat "$STAGED_MARKER")"
  case "$staged_day" in
    [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
    *) echo "xdpstats-publish: the staged-day marker does not hold a date; run --stage-only again" >&2; exit 1 ;;
  esac
  staged_data="$STAGE_DIR/$staged_day/$staged_day.jsonl.gz"
  if [ ! -r "$staged_data" ] || [ ! -r "$STAGE_DIR/$staged_day/$staged_day.manifest.json" ]; then
    echo "xdpstats-publish: the staged files for $staged_day are gone; run --stage-only again" >&2
    exit 1
  fi
  if [ ! -x "$REPORT_BIN" ]; then
    fail "xdplog-report binary missing at $REPORT_BIN"
  fi
  if [ ! -r "$DENY_FILE" ]; then
    fail "deny list missing or unreadable: $DENY_FILE"
  fi
  # Re-validated against the deny and removal lists as they are now: a list
  # that changed since staging must stop the enable, not be discovered by
  # tomorrow's run.
  check_removals
  # A list that exists but cannot be read must stop the enable, not be
  # silently left out of the re-validation.
  require_removals_usable
  staged_check=(export -check -in "$staged_data" -day "$staged_day" -own "$DENY_FILE" -id "$COMPONENT")
  staged_removals="$(removals_file)"
  if [ -e "$staged_removals" ] || [ -L "$staged_removals" ]; then
    staged_check+=(-removals "$staged_removals")
  fi
  if ! "$REPORT_BIN" "${staged_check[@]}" >>"$LOG_FILE" 2>&1; then
    fail "the staged day $staged_day no longer validates against the current lists; run --stage-only again"
  fi
  printf '%s\n' "$staged_day"
  exit 0
fi

# The publish switch. --stage-only is exempt: it is how a maintainer reviews
# the first sanitized day before turning publishing on, so it must work with
# publishing off.
if [ "$STAGE_ONLY" -eq 0 ] && [ "${XDPSTATS_DATASET_PUBLISH:-0}" != "1" ]; then
  log "info" "publishing is disabled (XDPSTATS_DATASET_PUBLISH != 1); nothing to do"
  exit 0
fi

if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  if ! flock -n 9; then
    log "info" "another publish run is in progress; exiting"
    exit 0
  fi
else
  # No flock(1): an atomic mkdir is the portable equivalent. The deploy host
  # has util-linux, so this branch only runs off it (the script's own test),
  # but a run must never proceed unlocked.
  LOCK_DIR="${LOCK_FILE}.d"
  if ! mkdir "$LOCK_DIR" 2>/dev/null; then
    log "info" "another publish run is in progress; exiting"
    exit 0
  fi
  trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT
fi

if [ ! -x "$REPORT_BIN" ]; then
  fail "xdplog-report binary missing at $REPORT_BIN"
fi
if [ ! -r "$DENY_FILE" ]; then
  fail "deny list missing or unreadable: $DENY_FILE"
fi

# GitHub's host keys are pinned; we never trust on first use. Only set up the
# SSH command when the run actually talks to an SSH remote, so a local
# file:// remote (the script test) needs no key at all.
if [ "${XDPSTATS_DATASET_NO_SSH:-0}" != "1" ]; then
  if [ ! -r "$SSH_KEY" ]; then
    fail "dataset deploy key missing or unreadable: $SSH_KEY"
  fi
  if [ ! -r "$KNOWN_HOSTS" ]; then
    fail "known_hosts missing or unreadable: $KNOWN_HOSTS; refusing to trust GitHub's host key on first use"
  fi
  export GIT_SSH_COMMAND="ssh -i $SSH_KEY -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$KNOWN_HOSTS -o BatchMode=yes"
fi
export GIT_TERMINAL_PROMPT=0

GIT=(git -c "user.name=$COMMIT_NAME" -c "user.email=$COMMIT_EMAIL" -c advice.detachedHead=false)

# ---- clone / sync -----------------------------------------------------------
# The repository's HEAD is the only state: a day already published with the
# same content is skipped by comparing hashes, so there is no local state file
# to drift from what was actually pushed.
sync_clone() {
  if [ ! -d "$WORK_DIR/.git" ]; then
    log "info" "cloning $REMOTE into $WORK_DIR"
    rm -rf "$WORK_DIR"
    if ! "${GIT[@]}" clone --branch "$BRANCH" "$REMOTE" "$WORK_DIR" >>"$LOG_FILE" 2>&1; then
      fail "clone of $REMOTE failed; is the deploy key registered on nhp-dataset?"
    fi
    return
  fi
  if ! "${GIT[@]}" -C "$WORK_DIR" fetch origin "$BRANCH" >>"$LOG_FILE" 2>&1; then
    fail "fetch from $REMOTE failed"
  fi
  # A run that died on a rebase conflict (push_with_retry) leaves
  # .git/rebase-merge behind, and a reset --hard does not clear it: HEAD stays
  # detached, this run's commits land on the detached HEAD, `git push origin
  # $BRANCH` then pushes a stale local branch and is rejected, and the pull
  # --rebase fails because a rebase is still "in progress" — the same failure
  # on every later run, with nothing watching the unit. Clear every
  # in-progress operation first (each of these exits non-zero when there is
  # nothing to abort, which is the normal case), then put the clone back on
  # the branch itself rather than on a detached HEAD.
  clear_in_progress
  if ! "${GIT[@]}" -C "$WORK_DIR" reset --hard "origin/$BRANCH" >>"$LOG_FILE" 2>&1; then
    fail "reset to origin/$BRANCH failed"
  fi
  if ! "${GIT[@]}" -C "$WORK_DIR" checkout -B "$BRANCH" "origin/$BRANCH" >>"$LOG_FILE" 2>&1; then
    fail "checkout of $BRANCH at origin/$BRANCH failed"
  fi
}

# clear_in_progress aborts any rebase, am, merge, cherry-pick or revert the
# clone was left in the middle of. An abort restores the pre-operation state
# (the local commits that were being replayed are back on the branch); the
# caller then discards them with reset --hard, which is safe because every day
# is re-derived from the raw cache on each run.
clear_in_progress() {
  "${GIT[@]}" -C "$WORK_DIR" rebase --abort >>"$LOG_FILE" 2>&1 || true
  "${GIT[@]}" -C "$WORK_DIR" am --abort >>"$LOG_FILE" 2>&1 || true
  "${GIT[@]}" -C "$WORK_DIR" merge --abort >>"$LOG_FILE" 2>&1 || true
  "${GIT[@]}" -C "$WORK_DIR" cherry-pick --abort >>"$LOG_FILE" 2>&1 || true
  "${GIT[@]}" -C "$WORK_DIR" revert --abort >>"$LOG_FILE" 2>&1 || true
}

# ---- helpers ----------------------------------------------------------------
data_rel() {
  local day="$1"
  printf 'data/%s/%s/%s/%s.jsonl.gz' "$VENDOR" "${day:0:4}" "${day:5:2}" "$day"
}

raw_file() { printf '%s/nhp_server_xdp-%s.log.gz' "$RAW_DIR" "$1"; }

# day_end_epoch prints the UTC epoch second at which <day> ended, i.e.
# <day+1>T00:00:00Z. GNU date first, BSD date second, like date_shift.
day_end_epoch() {
  local next
  next="$(date_shift "$1" +1)"
  if date -u -d "$next 00:00:00" +%s 2>/dev/null; then
    return 0
  fi
  date -u -j -f "%Y-%m-%d %H:%M:%S" "$next 00:00:00" +%s
}

# file_epoch prints one of <file>'s timestamps as epoch seconds: kind m is
# the mtime, kind c the inode change time (ctime). GNU stat first, BSD stat
# second, like date_shift. Prints nothing and returns 1 when neither form
# works or the answer is not a number, so a caller can fail closed on it.
file_epoch() {
  local f="$1" kind="$2" v
  case "$kind" in
    m) v="$(stat -c %Y "$f" 2>/dev/null || stat -f %m "$f" 2>/dev/null || true)" ;;
    c) v="$(stat -c %Z "$f" 2>/dev/null || stat -f %c "$f" 2>/dev/null || true)" ;;
    *) return 1 ;;
  esac
  case "$v" in
    ''|*[!0-9]*) return 1 ;;
  esac
  printf '%s\n' "$v"
}

# epoch_stamp prints <epoch> as YYYY-MM-DDTHH:MM:SSZ for a log line or a
# reason string. GNU date first, BSD date second; the raw number is the
# fallback so a caller never has to handle an empty stamp.
epoch_stamp() {
  date -u -d "@$1" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null \
    || date -u -r "$1" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null \
    || printf 'epoch %s' "$1"
}

# day_finality answers the only question the publisher's own completeness
# test ("is this day in the past?") cannot: is the cached copy of <day> the
# *whole* day?
#
# The collector pulls hourly, so yesterday's cache file is normally the copy
# taken at 23:20 and only becomes final after the 00:20 run. When that run
# does not land — the server is mid-deploy, the SSH pull fails, the collector
# lost its lock — the next publisher run (01:10, or any hour at all, because
# the timer is Persistent=true and fires immediately on a catch-up or a first
# enable) would otherwise publish a day missing its last minutes, with a
# manifest that says "coverage": "complete": nothing in the log text shows a
# missing tail, so dayFlags cannot see it. The dataset's history would then
# keep the truncated version for ever, mislabelled, with the full day
# committed on top of it by a later run.
#
# The cache file's own mtime cannot answer this either: the collector pins it
# to the remote log's last write, which is always inside the day. What does
# answer it is the third field of the sidecar the collector writes — the UTC
# epoch second at which the cache was last confirmed to equal the server's
# file, by a pull or by a later run finding the remote's (size, mtime)
# unchanged. A past day's log cannot grow any more (the daemon rotates
# daily), so a confirmation at or after the end of the day means the cache is
# the finished day.
#
# A sidecar written by a collector that predates that field has only two
# fields and can never be confirmed again once the server has dropped the day
# (14 days on the server against 90 in the relay's cache), so those days are
# judged from the cache file itself instead — see legacy_sidecar_finality.
#
# Prints nothing and returns 0 for a finished day; prints the reason and
# returns 1 otherwise. Every reason is a "not yet" or a "cannot tell", never
# a failure of the run: the day is skipped and a later run publishes it once
# the collector has confirmed it.
day_finality() {
  local day="$1" meta verified end stamp fields
  meta="$(raw_file "$day").meta"
  if [ ! -r "$meta" ]; then
    printf 'no readable cache sidecar (%s)' "$meta"
    return 1
  fi
  fields="$(awk -F'\t' 'NR==1{print NF; exit}' <"$meta" 2>/dev/null || true)"
  if [ "$fields" = "2" ]; then
    legacy_sidecar_finality "$day" "$meta"
    return $?
  fi
  verified="$(cut -f3 <"$meta" 2>/dev/null || true)"
  case "$verified" in
    ''|*[!0-9]*)
      printf 'cache sidecar %s records no usable verification time' "$meta"
      return 1 ;;
  esac
  if ! end="$(day_end_epoch "$day")" || [ -z "$end" ]; then
    printf 'cannot compute the end of %s' "$day"
    return 1
  fi
  case "$end" in
    ''|*[!0-9]*)
      printf 'cannot compute the end of %s' "$day"
      return 1 ;;
  esac
  if [ "$verified" -lt "$end" ]; then
    stamp="$(epoch_stamp "$verified")"
    printf 'the cache was last confirmed against the server at %s, before %s ended' "$stamp" "$day"
    return 1
  fi
  return 0
}

# legacy_sidecar_finality answers day_finality for a sidecar written by a
# collector that recorded no verification time: two tab-separated fields, the
# size and the mtime the server reported at the moment of the pull.
#
# Such a day cannot be confirmed by the collector any more once the server
# has aged it out of its own retention, and the relay's cache keeps it for
# weeks longer — so without this, every day cached before the field existed
# could never be published as complete, would age out of the cache
# unpublished, and COVERAGE.md would give a reason for the gap that is not
# true. The evidence is the cache file's own ctime.
#
# ctime is the moment the file's inode last changed, and the collector's pull
# is what changes it: it gzips into a temporary file, pins that file's mtime
# with touch -d (mtime is set, ctime is not), and renames it into place — all
# three at pull time. Nothing after the pull touches the cache file (the
# "cached, skip" path rewrites the sidecar, not the .gz), so ctime is the
# time of the pull that produced exactly these bytes, and content cannot
# change without moving it. A pull at or after the end of the day therefore
# proves what a verified_at at or after the end of the day proves: the bytes
# were taken after the daemon had finished writing that day's log.
#
# What ctime does *not* prove, and what this deliberately does not claim: it
# is not a record the collector made, and any later change to the inode
# (a chmod, a rename, a restore from a backup with cp -p, which keeps mtime
# but sets ctime to the restore time) moves it forward. The sidecar is
# therefore required to describe this cache file — its recorded remote mtime
# must equal the .gz's pinned mtime — and a cache file with no sidecar at all
# (the collector died between the rename and the sidecar write) is still
# refused: there is nothing to tie the bytes to a pull.
#
# Prints nothing and returns 0 when the cache file itself shows a pull at or
# after the end of the day (and logs that it did, so the decision is in
# publish.log); prints the reason and returns 1 otherwise.
legacy_sidecar_finality() {
  local day="$1" meta="$2" cache size mtime f_mtime f_ctime end stamp
  cache="$(raw_file "$day")"
  size="$(head -n 1 <"$meta" 2>/dev/null | cut -f1 || true)"
  mtime="$(head -n 1 <"$meta" 2>/dev/null | cut -f2 || true)"
  case "$size" in
    ''|*[!0-9]*)
      printf 'cache sidecar %s records no verification time and no usable remote size' "$meta"
      return 1 ;;
  esac
  case "$mtime" in
    ''|*[!0-9]*)
      printf 'cache sidecar %s records no verification time and no usable remote mtime' "$meta"
      return 1 ;;
  esac
  if [ ! -r "$cache" ]; then
    printf 'cache sidecar %s records no verification time, and the cache file %s is not readable' "$meta" "$cache"
    return 1
  fi
  if ! f_mtime="$(file_epoch "$cache" m)"; then
    printf 'cache sidecar %s records no verification time, and the mtime of the cache file %s cannot be read' "$meta" "$cache"
    return 1
  fi
  if [ "$f_mtime" != "$mtime" ]; then
    printf 'cache sidecar %s records no verification time and does not describe this cache file (sidecar mtime %s, file mtime %s)' "$meta" "$mtime" "$f_mtime"
    return 1
  fi
  if ! f_ctime="$(file_epoch "$cache" c)"; then
    printf 'cache sidecar %s records no verification time, and the ctime of the cache file %s cannot be read' "$meta" "$cache"
    return 1
  fi
  if ! end="$(day_end_epoch "$day")" || [ -z "$end" ]; then
    printf 'cannot compute the end of %s' "$day"
    return 1
  fi
  case "$end" in
    ''|*[!0-9]*)
      printf 'cannot compute the end of %s' "$day"
      return 1 ;;
  esac
  stamp="$(epoch_stamp "$f_ctime")"
  if [ "$f_ctime" -lt "$end" ]; then
    printf 'cache sidecar %s records no verification time, and the cache file was last changed at %s, before %s ended' "$meta" "$stamp" "$day"
    return 1
  fi
  log "info" "$day: sidecar $meta was written by an older collector; the cache file was last changed at $stamp, after the day ended, so it is treated as the finished day"
  return 0
}

# Days already present in the clone, one per line, sorted.
published_days() {
  [ -d "$WORK_DIR/data/$VENDOR" ] || return 0
  ( cd "$WORK_DIR" && find "data/$VENDOR" -type f -name '*.jsonl.gz' 2>/dev/null \
      | sed 's#.*/##; s#\.jsonl\.gz$##' | sort )
}

# Completed days still in the raw cache and inside the publishing window.
# "Completed" means more than "in the past": the cached copy must also be
# known to be the whole day (day_finality), or the day is skipped for now.
cached_days() {
  [ -d "$RAW_DIR" ] || return 0
  local f day why
  for f in "$RAW_DIR"/nhp_server_xdp-*.log.gz; do
    [ -e "$f" ] || continue
    day="$(basename "$f")"
    day="${day#nhp_server_xdp-}"
    day="${day%.log.gz}"
    case "$day" in
      [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
      *) continue ;;
    esac
    # Only finished days: today's file is still being written.
    # ISO dates compare correctly as strings.
    [[ "$day" < "$TODAY" ]] || continue
    [[ "$day" < "$SINCE" ]] && continue
    # A day whose cache was never confirmed after the day ended is not
    # skipped silently: the log line says why, because a day that stays
    # unpublished ages towards the raw cache's 90-day prune and the reason
    # is the only thing that tells an operator whether to wait for the
    # collector or to look at it.
    if [ "$ALLOW_UNFINAL" -eq 0 ] && ! why="$(day_finality "$day")"; then
      log "info" "skipping $day: $why"
      continue
    fi
    printf '%s\n' "$day"
  done | sort
}

# sha256_of_stdin exists because the deploy host (AL2023) has sha256sum and a
# developer laptop may only have shasum; both produce the same digest.
sha256_of_stdin() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum | cut -d' ' -f1
  else
    shasum -a 256 | cut -d' ' -f1
  fi
}

# date_shift <day> <delta> prints <day> shifted by <delta> days (e.g. "+1",
# "-1"), in UTC. GNU date first, BSD date second, so the script's own test can
# run off the deploy host.
date_shift() {
  local day="$1" delta="$2" sign="" n
  n="$delta"
  if date -u -d "$day $delta day" +%Y-%m-%d 2>/dev/null; then
    return 0
  fi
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

uncompressed_sha() { gzip -dc "$1" | sha256_of_stdin; }

# head_file_sha prints the sha256 of the *uncompressed* published day, or
# returns 1 when the day is not in HEAD. Comparing uncompressed content means
# a different gzip implementation cannot turn an identical day into a new
# commit.
head_file_sha() {
  local day="$1" rel
  rel="$(data_rel "$day")"
  "${GIT[@]}" -C "$WORK_DIR" cat-file -e "HEAD:$rel" 2>/dev/null || return 1
  "${GIT[@]}" -C "$WORK_DIR" cat-file -e "HEAD:${rel%.jsonl.gz}.manifest.json" 2>/dev/null || return 1
  "${GIT[@]}" -C "$WORK_DIR" show "HEAD:$rel" | gzip -dc | sha256_of_stdin
}

# manifest_coverage prints the "coverage" value of a manifest on disk, or
# nothing when it cannot be read (which then never equals a staged value, so
# the day is republished rather than skipped).
manifest_coverage() {
  [ -r "$1" ] || return 0
  sed -n 's/.*"coverage": *"\([a-z]*\)".*/\1/p' "$1" | head -1
}

# head_manifest_coverage prints the "coverage" value of the manifest in HEAD.
head_manifest_coverage() {
  local day="$1" rel
  rel="$(data_rel "$day")"
  "${GIT[@]}" -C "$WORK_DIR" show "HEAD:${rel%.jsonl.gz}.manifest.json" 2>/dev/null \
    | sed -n 's/.*"coverage": *"\([a-z]*\)".*/\1/p' | head -1
}

push_with_retry() {
  local attempt
  for attempt in 1 2 3; do
    if "${GIT[@]}" -C "$WORK_DIR" push origin "$BRANCH" >>"$LOG_FILE" 2>&1; then
      return 0
    fi
    # The dataset's aggregate bot commits to main after every data push, so a
    # rejection here is the normal case, not an error.
    log "info" "push rejected (attempt $attempt); rebasing onto origin/$BRANCH"
    if ! "${GIT[@]}" -C "$WORK_DIR" pull --rebase origin "$BRANCH" >>"$LOG_FILE" 2>&1; then
      # Never leave a half-finished rebase behind. With .git/rebase-merge
      # still there, every later run keeps a detached HEAD and its commits
      # never reach $BRANCH, so publishing stays broken until somebody
      # repairs the clone by hand. The conflict is still a failure: the day is
      # not published, and the next run re-exports it from the raw cache.
      "${GIT[@]}" -C "$WORK_DIR" rebase --abort >>"$LOG_FILE" 2>&1 || true
      fail "rebase onto origin/$BRANCH failed"
    fi
  done
  fail "push to $REMOTE failed three times"
}

# publish_day sanitizes one day into the staging directory and, unless this is
# a --stage-only run, commits it to the clone. It never pushes; the caller
# decides when. It returns 1 (after recording the refusal) when the exporter
# refuses that day: the day is not published and the caller carries on with
# the next one. Anything else that goes wrong aborts the whole run.
publish_day() {
  local day="$1" input="$2"
  local stage="$STAGE_DIR/$day"
  rm -rf "$stage"
  mkdir -p "$stage"
  chmod 0700 "$stage"

  local removals args out unfinal_why
  removals="$(removals_file)"
  # Checked again per day, not only once per run: the list is re-read for
  # every day, and a list that became unreadable between two days must not
  # let the second day out without -removals.
  require_removals_usable
  # Read the HEAD state before the export, so the same value decides both
  # the -incomplete flag below and the skip comparison after it.
  local head_sha="" head_cov=""
  if head_sha="$(head_file_sha "$day")"; then
    head_cov="$(head_manifest_coverage "$day" || true)"
  fi
  args=(-in "$input" -day "$day" -out "$stage" -own "$DENY_FILE"
        -id "$COMPONENT" -component "$COMPONENT" -vendor "$VENDOR" -since "$SINCE")
  # A raw-cache day that reached this point without being known to be the
  # whole day is either an --allow-unfinal run or a --stage-only review
  # (which publishes nothing); in both cases the exporter is told, so the
  # manifest says partial rather than complete. The exporter cannot see a
  # missing tail on its own: a log that stops mid-day looks like a quiet
  # last hour.
  #
  # A re-export from the already-published file (the raw cache aged out)
  # cannot be judged by day_finality either, and its records cannot show a
  # missing tail: re-deriving coverage from the text would promote an
  # --allow-unfinal partial day to complete with identical bytes. It
  # inherits HEAD's label instead: only a confirmed-final raw cache may
  # upgrade a day to complete.
  if [ "$input" = "$(raw_file "$day")" ]; then
    if ! unfinal_why="$(day_finality "$day")"; then
      args+=(-incomplete)
      log "warn" "$day is not known to be the finished day ($unfinal_why); exporting it as partial coverage"
    fi
  elif [ "$head_cov" != "complete" ]; then
    args+=(-incomplete)
    log "warn" "$day re-exported from the published file with HEAD coverage '${head_cov:-unknown}'; keeping partial coverage"
  fi
  if [ -e "$removals" ] || [ -L "$removals" ]; then
    args+=(-removals "$removals")
  fi

  if ! out="$("$REPORT_BIN" export "${args[@]}" 2>>"$LOG_FILE")"; then
    refuse_day "$day" "export of $day refused (nothing staged, nothing committed); see $LOG_FILE"
    return 1
  fi
  log "info" "staged $day: $out"

  if [ "$STAGE_ONLY" -eq 1 ]; then
    # No sanitized line is printed: each one carries a full third-party
    # source address, and this output goes into a CI transcript. The
    # manifest and the export's own counts are what a reviewer needs here;
    # the lines are reviewed on the host, where the staged day is left.
    printf '%s\n' "$day" >"$STAGED_MARKER"
    chmod 0600 "$STAGED_MARKER"
    echo "--- $day export: $out"
    echo "--- $day manifest ---"
    cat "$stage/$day.manifest.json"
    echo "--- staged in $stage (kept for review; no lines printed) ---"
    echo "review on the host: gzip -dc $stage/$day.jsonl.gz | head -50   # one JSON object per line"
    return 0
  fi

  local staged="$stage/$day.jsonl.gz" sha staged_cov
  sha="$(uncompressed_sha "$staged")"
  staged_cov="$(manifest_coverage "$stage/$day.manifest.json")"
  # Invariant guard: a re-export from the published file must never promote
  # a non-complete day to complete. The -incomplete branch above should make
  # this unreachable; refusing here keeps a future broken argument path from
  # silently committing the mislabel.
  if [ "$input" != "$(raw_file "$day")" ] && [ "$head_cov" != "complete" ] && [ "$staged_cov" = "complete" ]; then
    refuse_day "$day" "re-export of $day from the published file would promote coverage '${head_cov:-unknown}' to complete; only a confirmed raw cache may upgrade a day"
    return 1
  fi
  # Identical bytes are not enough to skip: the coverage label has to match
  # too. A day published as partial by --allow-unfinal and confirmed
  # afterwards holds exactly the bytes the cache already had, so without
  # this the label could never be upgraded by a re-export — the mislabel
  # would be as permanent as the one this gate exists to prevent.
  if [ "$head_sha" = "$sha" ] && [ "$head_cov" = "$staged_cov" ]; then
    log "info" "$day is already published with identical content; skipping"
    return 0
  fi

  local rel dest dir
  rel="$(data_rel "$day")"
  dest="$WORK_DIR/$rel"
  dir="$(dirname "$dest")"
  mkdir -p "$dir"
  cp "$staged" "$dest"
  cp "$stage/$day.manifest.json" "$dir/$day.manifest.json"
  local add=("$rel" "data/$VENDOR/${day:0:4}/${day:5:2}/$day.manifest.json")
  # Manifest signing is supported by the exporter (-sign-key) and by
  # nhp-dataset, but it is not configured: no signing key is generated or
  # installed, so no .sig is ever staged and every manifest is published
  # unsigned (`"signature": null`). Do not pass -sign-key here until a key is
  # registered in nhp-dataset's vendors/opennhp/signing-key.pub.
  if [ -f "$stage/$day.sig" ]; then
    cp "$stage/$day.sig" "$dir/$day.sig"
    add+=("data/$VENDOR/${day:0:4}/${day:5:2}/$day.sig")
  fi

  # The last gate, on the bytes that are actually about to be committed.
  local check=(export -check -in "$dest" -day "$day" -own "$DENY_FILE" -id "$COMPONENT")
  # The last gate sees the list exactly when the sanitizer did: an unreadable
  # list has already stopped the run above, and a list that is readable now is
  # passed here too.
  require_removals_usable
  if [ -e "$removals" ] || [ -L "$removals" ]; then
    check+=(-removals "$removals")
  fi
  if ! "$REPORT_BIN" "${check[@]}" >>"$LOG_FILE" 2>&1; then
    "${GIT[@]}" -C "$WORK_DIR" checkout -- . >>"$LOG_FILE" 2>&1 || true
    # A copy of a day that is not in HEAD is untracked, so checkout does not
    # remove it; leaving a file that failed validation inside the clone is
    # asking for it to be committed by something that adds more than one path.
    # A file that *is* in HEAD was restored by checkout and must stay.
    local f
    for f in "$dest" "$dir/$day.manifest.json" "$dir/$day.sig"; do
      [ -e "$f" ] || continue
      if ! "${GIT[@]}" -C "$WORK_DIR" ls-files --error-unmatch -- "${f#"$WORK_DIR"/}" >/dev/null 2>&1; then
        rm -f "$f"
      fi
    done
    refuse_day "$day" "post-copy validation of $day failed; nothing committed"
    return 1
  fi

  if ! "${GIT[@]}" -C "$WORK_DIR" add -- "${add[@]}" >>"$LOG_FILE" 2>&1; then
    fail "git add failed for $day"
  fi
  if ! "${GIT[@]}" -C "$WORK_DIR" commit -m "data($VENDOR): $COMPONENT XDP log $day" >>"$LOG_FILE" 2>&1; then
    fail "git commit failed for $day"
  fi
  log "info" "committed $day"
  COMMITTED=1
}

# maybe_push pushes at the granularity the mode asks for: every day for the
# daily and single re-export modes, once per month for the bulk ones, so a
# backfill does not race the dataset's aggregate bot once per day.
maybe_push() {
  local day="$1"
  [ "${COMMITTED:-0}" -eq 1 ] || return 0
  case "$MODE" in
    backfill|re-export-all)
      if [ "${day:0:7}" = "${PUSHED_MONTH:-}" ]; then
        return 0
      fi
      push_with_retry
      PUSHED_MONTH="${day:0:7}"
      ;;
    *)
      push_with_retry
      ;;
  esac
  COMMITTED=0
}

# write_coverage regenerates data/<vendor>/COVERAGE.md: the days published and
# the days between the first one and yesterday that are not. The manifest
# schema is closed, so a missing-day list cannot live there.
#
# Every missing day carries the reason, as far as this relay can tell it, and
# the reasons are not interchangeable: a day whose raw log is gone can never
# be published, while a day that is still cached and only unconfirmed is
# published by a later run (or by --allow-unfinal, labelled partial). This
# file is public, so the reasons name no path and quote no sidecar text —
# publish.log on the relay has those.
write_coverage() {
  local out="$WORK_DIR/data/$VENDOR/COVERAGE.md"
  local days first last day why
  days="$(published_days)"
  first="$(printf '%s\n' "$days" | head -1)"
  [ -n "$first" ] || return 0
  last="$(date_shift "$TODAY" -1)"
  {
    echo "# $VENDOR coverage"
    echo
    echo "Generated by xdpstats-publish.sh. A day listed under \"Missing days\""
    echo "has no published file. Each one says why, as far as the relay can"
    echo "tell:"
    echo
    echo "- **not in the relay's raw cache** — the raw log aged out of the"
    echo "  relay's 90-day cache before publishing was enabled, or the"
    echo "  collector never pulled it. Nothing can be published for it now."
    echo "- **cached, not confirmed as the whole day** — the relay still has"
    echo "  the day's raw log, but nothing confirms that the cached copy is"
    echo "  the whole day and not a copy taken before the day ended. A later"
    echo "  run publishes it once the collector confirms it;"
    echo "  \`xdpstats-publish.sh --allow-unfinal\` publishes it at once,"
    echo "  labelled partial."
    echo "- **cached and confirmed, not published** — the relay has the whole"
    echo "  day, but a run refused it or failed before publishing it (see"
    echo "  the publisher's log on the relay). A later run publishes it."
    echo
    echo "## Published days"
    echo
    printf '%s\n' "$days" | sed 's/^/- /'
    echo
    echo "## Missing days ($first .. $last)"
    echo
    day="$first"
    while [[ ! "$day" > "$last" ]]; do
      if ! printf '%s\n' "$days" | grep -qx "$day"; then
        why="not in the relay's raw cache"
        if [ -r "$(raw_file "$day")" ]; then
          if day_finality "$day" >/dev/null 2>&1; then
            why="cached and confirmed, not published"
          else
            why="cached, not confirmed as the whole day"
          fi
        fi
        echo "- $day — $why"
      fi
      next="$(date_shift "$day" +1)"
      # A date helper that stops advancing would spin here forever.
      [[ "$next" > "$day" ]] || break
      day="$next"
    done
  } >"$out.tmp"
  if [ -f "$out" ] && cmp -s "$out.tmp" "$out"; then
    rm -f "$out.tmp"
    return 0
  fi
  mv "$out.tmp" "$out"
  "${GIT[@]}" -C "$WORK_DIR" add -- "data/$VENDOR/COVERAGE.md" >>"$LOG_FILE" 2>&1 || true
  "${GIT[@]}" -C "$WORK_DIR" commit -m "data($VENDOR): update coverage" >>"$LOG_FILE" 2>&1 || true
  COMMITTED=1
}

# ---- main -------------------------------------------------------------------
COMMITTED=0
PUSHED_MONTH=""

sync_clone
# After the clone exists: an in-repo removals.txt is only visible then.
check_removals
# Before the first day is exported, so a run that cannot honour its removal
# requests commits nothing at all. publish_day checks again for every day.
require_removals_usable

case "$MODE" in
  daily|backfill) DAYS="$(cached_days)" ;;
  re-export)      DAYS="$REEXPORT_DAY" ;;
  re-export-all)  DAYS="$(published_days)" ;;
esac

if [ -z "$DAYS" ]; then
  log "info" "no days to publish (mode=$MODE)"
  rm -f "$FAILED_MARKER"
  exit 0
fi

# A stage-only run is a review of one day: the most recent finished one,
# unless a specific day was named with --re-export.
if [ "$STAGE_ONLY" -eq 1 ]; then
  DAYS="$(printf '%s\n' "$DAYS" | tail -1)"
fi

while IFS= read -r day; do
  [ -n "$day" ] || continue
  input=""
  if [ "$MODE" = "re-export" ] || [ "$MODE" = "re-export-all" ]; then
    if [ -r "$(raw_file "$day")" ]; then
      input="$(raw_file "$day")"
      # Re-exporting from the raw cache makes the same claim a daily run
      # makes — that this file is the whole day — so it passes the same
      # gate. (The fallback below makes no such claim: it re-sanitizes what
      # is already published, inheriting HEAD's coverage label and never
      # upgrading a partial day to complete.)
      if [ "$ALLOW_UNFINAL" -eq 0 ] && ! unfinal_why="$(day_finality "$day")"; then
        refuse_day "$day" "raw cache for $day is not known to be the finished day ($unfinal_why); refusing to re-export it from the cache (run the collector, or pass --allow-unfinal to publish it as partial)"
        continue
      fi
    else
      # The raw cache has aged out: redo the day from the published,
      # already-sanitized file. The sanitizer is idempotent, so this applies
      # the current deny and removal lists to it.
      input="$WORK_DIR/$(data_rel "$day")"
      if [ ! -r "$input" ]; then
        # Per day as well: one day whose raw log aged out before it was ever
        # published must not stop every later day from being redone.
        refuse_day "$day" "no raw cache and no published file for $day"
        continue
      fi
    fi
  else
    input="$(raw_file "$day")"
  fi
  # A refused day does not stop the run: the days after it are still valid and
  # still ageing towards the raw cache's 90-day prune.
  if ! publish_day "$day" "$input"; then
    continue
  fi
  maybe_push "$day"
done <<<"$DAYS"

if [ "$STAGE_ONLY" -eq 0 ]; then
  write_coverage
  if [ "${COMMITTED:-0}" -eq 1 ]; then
    push_with_retry
  fi
fi

# A stage-only run leaves its day (and the staged-day marker) in place for
# the human review and for the enable gate; every other mode wipes the
# staging directory, which also retires the marker.
if [ "$STAGE_ONLY" -eq 0 ]; then
  rm -rf "${STAGE_DIR:?}"/* 2>/dev/null || true
fi

# Every valid day has been published by now; a refusal is reported per day, in
# the marker and in the exit status, without having blocked the days after it.
if [ -n "$REFUSED_DAYS" ]; then
  refused_msg="refused day(s): ${REFUSED_DAYS% }; nothing was published for them; see $LOG_FILE"
  write_failed_marker "$refused_msg"
  log "error" "$refused_msg"
  echo "xdpstats-publish: $refused_msg" >&2
  exit 1
fi

rm -f "$FAILED_MARKER"
log "info" "complete: mode=$MODE days=$(printf '%s' "$DAYS" | tr '\n' ' ')"
