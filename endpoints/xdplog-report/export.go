package main

import (
	"bufio"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// exportCollectorVersion names the sanitization rules the file was produced
// with. Bump the "sanitization vN" part whenever a rule changes, so a reader
// can tell which transformations a given file went through.
const exportCollectorVersion = "xdplog-report export; sanitization v3"

// exitValidation is the exit code for a fail-closed refusal: the output was
// deleted and nothing must be uploaded. It is distinct from 1 (a usage or I/O
// error) so the publisher can tell "the data is not safe to publish" from
// "the run broke".
const exitValidation = 3

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func validationError(format string, args ...any) error {
	return &exitError{code: exitValidation, err: fmt.Errorf(format, args...)}
}

// Value kinds accepted per key. Anything else is refused rather than
// published: a new field in a future build may carry something we have not
// looked at, and this exporter's whole job is to not publish what it has not
// looked at.
const (
	valEnum = "enum"
	valUint = "uint"
	valSecs = "secs"
	valAddr = "addr"
)

var (
	enumRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	secsRe = regexp.MustCompile(`^[0-9]+s$`)

	eventKeys = map[string]string{
		"REASON": valEnum, "SRC": valAddr, "DST": valAddr, "LEN": valUint,
		"PROTO": valEnum, "SPT": valUint, "DPT": valUint, "RELAY": valUint,
	}
	// PASS is listed only so that nhpTag() can tell a PASS event apart from
	// an unknown tag; the sanitizer drops every PASS line whole (R0 in
	// sanitizer.line) and the validator refuses one in a file on disk.
	allowedKeys = map[string]map[string]string{
		"PASS": eventKeys,
		"DROP": eventKeys,
		"STAT": {
			"VERDICT": valEnum, "REASON": valEnum, "WINDOW": valSecs,
			"PKTS": valUint, "LOGGED": valUint, "TOTAL": valUint,
		},
		"SCAN": {
			"WINDOW": valSecs, "KIND": valEnum, "SRC": valAddr, "PROTO": valEnum,
			"DPT": valUint, "PKTS": valUint, "UNIQ_SRC": valUint,
			"UNIQ_PORT": valUint, "LRU": valUint,
		},
	}
)

// valueOK reports whether v is a well-formed value for the given kind.
func valueOK(kind, v string) bool {
	switch kind {
	case valEnum:
		return enumRe.MatchString(v)
	case valUint:
		_, err := strconv.ParseUint(v, 10, 64)
		return err == nil
	case valSecs:
		return secsRe.MatchString(v)
	case valAddr:
		_, err := netip.ParseAddr(v)
		return err == nil
	}
	return false
}

// nhpTag returns the tag name of an "[NHP-xxx]" field.
func nhpTag(f string) (string, bool) {
	if !strings.HasPrefix(f, "[NHP-") || !strings.HasSuffix(f, "]") {
		return "", false
	}
	tag := f[len("[NHP-") : len(f)-1]
	if _, ok := allowedKeys[tag]; !ok {
		return "", false
	}
	return tag, true
}

// isBudgetLine reports whether a STAT line is the per-packet budget marker.
// parseLine recognizes it positionally (f[3]), so the marker token has to
// survive sanitization as a single token in the same place (in a published
// record it becomes the "marker" key).
func isBudgetLine(tag string, f []string) bool {
	return tag == "STAT" && len(f) > 3 && f[3] == budgetMarker
}

// budgetToken keeps only "BYTES=<n>" from the budget line's first value token.
// The daemon writes "BYTES=<n>: <free text>", and the free text is not
// something this exporter has read.
func budgetToken(tok string) (string, bool) {
	if !strings.HasPrefix(tok, "BYTES=") {
		return "", false
	}
	v := tok[len("BYTES="):]
	n := 0
	for n < len(v) && v[n] >= '0' && v[n] <= '9' {
		n++
	}
	if n == 0 {
		return "", false
	}
	return "BYTES=" + v[:n], true
}

// sanitizer applies R1-R7 to one line at a time.
type sanitizer struct {
	id      string
	own     *denySet
	removal *denySet
}

// line returns the sanitized fields, or a non-empty drop reason. A non-nil
// error means the line could not be judged at all, which is a hard failure:
// the caller must not publish a file it could not fully account for.
func (s *sanitizer) line(f []string) (out []string, drop string, err error) {
	if len(f) < 3 || !parseClock(f[0]) {
		return nil, "unparsed", nil
	}
	tag, ok := nhpTag(f[2])
	if !ok {
		return nil, "unparsed", nil
	}
	// R0: no PASS event is ever exported. An allowed packet on the knock
	// port is written for every knock-shaped datagram, which includes the
	// knocks of people who legitimately use the demo — they are third
	// parties, so no deny list can tell them from anybody else, and
	// publishing their addresses (and the times they knocked) as attack
	// telemetry in a repository whose history keeps them would be wrong.
	// The tag alone decides: a PASS line this exporter has never seen is
	// dropped too, and its contents are never looked at.
	if tag == "PASS" {
		return nil, "pass", nil
	}
	// R1: the component id is our own hostname and is on every line. Replace
	// it unconditionally, so the result does not depend on the deny list
	// knowing that hostname.
	out = append(out, f[0], s.id, f[2])

	if isBudgetLine(tag, f) {
		// R5: keep the positional marker and the byte count, drop the rest.
		out = append(out, f[3])
		if len(f) > 4 {
			tok, ok := budgetToken(f[4])
			if !ok {
				return nil, "unparsed", nil
			}
			out = append(out, tok)
		}
		return out, "", nil
	}

	keys := allowedKeys[tag]
	for _, tok := range f[3:] {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" {
			return nil, "unparsed", nil // R6
		}
		kind, known := keys[k]
		if !known {
			return nil, "unparsed", nil // R6
		}
		switch k {
		case "DST":
			continue // R2: the destination is always this host's own address
		case "SRC":
			a, err := netip.ParseAddr(v)
			if err != nil {
				return nil, "unparsed", nil
			}
			a = a.Unmap()
			if s.own.Contains(a) {
				return nil, "own", nil // R3
			}
			if s.removal.Contains(a) {
				return nil, "removal", nil // R4
			}
		}
		if !valueOK(kind, v) {
			return nil, "unparsed", nil // R6
		}
		out = append(out, tok) // R7: kept verbatim, including the source address
	}
	return out, "", nil
}

// exportCounts is the accounting the validator's conservation check needs.
type exportCounts struct {
	in, out          int
	unparsed, own    int
	removal, pass    int
	budgetTextFixups int
}

func (c exportCounts) dropped() int { return c.unparsed + c.own + c.removal + c.pass }

// openLog opens a plain or gzipped log file for reading.
func openLog(path string) (io.ReadCloser, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".gz") {
		return fh, nil
	}
	gz, err := gzip.NewReader(fh)
	if err != nil {
		fh.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &gzReadCloser{gz: gz, fh: fh}, nil
}

type gzReadCloser struct {
	gz *gzip.Reader
	fh *os.File
}

func (g *gzReadCloser) Read(p []byte) (int, error) { return g.gz.Read(p) }
func (g *gzReadCloser) Close() error {
	err := g.gz.Close()
	if e := g.fh.Close(); err == nil {
		err = e
	}
	return err
}

// ---- manifest ----

type manifestFile struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Records int    `json:"records"`
}

type manifestSig struct {
	File      string `json:"file"`
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"key_id"`
}

// exportManifest is the nhp-dataset v1.0 manifest. The field set is closed
// (the schema sets additionalProperties: false), so nothing else may be added
// — in particular no own address, no host path and no deny-list content.
type exportManifest struct {
	ManifestVersion  string         `json:"manifest_version"`
	VendorID         string         `json:"vendor_id"`
	Date             string         `json:"date"`
	SchemaVersion    string         `json:"schema_version"`
	Components       []string       `json:"components"`
	Coverage         string         `json:"coverage"`
	Flags            []string       `json:"flags"`
	RecordUnit       string         `json:"record_unit"`
	RecordCount      int            `json:"record_count"`
	Files            []manifestFile `json:"files"`
	CollectorVersion string         `json:"collector_version"`
	Redactions       []string       `json:"redactions"`
	Signature        *manifestSig   `json:"signature"`
	GeneratedAtUTC   string         `json:"generated_at_utc"`
}

// loadSignKey reads a PKCS#8 PEM ed25519 private key.
func loadSignKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, fmt.Errorf("%s: not a PEM block", path)
	}
	key, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ed, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an ed25519 private key", path)
	}
	return ed, nil
}

// publicKeyPEM renders the matching public key as a PEM SPKI block, the form
// nhp-dataset expects in vendors/<vendor>/signing-key.pub.
func publicKeyPEM(key ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// writeGzip writes deterministic gzip output: no name, no timestamp, a fixed
// OS byte and a fixed compression level, so the same input always produces the
// same bytes (which is what makes a re-export a no-op instead of a new commit).
// lines are published records: one JSON object per line (encodeRecord).
func writeGzip(path string, lines []string) (int64, string, error) {
	var buf strings.Builder
	for _, l := range lines {
		buf.WriteString(l)
		buf.WriteByte('\n')
	}
	fh, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, "", err
	}
	zw, err := gzip.NewWriterLevel(fh, gzip.BestCompression)
	if err != nil {
		fh.Close()
		return 0, "", err
	}
	zw.Header.OS = 255
	if _, err = io.WriteString(zw, buf.String()); err != nil {
		zw.Close()
		fh.Close()
		return 0, "", err
	}
	if err = zw.Close(); err != nil {
		fh.Close()
		return 0, "", err
	}
	if err = fh.Close(); err != nil {
		return 0, "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, "", err
	}
	sum := sha256.Sum256(raw)
	return int64(len(raw)), hex.EncodeToString(sum[:]), nil
}

// runExport implements the `export` subcommand.
func runExport(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	check := fs.Bool("check", false, "validate -in against the deny lists and exit; produce nothing")
	in := fs.String("in", "", "raw or already-sanitized log file (.log or .log.gz)")
	day := fs.String("day", "", "the UTC day of -in, YYYY-MM-DD")
	out := fs.String("out", "", "staging directory for <day>.jsonl.gz and <day>.manifest.json")
	ownPath := fs.String("own", "", "deny file listing our own addresses, hostnames and identifiers (required)")
	removalsPath := fs.String("removals", "", "optional removals file: addresses whose owner asked to be left out")
	id := fs.String("id", "nhp-server", "constant written in place of the log's component id")
	component := fs.String("component", "nhp-server", "manifest components[0]")
	vendor := fs.String("vendor", "opennhp", "manifest vendor_id")
	signKeyPath := fs.String("sign-key", "", "optional PKCS#8 PEM ed25519 key; signs the manifest")
	signPubOut := fs.String("sign-pub-out", "", "optional path to write the signing key's public half (PEM)")
	maxBytes := fs.Int64("max-bytes", 50<<20, "refuse to publish a compressed file larger than this")
	strict := fs.Bool("strict", true, "refuse the day when any line could not be parsed")
	since := fs.String("since", defaultSiteSince, "earliest day to export, YYYY-MM-DD (empty disables the floor)")
	incomplete := fs.Bool("incomplete", false, "the input is not known to be the whole day: force coverage=partial")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *in == "" {
		return fmt.Errorf("-in is required")
	}
	own, err := loadDenySet(*ownPath, true)
	if err != nil {
		return err
	}
	removal, err := loadDenySet(*removalsPath, false)
	if err != nil {
		return err
	}
	if *check {
		return runExportCheck(*in, *day, *id, own, removal, stdout)
	}
	if *day == "" {
		return fmt.Errorf("-day is required")
	}
	if _, err = time.Parse("2006-01-02", *day); err != nil {
		return fmt.Errorf("-day %q: %w", *day, err)
	}
	if *since != "" && *day < *since {
		return validationError("day %s is before the publishing floor %s", *day, *since)
	}
	if got, ok := dateFromFilename(filepath.Base(*in)); ok && got != *day {
		return validationError("-day %s does not match the date in the file name (%s)", *day, got)
	}
	if *out == "" {
		return fmt.Errorf("-out is required")
	}
	if err = os.MkdirAll(*out, 0o700); err != nil {
		return err
	}

	dataPath := filepath.Join(*out, *day+".jsonl.gz")
	manifestPath := filepath.Join(*out, *day+".manifest.json")
	sigPath := filepath.Join(*out, *day+".sig")
	cleanup := func() {
		os.Remove(dataPath)
		os.Remove(manifestPath)
		os.Remove(sigPath)
	}

	lines, counts, err := sanitizeFile(*in, &sanitizer{id: *id, own: own, removal: removal})
	if err != nil {
		cleanup()
		return err
	}
	if counts.out+counts.dropped() != counts.in {
		cleanup()
		return validationError("count conservation failed: in=%d out=%d dropped=%d", counts.in, counts.out, counts.dropped())
	}
	if *strict && counts.unparsed > 0 {
		cleanup()
		return validationError("%d line(s) could not be parsed; refusing to publish the day", counts.unparsed)
	}

	// The flags come from the sanitized text, so a day is described by what is
	// actually published rather than by what the raw log contained. -incomplete
	// adds what the text cannot show: that the caller knows this file is not
	// the whole day.
	flags, coverage, err := dayFlags(lines, *day, *incomplete)
	if err != nil {
		cleanup()
		return err
	}

	size, sum, err := writeGzip(dataPath, lines)
	if err != nil {
		cleanup()
		return err
	}
	if size > *maxBytes {
		cleanup()
		return validationError("compressed size %d exceeds -max-bytes %d", size, *maxBytes)
	}

	man := exportManifest{
		ManifestVersion: "1.0", VendorID: *vendor, Date: *day, SchemaVersion: "v1.0",
		Components: []string{*component}, Coverage: coverage, Flags: flags,
		RecordUnit: "log_line", RecordCount: counts.out,
		Files: []manifestFile{{
			Name: filepath.Base(dataPath), SHA256: sum, Bytes: size, Records: counts.out,
		}},
		CollectorVersion: exportCollectorVersion,
		Redactions:       redactionNotes(*id, counts),
		GeneratedAtUTC:   time.Now().UTC().Format(time.RFC3339),
	}
	// raw is reused by both manifest marshals below; key, pemBytes and err
	// are declared here so nothing in the signing block shadows the
	// function's own err.
	var (
		raw      []byte
		key      ed25519.PrivateKey
		pemBytes []byte
	)
	if *signKeyPath != "" {
		key, err = loadSignKey(*signKeyPath)
		if err != nil {
			cleanup()
			return err
		}
		pub := key.Public().(ed25519.PublicKey)
		idSum := sha256.Sum256(pub)
		man.Signature = &manifestSig{
			File: filepath.Base(sigPath), Algorithm: "ed25519",
			KeyID: hex.EncodeToString(idSum[:]),
		}
		raw, err = marshalManifest(man)
		if err != nil {
			cleanup()
			return err
		}
		if err = os.WriteFile(sigPath, ed25519.Sign(key, raw), 0o600); err != nil {
			cleanup()
			return err
		}
		if *signPubOut != "" {
			pemBytes, err = publicKeyPEM(key)
			if err != nil {
				cleanup()
				return err
			}
			// Owner-only, like every other file this subcommand writes: the
			// public half is copied into the dataset repository by hand, so
			// nothing on this host needs to read it as another user.
			if err = os.WriteFile(*signPubOut, pemBytes, 0o600); err != nil {
				cleanup()
				return err
			}
		}
	}
	raw, err = marshalManifest(man)
	if err != nil {
		cleanup()
		return err
	}
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		cleanup()
		return err
	}

	// Independent second pass over what is actually on disk.
	if err := validateExported(dataPath, *id, own, removal); err != nil {
		cleanup()
		return err
	}

	fmt.Fprintf(stdout, "sha256=%s records=%d flags=%s coverage=%s bytes=%d\n",
		sum, counts.out, strings.Join(flags, ","), coverage, size)
	return nil
}

func marshalManifest(m exportManifest) ([]byte, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func redactionNotes(id string, c exportCounts) []string {
	return []string{
		fmt.Sprintf("component id replaced with the constant %q", id),
		"DST token removed from every event line",
		fmt.Sprintf("%d line(s) dropped: PASS events are never exported (they carry legitimate clients' addresses)", c.pass),
		fmt.Sprintf("%d line(s) dropped: source address is one of our own", c.own),
		fmt.Sprintf("%d line(s) dropped: source address is on the removal list", c.removal),
		"free text after EVENT_LOG_BUDGET_EXHAUSTED BYTES=<n> removed",
		"each record is one JSON object per line; every value is a string",
		"source addresses are NOT redacted: full IPv4 and IPv6 source addresses are published (see nhp-dataset PRIVACY.md)",
	}
}

// sanitizeFile reads a log file and returns the sanitized records (one JSON
// object per line) plus the accounting. An I/O or over-long-line failure is an
// error, not a silent truncation.
//
// The input is either the daemon's raw log or an already-published file — the
// re-export path falls back to the published day once the raw cache has aged
// out. A line that starts with "{" can only be a published record (a log line
// starts with a clock), so it is decoded and run through the same rules; one
// that does not decode is counted as unparsed, which under -strict refuses the
// day.
func sanitizeFile(path string, s *sanitizer) ([]string, exportCounts, error) {
	var c exportCounts
	rc, err := openLog(path)
	if err != nil {
		return nil, c, err
	}
	defer rc.Close()

	var lines []string
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if strings.HasPrefix(line, "{") {
			var rule string
			if fields, rule = decodeRecord(line); rule != "" {
				c.in++
				c.unparsed++
				continue
			}
		}
		c.in++
		out, drop, err := s.line(fields)
		if err != nil {
			return nil, c, err
		}
		switch drop {
		case "":
			rec, err := encodeRecord(out)
			if err != nil {
				return nil, c, err
			}
			c.out++
			lines = append(lines, rec)
		case "own":
			c.own++
		case "removal":
			c.removal++
		case "pass":
			c.pass++
		default:
			c.unparsed++
		}
	}
	if err := sc.Err(); err != nil {
		return nil, c, fmt.Errorf("%s: %w", path, err)
	}
	return lines, c, nil
}

// dayFlags derives the manifest coverage/flags from the published records.
//
// incomplete is the one thing the records cannot show. The analyzer can only
// see a restart or an exhausted event-log budget inside the file it was
// given; it cannot see that the file stops before the day does — a log copied
// while the daemon was still writing it ends mid-day and looks exactly like a
// quiet last hour. A caller that knows its input is not known to be the whole
// day (the publisher's raw cache was never confirmed against the server
// after the day ended) passes -incomplete, and the day is published as
// partial instead of complete.
//
// The manifest's flag vocabulary is left alone: "partial" and "restart" are
// the values this exporter has always written, and the manifest schema is
// closed, so there is nowhere to record *why* the day is partial.
func dayFlags(lines []string, day string, incomplete bool) ([]string, string, error) {
	var text strings.Builder
	for _, l := range lines {
		t, rule := recordText(l)
		if rule != "" {
			return nil, "", validationError("a published record does not decode (%s); refusing to publish the day", rule)
		}
		text.WriteString(t)
		text.WriteByte('\n')
	}
	an := NewAnalyzer("", "")
	if err := an.Consume(strings.NewReader(text.String()), day); err != nil {
		return nil, "", err
	}
	rep := an.Build(1, nil, false)
	if rep.BadLines > 0 {
		return nil, "", validationError("%d sanitized line(s) do not parse; refusing to publish the day", rep.BadLines)
	}
	var flags []string
	if len(rep.Restarts) > 0 || len(rep.BudgetExhausted) > 0 || incomplete {
		flags = append(flags, "partial")
	}
	if len(rep.Restarts) > 0 {
		flags = append(flags, "restart")
	}
	coverage := "complete"
	if len(flags) > 0 {
		coverage = "partial"
	}
	if flags == nil {
		flags = []string{}
	}
	return flags, coverage, nil
}
