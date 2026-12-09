package main

// live.go implements `xdplog-report live`: the stats site's live packet total.
//
// The hourly `site` build publishes the log-derived figures. This command
// runs every ~30 s and only moves the all-time packet total: it reads the
// exact XDP drop-counter snapshots the relay sampler writes under -counter,
// turns them into per-day increments (one bucket per counter generation, so a
// daemon restart never double counts or loses a day), and patches
// NHP_TOTAL_ATTACK_BLOCKED in totalnumber.js and the hero span in index.html.
//
//	live = sum(index drop_pkts, day < today)
//	     + counter increments of completed days the index does not carry yet
//	     + counter increments of today
//
// When no usable counter snapshot exists the total falls back to the sum of
// every index row, which is what `site` itself publishes. index.json is only
// ever read here.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const liveStateSchema = 1

var (
	liveInstanceRe   = regexp.MustCompile(`^i-(?:[0-9a-f]{8}|[0-9a-f]{17})$`)
	liveGenerationRe = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}-[1-9][0-9]{0,9}$`)
	liveSourceRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

	liveBlockedRe = regexp.MustCompile(`(?m)^(?:const|var) NHP_TOTAL_ATTACK_BLOCKED = (\d+);\n`)
	liveSourcesRe = regexp.MustCompile(`(?m)^(?:const|var) NHP_TOTAL_ATTACK_SOURCE_IPS = \d+;$`)
	liveRegionsRe = regexp.MustCompile(`(?m)^(?:const|var) NHP_TOTAL_ATTACK_REGIONS = \d+;$`)
	liveStampRe   = regexp.MustCompile(`(?m)^// Live total updated: .*\n`)
	liveHeroRe    = regexp.MustCompile(`id="total-attacks" data-total="\d+">[\d,]+</span>`)
)

// counterSnap is one snapshot file written by the relay sampler.
type counterSnap struct {
	Source     string `json:"source"`
	Instance   string `json:"instance"`
	Generation string `json:"generation"`
	Schema     int    `json:"schemaVersion"`
	ObservedAt string `json:"observedAt"`
	StartedAt  string `json:"startedAt"`
	Count      int64  `json:"count"`

	observed, started time.Time
	path              string
}

// liveGen is the persisted per-generation bookkeeping.
type liveGen struct {
	StartedAt      string            `json:"startedAt"`
	First          map[string]uint64 `json:"first"`
	LastByDay      map[string]uint64 `json:"lastByDay"`
	Last           uint64            `json:"last"`
	LastObservedAt string            `json:"lastObservedAt"`
	Adopted        bool              `json:"adopted"`
}

type liveState struct {
	Schema      int                 `json:"schema"`
	Generations map[string]*liveGen `json:"generations"`
}

const (
	liveStateRetentionDays = 14
	liveSnapshotMaxAge     = 3 * 24 * time.Hour
)

func loadLiveState(path string) (*liveState, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &liveState{Schema: liveStateSchema, Generations: map[string]*liveGen{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var st liveState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.Schema != liveStateSchema {
		return nil, fmt.Errorf("%s: unsupported schema %d", path, st.Schema)
	}
	if st.Generations == nil {
		st.Generations = map[string]*liveGen{}
	}
	return &st, nil
}

// readCounterTree reads <dir>/<source>/<instance>/<generation>.json. A file
// that fails validation is reported and skipped, never guessed at.
func readCounterTree(dir string, log io.Writer) ([]counterSnap, error) {
	if _, err := os.ReadDir(dir); err != nil {
		return nil, err
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*.json"))
	sort.Strings(paths)
	var out []counterSnap
	for _, p := range paths {
		s, err := readSnap(p)
		if err != nil {
			fmt.Fprintf(log, "live: skipping %s: %v\n", p, err)
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func readSnap(p string) (counterSnap, error) {
	var s counterSnap
	b, err := os.ReadFile(p)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	rel := strings.Split(filepath.ToSlash(p), "/")
	n := len(rel)
	if n < 3 || s.Source != rel[n-3] || s.Instance != rel[n-2] ||
		s.Generation+".json" != rel[n-1] {
		return s, fmt.Errorf("path does not match content")
	}
	switch {
	case s.Schema != 1:
		return s, fmt.Errorf("schema %d", s.Schema)
	case !liveSourceRe.MatchString(s.Source), !liveInstanceRe.MatchString(s.Instance),
		!liveGenerationRe.MatchString(s.Generation):
		return s, fmt.Errorf("bad identity")
	case s.Count < 0:
		return s, fmt.Errorf("negative count")
	}
	if s.observed, err = time.Parse(time.RFC3339, s.ObservedAt); err != nil {
		return s, err
	}
	if s.started, err = time.Parse(time.RFC3339, s.StartedAt); err != nil {
		return s, err
	}
	if s.started.After(s.observed) {
		return s, fmt.Errorf("startedAt after observedAt")
	}
	s.path = p
	return s, nil
}

func utcDay(t time.Time) string { return t.UTC().Format("2006-01-02") }

func nextDay(d string) string {
	t, _ := time.Parse("2006-01-02", d)
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}

// ingest folds the snapshots into the state for `today`.
func (st *liveState) ingest(snaps []counterSnap, today string, log io.Writer) {
	for _, s := range snaps {
		key := s.Source + "|" + s.Instance + "|" + s.Generation
		count := uint64(s.Count)
		g := st.Generations[key]
		if g == nil {
			g = &liveGen{StartedAt: s.StartedAt, First: map[string]uint64{}, LastByDay: map[string]uint64{}}
			st.Generations[key] = g
		}
		if g.First == nil {
			g.First = map[string]uint64{}
		}
		if g.LastByDay == nil {
			g.LastByDay = map[string]uint64{}
		}
		if _, ok := g.First[today]; !ok {
			switch {
			case utcDay(s.started) >= today:
				g.First[today] = 0
			case len(g.First) > 0:
				g.First[today] = count
			default:
				// First sight of a generation that began before today: the
				// earlier part is already in the index, so count only from here.
				g.First[today] = count
				g.Adopted = true
				fmt.Fprintf(log, "live: adopting %s at %d; today is undercounted until the log takes over\n", key, count)
			}
		}
		if count < g.Last {
			fmt.Fprintf(log, "Critical: live: counter %s went backwards (%d < %d); treating as reset\n", key, count, g.Last)
			g.First[today] = count
		}
		g.Last = count
		g.LastByDay[today] = count
		g.LastObservedAt = s.ObservedAt
	}
}

// counterDays returns increments keyed by source then day.
func (st *liveState) counterDays() map[string]map[string]uint64 {
	out := map[string]map[string]uint64{}
	for key, g := range st.Generations {
		src := strings.SplitN(key, "|", 2)[0]
		for d, first := range g.First {
			end, ok := g.First[nextDay(d)]
			if !ok {
				end, ok = g.LastByDay[d]
			}
			if !ok || end < first {
				continue
			}
			if out[src] == nil {
				out[src] = map[string]uint64{}
			}
			out[src][d] += end - first
		}
	}
	return out
}

func (st *liveState) prune(today string) {
	t, _ := time.Parse("2006-01-02", today)
	cut := t.AddDate(0, 0, -liveStateRetentionDays).Format("2006-01-02")
	for key, g := range st.Generations {
		if o, err := time.Parse(time.RFC3339, g.LastObservedAt); err == nil && utcDay(o) < cut {
			delete(st.Generations, key)
			continue
		}
		for d := range g.First {
			if d < cut {
				delete(g.First, d)
			}
		}
		for d := range g.LastByDay {
			if d < cut {
				delete(g.LastByDay, d)
			}
		}
	}
}

// liveTotal applies the formula; fallback reports that the counter was unusable.
func liveTotal(rows []SiteDaySummary, days map[string]map[string]uint64, today string) (total uint64, fallback bool) {
	if len(days) == 0 {
		for _, r := range rows {
			total += r.DropPkts
		}
		return total, true
	}
	have := map[string]bool{}
	minDay := ""
	for _, r := range rows {
		have[r.Source+"|"+r.Day] = true
		if minDay == "" || r.Day < minDay {
			minDay = r.Day
		}
		if r.Day < today {
			total += r.DropPkts
		}
	}
	for src, byDay := range days {
		for d, n := range byDay {
			switch {
			case d == today:
				total += n
			case d < today && !have[src+"|"+d] && d >= minDay:
				total += n
			}
		}
	}
	return total, false
}

func readIndexRows(out string) ([]SiteDaySummary, error) {
	b, err := os.ReadFile(filepath.Join(out, "index.json"))
	if err != nil {
		return nil, err
	}
	var rows []SiteDaySummary
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("index.json: %w", err)
	}
	return rows, nil
}

// patchTotalNumberJS rewrites only the packet-total line. It returns false
// when the file does not have the expected shape (nothing is written then).
func patchTotalNumberJS(in []byte, total uint64, now time.Time) ([]byte, bool) {
	s := string(in)
	if len(liveBlockedRe.FindAllString(s, -1)) != 1 ||
		len(liveSourcesRe.FindAllString(s, -1)) != 1 ||
		len(liveRegionsRe.FindAllString(s, -1)) != 1 {
		return nil, false
	}
	s = liveStampRe.ReplaceAllString(s, "")
	repl := fmt.Sprintf("// Live total updated: %s\nvar NHP_TOTAL_ATTACK_BLOCKED = %d;\n", now.UTC().Format(time.RFC3339), total)
	return []byte(liveBlockedRe.ReplaceAllLiteralString(s, repl)), true
}

func patchIndexHTML(in []byte, total uint64) ([]byte, bool) {
	if len(liveHeroRe.FindAll(in, -1)) != 1 {
		return nil, false
	}
	repl := fmt.Sprintf(`id="total-attacks" data-total="%d">%s</span>`, total, groupThousands(total))
	return liveHeroRe.ReplaceAllLiteral(in, []byte(repl)), true
}

func publishLive(out string, total uint64, now time.Time, log io.Writer) {
	js := filepath.Join(out, "totalnumber.js")
	if b, err := os.ReadFile(js); err != nil {
		fmt.Fprintf(log, "live: not publishing totalnumber.js: %v\n", err)
	} else if nb, ok := patchTotalNumberJS(b, total, now); !ok {
		fmt.Fprintf(log, "live: totalnumber.js has an unexpected shape; left untouched\n")
	} else if err := writeFileAtomic(js, nb, 0o644); err != nil {
		fmt.Fprintf(log, "live: writing totalnumber.js: %v\n", err)
	}

	page := filepath.Join(out, "index.html")
	// Optimistic concurrency against `site`, which rewrites the same file:
	// never write over a copy that changed since it was read.
	for attempt := 0; attempt < 3; attempt++ {
		before, err := os.Stat(page)
		if err != nil {
			fmt.Fprintf(log, "live: not publishing index.html: %v\n", err)
			return
		}
		b, err := os.ReadFile(page)
		if err != nil {
			fmt.Fprintf(log, "live: reading index.html: %v\n", err)
			return
		}
		nb, ok := patchIndexHTML(b, total)
		if !ok {
			fmt.Fprintf(log, "live: index.html hero span not found exactly once; left untouched\n")
			return
		}
		after, err := os.Stat(page)
		if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
			continue
		}
		if err := writeFileAtomic(page, nb, 0o644); err != nil {
			fmt.Fprintf(log, "live: writing index.html: %v\n", err)
		}
		return
	}
	fmt.Fprintf(log, "live: index.html kept changing; skipped this tick\n")
}

func pruneSnapshots(snaps []counterSnap, now time.Time) {
	for _, s := range snaps {
		if now.Sub(s.observed) > liveSnapshotMaxAge {
			os.Remove(s.path)
		}
	}
}

// liveTick is one run; it is separate from flag parsing for tests.
func liveTick(counterDir, out, statePath string, publish bool, now time.Time, stdout io.Writer) (uint64, error) {
	today := utcDay(now)
	st, err := loadLiveState(statePath)
	if err != nil {
		return 0, err
	}
	rows, rerr := readIndexRows(out)
	snaps, cerr := readCounterTree(counterDir, stdout)
	if cerr != nil {
		fmt.Fprintf(stdout, "live: counter tree unavailable (%v); using the log total\n", cerr)
	}
	st.ingest(snaps, today, stdout)
	st.prune(today)
	pruneSnapshots(snaps, now)
	if err := writeJSONBytes(statePath, st); err != nil {
		return 0, err
	}
	if rerr != nil {
		return 0, fmt.Errorf("index.json unreadable: %w", rerr)
	}
	total, fb := liveTotal(rows, st.counterDays(), today)
	if fb {
		fmt.Fprintf(stdout, "live: no counter data; falling back to the log total\n")
	}
	fmt.Fprintf(stdout, "live: total=%d fallback=%v publish=%v\n", total, fb, publish)
	if publish {
		publishLive(out, total, now, stdout)
	}
	return total, nil
}

func writeJSONBytes(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0o640)
}

// liveCheck prints counter increments against the logs' DROP totals. The
// counter counts every XDP_DROP; the log only what [NHP-STAT] recorded, so a
// complete day must satisfy counter >= logged drops (attack + non-attack).
func liveCheck(st *liveState, logs, today string, stdout io.Writer) error {
	days := st.counterDays()
	var srcs []string
	for s := range days {
		srcs = append(srcs, s)
	}
	sort.Strings(srcs)
	bad := 0
	fmt.Fprintf(stdout, "%-8s %-10s %12s %12s %12s %10s\n", "source", "day", "counter", "log-drops", "attack-only", "residual")
	for _, s := range srcs {
		var ds []string
		for d := range days[s] {
			if d < today {
				ds = append(ds, d)
			}
		}
		sort.Strings(ds)
		for _, d := range ds {
			an := NewAnalyzer(d, d)
			found := false
			for _, ext := range []string{".log", ".log.gz"} {
				p := filepath.Join(logs, s, fmt.Sprintf("nhp_%s_xdp-%s%s", s, d, ext))
				if _, err := os.Stat(p); err == nil {
					if err := openAndConsume(an, p, d); err != nil {
						return err
					}
					found = true
					break
				}
			}
			if !found {
				fmt.Fprintf(stdout, "%-8s %-10s %12d %12s\n", s, d, days[s][d], "(no log)")
				continue
			}
			rep := an.Build(1, nil, true)
			all := rep.DropPkts + rep.NonAttackPkts
			flag := ""
			if days[s][d] < all {
				flag = "  MISMATCH: counter below logged drops"
				bad++
			}
			fmt.Fprintf(stdout, "%-8s %-10s %12d %12d %12d %10d%s\n", s, d, days[s][d], all, rep.DropPkts, int64(days[s][d])-int64(all), flag)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d day(s) where the counter is below the logged drops", bad)
	}
	return nil
}

func runLive(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("live", flag.ContinueOnError)
	counter := fs.String("counter", "", "directory of counter snapshots (required)")
	out := fs.String("out", "", "site web root (required)")
	state := fs.String("state", "", "live state file, outside the web root (required)")
	logs := fs.String("logs", "", "raw log directory (with -check)")
	publish := fs.Bool("publish", false, "patch totalnumber.js and index.html (default: shadow run)")
	check := fs.Bool("check", false, "compare counter increments with the logs and exit non-zero on mismatch")
	nowFlag := fs.String("now", "", "override the current time (RFC 3339, for tests)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *counter == "" || *out == "" || *state == "" {
		return fmt.Errorf("-counter, -out and -state are required")
	}
	if rel, err := filepath.Rel(*out, *state); err == nil && !strings.HasPrefix(rel, "..") {
		return fmt.Errorf("-state must be outside the web root")
	}
	now := time.Now().UTC()
	if *nowFlag != "" {
		t, err := time.Parse(time.RFC3339, *nowFlag)
		if err != nil {
			return fmt.Errorf("-now: %w", err)
		}
		now = t.UTC()
	} else if v := os.Getenv("XDPSTATS_TODAY"); v != "" {
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return fmt.Errorf("XDPSTATS_TODAY: %w", err)
		}
		now = t
	}
	if *check {
		if *logs == "" {
			return fmt.Errorf("-check needs -logs")
		}
		st, err := loadLiveState(*state)
		if err != nil {
			return err
		}
		return liveCheck(st, *logs, utcDay(now), stdout)
	}
	_, err := liveTick(*counter, *out, *state, *publish, now, stdout)
	return err
}
