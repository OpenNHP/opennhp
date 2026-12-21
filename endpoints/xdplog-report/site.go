package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SiteOptions are the parsed flags for the `site` subcommand. -mask-ip defaults
// to true here (different from the single-file CLI) because the public web
// surface should not leak full source IPs.
type SiteOptions struct {
	LogsDir string
	OutDir  string
	// StatePath is the incremental-build state file. It defaults to
	// <OutDir>/state.json, but -state lets a caller keep it OUT of the
	// directory nginx serves: the state records the absolute path of every
	// raw cache file, which is host layout an anonymous visitor has no
	// business reading. Point it somewhere private.
	StatePath string
	TopN      int
	GeoMMDB   string
	GeoCSV    string
	MaskIP    bool
	Force     bool
	Today     string // YYYY-MM-DD (UTC), supplied by the caller
	// Since is the earliest day (YYYY-MM-DD) the site publishes. Days older
	// than this are neither rendered nor counted in the homepage total; see
	// defaultSiteSince. Empty disables the floor.
	Since string
	// HistoryPath is an optional history snapshot (history.json) that seeds
	// the site's counters and freezes the days it lists. The days it lists
	// are published from the snapshot, not from the logs: the live copy of
	// the same day is not analyzed, not counted and not published, so the
	// day appears once and the totals do not double. The snapshot is the
	// only carrier of the totals for the days before the -since floor, so a
	// path that cannot be read is an error, never a silent fallback.
	HistoryPath string
}

// defaultSiteSince is the first day the public site counts.
//
// The XDP filter was attached to the demo host later than the logs that were
// already sitting in its log directory, so everything before this date is a
// partial record: counting it would understate the totals and, worse, make
// the all-time hero number quietly wrong by an amount nobody can audit. The
// floor is a publishing decision, not a data-availability one — the detail
// pages for older days are simply not part of this site.
const defaultSiteSince = "2026-10-16"

// SiteDaySummary is one row of the site's index. Field names are part of the
// published index.json contract; do not rename without a schema bump.
type SiteDaySummary struct {
	Source           string  `json:"source"`
	Day              string  `json:"day"`
	Partial          bool    `json:"partial"`
	DropPkts         uint64  `json:"drop_pkts"`
	PassPkts         uint64  `json:"pass_pkts"`
	DropShare        float64 `json:"drop_share"`
	UniqueIPs        int     `json:"unique_attack_ips"`
	PeakHour         string  `json:"peak_hour,omitempty"`
	RestartsDetected int     `json:"restarts_detected"`
	BudgetExhausted  bool    `json:"budget_exhausted"`
	UnknownReasons   bool    `json:"unknown_reasons"`
	TopCategory      string  `json:"top_category,omitempty"`
	// History marks a row that came from a history snapshot rather than from
	// a log. Such a row has no detail page — the snapshot carries the day's
	// summary, not its events — so the homepage renders its day as plain
	// text, and pass_pkts on it means "not recorded" rather than "zero".
	// The field is optional and omitted on live rows, so the bytes of a live
	// row's JSON are unchanged.
	History bool `json:"history,omitempty"`
	// AsOf is the UTC time (RFC 3339) a still-running day was last built.
	// Only partial rows carry it, so the JSON of a finished day is unchanged.
	AsOf string `json:"as_of,omitempty"`
}

// SiteDayState is the per-day fingerprint kept in state.json so unchanged
// inputs can be skipped on the next invocation.
type SiteDayState struct {
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime_unix"`
	Built bool   `json:"built"`
	Path  string `json:"path"` // absolute path to the gzipped cache file (informational)
	// Render is the detail-page template version that produced the page on
	// disk. Zero means "written by a binary that did not record it", which
	// is exactly what every existing state.json decodes to. It is a
	// per-day field rather than a state-schema bump on purpose: a schema
	// change would refuse to load the old file and force an operator to
	// delete state.json or pass -force, while a field the old file simply
	// lacks degrades to "this page predates the current template" and
	// rebuilds itself. See siteRenderVersion.
	Render int `json:"render"`
	// Geo is the geo source whose lookups produced this day, empty for
	// none. A day analyzed with no database has no region table and no
	// regions, and nothing about its raw log changing would ever rebuild
	// it — so installing the database has to be what marks it stale. See
	// geoKey.
	Geo string `json:"geo,omitempty"`
}

// geoKey names the geo source a run is using, for the per-day fingerprint.
// Only the path is part of it, deliberately not the database's size or mtime:
// MaxMind publishes twice a week, and re-analyzing every cached day on each
// update would rewrite every page for a table nobody reads. Re-deriving after
// a database swap is what -force is for.
func geoKey(opts *SiteOptions) string {
	switch {
	case opts.GeoMMDB != "":
		return "mmdb:" + opts.GeoMMDB
	case opts.GeoCSV != "":
		return "csv:" + opts.GeoCSV
	default:
		return ""
	}
}

// geoStale reports whether a day analyzed under prev has to be re-analyzed
// because the current run has a geo source prev did not use.
//
// Only that direction triggers a rebuild. Taking a database away must not wipe
// the attribution a published day already carries: its raw log may already
// have aged out of the collector's cache, in which case the region table and
// the day's regions are unrecoverable, and a site that quietly lost them
// would report a smaller region total than it really saw.
func geoStale(prev string, want string) bool {
	return want != "" && prev != want
}

// siteRenderVersion identifies the detail-page markup this binary writes.
// processSiteDay treats a day whose state records a different version as
// dirty and re-renders it, so a change to render_html.go reaches pages that
// were published by an earlier deploy without an operator having to notice.
//
// Bump it whenever a template change must reach already-published pages. A
// data-only change needs no bump: the input fingerprint already forces a
// rebuild whenever the raw log changes. Day pages whose raw log has been
// pruned cannot be rebuilt from the log, but their HTML is a pure function of
// the published d/<source>/<day>.json, so they are re-rendered from that — see
// rerenderPageOnlyDay.
const siteRenderVersion = 2

// SiteState is the on-disk incremental state.
type SiteState struct {
	Schema int                                `json:"schema"`
	Days   map[string]map[string]SiteDayState `json:"days"` // days[source][day]
	// History is the fingerprint of the history snapshot the index was last
	// rendered from, empty when there was none. It is part of the state
	// because the snapshot feeds the homepage's counters: a changed
	// snapshot has to rewrite the index, or the totals would keep the
	// baseline they had when the snapshot was first read. A state file
	// written before this field existed decodes to the empty string and
	// therefore asks for one rebuild, which is the right thing to do.
	History string `json:"history,omitempty"`
}

const siteStateSchema = 1

// runSite parses flags, scans the input directory, and rebuilds the static
// site. It is read-only on its inputs — the raw logs and the collector cache —
// and the only files it removes are the pre-floor detail pages under -out that
// it published itself. Those are deleted only after every publishable day has
// succeeded and immediately before the index that stops linking them is
// written, so a run that gives up leaves the site it was serving intact.
func runSite(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("xdplog-report site", flag.ContinueOnError)
	today := time.Now().UTC().Format("2006-01-02")
	if v := os.Getenv("XDPSTATS_TODAY"); v != "" {
		today = v
	}
	opts := &SiteOptions{
		TopN:   20,
		MaskIP: true,
		Today:  today,
		Since:  defaultSiteSince,
	}
	fs.StringVar(&opts.LogsDir, "logs", "", "directory of <source>/nhp_server_xdp-YYYY-MM-DD.log[.gz]")
	fs.StringVar(&opts.OutDir, "out", "", "web root directory (created if missing)")
	fs.StringVar(&opts.StatePath, "state", "", "incremental-build state file (default <out>/state.json; keep it out of the web root)")
	fs.IntVar(&opts.TopN, "top", opts.TopN, "rows in each TOP table")
	fs.StringVar(&opts.GeoCSV, "geo-csv", "", "optional CIDR->region CSV for the region section")
	fs.StringVar(&opts.GeoMMDB, "geo-mmdb", "", "optional GeoLite2-City .mmdb file for the region section")
	fs.BoolVar(&opts.MaskIP, "mask-ip", opts.MaskIP, "truncate source IPs in the public site (default true)")
	fs.BoolVar(&opts.Force, "force", false, "rebuild every day even if inputs are unchanged")
	fs.StringVar(&opts.Since, "since", opts.Since, "earliest YYYY-MM-DD day to publish (default "+defaultSiteSince+"; empty publishes all days)")
	fs.StringVar(&opts.HistoryPath, "history", "", "optional history snapshot (JSON) seeding the site's counters and freezing the days it lists")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if opts.LogsDir == "" {
		return fmt.Errorf("-logs is required")
	}
	if opts.OutDir == "" {
		return fmt.Errorf("-out is required")
	}
	if opts.TopN < 1 {
		return fmt.Errorf("-top must be >= 1")
	}
	if opts.Since != "" {
		if _, err := time.Parse("2006-01-02", opts.Since); err != nil {
			return fmt.Errorf("-since must be YYYY-MM-DD: %q", opts.Since)
		}
	}
	if opts.GeoCSV != "" && opts.GeoMMDB != "" {
		return fmt.Errorf("-geo-csv and -geo-mmdb are mutually exclusive")
	}

	// The history snapshot is loaded before anything is written, and a
	// snapshot that cannot be read stops the run. The snapshot is the only
	// carrier of the totals for the days before the -since floor, so a
	// silent fallback to counting only the site's own days would shrink the
	// published all-time numbers by an amount nobody could audit — the
	// exact failure this site is written against.
	var hist *SiteHistory
	if opts.HistoryPath != "" {
		h, err := loadSiteHistory(opts.HistoryPath)
		if err != nil {
			return err
		}
		hist = h
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return fmt.Errorf("create -out: %w", err)
	}
	if opts.StatePath == "" {
		opts.StatePath = filepath.Join(opts.OutDir, "state.json")
	}
	if err := os.MkdirAll(filepath.Dir(opts.StatePath), 0o755); err != nil {
		return fmt.Errorf("create -state dir: %w", err)
	}

	var geo GeoResolver
	if opts.GeoCSV != "" {
		g, err := loadGeoCSV(opts.GeoCSV)
		if err != nil {
			return fmt.Errorf("load geo: %w", err)
		}
		geo = g
	}
	if opts.GeoMMDB != "" {
		g, closer, err := loadGeoMMDB(opts.GeoMMDB)
		if err != nil {
			return fmt.Errorf("load geo mmdb: %w", err)
		}
		defer closer.Close()
		geo = g
	}

	state, err := loadSiteState(opts.StatePath)
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	// Snapshot the loaded state so saveSiteState can detect "nothing changed"
	// and skip the rewrite — that is what makes a cron with no new logs a true
	// no-op (no mtime churn on index/state).
	loadedSnapshot := state.snapshot()

	inputs, err := collectSiteInputs(opts.LogsDir, opts.OutDir)
	if err != nil {
		return err
	}
	// A site that consists entirely of page-only entries (raw cache all
	// pruned past RETENTION_DAYS) is still a valid site: rebuild the index
	// from the already-published detail pages. Bail only when there is
	// truly nothing to publish.
	hasRaw := false
	for _, in := range inputs {
		if !in.PageOnly {
			hasRaw = true
			break
		}
	}
	if !hasRaw {
		return fmt.Errorf("no nhp_server_xdp-YYYY-MM-DD.log[.gz] files under %s", opts.LogsDir)
	}

	// Refuse a misconfigured -since before touching anything. The unpublish
	// pass below deletes pre-floor detail pages, and the case this guards is
	// exactly the one where that would delete all of them: publishing an empty
	// index would blank the public stats page, and unpublishing every day on
	// the way there would leave a site of dead links instead. The daily cron
	// turns this into a failed unit and a loud log line rather than either.
	//
	// A day the history snapshot carries counts as publishable: it is
	// published from the snapshot when the live site cannot produce it, and
	// from the live site when it can -- either way it is in the index, so
	// the floor does not exclude it.
	historyDays := 0
	if hist != nil {
		for _, d := range hist.Days {
			if opts.publishesDay(d.Day) {
				historyDays++
			}
		}
	}
	publishable := 0
	for _, in := range inputs {
		if opts.publishesDay(in.Day) {
			publishable++
		}
	}
	if publishable == 0 && historyDays == 0 && len(inputs) > 0 {
		return fmt.Errorf("no day on or after -since %s among %d discovered input(s) or the history snapshot's days; refusing to publish an empty index", opts.Since, len(inputs))
	}

	var summaries []SiteDaySummary
	dirty := false
	var pageRenderErr error
	// Days below the -since floor, collected here and deleted only once every
	// publishable day has been processed successfully. Deleting them inline
	// instead meant that an exit between there and the index write — a raw log
	// that cannot be analyzed, the empty-index refusal — left the pages already
	// removed while the index on disk still linked them and still counted them
	// in the hero total: a site of dead links until some later run rebuilt the
	// index.
	var preFloor []siteInput
	for _, in := range inputs {
		// The floor comes first, and it applies to every day the site can
		// see — the snapshot's days included. A day below it is not analyzed,
		// not written, and not in the index, so it cannot reach the homepage
		// total either. A site that published the day before the floor existed
		// still has to take it back down — see unpublishDay, and the ordering
		// note on preFloor.
		if !opts.publishesDay(in.Day) {
			preFloor = append(preFloor, in)
			continue
		}
		summary, wasDirty, err := processSiteDay(opts, geo, in, state, stdout)
		switch {
		case err == nil:
		case in.PageOnly && errors.Is(err, errUnreadablePage):
			// A page-only entry whose published JSON cannot be read is a true
			// orphan: drop it from the index rather than fail the whole run.
			// The state.json entry, if any, is left in place; a future -force
			// rebuild will reconcile.
			fmt.Fprintf(stdout, "site: dropping orphan %s/%s: %v\n", in.Source, in.Day, err)
			continue
		case in.PageOnly:
			// A page-only day whose record read fine but whose HTML could not
			// be written — an EACCES, an ENOSPC, a failed rename. The day's
			// numbers are still exactly right, so it stays in the index and in
			// the hero total and the run reports failure at the end; dropping
			// it here would silently shrink the public total every time the
			// web root was briefly unwritable, and the next good run would
			// put it back without anything having flagged the gap.
			pageRenderErr = errors.Join(pageRenderErr, fmt.Errorf("%s/%s: %w", in.Source, in.Day, err))
		default:
			return fmt.Errorf("%s/%s: %w", in.Source, in.Day, err)
		}
		summaries = append(summaries, summary)
		if wasDirty {
			dirty = true
		}
	}

	// Every day that survived the floor dropped out as an unreadable orphan.
	// Rendering that would overwrite a populated index with an empty one, so
	// refuse instead. A genuinely empty site (-logs holds nothing at all) still
	// publishes an empty index, as it always has. Like the -since refusal
	// above, this sits above the unpublish pass: a run that is going to give
	// up must not have taken any page down on its way out.
	//
	// A history snapshot's rows are content of their own: the index still
	// lists them, so it is not empty and there is nothing to refuse.
	if len(summaries) == 0 && historyDays == 0 && len(inputs) > 0 {
		return fmt.Errorf("none of the %d discovered input(s) on or after -since %s could be read; refusing to publish an empty index", len(inputs), opts.Since)
	}

	// Every publishable day is now known good, so the days below the floor can
	// come down: the index rebuilt below no longer lists them.
	var unpublishErr error
	var removedPreSince int
	for _, in := range preFloor {
		n, err := unpublishDay(opts, state, in)
		if err != nil {
			// Collected rather than returned: one unremovable page must not
			// cost the site the index and state written below. The run still
			// reports failure, because a pre-floor page left reachable is
			// exactly what the floor exists to prevent.
			unpublishErr = errors.Join(unpublishErr, err)
		}
		removedPreSince += n
		if n > 0 {
			// Taking a published day down changes what the index says, so the
			// index has to be rewritten even though no day page was rebuilt.
			// Without this the row for the day we just unpublished would stay
			// in index.json and in the hero total until some other input
			// happened to change.
			dirty = true
		}
	}
	if len(preFloor) > 0 {
		fmt.Fprintf(stdout, "site: %d day(s) before -since %s unpublished (%d detail page file(s) removed)\n", len(preFloor), opts.Since, removedPreSince)
	}

	// The all-time source and region counts come from each day's private
	// facts, unioned here. Computed on every run, not only a dirty one, so a
	// day whose facts cannot be read is reported today rather than the day
	// some unrelated input next goes stale.
	//
	// Every published day is unioned: the days analyzed from the logs and
	// the days published from the snapshot alike. That is what makes the two
	// figures exact rather than a sum of two periods' counts — the snapshot's
	// days contribute their own sets, so an address seen in the snapshot's
	// period and in the live one is counted once.
	//
	// The snapshot's own all-time counts are NOT added on top of that union.
	// Two unions can only be merged when both sets are present, and adding
	// their sizes instead counts an address seen in both periods twice: the
	// sum of two set sizes is at least their union, never at most it. The
	// snapshot is used only for its days whose facts are gone — the days the
	// live site cannot produce at all — because nothing else carries those
	// days' attackers: the part of its source count those days alone can have
	// contributed is added. Its region count is never applied at all: the
	// published region total is the union over the published days. See
	// historyBaseline for why the two figures differ.
	var snapshotRows []SiteDaySummary
	var frozenRows []SiteDaySummary
	if hist != nil {
		analyzed := make(map[string]struct{}, len(summaries))
		for _, s := range summaries {
			analyzed[s.Source+"/"+s.Day] = struct{}{}
		}
		for _, r := range hist.Rows() {
			// The floor applies to the snapshot's days as well: a day
			// below it is not published, so it is not in the index and it
			// does not reach the hero total.
			if !opts.publishesDay(r.Day) {
				continue
			}
			snapshotRows = append(snapshotRows, r)
			// A day the live site produced supersedes the snapshot's row
			// for it: the live numbers, a real detail page to click, and the
			// day's attackers in the union above. The snapshot's row is kept
			// only for the days the live site cannot produce.
			if _, dup := analyzed[r.Source+"/"+r.Day]; dup {
				continue
			}
			frozenRows = append(frozenRows, r)
		}
	}
	rows := make([]SiteDaySummary, 0, len(frozenRows)+len(summaries))
	rows = append(rows, frozenRows...)
	rows = append(rows, summaries...)

	union := unionDayFacts(opts.StatePath, rows)

	// What the snapshot adds on top of the union: the part of its baseline
	// that covers its own days whose facts are not on disk.
	//
	// The baseline is dropped entirely when the snapshot lists days below the
	// publishing floor. Its own counts are a union over *all* its days, and a
	// snapshot-level total cannot be split by day, so the part of it that
	// covers the unpublished days cannot be told apart from the part that
	// covers the published ones: subtracting the published days' facts would
	// leave the unpublished days' attackers in the remainder, and adding that
	// would count days the site does not publish at all.
	//
	// What is published instead is the union over the published days and
	// nothing else. A published day whose per-day records are gone then
	// contributes nothing, so the two figures are a lower bound rather than an
	// exact count.
	baselineUnavailable := hist != nil && hist.BelowFloor(opts.publishesDay)
	var baseline historyBaseline
	if hist != nil && len(snapshotRows) > 0 && !baselineUnavailable {
		snapUnion := unionDayFacts(opts.StatePath, snapshotRows)
		baseline = hist.baselineFor(snapUnion, len(snapUnion.Missing))
	}
	if baselineUnavailable {
		baseline = historyBaseline{Unavailable: true}
	}
	// Neither figure is exact when a published day contributed nothing. Which
	// way each one is off depends on how the snapshot stood in for it, if it
	// did: see historyBaseline.sourcesBound and regionsBound.
	baseline.Missing = len(union.Missing) > 0
	if len(union.Missing) > 0 {
		switch {
		case baseline.Applied:
			fmt.Fprintf(stdout, "site: %d day(s) contribute no source/region data (%s); the history snapshot's own source count stands in for them: it is added, so the all-time source total may count an address seen in both periods twice (upper bound); the all-time region total is the union over the published days and may miss a region (lower bound)\n",
				len(union.Missing), strings.Join(union.Missing, ", "))
		case baselineUnavailable:
			fmt.Fprintf(stdout, "site: %d day(s) contribute no source/region data (%s); the history snapshot's own counts cannot be applied (it lists day(s) below -since %s), so the all-time totals are a lower bound\n",
				len(union.Missing), strings.Join(union.Missing, ", "), opts.Since)
		default:
			fmt.Fprintf(stdout, "site: %d day(s) contribute no source/region data (%s); the all-time totals are a lower bound\n",
				len(union.Missing), strings.Join(union.Missing, ", "))
		}
	}

	// The snapshot is part of the index's fingerprint: a changed snapshot
	// has to rewrite the homepage, or the counters would keep the baseline
	// they had when the snapshot was first read.
	historyFP := hist.Fingerprint()
	if historyFP != state.History {
		dirty = true
		state.History = historyFP
	}
	if len(frozenRows) > 0 {
		fmt.Fprintf(stdout, "site: %d day(s) published from the history snapshot (the collector no longer has their logs)\n", len(frozenRows))
	}
	if hist != nil {
		switch {
		case baselineUnavailable:
			fmt.Fprintf(stdout, "site: the history snapshot covers %d published day(s) and lists day(s) below -since %s; its own source count (%d) is not applied, because a snapshot-level total cannot be split by day\n",
				len(snapshotRows), opts.Since, hist.Totals.SourceIPs)
		case len(snapshotRows) > 0:
			fmt.Fprintf(stdout, "site: the history snapshot covers %d published day(s); its own source count (%d) is added, only for the days whose per-day records are gone\n",
				len(snapshotRows), hist.Totals.SourceIPs)
		}
		// The snapshot's region count is recorded and never applied, so a
		// snapshot that still carries one says so rather than leaving an
		// operator to wonder why the published figure ignores it.
		if hist.Totals.Regions != 0 {
			fmt.Fprintf(stdout, "site: the history snapshot's region count (%d) is ignored: the all-time region total is the union over the published days\n",
				hist.Totals.Regions)
		}
	}

	if dirty {
		// The index before the state, deliberately. The index is what links
		// the pages just taken down, so if it cannot be rendered the state
		// must not record the removals either — the next run then rebuilds
		// both, instead of inheriting a state that says the index is current
		// while the site still serves links to deleted pages.
		if err := renderIndex(opts, rows, union, baseline, hist); err != nil {
			return fmt.Errorf("render index: %w", err)
		}
		if err := saveSiteState(opts.StatePath, state); err != nil {
			return fmt.Errorf("save state: %w", err)
		}
	} else {
		// Verify the on-disk state still matches the loaded one. If they
		// differ, the file was edited by hand; rewrite it from our in-memory
		// view so the next run starts clean.
		if !state.equal(loadedSnapshot) {
			if err := saveSiteState(opts.StatePath, state); err != nil {
				return fmt.Errorf("save state: %w", err)
			}
		}
	}
	// Both collected failures are reported only after the site has been
	// published, so that a page this run could not write or delete costs the
	// site nothing it was serving: the index and the state are written either
	// way, and the run still exits non-zero for the cron to alert on.
	if err := errors.Join(unpublishErr, pageRenderErr); err != nil {
		return err
	}

	var n int
	for _, s := range summaries {
		if s.DropPkts > 0 || s.PassPkts > 0 || s.Partial {
			n++
		}
	}
	fmt.Fprintf(stdout, "site: processed %d day(s); %s\n", n, ternary(dirty, "wrote day pages + index", "no input changes, no writes"))
	return nil
}

// ternary returns a when cond is true, b otherwise. Tiny helper for the
// progress message so we don't pull in a dependency.
func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

// publishesDay reports whether day falls on or after the -since floor. An
// empty floor publishes everything, which is what local debug runs want.
//
// A day this cannot parse is published rather than dropped: -since is already
// validated at the flag boundary, so a malformed day reaching here is a
// collector bug worth surfacing in the index rather than one worth hiding.
// Well-formed days compare as plain strings because both sides are
// zero-padded YYYY-MM-DD, which sorts identically to the dates themselves.
func (o *SiteOptions) publishesDay(day string) bool {
	if o.Since == "" {
		return true
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return true
	}
	return day >= o.Since
}

// unpublishDay removes one day's published detail page and forgets its state
// entry. It reports how many files it deleted.
//
// The -since floor is a publishing decision, and a site that was already
// serving days below it has to actually take them back down: skipping the day
// stops this run from writing a page or an index row for it, but a
// d/<source>/<day>.{html,json} left on disk stays reachable at its old URL —
// unlinked, yes, but not unpublished, and not the partial record the floor
// exists to withhold. This is the migration path for stats.opennhp.org, whose
// pages for days before the floor were published by an earlier deploy.
//
// Only files this run owns are removed, and only for days this run discovered
// under -logs or under <out>/d. The day string is the date-shaped capture from
// those filenames' regex, so it cannot escape d/<source>/. A page that is
// already gone is not an error: the second run of the migration, and every
// later daily run, must stay a no-op.
func unpublishDay(opts *SiteOptions, state *SiteState, in siteInput) (int, error) {
	var removed int
	for _, ext := range []string{".json", ".html"} {
		p := filepath.Join(opts.OutDir, "d", in.Source, in.Day+ext)
		if err := os.Remove(p); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return removed, fmt.Errorf("unpublish %s: %w", p, err)
		}
		removed++
	}
	// The day's facts go down with its pages. Leaving them would keep the
	// day's attackers in the all-time source count for a day the index no
	// longer lists — the exact "published number disagrees with the pages
	// behind it" state the -since floor exists to prevent.
	if err := removeDayFacts(dayFactsPath(opts.StatePath, in.Source, in.Day)); err != nil {
		return removed, fmt.Errorf("unpublish facts: %w", err)
	}
	if days, ok := state.Days[in.Source]; ok {
		delete(days, in.Day)
	}
	return removed, nil
}

// siteInput is one (source, day, file) tuple discovered on disk. PageOnly
// is true when there is no raw log under -logs (typically because the
// collector pruned it past RETENTION_DAYS) but an existing detail page
// under <out>/d/<src>/<day>.json is still published — those entries keep
// the index showing history without needing a raw rebuild.
type siteInput struct {
	Source   string
	Day      string
	Path     string
	PageOnly bool
}

// collectSiteInputs walks <logs>/<source>/ and yields nhp_<source>_xdp-YYYY-MM-DD.log
// and *.log.gz entries. evaluate/audit files (anything else matching nhp_server_xdp-)
// and files with malformed dates are ignored. The input directory is expected to
// be already filtered to whatever the collector chose to pull.
//
// In addition, it walks <out>/d/<source>/<day>.json for detail pages that
// have no matching raw input — these become PageOnly entries. The result is
// the union of the two sets; if a day exists both ways the raw input wins
// (and a subsequent rebuild will overwrite the page).
func collectSiteInputs(logsDir, outDir string) ([]siteInput, error) {
	rawByKey := map[string]siteInput{}
	pageOnlyByKey := map[string]siteInput{}

	if logsDir != "" {
		if err := collectRawInputs(logsDir, rawByKey); err != nil {
			return nil, err
		}
	}
	if outDir != "" {
		if err := collectPageOnlyInputs(outDir, pageOnlyByKey); err != nil {
			return nil, err
		}
	}

	// Anything that already has a raw input takes precedence — the rebuild
	// path will overwrite the page and the index will reflect the latest
	// analysis. PageOnly is reserved for days whose raw log has been pruned
	// (or never pulled).
	for k := range rawByKey {
		delete(pageOnlyByKey, k)
	}

	// Always include page-only entries; raw entries that lack a page are
	// still processed and rebuild the page from the raw log.
	out := make([]siteInput, 0, len(rawByKey)+len(pageOnlyByKey))
	for _, v := range rawByKey {
		out = append(out, v)
	}
	for _, v := range pageOnlyByKey {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// collectRawInputs walks <logs>/<source>/ for raw nhp_<source>_xdp-*.log[.gz]
// files and writes them into dst keyed by "<source>/<day>".
func collectRawInputs(logsDir string, dst map[string]siteInput) error {
	st, err := os.Stat(logsDir)
	if err != nil {
		return fmt.Errorf("-logs: %w", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("-logs %s is not a directory", logsDir)
	}
	sources, err := os.ReadDir(logsDir)
	if err != nil {
		return err
	}
	// The prefix names the daemon that wrote the log and must agree with the
	// directory the collector staged it under, so an AC log that lands in
	// raw/server/ (or the reverse) is ignored instead of counted as the wrong
	// source.
	dateRe := regexp.MustCompile(`^nhp_(server|ac)_xdp-(\d{4}-\d{2}-\d{2})\.log(?:\.gz)?$`)
	for _, s := range sources {
		if !s.IsDir() {
			continue
		}
		sourceName := s.Name()
		sourceDir := filepath.Join(logsDir, sourceName)
		entries, err := os.ReadDir(sourceDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			m := dateRe.FindStringSubmatch(name)
			if m == nil || m[1] != sourceName {
				continue
			}
			key := sourceName + "/" + m[2]
			dst[key] = siteInput{
				Source: sourceName,
				Day:    m[2],
				Path:   filepath.Join(sourceDir, name),
			}
		}
	}
	return nil
}

// collectPageOnlyInputs walks <out>/d/<source>/<day>.json and yields entries
// for days that have no raw input. dst is keyed by "<source>/<day>".
//
// A missing <out>/d directory is not an error: the first run of a fresh
// deploy has nothing to discover and the index will be built entirely from
// raw inputs as before.
func collectPageOnlyInputs(outDir string, dst map[string]siteInput) error {
	dRoot := filepath.Join(outDir, "d")
	if _, err := os.Stat(dRoot); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	sources, err := os.ReadDir(dRoot)
	if err != nil {
		return err
	}
	dateRe := regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\.json$`)
	for _, s := range sources {
		if !s.IsDir() {
			continue
		}
		sourceName := s.Name()
		sourceDir := filepath.Join(dRoot, sourceName)
		entries, err := os.ReadDir(sourceDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			m := dateRe.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			day := m[1]
			key := sourceName + "/" + day
			dst[key] = siteInput{
				Source:   sourceName,
				Day:      day,
				Path:     filepath.Join(sourceDir, e.Name()),
				PageOnly: true,
			}
		}
	}
	return nil
}

// errUnreadablePage marks a page-only day whose published JSON could not be
// read or parsed. It is the one page-only failure that legitimately costs a
// day its row in the index, and it is tagged so the caller can tell it apart
// from every other error this function returns — those are problems with this
// run, not with the day's record, and the day keeps its row.
var errUnreadablePage = errors.New("unreadable published page")

// processSiteDay analyzes one (source, day) pair, writes its JSON/HTML if the
// input changed (or opts.Force, or the template version moved), updates state
// in place, and returns the summary for the index. The bool reports whether
// this day was rebuilt so the caller can decide whether the index and
// state.json need to be rewritten.
//
// For a PageOnly input (no raw log under -logs, only an existing detail page
// under <out>/d/<src>/<day>.json, typically because the collector pruned a
// raw cache older than RETENTION_DAYS), the numbers are never re-analyzed: the
// summary is read straight from the on-disk page so the index keeps showing
// history. Its HTML is still re-rendered when the page predates the current
// template, because that needs no raw log — see rerenderPageOnlyDay.
//
// The two page-only failures are deliberately not interchangeable. An
// unreadable record (errUnreadablePage) comes back with a zero summary, and
// the caller drops the day. A failed re-render comes back with the summary
// intact, because the day's numbers are correct even though its markup is
// stale — a transient write failure must not delete the day from the index
// and shrink the published all-time total.
func processSiteDay(opts *SiteOptions, geo GeoResolver, in siteInput, state *SiteState, stdout io.Writer) (SiteDaySummary, bool, error) {
	if in.PageOnly {
		sum, err := summaryFromPage(in, opts.Today, opts.OutDir)
		if err != nil {
			// Page-only with no readable page is a true orphan: drop it
			// from the index rather than emit zeros that look like "no
			// attacks". The state entry, if any, is left in place; the
			// next raw rebuild (e.g. -force) will reconcile.
			return SiteDaySummary{}, false, err
		}
		rendered, err := rerenderPageOnlyDay(opts, state, in)
		if err != nil {
			return sum, false, err
		}
		return sum, rendered, nil
	}

	fi, err := os.Stat(in.Path)
	if err != nil {
		return SiteDaySummary{}, false, err
	}
	prevDays, ok := state.Days[in.Source]
	if !ok {
		prevDays = map[string]SiteDayState{}
		state.Days[in.Source] = prevDays
	}
	prev := prevDays[in.Day]
	// Four ways a day is dirty: the input fingerprint moved, the operator
	// asked for a full rebuild, the page was rendered by a different
	// template version, or a geo source appeared that this day was not
	// analyzed with. The third is what lets a markup-only change reach every
	// published day — the input has not changed at all in that case, so
	// without siteRenderVersion those pages would keep whatever title the
	// deploy that first wrote them happened to use. The fourth is what makes
	// installing the GeoLite2 database reach days published before it
	// existed, instead of leaving the site's region total at whatever the
	// days after the install happened to see.
	unchanged := !opts.Force &&
		prev.Built &&
		prev.Render == siteRenderVersion &&
		!geoStale(prev.Geo, geoKey(opts)) &&
		prev.Size == fi.Size() &&
		prev.MTime == fi.ModTime().Unix()
	if unchanged {
		sum, err := summaryFromStateWithOpts(in, prev, opts.Today, opts.OutDir)
		if err == nil {
			return sum, false, nil
		}
		// state.json says "built" but the on-disk page is missing or
		// unreadable. Falling through here rebuilds the page from the
		// still-present raw input. Without this, a day whose page has been
		// lost (cleared web root, partial first run, -out change) would be
		// published as 0 DROP packets with a link to a 404 — the public
		// site would look like "no attacks" exactly when the data is
		// unavailable, which is the warning the index note already tries
		// to head off.
	}

	an := NewAnalyzer(in.Day, in.Day)
	if err := openAndConsume(an, in.Path, in.Day); err != nil {
		return SiteDaySummary{}, false, err
	}
	rep := an.Build(opts.TopN, geo, opts.MaskIP)
	// Detail pages live at <out>/d/<source>/<day>.html, so the index is two
	// levels up. A single ".." would resolve to <out>/d/index.html, which
	// does not exist.
	rep.BackLink = "../../index.html"
	rep.IsSiteDetail = true

	// The day's source and region sets are captured here, while the raw log
	// that produced them still exists. Once the collector prunes it, this is
	// the last chance: the published JSON carries only counts and a top N,
	// neither of which can be unioned across days.
	addrs := an.SourceAddrs()
	srcs := make([]uint64, 0, len(addrs))
	for _, addr := range addrs {
		srcs = append(srcs, sourceHash(addr))
	}
	sort.Slice(srcs, func(i, j int) bool { return srcs[i] < srcs[j] })
	factsPath := dayFactsPath(opts.StatePath, in.Source, in.Day)
	regions := an.Regions()
	if geo == nil {
		// A run without a geo source must not erase attribution an earlier
		// run derived. -force re-analyzes every cached day, and the raw log
		// ages out of the collector's cache, so the facts file is the last
		// copy of it. geoStale only protects the non-forced path (taking a
		// database away does not mark a day dirty); this covers the forced
		// one, which is what every deploy runs.
		if _, prevRegions, err := readDayFacts(factsPath); err == nil && len(prevRegions) > 0 {
			regions = prevRegions
			fmt.Fprintf(stdout, "site: %s/%s: no geo source; kept %d region(s) from the existing facts\n",
				in.Source, in.Day, len(regions))
		}
	}
	if err := writeDayFacts(factsPath, srcs, regions); err != nil {
		return SiteDaySummary{}, false, fmt.Errorf("write facts: %w", err)
	}

	dayDir := filepath.Join(opts.OutDir, "d", in.Source)
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		return SiteDaySummary{}, false, err
	}
	if err := writeJSONAtomic(filepath.Join(dayDir, in.Day+".json"), rep); err != nil {
		return SiteDaySummary{}, false, err
	}
	if err := writeHTMLAtomic(filepath.Join(dayDir, in.Day+".html"), rep); err != nil {
		return SiteDaySummary{}, false, err
	}

	prevDays[in.Day] = SiteDayState{
		Size:   fi.Size(),
		MTime:  fi.ModTime().Unix(),
		Built:  true,
		Path:   in.Path,
		Render: siteRenderVersion,
		Geo:    geoKey(opts),
	}

	return summaryFromReport(in, rep, opts.Today), true, nil
}

// rerenderPageOnlyDay rewrites a page-only day's HTML from the report JSON
// published beside it, but only when the state says the page came from a
// different template version. It reports whether it rewrote anything.
//
// The raw log is gone — that is what makes the day page-only — but the HTML
// is a pure function of d/<source>/<day>.json, which is still on disk. So a
// title or subtitle change can reach these days too, instead of leaving the
// oldest pages on a template nobody runs any more while the recent ones move
// on. The JSON is deliberately not rewritten: it was just read, its content is
// the day's only remaining record, and rewriting it would churn the file the
// next run parses for no change in bytes.
//
// Size, MTime, Path and Geo are carried over untouched so that a day whose raw
// log reappears is still rebuilt from the log rather than trusted from here.
func rerenderPageOnlyDay(opts *SiteOptions, state *SiteState, in siteInput) (bool, error) {
	var prev SiteDayState
	if days, ok := state.Days[in.Source]; ok {
		prev = days[in.Day]
	}
	if prev.Built && prev.Render == siteRenderVersion {
		return false, nil
	}

	b, err := os.ReadFile(in.Path)
	if err != nil {
		return false, err
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return false, fmt.Errorf("%s: %w", in.Path, err)
	}
	// A record written before the region columns were renamed is rewritten
	// in the current format, so the published d/ tree never mixes two
	// spellings of the same column. Only the format changes: the reader has
	// already mapped the old keys, and no number is recomputed.
	if rep.Schema < reportSchema {
		rep.Schema = reportSchema
		if err := writeJSONAtomic(in.Path, &rep); err != nil {
			return false, err
		}
	}
	// Same two fields processSiteDay sets before writing the page; the
	// published JSON carries them, and a page written by an older binary or
	// hand-assembled may not.
	rep.BackLink = "../../index.html"
	rep.IsSiteDetail = true
	var sb strings.Builder
	if err := renderHTML(&sb, &rep); err != nil {
		return false, err
	}
	htmlPath := filepath.Join(opts.OutDir, "d", in.Source, in.Day+".html")
	if err := writeFileAtomic(htmlPath, []byte(sb.String()), 0o644); err != nil {
		return false, err
	}

	next := SiteDayState{
		Size:   prev.Size,
		MTime:  prev.MTime,
		Built:  true,
		Path:   prev.Path,
		Render: siteRenderVersion,
		Geo:    prev.Geo,
	}
	if days, ok := state.Days[in.Source]; ok {
		days[in.Day] = next
	} else {
		state.Days[in.Source] = map[string]SiteDayState{in.Day: next}
	}
	return true, nil
}

// snapshot returns a deep copy of state for change detection.
func (s *SiteState) snapshot() SiteState {
	out := SiteState{Schema: s.Schema, History: s.History, Days: map[string]map[string]SiteDayState{}}
	for src, days := range s.Days {
		cp := map[string]SiteDayState{}
		for d, st := range days {
			cp[d] = st
		}
		out.Days[src] = cp
	}
	return out
}

// equal reports whether s and other are byte-equal at the JSON level. We
// compare by re-encoding to JSON because the in-memory maps have no
// stable iteration order.
func (s *SiteState) equal(other SiteState) bool {
	a, err := json.Marshal(s)
	if err != nil {
		return false
	}
	b, err := json.Marshal(&other)
	if err != nil {
		return false
	}
	return string(a) == string(b)
}

// summaryFromReport rebuilds a SiteDaySummary from a freshly built Report.
func summaryFromReport(in siteInput, rep *Report, today string) SiteDaySummary {
	asOf := ""
	if in.Day >= today {
		asOf = time.Now().UTC().Format(time.RFC3339)
	}
	return SiteDaySummary{
		AsOf:             asOf,
		Source:           in.Source,
		Day:              in.Day,
		Partial:          in.Day >= today,
		DropPkts:         rep.DropPkts,
		PassPkts:         rep.PassPkts,
		DropShare:        rep.DropShare,
		UniqueIPs:        rep.UniqueIPs,
		PeakHour:         rep.PeakHour,
		RestartsDetected: len(rep.Restarts),
		BudgetExhausted:  len(rep.BudgetExhausted) > 0,
		UnknownReasons:   len(rep.UnknownRsns) > 0,
		TopCategory:      topCategoryOf(rep),
	}
}

// summaryFromStateWithOpts rebuilds the summary used in index.json when a
// day's inputs are unchanged. The numeric totals come from the previously
// written JSON file (which is the source of truth on disk); we re-read it
// because state.json deliberately does not mirror report numbers.
//
// Returns an error when the JSON is missing or unparseable. The caller is
// expected to react by treating the day as dirty and rebuilding from the
// raw input — emitting a zero summary would publish 0 DROP packets with a
// link to a 404 page, which on a public "attack stats" site reads as "no
// attacks" right when the data is unavailable.
func summaryFromStateWithOpts(in siteInput, st SiteDayState, today, outDir string) (SiteDaySummary, error) {
	sum := SiteDaySummary{
		Source:  in.Source,
		Day:     in.Day,
		Partial: in.Day >= today,
	}
	path := filepath.Join(outDir, "d", in.Source, in.Day+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		return SiteDaySummary{}, fmt.Errorf("%s: %w", path, err)
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return SiteDaySummary{}, fmt.Errorf("%s: %w", path, err)
	}
	sum.DropPkts = rep.DropPkts
	sum.PassPkts = rep.PassPkts
	sum.DropShare = rep.DropShare
	sum.UniqueIPs = rep.UniqueIPs
	sum.PeakHour = rep.PeakHour
	sum.RestartsDetected = len(rep.Restarts)
	sum.BudgetExhausted = len(rep.BudgetExhausted) > 0
	sum.UnknownReasons = len(rep.UnknownRsns) > 0
	sum.TopCategory = topCategoryOf(&rep)
	return sum, nil
}

// summaryFromPage reads a SiteDaySummary directly from an on-disk detail
// page JSON. Used for PageOnly inputs: the raw log is gone (typically
// pruned by the collector's RETENTION_DAYS) but the day has already been
// analyzed and published, so the index can keep showing it without a raw
// rebuild.
//
// Both read errors are tagged errUnreadablePage: the day has no usable record
// left, which is what lets the caller drop it from the index instead of
// failing the run.
func summaryFromPage(in siteInput, today, outDir string) (SiteDaySummary, error) {
	sum := SiteDaySummary{
		Source:  in.Source,
		Day:     in.Day,
		Partial: in.Day >= today,
	}
	b, err := os.ReadFile(in.Path)
	if err != nil {
		return SiteDaySummary{}, fmt.Errorf("%w: %s: %w", errUnreadablePage, in.Path, err)
	}
	var rep Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return SiteDaySummary{}, fmt.Errorf("%w: %s: %w", errUnreadablePage, in.Path, err)
	}
	sum.DropPkts = rep.DropPkts
	sum.PassPkts = rep.PassPkts
	sum.DropShare = rep.DropShare
	sum.UniqueIPs = rep.UniqueIPs
	sum.PeakHour = rep.PeakHour
	sum.RestartsDetected = len(rep.Restarts)
	sum.BudgetExhausted = len(rep.BudgetExhausted) > 0
	sum.UnknownReasons = len(rep.UnknownRsns) > 0
	sum.TopCategory = topCategoryOf(&rep)
	return sum, nil
}

// topCategoryOf returns the leading category from a freshly built Report.
// Categories are sorted by exact DROP packets in analyze.go so the first
// row is the largest by design.
func topCategoryOf(rep *Report) string {
	if len(rep.Categories) == 0 {
		return ""
	}
	return rep.Categories[0].Category
}

// openAndConsume opens the (possibly gzipped) log and feeds it to the
// Analyzer. It centralizes the .gz suffix check that main.go also does.
func openAndConsume(an *Analyzer, path, day string) error {
	fh, err := os.Open(path)
	if err != nil {
		return err
	}
	defer fh.Close()
	var r io.Reader = fh
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(fh)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer gz.Close()
		r = gz
	}
	if err := an.Consume(r, day); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSONAtomic writes data as JSON via a sibling temp file then rename.
func writeJSONAtomic(path string, rep *Report) error {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b, 0o644)
}

// writeHTMLAtomic writes the rendered HTML page via a sibling temp file then rename.
func writeHTMLAtomic(path string, rep *Report) error {
	var sb strings.Builder
	if err := renderHTML(&sb, rep); err != nil {
		return err
	}
	return writeFileAtomic(path, []byte(sb.String()), 0o644)
}

// writeFileAtomic writes b to path via <path>.tmp.<pid> + os.Rename, so a
// concurrent reader never sees a half-written file.
func writeFileAtomic(path string, b []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// loadSiteState reads state.json from path. Missing file is not an error:
// the state is initialized empty. A corrupt file is reported and aborts the
// run to avoid silently rewriting away an inconsistent state.
func loadSiteState(path string) (*SiteState, error) {
	st := &SiteState{
		Schema: siteStateSchema,
		Days:   map[string]map[string]SiteDayState{},
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var loaded SiteState
	if err := json.Unmarshal(b, &loaded); err != nil {
		return nil, fmt.Errorf("%s: corrupt: %w", path, err)
	}
	if loaded.Days == nil {
		loaded.Days = map[string]map[string]SiteDayState{}
	}
	if loaded.Schema != siteStateSchema {
		return nil, fmt.Errorf("%s: state schema %d, expected %d (rerun with -force or delete state.json)", path, loaded.Schema, siteStateSchema)
	}
	return &loaded, nil
}

// saveSiteState writes state.json atomically.
func saveSiteState(path string, st *SiteState) error {
	st.Schema = siteStateSchema
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b, 0o644)
}
