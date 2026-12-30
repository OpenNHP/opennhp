#!/bin/bash
# xdpstats-collect.sh
#
# Pulls nhp_server_xdp-/nhp_ac_xdp-YYYY-MM-DD.log files from nhp-server and nhp-ac via SSH and
# rebuilds the stats.opennhp.org static site. Driven by a systemd timer on
# the relay host (deploy/scripts/xdpstats.timer, OnCalendar=*-*-* 00:20:00
# UTC, Persistent=true). Run by hand with no arguments to trigger a single
# pass; debug flags `-n` (no download) and `-v` (verbose) are accepted.
#
# `-f` / `--force` (or the environment variable XDPSTATS_SITE_FORCE=1) asks
# for a full rebuild of the site: every cached day is re-analyzed and every
# page and the index are written again, even when the inputs have not
# changed. That matters because `xdplog-report site` only rewrites the
# index when an input moved — so a deploy that changes what the site says
# (the published figures, the hero, the markup) would otherwise leave the
# previous build published until some log happens to change. The deploy uses
# it for exactly that reason; the daily timer run does not need it.
#
# Sources are described in /home/ec2-user/xdpstats/sources.conf, one per
# line, in the form:
#
#   <name> <ssh_user> <host> <log_dir>
#
# Two lines ship: "server" (nhp_server_xdp-*) and "ac" (nhp_ac_xdp-*). The
# log file prefix is nhp_<name>_xdp, derived from the source name.
#
# The collector:
#   1. Reads sources.conf and resolves each (source) -> remote host + user.
#   2. For every source, calls `list` on the remote forced-command script
#      and parses (date|size|mtime) tuples.
#   3. For every (source, date) the local cache is missing, smaller than
#      the remote, OR has today's UTC date, runs `get <date>`, validates
#      the last line, gzips, and writes the cache atomically. Every day the
#      remote still lists has its sidecar (.log.gz.meta) stamped with the
#      time at which the cache was last confirmed to equal the remote file —
#      after a pull (stamped with the time the pull's `list` call started, so
#      the stamp can never be later than the bytes), and also after a past day
#      is found unchanged — because
#      xdpstats-publish.sh publishes a day only once that stamp is at or
#      after the end of the day (see write_meta).
#   4. Runs `xdplog-report site` to rebuild the static site from the cache,
#      passing -geo-mmdb when the GeoLite2 database is present on the relay
#      (installed on the relay by the deploy-xdpstats job from S3, or unpacked
#      by hand to the same path) and -history when the history snapshot is
#      present beside the state.
#      With -f (or XDPSTATS_SITE_FORCE=1) it also passes -force, which
#      re-analyzes every cached day and rewrites every page.
#   5. Prunes raw cache files older than 90 days.
#
# Concurrency: protected by a non-blocking flock at $RAW_DIR/.lock. A second
# invocation (timer + manual run racing) exits 0 without doing work.
#
# Errors: never deletes an existing cache file on failure; the systemd unit
# is marked failed and on the next tick we retry. Re-runs are idempotent:
# identical (size, mtime) days are skipped by xdplog-report site.

set -euo pipefail

# ---- paths -----------------------------------------------------------------
# Three roots, deliberately in three places:
#
#   RAW_DIR  — the unmasked log cache (full source IPs). 0700, under $HOME,
#              and NOT reachable from the web root. This is the only copy of
#              unmasked data on the relay, so it is the thing the web root's
#              permissions must never expose.
#   WEB_DIR  — the published site. Lives under /var/www, not $HOME: on
#              AL2023 /home/ec2-user is mode 0700 and nginx workers run as
#              nginx, so a root under $HOME returns 403 to every request.
#   STATE    — the incremental-build state, kept beside the per-day fact
#              files that hang off it (facts/<source>/<day>.facts: the hashed
#              source and region sets the all-time attacker and region
#              totals are unioned from). Kept out of WEB_DIR on purpose:
#              state.json records the absolute path of every raw cache file,
#              which is host layout an anonymous visitor has no business
#              reading, and the fact files are derived from unmasked source
#              addresses.
XDPSTATS_DIR="/home/ec2-user/xdpstats"
RAW_DIR="$XDPSTATS_DIR/raw"
WEB_DIR="/var/www/stats"
STATE_FILE="$XDPSTATS_DIR/state.json"
SOURCES_CONF="$XDPSTATS_DIR/sources.conf"
# The history snapshot: the site's own numbers for the days the collector's
# cache no longer reaches, and the fallback the site publishes those days
# from. A day the cache still has is analyzed from the log like any other
# day, so the snapshot only carries what is left. It is installed by
# deploy-xdpstats from deploy/config-templates/xdpstats/history.json and stays
# private, beside the state rather than under the web root.
HISTORY_FILE="$XDPSTATS_DIR/history.json"
LOG_FILE="$XDPSTATS_DIR/collect.log"
LOCK_FILE="$RAW_DIR/.lock"
RETENTION_DAYS=90
SITE_BIN="/usr/local/bin/xdplog-report"
SITE_ARGS=("-top" "20" "-state" "$STATE_FILE")

# Identity used for every pull. It is a dedicated ed25519 key whose matching
# public key sits on the server behind the nhp-xdplog-export.sh forced
# command; it is NOT the deploy key, and it grants nothing else.
SSH_IDENTITY="/home/ec2-user/.ssh/stats_collector_key"
KNOWN_HOSTS="/home/ec2-user/.ssh/known_hosts"
SSH_OPTS=(
  -i "$SSH_IDENTITY"
  # Without IdentitiesOnly, ssh offers every identity in the agent and every
  # default key file first; the server would then see a rejected public-key
  # attempt before the collector's key, and with MaxAuthTries set low a
  # future extra key file in $HOME would lock the collector out.
  -o IdentitiesOnly=yes
  # No prompting: this runs from a timer. Trust comes from the pre-seeded
  # ssh_host_keys blob installed by deploy-xdpstats, never from TOFU, and a
  # changed server host key must be a visible failure, not a silent accept.
  -o StrictHostKeyChecking=yes
  -o UserKnownHostsFile="$KNOWN_HOSTS"
  -o BatchMode=yes
  -o ConnectTimeout=15
)
TODAY="$(date -u +%Y-%m-%d)"

# ---- flags ------------------------------------------------------------------
DEBUG_LIST_ONLY=0
VERBOSE=0
FORCE=0
for arg in "$@"; do
  case "$arg" in
    -n) DEBUG_LIST_ONLY=1 ;;
    -v) VERBOSE=1 ;;
    -f|--force) FORCE=1 ;;
    -h|--help)
      # The whole header, up to the last comment line before `set -euo
      # pipefail` — the line count moves whenever the header does.
      sed -n '2,/^set -euo pipefail$/{/^set -euo pipefail$/d;s/^# \{0,1\}//;p;}' "$0"
      exit 0
      ;;
    *) echo "xdpstats-collect: unknown argument: $arg" >&2; exit 64 ;;
  esac
done

# The environment variable is the systemd manager's way in: a unit started
# after `systemctl set-environment XDPSTATS_SITE_FORCE=1` inherits it, so the
# deploy can ask for a full rebuild without changing the unit's ExecStart
# and without running the collector outside the unit's sandbox.
if [ "${XDPSTATS_SITE_FORCE:-0}" = "1" ]; then
  FORCE=1
fi

log() {
  printf '%s [%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${1:-info}" "${2:-}" >>"$LOG_FILE"
}
vlog() { [ "$VERBOSE" -eq 1 ] && log "debug" "$*"; log "info" "$*"; }

# write_meta writes one day's sidecar, atomically, as three tab-separated
# fields:
#
#   <remote size> <remote mtime> <verified_at>
#
# The first two are what the server reported for the day; verified_at is the
# UTC epoch second at which this cache entry was last *confirmed* to equal the
# remote file — either by pulling it (write_meta after the rename) or by
# seeing the remote's (size, mtime) still match it on a later run (the
# "cached, skip" path).
#
# A pull's stamp is taken BEFORE the source's `list` call, not when the pull
# finishes: it answers "what is the earliest moment these bytes could have
# been read", so a transfer that starts at 23:59:3x and completes at 00:00:0x
# is stamped with the day it started in and is not mistaken for a copy taken
# after the day ended. The "cached, skip" path stamps the moment of the
# confirmation, which only ever happens for a day that is already in the
# past.
#
# verified_at is what lets xdpstats-publish.sh tell a finished day from a
# truncated one. The .gz's own mtime cannot: it is deliberately pinned to the
# remote log's mtime, which is the moment the daemon last *wrote* to that
# day's log and therefore always falls inside the day. A copy pulled at 23:20
# is missing the day's last 40 minutes, and nothing about the file itself
# says so — only the time of the pull that produced (or re-confirmed) it
# does. The publisher publishes a day only once its sidecar carries a
# verified_at at or after the end of that day.
#
# The sidecar's mtime is pinned to the remote mtime, as before, so it ages
# with its cache file under the retention find.
write_meta() {
  local meta="$1" size="$2" mtime="$3" verified="$4"
  local tmp="${meta}.tmp.$$"
  if ! printf '%s\t%s\t%s\n' "$size" "$mtime" "$verified" >"$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  if ! chmod 0640 "$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  # Match the .gz's mtime so the sidecar and its cache file age together
  # under find -mtime (otherwise the meta gets pruned first and we end up
  # re-pulling for no reason).
  if ! touch -d "@$mtime" "$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  mv "$tmp" "$meta"
}

mkdir -p "$RAW_DIR" "$WEB_DIR"
chmod 0700 "$RAW_DIR"
touch "$LOG_FILE"

# flock returns the fd on the lock path; if another run holds it, exit cleanly.
# Check for the binary first: without this, a missing flock is reported by
# the shell as "command not found", `! flock` turns that into "lock is held",
# and the run exits 0 having done nothing at all — a timer that looks green
# and never collects.
if ! command -v flock >/dev/null 2>&1; then
  log "error" "flock(1) not found (util-linux); refusing to run unlocked"
  exit 1
fi
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
  log "info" "another collect run is in progress; exiting"
  exit 0
fi

if [ ! -r "$SOURCES_CONF" ]; then
  log "error" "sources.conf not readable: $SOURCES_CONF"
  exit 1
fi

# Both files are installed by deploy-xdpstats on the same host as this
# script. Fail loudly rather than falling back: a missing identity means
# every pull is refused, and a missing known_hosts under
# StrictHostKeyChecking=yes means the same with a much more confusing error.
if [ ! -r "$SSH_IDENTITY" ]; then
  log "error" "collector SSH key missing or unreadable: $SSH_IDENTITY"
  exit 1
fi
if [ ! -r "$KNOWN_HOSTS" ]; then
  log "error" "known_hosts missing or unreadable: $KNOWN_HOSTS"
  log "error" "refusing to trust the server host key on first use"
  exit 1
fi

# ---- main loop: one source at a time ---------------------------------------
any_pulled=0
any_failed=0
while read -r name user host log_dir || [ -n "$name" ]; do
  # `|| [ -n "$name" ]` so a final line without a trailing newline still
  # parses: read returns non-zero on EOF-without-newline, and a hand-edited
  # sources.conf can easily be saved that way. Without this guard the
  # loop silently drops its last entry on every deploy.
  case "$name" in ''|\#*) continue ;; esac
  if [ -z "$user" ] || [ -z "$host" ] || [ -z "$log_dir" ]; then
    log "error" "bad sources.conf entry for '$name' (want: name user host log_dir)"
    any_failed=1
    continue
  fi

  case "$name" in
    server|ac) ;;
    *)
      log "error" "unknown source '$name' (want server or ac)"
      any_failed=1
      continue
      ;;
  esac
  prefix="nhp_${name}_xdp"

  src_raw="$RAW_DIR/$name"
  mkdir -p "$src_raw"
  chmod 0700 "$src_raw"

  # list: TSV lines "date<TAB>size<TAB>mtime".
  # The forced command on the server is the only thing the key can run;
  # shell, scp, sftp, agent forwarding are all blocked at authorized_keys.
  #
  # </dev/null is load-bearing, not decoration. This loop reads its source
  # list from a here-string on stdin, and ssh inherits that fd and drains it
  # before running the remote command: without the redirect the FIRST day is
  # pulled and every later line of `list` is silently swallowed, so a
  # 14-day retention window yields exactly one day's page and no error
  # anywhere. The outer `while read ... done <"$SOURCES_CONF"` has the same
  # hazard, which is why the redirect appears on both.
  # The verification time every pull in this source's loop is recorded with.
  # It is taken BEFORE `list` — i.e. before any byte of this source's files
  # could have been captured — and never after the transfer: a stamp taken
  # when a pull *finishes* can fall on the next day although the bytes were
  # read before the day ended (a pull of today's log that starts at 23:59:3x
  # and is written at 00:00:0x), and the publisher would then accept a
  # truncated day as complete. An early stamp can only ever be more
  # conservative than the truth: it understates how fresh the cache is, so a
  # day is republished a tick later, never mislabelled.
  source_verified_at="$(date -u +%s)"

  list_out=$(ssh "${SSH_OPTS[@]}" "$user@$host" list </dev/null 2>>"$LOG_FILE") || {
    log "error" "$name: ssh list failed (see $LOG_FILE)"
    any_failed=1
    continue
  }
  vlog "$name: list returned $(echo "$list_out" | wc -l) day(s)"

  if [ "$DEBUG_LIST_ONLY" -eq 1 ]; then
    echo "=== $name ($user@$host) ==="
    echo "$list_out"
    continue
  fi

  while IFS=$'\t' read -r date size mtime; do
    case "$date" in ''|[!0-9]*) continue ;; esac
    cache="$src_raw/${prefix}-${date}.log.gz"
    # Sidecar recording the (size, mtime) the server reported for this day,
    # and when this cache entry was last confirmed to equal the remote file.
    # See write_meta.
    meta="$cache.meta"
    need_pull=0
    if [ ! -f "$cache" ] || [ ! -f "$meta" ]; then
      need_pull=1
      reason="missing"
    elif [ "$date" = "$TODAY" ]; then
      # today's log is still being written: always re-pull so partial rows
      # disappear on the next timer tick.
      need_pull=1
      reason="today"
    else
      # Compare against what the server reported when we last pulled, NOT
      # against the size of the local .gz: the remote figure is the
      # uncompressed log and the local one is gzip, so "remote > local" is
      # true for essentially every real log and would re-pull the whole
      # 14-day retention window every night, forever.
      cached_size=$(cut -f1 <"$meta" 2>/dev/null || echo "")
      cached_mtime=$(cut -f2 <"$meta" 2>/dev/null || echo "")
      if [ "$cached_size" != "$size" ] || [ "$cached_mtime" != "$mtime" ]; then
        need_pull=1
        reason="remote ${size}/${mtime} vs cached ${cached_size:-?}/${cached_mtime:-?}"
      fi
    fi

    if [ "$need_pull" -eq 0 ]; then
      # The remote still reports exactly what we cached, and this is not
      # today: the daemon rotates its log daily, so a past day's file cannot
      # grow any more, and the cache is therefore the finished day. Record
      # that confirmation — without it the publisher has no way to tell a
      # copy pulled at 23:20 (missing the day's last 40 minutes) from one
      # confirmed after the day ended, because the cache file's mtime is
      # pinned to the remote log's last write, which is always inside the
      # day. A sidecar that cannot be written is a failure: the day would
      # silently stay unpublishable.
      verified_at="$(date -u +%s)"
      if ! write_meta "$meta" "$cached_size" "$cached_mtime" "$verified_at"; then
        log "error" "$name/$date: could not record the verification time in $meta"
        any_failed=1
        continue
      fi
      vlog "$name/$date: cached, skip (confirmed equal to remote at $verified_at)"
      continue
    fi

    vlog "$name/$date: pulling ($reason, ${size} bytes)"
    tmp=$(mktemp -p "$src_raw" "tmp-${prefix}-${date}-XXXXXX.log")
    if ! ssh "${SSH_OPTS[@]}" "$user@$host" "get $date" </dev/null >"$tmp" 2>>"$LOG_FILE"; then
      log "error" "$name/$date: ssh get failed"
      rm -f "$tmp"
      any_failed=1
      continue
    fi
    if [ "$date" = "$TODAY" ]; then
      log "info" "$name/$date: today transfer: $(wc -c <"$tmp") bytes"
    fi
    # Reject empty files and files that do not end in a newline (which would
    # indicate the writer was mid-line when we cut the connection).
    if [ ! -s "$tmp" ]; then
      log "error" "$name/$date: empty get, dropping"
      rm -f "$tmp"
      any_failed=1
      continue
    fi
    last_byte=$(tail -c1 "$tmp" | od -An -c | tr -d ' ')
    if [ "$last_byte" != "\n" ]; then
      # The writer truncates on the next line; dropping the trailing partial
      # line keeps the analyzer honest. Truncate the file at the last
      # newline so the gzip'd cache is still useful.
      vlog "$name/$date: trailing partial line; trimming"
      head -n -1 "$tmp" >"${tmp}.trim" && mv "${tmp}.trim" "$tmp"
      if [ ! -s "$tmp" ]; then
        log "error" "$name/$date: only partial content, dropping"
        rm -f "$tmp"
        any_failed=1
        continue
      fi
    fi
    # Atomic gzip replace: write to <file>.tmp and rename. Use gzip -n so the
    # output is deterministic across rebuilds (no mtime embedded in the gzip
    # header). gzip itself does NOT preserve the source file's mtime on the
    # .gz file system entry: it sets the .gz's mtime to "now". If we let
    # that stand, find -mtime (the retention check below) measures from the
    # pull time, not the log date — and a -force re-pull pushes every
    # affected day's clock forward by however long the deploy took. Pin
    # the .gz's mtime to the source log's mtime (epoch seconds, reported
    # by `list`) so retention always counts from the day the log actually
    # ends.
    gztmp="${cache}.tmp.$$"
    if ! gzip -n -c "$tmp" >"$gztmp"; then
      log "error" "$name/$date: gzip failed"
      rm -f "$tmp" "$gztmp"
      any_failed=1
      continue
    fi
    chmod 0640 "$gztmp"
    if ! touch -d "@$mtime" "$gztmp"; then
      log "error" "$name/$date: touch -d @${mtime} on gzipped cache failed"
      rm -f "$tmp" "$gztmp"
      any_failed=1
      continue
    fi
    mv "$gztmp" "$cache"
    # Record what the server reported for this day, and when we pulled it,
    # BEFORE considering the pull complete. If the process dies between the
    # rename and here, the next run sees a cache with no sidecar and
    # re-pulls, which is right.
    #
    # The verification time is $source_verified_at, captured before this
    # source's `list` call and therefore before this `get` started — NOT
    # $(date -u +%s) here. The stamp answers "when is the earliest moment
    # these bytes could have been read from the server", and a pull that
    # begins at 23:59:3x and finishes at 00:00:0x must not be stamped with
    # the next day: those bytes may be missing the day's last seconds, and a
    # stamp at or after the end of the day is exactly what the publisher
    # reads as "the cache is the finished day".
    if ! write_meta "$meta" "$size" "$mtime" "$source_verified_at"; then
      log "error" "$name/$date: could not write the cache meta $meta"
      rm -f "$tmp"
      any_failed=1
      continue
    fi
    rm -f "$tmp"
    any_pulled=1
  done <<<"$list_out"
done <"$SOURCES_CONF"

if [ "$DEBUG_LIST_ONLY" -eq 1 ]; then
  exit 0
fi

# ---- rebuild site -----------------------------------------------------------
# GeoLite2-City, if it has been unpacked on the relay, is what turns a source
# address into a region. It is optional on purpose: the database is licensed
# from MaxMind, so it is not shipped in the repo or the build artifacts;
# deploy-xdpstats installs it from a private S3 bucket, and unpacking it by
# hand to the same path still works. A host without one still builds a
# correct site — it just publishes no region counts.
# XDPSTATS_GEO_MMDB pins the path; otherwise the newest
# readable database under /home/ec2-user/GeoLite2-City_*/ is used, so
# unpacking a newer build into its own dated directory keeps working instead
# of silently falling back to "no GeoIP".
GEO_MMDB="${XDPSTATS_GEO_MMDB:-}"
if [ -z "$GEO_MMDB" ]; then
  shopt -s nullglob
  cands=(/home/ec2-user/GeoLite2-City_*/GeoLite2-City.mmdb)
  shopt -u nullglob
  # The glob expands in lexicographic order, which for the dated directories
  # MaxMind ships is build order: the last readable candidate is the newest.
  for c in ${cands[@]+"${cands[@]}"}; do
    if [ -r "$c" ]; then
      GEO_MMDB="$c"
    fi
  done
fi
if [ -n "$GEO_MMDB" ] && [ -r "$GEO_MMDB" ]; then
  SITE_ARGS+=("-geo-mmdb" "$GEO_MMDB")
  log "info" "GeoIP enabled from $GEO_MMDB"
else
  log "error" "no readable GeoLite2-City database under /home/ec2-user/GeoLite2-City_*/ (or XDPSTATS_GEO_MMDB); region table and region totals stay empty"
fi

# The history snapshot carries the days the collector's cache no longer
# reaches, and the baseline the site's counters start from. It is passed only
# when it is readable: a snapshot that cannot be read is a configuration
# error the site refuses to run with, and the alternative — running without it
# — would shrink the published all-time totals to whatever the cache still
# holds. So a missing snapshot is logged loudly here instead of silently
# shrinking the numbers.
if [ -r "$HISTORY_FILE" ]; then
  SITE_ARGS+=("-history" "$HISTORY_FILE")
  log "info" "history snapshot in use: $HISTORY_FILE"
else
  log "info" "no history snapshot at $HISTORY_FILE; the site counts from its own data only"
fi

if [ -x "$SITE_BIN" ]; then
  # A forced rebuild re-analyzes every cached day and rewrites every page and
  # the index, even when the inputs have not changed. The site skips the
  # unchanged days on its own, and it only rewrites the index when some input
  # moved — so a deploy that changes what the site publishes (the figures, the
  # hero, the markup) would leave the previous build published until a log
  # happened to change. The deploy asks for the forced rebuild; the daily
  # timer run does not, because there the incremental path is the point.
  if [ "$FORCE" -eq 1 ]; then
    SITE_ARGS+=("-force")
    log "info" "forcing a full site rebuild (-force)"
  fi
  log "info" "running xdplog-report site"
  if ! "$SITE_BIN" site -logs "$RAW_DIR" -out "$WEB_DIR" "${SITE_ARGS[@]}" >>"$LOG_FILE" 2>&1; then
    # A failed site run is not always a no-op: it publishes the index and the
    # state first and reports afterwards when the only thing that went wrong is
    # a page it could not write or a pre-floor page it could not delete, so the
    # log is the place that says which of the two happened.
    log "error" "xdplog-report site failed; see $LOG_FILE for what was published"
    exit 1
  fi
else
  log "error" "xdplog-report binary missing at $SITE_BIN; skipping site render"
  exit 1
fi

# ---- prune old raw cache ----------------------------------------------------
# Keep at most RETENTION_DAYS days of compressed logs; we use mtime because
# the pull path pins each .gz's mtime to the source log's mtime (see the
# note above the gzip step). That makes the retention clock count from the
# log date, not the pull time, and keeps -force rebuilds from pushing
# every affected day forward. -mindepth 1 keeps the .lock and any future
# siblings. Sidecars go with their log and are not counted: a day is one
# file, and the reported number is days, not deletions.
find "$RAW_DIR" -mindepth 1 -maxdepth 2 -type f -name '*.log.gz.meta' \
  -mtime "+${RETENTION_DAYS}" -delete >/dev/null
pruned=$(find "$RAW_DIR" -mindepth 1 -maxdepth 2 -type f -name '*.log.gz' \
  -mtime "+${RETENTION_DAYS}" -delete -print | wc -l)
if [ "$pruned" -gt 0 ]; then
  log "info" "pruned $pruned raw cache file(s) older than $RETENTION_DAYS days"
fi

if [ "$any_pulled" -eq 1 ]; then
  log "info" "complete: pulled at least one day, site rewritten"
elif [ "$FORCE" -eq 1 ]; then
  # A forced rebuild rewrote the site even though no log changed, so the
  # "idempotent path" wording would be wrong here: the site was rebuilt.
  log "info" "complete: no new days; site rebuilt anyway (-force)"
else
  log "info" "complete: no new days; idempotent path"
fi

# A source that could not be listed means the cache is now older than the
# server's, and the site above has just been rebuilt from it and would look
# perfectly healthy. Exit non-zero so `systemctl status xdpstats` and the
# deploy summary go red: a collector that has quietly stopped reaching the
# server is exactly the failure nobody notices until the data is gone. The
# server keeps only 14 days of logs, so silence is not recoverable later.
if [ "$any_failed" -eq 1 ]; then
  log "error" "one or more sources failed; the published site may be stale"
  exit 1
fi
exit 0