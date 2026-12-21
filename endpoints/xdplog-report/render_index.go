package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"
	"time"
)

// siteTitle is the site's headline: the index page's <h1> and its og:title.
// The browser tab gets siteDocumentTitle instead — see there.
const siteTitle = "Invisible Server, Visible Attacks"

// siteDocumentTitle is the <title>: what a search result, a bookmark or a chat
// preview shows. It is deliberately not siteTitle, because the two answer
// different questions — a tab and a search snippet have room to say what the
// site is *about*, the heading above the fold does not.
const siteDocumentTitle = "Zero Trust in Action: Live Attacks on OpenNHP Servers"

// siteURL is the site's public origin, used only by the canonical, og:url and
// og:image tags. Those name the page to a crawler; the browser never fetches
// them, so an absolute URL in the head does not make the page reach off-host.
const siteURL = "https://stats.opennhp.org/"

// Outbound links in the subtitle. They are plain <a href> navigation, never
// fetched by the browser, and are the only absolute URLs besides siteURL that
// the self-containment test (selfContainedError) accepts, and only as an
// anchor's href.
const (
	projectURL = "https://opennhp.org"
	datasetURL = "https://github.com/OpenNHP/nhp-dataset"
)

// The description tag and its Open Graph twin. The on-page intro paragraph
// says "server" and this copy says "servers": one page reports one host
// today, and search and social copy is written for the whole deployment.
const (
	siteDescription   = "Real attack data from servers hidden by OpenNHP. Daily stats on port scans, SYN floods and probes silently dropped before they could connect."
	siteOGDescription = "Every scan and probe that hit our OpenNHP-protected servers, silently dropped before it could connect. Updated hourly."
)

// siteOGImage is the preview image social platforms show when the homepage is
// shared. It lives in the web root like every other static asset, and this
// constant is the one place that says so — note the file itself is not
// generated here and has to be deployed alongside the HTML.
const siteOGImage = siteURL + "og.png"

// indexPageData is the template input for the site's index.html.
type indexPageData struct {
	Summaries []SiteDaySummary
	Masked    bool
	SiteTitle string
	// ProjectURL and DatasetURL are the subtitle's outbound links.
	ProjectURL string
	DatasetURL string
	// DocTitle is the <title>, which is not SiteTitle; Descr and OGDescr are
	// the meta description and its Open Graph twin, SiteURL their canonical
	// origin and OGImage the social preview. All are static copy.
	DocTitle string
	Descr    string
	OGDescr  string
	SiteURL  string
	OGImage  string
	// TotalRaw is the un-formatted all-time DROP packet count, used as the
	// counter's data-total attribute; TotalDropPkts is the same number with
	// thousands separators, used as the counter's static fallback text.
	TotalRaw      uint64
	TotalDropPkts string
	// SinceDay is the earliest published day, already in YYYY-MM-DD. Empty
	// when there is nothing to publish, which suppresses the hero block.
	SinceDay string
	// TotalSources and TotalRegions are the all-time distinct source IPs
	// and regions — the same unions totalnumber.js exports as
	// NHP_TOTAL_ATTACK_SOURCE_IPS and NHP_TOTAL_ATTACK_REGIONS. Unlike the
	// packet total they cannot be reproduced from index.json (the per-day sets
	// behind them stay private, see facts.go), so the page's note says they
	// are unions. Zero hides the figure: no geo source means no regions, and
	// showing "0 regions" would read as "no attacks from anywhere".
	//
	// They are the union over every published day's own sets, plus whatever
	// the history snapshot stands in for (baseline): an address seen on ten
	// days is one attacker, and one seen in the snapshot's period and in the
	// live one is one attacker too.
	//
	// The region total is the union and nothing else. The snapshot's own
	// region count is never applied: regions are a closed set of ~250
	// codes both periods share almost entirely, so any arithmetic that
	// combines the two can only be wrong. See historyBaseline.
	//
	// A region is the ISO 3166-1 alpha-2 code the GeoIP database attributes
	// an address to: the two-letter codes the international standard assigns
	// to every country and area it lists. The exported constant is named for
	// that set too (NHP_TOTAL_ATTACK_REGIONS): the standard's list covers
	// dependencies and disputed areas as well, and a published figure called
	// a country count is a claim about them.
	TotalSources int
	TotalRegions int
	// HasHistory is true when the index carries rows published from the
	// history snapshot: the days the live site cannot produce. Those rows
	// have no detail page, and the page says so, because a reader who cannot
	// click a date deserves to know why.
	HasHistory bool
	// BaselineFromSnapshot is true when the snapshot's own source count
	// stands in for days whose per-day records are gone: it is added to the
	// union (an upper bound). The snapshot's region count is never applied.
	// See historyBaseline.
	BaselineFromSnapshot bool
	// SnapshotBelowFloor is true when the history snapshot lists days the
	// site does not publish, so its own count could not be applied: a
	// snapshot-level total cannot be split by day. Those days contribute
	// nothing to the two figures.
	SnapshotBelowFloor bool
	// NothingStandsIn is true when a published day contributed no source or
	// region data and the snapshot did not stand in for it.
	NothingStandsIn bool
	// BoundNote says which of the two figures is exact, an upper bound or a
	// lower bound. Empty when both are exact. totalnumber.js prints the same
	// sentence.
	BoundNote string
}

// renderIndex writes index.html, index.json, countup.js and totalnumber.js
// under opts.OutDir. The HTML pulls in no third-party resources — the two
// scripts it references are same-origin files this function writes, and the
// absolute URLs in its head are metadata a crawler reads, not subresources a
// browser fetches — and the JSON is the same data in machine-friendly form.
// Rows are sorted by day descending (most recent first), then by source name
// for ties.
//
// union carries the all-time source and region counts, computed by the
// caller from the per-day facts. They are passed in rather than recomputed
// here so the run can report the days that could not contribute.
//
// baseline is what the history snapshot adds on top of that union: the part
// of its own counts that covers the days whose per-day records are gone.
//
// hist is the history snapshot the caller loaded, if any. Its rows are
// already among the rows passed in; it is passed separately for the two
// things a row cannot carry: the counting start it names, and the baseline
// its period contributes to the source count.
func renderIndex(opts *SiteOptions, rows []SiteDaySummary, union factsUnion, baseline historyBaseline, hist *SiteHistory) error {
	ordered := append([]SiteDaySummary(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Day != ordered[j].Day {
			return ordered[i].Day > ordered[j].Day
		}
		return ordered[i].Source < ordered[j].Source
	})

	if err := writeIndexJSON(opts.OutDir, ordered); err != nil {
		return err
	}
	if err := writeCountUpJS(opts.OutDir); err != nil {
		return err
	}
	// The all-time total is the sum of every indexed row's exact DROP packet
	// count, so days whose raw log has already aged out of the collector's
	// cache keep counting as long as their detail page is still published.
	// Days below the -since floor never reach here, so they cannot inflate
	// the number either. A frozen day's row carries the snapshot's own
	// count, which is what keeps the total equal to the sum of index.json's
	// drop_pkts even with the snapshot's days in it.
	var total uint64
	for _, s := range ordered {
		total += s.DropPkts
	}
	// The counting start is the earliest day the site publishes, which is
	// what the rows say. The snapshot's own "since" is used when it names an
	// earlier day the site does count — a snapshot records what the page said,
	// which can be a day the site never published — but not when it names a
	// day below the publishing floor: that day is not published, so the site
	// does not count from it.
	var since string
	if len(ordered) > 0 {
		// Sorted newest-first, so the last row holds the earliest day. It is
		// already YYYY-MM-DD, which is the format the whole site uses.
		since = ordered[len(ordered)-1].Day
	}
	if hist != nil && hist.Since != "" && opts.publishesDay(hist.Since) {
		if since == "" || hist.Since < since {
			since = hist.Since
		}
	}
	// The source and region totals are the union over every published day's
	// own sets, plus what the snapshot stands in for the days whose records
	// are gone. The snapshot's own all-time counts are never added on top of
	// the union: the sum of two set sizes is at least their union, never at
	// most it, so that would count an address seen in both periods twice.
	//
	// The region total is the union and nothing else. The snapshot's own
	// region count is never applied -- regions are a closed set of ~250
	// codes that both periods share almost entirely, so the site's published
	// figure has to be the number of distinct region labels the geo source
	// produced over the published days, and nothing else can be merged into
	// it. See historyBaseline.
	totalSources := union.Sources + baseline.Sources
	totalRegions := union.Regions
	// The page explains the snapshot's rows only when there are any: a
	// snapshot whose days the live site produced has nothing of its own to
	// show, and the site's figures are then simply the union over the
	// published days.
	hasHistory := false
	for _, r := range ordered {
		if r.History {
			hasHistory = true
			break
		}
	}
	if err := writeTotalNumberJS(opts.OutDir, total, totalSources, totalRegions, since, baseline, hist, opts.GeoMMDB == "" && opts.GeoCSV == ""); err != nil {
		return err
	}
	return writeIndexHTML(opts.OutDir, indexPageData{
		Summaries:     ordered,
		Masked:        opts.MaskIP,
		SiteTitle:     siteTitle,
		ProjectURL:    projectURL,
		DatasetURL:    datasetURL,
		DocTitle:      siteDocumentTitle,
		Descr:         siteDescription,
		OGDescr:       siteOGDescription,
		SiteURL:       siteURL,
		OGImage:       siteOGImage,
		TotalRaw:      total,
		TotalDropPkts: groupThousands(total),
		SinceDay:      since,

		TotalSources:         totalSources,
		TotalRegions:         totalRegions,
		HasHistory:           hasHistory,
		BaselineFromSnapshot: baseline.Applied,
		SnapshotBelowFloor:   baseline.Unavailable,
		NothingStandsIn:      baseline.Missing && !baseline.Applied,
		BoundNote:            baseline.boundNote(),
	})
}

// groupThousands renders n with thousands separators ("1234567" becomes
// "1,234,567"). Hand-rolled rather than pulling in a formatting dependency for
// the two numbers a visitor sees on the site.
func groupThousands(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + len(s)/3)
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// group renders a number with thousands separators from a template. Counts
// reach the templates as several Go types (uint64 packet totals, int IP
// counts), so the value is adapted here instead of at every call site.
func group(v any) string {
	switch n := v.(type) {
	case uint64:
		return groupThousands(n)
	case int:
		if n < 0 {
			return strconv.Itoa(n)
		}
		return groupThousands(uint64(n))
	case int64:
		if n < 0 {
			return strconv.FormatInt(n, 10)
		}
		return groupThousands(uint64(n))
	case uint:
		return groupThousands(uint64(n))
	default:
		return fmt.Sprint(v)
	}
}

// sourceLabels maps a source directory name to what the site calls it in
// prose. "server" alone reads as a generic noun next to a table that is
// otherwise all dates and numbers — and every host in the fleet is a server,
// so the column answered no question. The JSON keeps the directory name:
// `source` is part of the published index.json contract and changing it would
// break anyone already parsing it.
var sourceLabels = map[string]string{
	"server": "nhp-server",
	"ac":     "nhp-ac",
}

// sourceLabel renders a source name for display, falling back to the raw
// name for any source added later.
func sourceLabel(name string) string {
	if label, ok := sourceLabels[name]; ok {
		return label
	}
	return name
}

// writeTotalNumberJS writes totalnumber.js: the all-time DROP packet total
// plus the all-time distinct source-IP and region counts, as plain
// JavaScript constants, so another site can show the same numbers with a
// <script src> tag and no JSON parsing.
//
// It is a sibling of index.json rather than a replacement for it. index.json
// stays the authoritative machine-readable artifact (one row per day, the
// packet total reproducible by summing drop_pkts); this file is the
// headline-figure answer for a consumer that wants the numbers and nothing
// else. Only the packet total is reproducible from index.json — the other two
// need per-day sets that cannot be published, see facts.go.
//
// Contents are a pure function of the summaries and the facts, so re-running
// the site build rewrites a byte-identical file and the daily cron stays a
// no-op.
func writeTotalNumberJS(outDir string, total uint64, sources, regions int, since string, baseline historyBaseline, hist *SiteHistory, noGeo bool) error {
	body := totalNumberJS(total, sources, regions, since, baseline, hist, noGeo)
	return writeFileAtomic(outDir+"/totalnumber.js", []byte(body), 0o644)
}

// totalNumberJS renders the export. since is empty when nothing is published;
// the constants are still emitted (as 0) so a consumer's <script src> never
// 404s and leave a dangling reference.
//
// The third constant is the number of regions: distinct ISO 3166-1 alpha-2
// codes, which are not all countries.
//
// hist is the history snapshot, when there is one, and baseline is what it
// contributes on top of the union the site computed from the per-day facts.
// They do not change the numbers — the caller has already added them — but
// they change what the numbers mean, and a consumer reading this file has to
// be told.
//
// noGeo says this run had no geo source at all, so a region total of 0 means
// "nothing was attributed", not "attacked from nowhere". The file says so, in
// a comment that deliberately does not spell any constant's name out in full.
func totalNumberJS(total uint64, sources, regions int, since string, baseline historyBaseline, hist *SiteHistory, noGeo bool) string {
	var b strings.Builder
	b.WriteString("// Generated by endpoints/xdplog-report site. Do not edit by hand.\n")
	b.WriteString("// Attack (DROP) packets silently dropped by the nhp-server XDP ingress\n")
	b.WriteString("// filter, summed over every day this site publishes. Same number the\n")
	b.WriteString("// homepage hero shows; index.json is the row-level source of truth.\n")
	b.WriteString("//\n")
	if hist != nil {
		b.WriteString("// The total spans two periods: the days a saved history snapshot\n")
		b.WriteString("// froze contribute their own counts, and the days published since\n")
		b.WriteString("// add theirs on top.\n")
		b.WriteString("//\n")
	}
	b.WriteString("// The next two are unions, not sums: an address or region seen on\n")
	b.WriteString("// ten days is counted once. Private/reserved sources are excluded,\n")
	b.WriteString("// and a source the GeoLite2 database cannot place belongs to no\n")
	b.WriteString("// region, so it raises the source count only.\n")
	if hist != nil {
		b.WriteString("// The union covers every published day, the snapshot's days included:\n")
		b.WriteString("// an address seen in the snapshot's period and in the live one is\n")
		b.WriteString("// one attacker, counted once.\n")
	}
	if baseline.Applied {
		b.WriteString("// Days whose per-day records are gone are covered by the snapshot's\n")
		b.WriteString("// own source count instead. It is added to the union, which can\n")
		b.WriteString("// count an address seen in both periods twice. The snapshot's region\n")
		b.WriteString("// count is not used: the region total is the union over the\n")
		b.WriteString("// published days and nothing else.\n")
	}
	if baseline.Unavailable {
		b.WriteString("// The history snapshot lists days before the publishing floor, so\n")
		b.WriteString("// its own count could not be applied: a snapshot-level total cannot\n")
		b.WriteString("// be split by day. Those days contribute nothing to the two figures\n")
		b.WriteString("// above.\n")
	}
	if baseline.Missing && !baseline.Applied {
		b.WriteString("// A published day whose per-day records are gone contributes no\n")
		b.WriteString("// source or region data and nothing stands in for it.\n")
	}
	if note := baseline.boundNote(); note != "" {
		b.WriteString("// " + note + "\n")
	}
	if since != "" {
		fmt.Fprintf(&b, "// Counting starts: %s (UTC).\n", since)
	}
	// The comment never spells a constant out in full: the deploy gate greps
	// each one by name, and a second match would hand it two lines.
	b.WriteString("// The last constant counts regions: distinct ISO 3166-1 alpha-2 codes.\n")
	if regions == 0 && noGeo {
		b.WriteString("// No GeoIP database was available to this run, so no source was\n")
		b.WriteString("// attributed to a region; a zero here is \"not measured\", not\n")
		b.WriteString("// \"attacked from nowhere\".\n")
	}
	fmt.Fprintf(&b, "var NHP_TOTAL_ATTACK_BLOCKED = %d;\n", total)
	fmt.Fprintf(&b, "var NHP_TOTAL_ATTACK_SOURCE_IPS = %d;\n", sources)
	fmt.Fprintf(&b, "var NHP_TOTAL_ATTACK_REGIONS = %d;\n", regions)
	return b.String()
}

// writeCountUpJS writes the homepage counter's script next to index.html. Its
// contents are a compile-time constant, so re-running the site build rewrites
// a byte-identical file.
func writeCountUpJS(outDir string) error {
	return writeFileAtomic(outDir+"/countup.js", []byte(countUpJS), 0o644)
}

// countUpJS is the homepage counter animation, served same-origin from the
// site root and allowed by the nginx vhost's `script-src 'self'`. It animates
// every element carrying data-total: the packet total, source IPs and
// regions.
//
// Progressive enhancement: the hero span in index.html already contains the
// real formatted total, so with JavaScript disabled, blocked by an older CSP,
// or under prefers-reduced-motion the number simply reads as static text.
// The script only rewinds it to 0 and counts up.
const countUpJS = `(function () {
  "use strict";
  var reduce = window.matchMedia &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var animate = !(reduce || typeof requestAnimationFrame !== "function");

  var DURATION = 2500;
  function easeOutExpo(t) {
    return t === 1 ? 1 : 1 - Math.pow(2, -10 * t);
  }

  function countUp(el) {
    var target = parseInt(el.getAttribute("data-total"), 10);
    if (!isFinite(target) || target <= 0) return;
    var final = el.textContent;

    function run() {
      var start = null;
      function frame(now) {
        if (start === null) start = now;
        var p = Math.min((now - start) / DURATION, 1);
        el.textContent = Math.round(target * easeOutExpo(p))
          .toLocaleString("en-US");
        if (p < 1) {
          requestAnimationFrame(frame);
        } else {
          // Land on the server-rendered text, never on a rounded float.
          el.textContent = final;
        }
      }
      requestAnimationFrame(frame);
    }

    // The hero sits above the fold, but observe anyway: on a short viewport
    // the animation should start when the counter is seen, not at page load.
    if (typeof IntersectionObserver !== "function") {
      run();
      return;
    }
    var io = new IntersectionObserver(function (entries) {
      for (var i = 0; i < entries.length; i++) {
        if (!entries[i].isIntersecting) continue;
        io.disconnect();
        run();
        return;
      }
    }, { threshold: 0.4 });
    io.observe(el);
  }

  var els = document.querySelectorAll("[data-total]");
  if (animate) for (var n = 0; n < els.length; n++) countUp(els[n]);

  // Live refresh of the hero total. totalnumber.js is re-injected as a
  // same-origin script (CSP allows script-src 'self' but not fetch); it
  // declares its constants with var so a second load is not a SyntaxError.
  var hero = document.getElementById("total-attacks");
  var stamp = document.getElementById("live-updated");
  var shown = hero ? parseInt(hero.getAttribute("data-total"), 10) : NaN;
  function show(to) {
    if (to === shown) return;
    var from = shown;
    shown = to;
    hero.setAttribute("data-total", String(to));
    if (reduce || to < from || typeof requestAnimationFrame !== "function") {
      hero.textContent = to.toLocaleString("en-US");
      return;
    }
    var t0 = null;
    function step(now) {
      if (t0 === null) t0 = now;
      var p = Math.min((now - t0) / 1200, 1);
      hero.textContent = Math.round(from + (to - from) * easeOutExpo(p))
        .toLocaleString("en-US");
      if (p < 1) requestAnimationFrame(step);
    }
    requestAnimationFrame(step);
  }
  function refresh() {
    var s = document.createElement("script");
    s.src = "totalnumber.js?ts=" + Date.now();
    s.onload = function () {
      var v = window.NHP_TOTAL_ATTACK_BLOCKED;
      if (typeof v === "number" && isFinite(v) && v >= 0) {
        show(v);
        if (stamp) stamp.textContent = "live counter updated " +
          new Date().toISOString().slice(11, 19) + " UTC";
      }
      if (s.parentNode) s.parentNode.removeChild(s);
    };
    s.onerror = function () { if (s.parentNode) s.parentNode.removeChild(s); };
    document.head.appendChild(s);
  }
  if (hero && isFinite(shown)) setInterval(refresh, 30000);
})();
`

// writeIndexJSON writes index.json atomically.
func writeIndexJSON(outDir string, summaries []SiteDaySummary) error {
	// Marshal an empty slice rather than a nil one: json.MarshalIndent writes
	// nil as `null`, and the contract is a JSON array. A consumer doing
	// `for (const row of data)` gets a TypeError on null, which on an empty
	// site would look like a broken deploy rather than "no days yet".
	rows := summaries
	if rows == nil {
		rows = []SiteDaySummary{}
	}
	body, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return writeFileAtomic(outDir+"/index.json", body, 0o644)
}

// writeIndexHTML executes the index template and writes index.html atomically.
func writeIndexHTML(outDir string, data indexPageData) error {
	var sb strings.Builder
	if err := htmlIndex.Execute(&sb, data); err != nil {
		return err
	}
	return writeFileAtomic(outDir+"/index.html", []byte(sb.String()), 0o644)
}

// siteFlag is one status chip in the index table's Flags column. The label
// and class are plain data; the template emits the markup so html/template
// escapes them in place. No raw template.HTML is ever built here.
type siteFlag struct {
	Label string
	Class string
}

// flagsFor returns the chips for one day's summary, in display order. An empty
// result renders as an em dash placeholder in the template.
//
// The history chip comes first: it is the one that changes how the row is
// read, because a frozen day has no detail page to click.
func flagsFor(s SiteDaySummary) []siteFlag {
	var out []siteFlag
	if s.History {
		out = append(out, siteFlag{Label: "history", Class: "tag-info"})
	}
	if s.Partial {
		label := "partial"
		if t, err := time.Parse(time.RFC3339, s.AsOf); err == nil {
			label = "in progress · updated " + t.UTC().Format("15:04") + " UTC"
		}
		out = append(out, siteFlag{Label: label, Class: "tag-warn"})
	}
	if s.BudgetExhausted {
		out = append(out, siteFlag{Label: "budget", Class: "tag-warn"})
	}
	if s.RestartsDetected > 0 {
		out = append(out, siteFlag{Label: "restart", Class: "tag-info"})
	}
	if s.UnknownReasons {
		out = append(out, siteFlag{Label: "unknown", Class: "tag-info"})
	}
	return out
}

// htmlIndex is the index page template. It loads no third-party resource: the
// only subresources are the two same-origin scripts this generator writes —
// countup.js, the hero counter, and totalnumber.js, whose NHP_TOTAL_ATTACK_BLOCKED
// binding the homepage loads for itself, so a reader (or another script on the
// page) can quote the same total the hero shows — and the nginx vhost allows
// them via `script-src 'self'`. The absolute URLs in <head> are canonical/og
// metadata naming the page's own origin; a crawler reads them, the browser
// never fetches them. The visual language mirrors the per-day detail page so
// visitors see the same nav and styling on both.
var htmlIndex = template.Must(template.New("htmlIndex").Funcs(template.FuncMap{
	"pct": pc,
	"dayLink": func(s SiteDaySummary) string {
		return "d/" + s.Source + "/" + s.Day + ".html"
	},
	"sourceLabel": sourceLabel,
	"flags":       flagsFor,
	"group":       group,
}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.DocTitle}}</title>
<meta name="description" content="{{.Descr}}">
<link rel="canonical" href="{{.SiteURL}}">
<meta property="og:title" content="{{.SiteTitle}}">
<meta property="og:description" content="{{.OGDescr}}">
<meta property="og:url" content="{{.SiteURL}}">
<meta property="og:type" content="website">
<meta property="og:image" content="{{.OGImage}}">
<meta name="twitter:card" content="summary_large_image">
<script src="countup.js" defer></script>
<script src="./totalnumber.js" defer></script>
<style>
:root{--fg:#1f2328;--muted:#656d76;--line:#d0d7de;--chip:#f6f8fa;--accent:#cf222e;--accent2:#0969da;--warn-bg:#fff8e1;--warn-fg:#7c5e16;--info-bg:#ddf4ff;--info-fg:#0969da}
*{box-sizing:border-box}
body{margin:0;padding:32px 20px 64px;font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",Helvetica,Arial,sans-serif;color:var(--fg);background:var(--chip)}
main{max-width:1100px;margin:0 auto;background:#fff;border:1px solid var(--line);border-radius:12px;padding:28px 32px;box-shadow:0 1px 3px rgba(0,0,0,.05)}
h1{margin:0 0 4px;font-size:26px;letter-spacing:-.01em}
h2{margin:32px 0 10px;font-size:18px;border-bottom:1px solid var(--line);padding-bottom:6px}
header p{margin:0}
ul{margin:8px 0 16px;padding-left:22px}
code{font:12.5px/1.4 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;background:var(--chip);padding:1px 5px;border-radius:4px}
.tablewrap{overflow-x:auto}
table{width:100%;border-collapse:collapse;margin:6px 0 22px;font-variant-numeric:tabular-nums}
th,td{padding:6px 8px;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}
th{font-size:11.5px;text-transform:uppercase;letter-spacing:.05em;color:var(--muted);background:var(--chip);white-space:nowrap}
td.num,th.num{text-align:right}
/* Day, top category and peak hour are single tokens a reader scans down the
   column; letting them break mid-value (2026-10-<wbr>19) made every row two
   lines tall. nowrap pushes the width onto the table instead, and the wrapper
   scrolls when the sum exceeds the viewport. */
td.nowrap{white-space:nowrap}
.muted{color:var(--muted)}
.tag{display:inline-block;font-size:11.5px;padding:1px 6px;border-radius:8px;margin-right:3px;background:var(--chip);color:var(--muted)}
.tag-warn{background:var(--warn-bg);color:var(--warn-fg)}
.tag-info{background:var(--info-bg);color:var(--info-fg)}
a{color:var(--accent2);text-decoration:none}
a:hover{text-decoration:underline}
.note{border-left:3px solid var(--line);background:var(--chip);padding:10px 14px;border-radius:6px;margin:18px 0;color:var(--muted);font-size:13px}
/* Hero counter. The label says "packets" because that is what DropPkts
   counts — the daily table calls the same number "DROP packets (exact)" and
   the detail pages "Attack (DROP) packets"; calling it attacks would
   overstate what a dropped packet is. The three figures (packets, source IPs,
   regions) sit side by side with the label under each. They are green
   rather than the red accent so they read as attacks stopped, not as a
   current alert, and deliberately do not use tabular-nums: the digits change
   width while counting and a fixed advance makes them jitter. */
.hero{margin:26px 0 8px;text-align:center}
.hero-label{font-size:11.5px;text-transform:uppercase;letter-spacing:.08em;color:var(--muted)}
.hero-num{font-size:48px;font-weight:700;line-height:1.15;letter-spacing:-.02em;color:#1a7f37;animation:hero-in .9s cubic-bezier(.16,1,.3,1) both}
.hero-stats{display:flex;flex-wrap:wrap;justify-content:center;align-items:flex-start;gap:12px 56px}
.hero-stat{text-align:center}
.hero-stat .hero-label{margin-top:4px}
@keyframes hero-in{from{opacity:0;transform:translateY(12px) scale(.97)}to{opacity:1;transform:none}}
@media (prefers-reduced-motion:reduce){.hero-num{animation:none}}
footer{margin-top:34px;padding-top:14px;border-top:1px solid var(--line);color:var(--muted);font-size:12px}
@media print{body{background:#fff;padding:0}main{border:0;box-shadow:none;padding:0}}
</style>
</head>
<body>
<main>
<header>
<h1>{{.SiteTitle}}</h1>
<p class="muted">A live log of every scan and probe that hit our <a href="{{.ProjectURL}}" rel="noopener">OpenNHP</a>-protected server and was silently dropped before it could connect. Updated hourly. All raw log files are archived in the <a href="{{.DatasetURL}}" rel="noopener">nhp-dataset</a> repository for research purposes.</p>
</header>

{{if .SinceDay}}
<section class="hero" aria-label="All-time attack totals">
<div class="hero-stats">
<div class="hero-stat">
<div><span class="hero-num" id="total-attacks" data-total="{{.TotalRaw}}">{{.TotalDropPkts}}</span></div>
<div class="hero-label">Attack packets blocked</div>
<div class="muted" id="live-updated"></div>
</div>
{{if .TotalSources}}<div class="hero-stat">
<div><span class="hero-num" id="total-sources" data-total="{{.TotalSources}}">{{group .TotalSources}}</span></div>
<div class="hero-label">Source IPs</div>
</div>{{end}}
{{if .TotalRegions}}<div class="hero-stat">
<div><span class="hero-num" id="total-regions" data-total="{{.TotalRegions}}">{{group .TotalRegions}}</span></div>
<div class="hero-label">Regions</div>
</div>{{end}}
</div>
</section>
{{end}}

<p class="note">
{{if .SinceDay}}Since {{.SinceDay}}. {{end}}Days are UTC. Click a row to open the detail page.
{{if .Masked}}Source IPs on the detail pages are truncated to <code>a.b.c.x</code> (IPv4) and the first 48 bits (IPv6).{{else}}
Source IPs on the detail pages are <strong>not</strong> masked.
{{end}}
tcp/22 scans never reach the host's NIC and are not counted. During deploys or restarts the XDP filter is detached and the gap shows as missing minutes, not as zero attacks.
Regions follow the international standard ISO 3166-1: the two-letter codes it assigns to every country and area it lists, which is what the GeoIP database attributes an address to. The figure counts the regions the attacking addresses were attributed to &mdash; not the attackers, and not the addresses.
{{if .HasHistory}}Rows tagged <span class="tag tag-info">history</span> come from a saved snapshot of this page: the days the collector no longer has a log for. They have no detail page. The source IP and region totals are unions over the published days, so an address seen on ten days &mdash; or in the snapshot's period and in the one since &mdash; is counted once. {{if .SnapshotBelowFloor}}The snapshot also lists days before the publishing floor, so its own count cannot be applied &mdash; a snapshot-level total cannot be split by day &mdash; and those days contribute nothing to the two figures. {{end}}{{end}}
{{if .BaselineFromSnapshot}}For the days whose per-day records are gone the snapshot's own source count stands in: it is added to the union, which can count an address seen in both periods twice. Its region count is not used &mdash; the region total is the union over the published days. {{end}}{{if .NothingStandsIn}}A published day whose per-day records are gone contributes no source or region data and nothing stands in for it. {{end}}{{.BoundNote}}
</p>

<h2>Daily index</h2>
<div class="tablewrap">
<table>
<thead><tr><th>Day (UTC)</th><th>Source</th><th class="num">DROP packets (exact)</th><th class="num">Share</th><th class="num">Unique sources</th><th>Top category</th><th>Peak hour</th><th>Flags</th></tr></thead>
<tbody>
{{range $s := .Summaries}}<tr>
<td class="nowrap">{{if $s.History}}{{$s.Day}}{{else}}<a href="{{dayLink $s}}">{{$s.Day}}</a>{{end}}</td>
<td>{{sourceLabel $s.Source}}</td>
<td class="num">{{$s.DropPkts}}</td>
<td class="num">{{pct $s.DropShare}}</td>
<td class="num">{{$s.UniqueIPs}}</td>
<td class="nowrap">{{$s.TopCategory}}</td>
<td class="nowrap">{{$s.PeakHour}}</td>
<td>{{if flags $s}}{{range flags $s}}<span class="tag {{.Class}}">{{.Label}}</span>{{end}}{{else}}<span class="muted">&mdash;</span>{{end}}</td>
</tr>{{end}}
</tbody>
</table>
</div>

<footer>
Generated offline by <code>endpoints/xdplog-report site</code>. Each row links to a per-day report built from the day's <code>nhp_server_xdp-YYYY-MM-DD.log</code> file pulled from the relay cron.
{{if .HasHistory}}Rows marked <span class="tag tag-info">history</span> come from a <code>history.json</code> snapshot generated by <code>xdplog-report history</code>; they have no detail page. {{end}}
</footer>
</main>
</body>
</html>
`))
