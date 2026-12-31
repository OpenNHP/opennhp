package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const testDeny = `# our own infrastructure
203.0.113.10  10.0.1.10
198.51.100.20 10.0.1.20
10.0.1.0/24
169.254.0.0/16
host:.opennhp.org
re:\bi-[0-9a-f]{17}\b
`

const testRemovals = `# removal requests
192.0.2.7
198.51.100.128/25
`

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeGz(t *testing.T, dir, name, body string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, dir, name, buf.String())
}

func readGz(t *testing.T, path string) string {
	t.Helper()
	rc, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var sb strings.Builder
	buf := make([]byte, 32*1024)
	for {
		n, err := rc.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return sb.String()
}

// records decodes a published file the way a consumer of a .jsonl.gz file
// would: every non-empty line must be exactly one JSON object whose values
// are all strings.
func records(t *testing.T, body string) []map[string]string {
	t.Helper()
	var out []map[string]string
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if line == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			t.Fatalf("line is not valid JSON: %q", line)
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		var raw map[string]json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			t.Fatalf("line is not a JSON object: %v", err)
		}
		if raw == nil {
			t.Fatal("line is JSON null, not an object")
		}
		if _, err := dec.Token(); err != io.EOF {
			t.Fatalf("line carries data after the JSON object: %v", err)
		}
		rec := make(map[string]string, len(raw))
		for k, v := range raw {
			if len(v) == 0 || v[0] != '"' {
				t.Fatalf("key %q has a non-string value %s", k, v)
			}
			var val string
			if err := json.Unmarshal(v, &val); err != nil {
				t.Fatalf("key %q: %v", k, err)
			}
			rec[k] = val
		}
		out = append(out, rec)
	}
	return out
}

// runExportOK runs an export and fails the test if it refuses.
func runExportOK(t *testing.T, in, day, outDir, dir string, extra ...string) string {
	t.Helper()
	args := append([]string{
		"-in", in, "-day", day, "-out", outDir,
		"-own", filepath.Join(dir, "deny.txt"),
		"-removals", filepath.Join(dir, "removals.txt"),
	}, extra...)
	var out bytes.Buffer
	if err := runExport(args, &out); err != nil {
		t.Fatalf("export: %v", err)
	}
	return out.String()
}

func setup(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	writeFile(t, dir, "deny.txt", testDeny)
	writeFile(t, dir, "removals.txt", testRemovals)
	return dir
}

// realLines are lines in the exact shape nhp-serverd writes.
var realLines = []string{
	"00:00:01 server.opennhp.org [NHP-DROP] REASON=TCP_SYN_SCAN SRC=198.51.100.77 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=44001 DPT=443 RELAY=0",
	"00:00:02 server.opennhp.org [NHP-PASS] REASON=NHP_DEFAULT SRC=2001:db8::1 DST=2001:db8::2 LEN=128 PROTO=UDP SPT=62201 DPT=62206 RELAY=1",
	"00:00:05 server.opennhp.org [NHP-DROP] REASON=UDP_SHORT SRC=2001:db8::1 DST=2001:db8::2 LEN=28 PROTO=UDP SPT=62201 DPT=62206 RELAY=0",
	"00:00:03 server.opennhp.org [NHP-DROP] REASON=UDP_OTHER SRC=2001:0db8:0000:0000:0000:0000:0000:0002 DST=203.0.113.10 LEN=40 PROTO=UDP SPT=53 DPT=53 RELAY=0",
	"00:00:04 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=::ffff:192.0.2.55 DST=203.0.113.10 LEN=40 PROTO=TCP SPT=1 DPT=2 RELAY=0",
	"00:01:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_SYN_SCAN WINDOW=60s PKTS=120 LOGGED=12 TOTAL=1000",
	"00:02:00 server.opennhp.org [NHP-SCAN] WINDOW=60s KIND=SRC SRC=198.51.100.77 PKTS=99",
	"00:02:00 server.opennhp.org [NHP-SCAN] WINDOW=60s KIND=PORT PROTO=TCP DPT=443 PKTS=99",
	"00:02:00 server.opennhp.org [NHP-SCAN] WINDOW=60s KIND=TOTAL UNIQ_SRC=3 UNIQ_PORT=2 PKTS=99 LRU=0",
}

func TestExportSanitizesRealLines(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-01.log.gz", strings.Join(realLines, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-01", outDir, dir)

	body := readGz(t, filepath.Join(outDir, "2026-11-01.jsonl.gz"))
	if strings.Contains(body, "opennhp.org") {
		t.Fatal("hostname survived sanitization")
	}
	if strings.Contains(body, `"DST"`) {
		t.Fatal("DST token survived sanitization")
	}
	if strings.Contains(body, `"PASS"`) {
		t.Fatal("a PASS event survived sanitization")
	}
	recs := records(t, body)
	if len(recs) != 8 {
		t.Fatalf("got %d records, want 8 (9 lines minus the PASS event)", len(recs))
	}
	var srcs []string
	events := map[string]int{}
	kinds := map[string]bool{}
	for _, r := range recs {
		if r["component"] != "nhp-server" {
			t.Errorf("component id is %q, want nhp-server", r["component"])
		}
		if !parseClock(r["time"]) {
			t.Errorf("time is %q", r["time"])
		}
		events[r["event"]]++
		if r["event"] == "SCAN" {
			kinds[r["KIND"]] = true
		}
		if r["event"] == "STAT" && r["VERDICT"] != "DROP" {
			t.Errorf("VERDICT = %q, want DROP", r["VERDICT"])
		}
		if _, ok := r["DST"]; ok {
			t.Error("a DST key survived sanitization")
		}
		if src := r["SRC"]; src != "" {
			srcs = append(srcs, src)
		}
		text, rule := recordText(mustLine(t, r))
		if rule != "" {
			t.Errorf("record does not decode (%s)", rule)
		} else if _, err := parseLine(text); err != nil {
			t.Errorf("record no longer parses as a log line: %v", err)
		}
	}
	if events["DROP"] != 4 || events["STAT"] != 1 || events["SCAN"] != 3 || len(events) != 3 {
		t.Errorf("events = %v", events)
	}
	if !kinds["SRC"] || !kinds["PORT"] || !kinds["TOTAL"] {
		t.Errorf("scan kinds = %v", kinds)
	}
	want := []string{
		"198.51.100.77", // IPv4 verbatim
		"2001:db8::1",   // compressed IPv6 verbatim
		"2001:0db8:0000:0000:0000:0000:0000:0002", // expanded IPv6 verbatim
		"::ffff:192.0.2.55",                       // IPv4-mapped verbatim
		"198.51.100.77",                           // the SCAN line's source
	}
	if len(srcs) != len(want) {
		t.Fatalf("sources = %v, want %v", srcs, want)
	}
	for i := range want {
		if srcs[i] != want[i] {
			t.Errorf("source %d = %q, want %q", i, srcs[i], want[i])
		}
	}
}

// mustLine re-encodes a decoded record; it exists so the round trip is
// exercised through the same encoder the exporter writes with.
func mustLine(t *testing.T, rec map[string]string) string {
	t.Helper()
	f := []string{rec["time"], rec["component"], "[NHP-" + rec["event"] + "]"}
	if m := rec["marker"]; m != "" {
		f = append(f, m)
	}
	keys := make([]string, 0, len(rec))
	for k := range rec {
		if k != "time" && k != "component" && k != "event" && k != "marker" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		f = append(f, k+"="+rec[k])
	}
	line, err := encodeRecord(f)
	if err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	return line
}

func TestExportDropsOwnAndRemovedSources(t *testing.T) {
	dir := setup(t)
	lines := []string{
		"00:00:01 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=203.0.113.10 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"00:00:02 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=10.0.1.55 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"00:00:03 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=169.254.169.254 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"00:00:04 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=192.0.2.7 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"00:00:05 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.200 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"00:00:06 server.opennhp.org [NHP-SCAN] WINDOW=60s KIND=SRC SRC=203.0.113.10 PKTS=5",
		"00:00:07 server.opennhp.org [NHP-SCAN] WINDOW=60s KIND=SRC SRC=192.0.2.7 PKTS=5",
		"00:00:08 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.77 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
	}
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-02.log.gz", strings.Join(lines, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-02", outDir, dir)

	body := readGz(t, filepath.Join(outDir, "2026-11-02.jsonl.gz"))
	kept := records(t, body)
	if len(kept) != 1 || kept[0]["SRC"] != "198.51.100.77" {
		t.Fatalf("want exactly the one third-party record, got %v", kept)
	}

	raw, err := os.ReadFile(filepath.Join(outDir, "2026-11-02.manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var man exportManifest
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	if man.RecordCount != 1 || man.Files[0].Records != 1 {
		t.Errorf("record counts = %d/%d, want 1/1", man.RecordCount, man.Files[0].Records)
	}
	joined := strings.Join(man.Redactions, "\n")
	if !strings.Contains(joined, "4 line(s) dropped: source address is one of our own") {
		t.Errorf("own-drop count missing from redactions: %q", joined)
	}
	if !strings.Contains(joined, "3 line(s) dropped: source address is on the removal list") {
		t.Errorf("removal-drop count missing from redactions: %q", joined)
	}
}

func TestExportBudgetLineKeepsOnlyByteCount(t *testing.T) {
	dir := setup(t)
	line := "00:00:09 server.opennhp.org [NHP-STAT] EVENT_LOG_BUDGET_EXHAUSTED BYTES=67108864: per-packet lines suppressed for the rest of the day; the per-class totals continue"
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-03.log.gz", line+"\n")
	outDir := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-03", outDir, dir)

	body := strings.TrimSpace(readGz(t, filepath.Join(outDir, "2026-11-03.jsonl.gz")))
	want := `{"time":"00:00:09","component":"nhp-server","event":"STAT","marker":"EVENT_LOG_BUDGET_EXHAUSTED","BYTES":"67108864"}`
	if body != want {
		t.Fatalf("budget record = %q, want %q", body, want)
	}
	text, rule := recordText(body)
	if rule != "" {
		t.Fatalf("budget record does not decode (%s)", rule)
	}
	if _, err := parseLine(text); err != nil {
		t.Fatalf("sanitized budget line no longer parses: %v", err)
	}
}

func TestExportStrictRefusesUnparsedLines(t *testing.T) {
	dir := setup(t)
	lines := []string{
		"00:00:01 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.77 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=1 DPT=2 RELAY=0",
		"not a log line at all",
		"00:00:02 server.opennhp.org [NHP-NEW] REASON=TCP_OTHER SRC=198.51.100.78",
		"00:00:03 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.79 PAYLOAD=hello",
	}
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-04.log.gz", strings.Join(lines, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	err := runExport([]string{
		"-in", in, "-day", "2026-11-04", "-out", outDir,
		"-own", filepath.Join(dir, "deny.txt"),
		"-removals", filepath.Join(dir, "removals.txt"),
	}, &bytes.Buffer{})
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitValidation {
		t.Fatalf("want a validation refusal (exit 3), got %v", err)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Fatalf("refused export left %d file(s) behind", len(entries))
	}
}

func TestExportCheckRejectsLeakedOutput(t *testing.T) {
	dir := setup(t)
	bad := strings.Join([]string{
		`{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"203.0.113.10","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:02","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
	}, "\n") + "\n"
	in := writeGz(t, dir, "2026-11-05.jsonl.gz", bad)

	err := runExport([]string{
		"-check", "-in", in, "-day", "2026-11-05",
		"-own", filepath.Join(dir, "deny.txt"),
		"-removals", filepath.Join(dir, "removals.txt"),
	}, &bytes.Buffer{})
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitValidation {
		t.Fatalf("want a validation refusal (exit 3), got %v", err)
	}
	if !strings.Contains(err.Error(), "line 1 violates rule own-address") {
		t.Errorf("error should name the line and the rule, got %q", err)
	}
	if strings.Contains(err.Error(), "203.0.113.10") {
		t.Errorf("error echoed the leaked address: %q", err)
	}

	// A hostname in any position is refused too, by the text rules.
	hostLeak := writeGz(t, dir, "2026-11-06.jsonl.gz",
		`{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`+"\n"+
			`{"time":"00:00:02","component":"i-0123456789abcdef0","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.78","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`+"\n")
	err = runExport([]string{
		"-check", "-in", hostLeak, "-day", "2026-11-06",
		"-own", filepath.Join(dir, "deny.txt"),
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "line 2 violates rule") {
		t.Fatalf("instance id should be refused, got %v", err)
	}
}

// TestExportNeverPublishesPassEvents pins the rule that a PASS line never
// reaches the published file, whatever its reason and whatever it carries.
// A knock-shaped datagram on the knock port is logged as
// [NHP-PASS] REASON=NHP_DEFAULT, and that includes the knocks of people who
// legitimately use the demo: they are third parties, so the own-address and
// removal lists cannot catch them, and the export would otherwise publish
// their addresses and the times they knocked as attack telemetry.
func TestExportNeverPublishesPassEvents(t *testing.T) {
	dir := setup(t)
	lines := []string{
		"00:00:01 server.opennhp.org [NHP-PASS] REASON=NHP_DEFAULT SRC=198.51.100.77 DST=203.0.113.10 LEN=128 PROTO=UDP SPT=62201 DPT=62206 RELAY=0",
		"00:00:02 server.opennhp.org [NHP-PASS] REASON=NHP_RELAY SRC=198.51.100.78 DST=203.0.113.10 LEN=128 PROTO=UDP SPT=62201 DPT=62206 RELAY=1",
		"00:00:03 server.opennhp.org [NHP-PASS] REASON=KNOCK_ADMITTED SRC=198.51.100.79 DST=203.0.113.10 LEN=128 PROTO=UDP SPT=62201 DPT=62206 RELAY=0",
		"00:00:04 server.opennhp.org [NHP-PASS] REASON=SSH_RELAY SRC=198.51.100.80 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=44001 DPT=22 RELAY=1",
		"00:00:05 server.opennhp.org [NHP-PASS] REASON=DHCP_CLIENT SRC=198.51.100.81 DST=203.0.113.10 LEN=300 PROTO=UDP SPT=67 DPT=68 RELAY=0",
		// A PASS reason this exporter has never seen, carrying a key it does
		// not know: still dropped, and not counted as an unparsed line.
		"00:00:06 server.opennhp.org [NHP-PASS] REASON=SOMETHING_NEW SRC=198.51.100.82 PAYLOAD=hello",
		// A PASS line from one of our own addresses is a PASS drop too.
		"00:00:07 server.opennhp.org [NHP-PASS] REASON=NHP_DEFAULT SRC=203.0.113.10 DST=203.0.113.10 LEN=128 PROTO=UDP SPT=1 DPT=2 RELAY=0",
		"00:00:08 server.opennhp.org [NHP-DROP] REASON=TCP_SYN_SCAN SRC=198.51.100.90 DST=203.0.113.10 LEN=60 PROTO=TCP SPT=44001 DPT=443 RELAY=0",
	}
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-10.log.gz", strings.Join(lines, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-10", outDir, dir)

	body := readGz(t, filepath.Join(outDir, "2026-11-10.jsonl.gz"))
	if strings.Contains(body, `"PASS"`) {
		t.Fatal("a PASS event was exported")
	}
	kept := records(t, body)
	if len(kept) != 1 || kept[0]["SRC"] != "198.51.100.90" {
		t.Fatalf("want exactly the one DROP record, got %v", kept)
	}

	raw, err := os.ReadFile(filepath.Join(outDir, "2026-11-10.manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var man exportManifest
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	if man.RecordCount != 1 || man.Files[0].Records != 1 {
		t.Errorf("record counts = %d/%d, want 1/1", man.RecordCount, man.Files[0].Records)
	}
	joined := strings.Join(man.Redactions, "\n")
	if !strings.Contains(joined, "7 line(s) dropped: PASS events are never exported") {
		t.Errorf("PASS-drop count missing from redactions: %q", joined)
	}
}

// TestExportCheckRejectsPassEvents pins the second pass: a file that carries
// a PASS event (an older exporter's output, a hand edit) is refused before
// it can be committed.
func TestExportCheckRejectsPassEvents(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "2026-11-11.jsonl.gz", strings.Join([]string{
		`{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:02","component":"nhp-server","event":"PASS","REASON":"NHP_DEFAULT","SRC":"198.51.100.78","LEN":"60","PROTO":"UDP","SPT":"1","DPT":"2","RELAY":"0"}`,
	}, "\n")+"\n")

	err := runExport([]string{
		"-check", "-in", in, "-day", "2026-11-11",
		"-own", filepath.Join(dir, "deny.txt"),
		"-removals", filepath.Join(dir, "removals.txt"),
	}, &bytes.Buffer{})
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitValidation {
		t.Fatalf("want a validation refusal (exit 3), got %v", err)
	}
	if !strings.Contains(err.Error(), "line 2 violates rule pass-event") {
		t.Errorf("error should name the line and the rule, got %q", err)
	}
	if strings.Contains(err.Error(), "198.51.100.78") {
		t.Errorf("error echoed the address: %q", err)
	}
}

// TestExportWritesJSONLines pins what the .jsonl.gz file name promises: every
// line is one JSON object, and a plain log line in a file that is about to be
// committed is refused rather than published under a JSON Lines name.
func TestExportWritesJSONLines(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-17.log.gz", strings.Join(realLines, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-17", outDir, dir)

	body := readGz(t, filepath.Join(outDir, "2026-11-17.jsonl.gz"))
	if recs := records(t, body); len(recs) != 8 {
		t.Fatalf("got %d JSON records, want 8", len(recs))
	}
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			t.Fatalf("line is not a JSON object: %q", line)
		}
		if strings.Contains(line, "\\u") {
			t.Errorf("line escapes a character the exporter never writes: %q", line)
		}
	}
	// The file name is part of the contract: the manifest must name it, and
	// the dataset's v1.0 schema only accepts YYYY-MM-DD.jsonl.gz.
	man, _ := readManifest(t, filepath.Join(outDir, "2026-11-17.manifest.json"))
	if man.Files[0].Name != "2026-11-17.jsonl.gz" || man.RecordUnit != "log_line" {
		t.Errorf("manifest files[0]/record_unit = %q/%q", man.Files[0].Name, man.RecordUnit)
	}
}

// TestExportCheckRejectsNonRecords pins the second pass's reading of a
// published file: only a record this exporter could have written is accepted.
func TestExportCheckRejectsNonRecords(t *testing.T) {
	dir := setup(t)
	good := `{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`
	cases := []struct {
		name, line, rule string
	}{
		{"plain log line", "00:00:01 nhp-server [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.77 LEN=60", "not-json-object"},
		{"json array", `["00:00:01","nhp-server","DROP"]`, "not-json-object"},
		{"truncated", `{"time":"00:00:01","component":"nhp-server"`, "not-json-object"},
		{"two objects", good + good, "trailing-data"},
		{"duplicate key", `{"time":"00:00:01","component":"nhp-server","event":"DROP","SRC":"198.51.100.77","SRC":"203.0.113.10"}`, "duplicate-key"},
		{"number value", `{"time":"00:00:01","component":"nhp-server","event":"DROP","LEN":60}`, "non-string-value"},
		{"null value", `{"time":"00:00:01","component":"nhp-server","event":"DROP","LEN":null}`, "non-string-value"},
		{"object value", `{"time":"00:00:01","component":"nhp-server","event":"DROP","LEN":{"n":60}}`, "non-string-value"},
		{"missing event", `{"time":"00:00:01","component":"nhp-server","REASON":"TCP_OTHER"}`, "missing-field"},
		{"unknown tag", `{"time":"00:00:01","component":"nhp-server","event":"NEW"}`, "unknown-tag"},
		{"marker on a drop", `{"time":"00:00:01","component":"nhp-server","event":"DROP","marker":"EVENT_LOG_BUDGET_EXHAUSTED"}`, "bad-marker"},
		{"unknown key", `{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","PAYLOAD":"hello"}`, "unknown-key:PAYLOAD"},
		{"dst key", `{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","DST":"198.51.100.1"}`, "dst-token"},
		{"removed address", `{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"192.0.2.7"}`, "removed-address"},
		{"other component id", `{"time":"00:00:01","component":"i-0123456789abcdef0","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77"}`, "component-id"},
		// An instance id hidden behind a JSON escape is still the instance id.
		{"escaped instance id", `{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"i-\u0030123456789abcdef0","SRC":"198.51.100.77"}`, "own-re:"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := writeGz(t, dir, "2026-11-18.jsonl.gz", good+"\n"+c.line+"\n")
			err := runExport([]string{
				"-check", "-in", in, "-day", "2026-11-18",
				"-own", filepath.Join(dir, "deny.txt"),
				"-removals", filepath.Join(dir, "removals.txt"),
			}, &bytes.Buffer{})
			var ee *exitError
			if !errors.As(err, &ee) || ee.code != exitValidation {
				t.Fatalf("want a validation refusal (exit 3), got %v", err)
			}
			if !strings.Contains(err.Error(), "line 2 violates rule "+c.rule) {
				t.Errorf("error = %q, want line 2 rule %s", err, c.rule)
			}
			for _, leak := range []string{"198.51.100.77", "192.0.2.7", "203.0.113.10", "hello"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("error echoed %q: %q", leak, err)
				}
			}
		})
	}
}

// TestExportReExportsRecordsAndDropsPassRecords pins the re-export path's
// input: an already-published file is decoded, run through the same rules,
// and a PASS record in it is dropped like a PASS line in a raw log.
func TestExportReExportsRecordsAndDropsPassRecords(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "2026-11-19.jsonl.gz", strings.Join([]string{
		`{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:02","component":"nhp-server","event":"PASS","REASON":"NHP_DEFAULT","SRC":"198.51.100.78","LEN":"60","PROTO":"UDP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:03","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"192.0.2.7","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:04","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.79","LEN":"60"`,
	}, "\n")+"\n")
	outDir := filepath.Join(dir, "out")
	err := runExport([]string{
		"-in", in, "-day", "2026-11-19", "-out", outDir,
		"-own", filepath.Join(dir, "deny.txt"),
		"-removals", filepath.Join(dir, "removals.txt"),
	}, &bytes.Buffer{})
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitValidation {
		t.Fatalf("a record that does not decode must refuse the day, got %v", err)
	}

	// Without the truncated line the same file exports, and the PASS record
	// and the removed address are gone.
	writeGz(t, dir, "2026-11-19.jsonl.gz", strings.Join([]string{
		`{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"198.51.100.77","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:02","component":"nhp-server","event":"PASS","REASON":"NHP_DEFAULT","SRC":"198.51.100.78","LEN":"60","PROTO":"UDP","SPT":"1","DPT":"2","RELAY":"0"}`,
		`{"time":"00:00:03","component":"nhp-server","event":"DROP","REASON":"TCP_OTHER","SRC":"192.0.2.7","LEN":"60","PROTO":"TCP","SPT":"1","DPT":"2","RELAY":"0"}`,
	}, "\n")+"\n")
	runExportOK(t, in, "2026-11-19", outDir, dir)
	recs := records(t, readGz(t, filepath.Join(outDir, "2026-11-19.jsonl.gz")))
	if len(recs) != 1 || recs[0]["SRC"] != "198.51.100.77" || recs[0]["time"] != "00:00:01" {
		t.Fatalf("re-export = %v", recs)
	}
}
