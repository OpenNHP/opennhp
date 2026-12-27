package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// validateExported is the independent second pass. It reads only the file on
// disk and the deny lists — nothing from the sanitizer's own run — and it
// reports the line number and the rule that failed, never the line itself,
// because the whole point of the check is that the file may contain something
// that must not be echoed into a log or a CI transcript.
//
// The checks, in order of how much they would have cost us:
//
//  1. every line is one JSON object record (decodeRecord), it parses, its
//     component id is the constant and it is not a PASS event (none is ever
//     exported);
//  2. every token is a known key of that tag with a well-formed value, and no
//     DST token survived;
//  3. no address token falls in the own or removal set;
//  4. no host:/re:/address text rule matches anywhere in the line.
func validateExported(path, id string, own, removal *denySet) error {
	rc, err := openLog(path)
	if err != nil {
		return err
	}
	defer rc.Close()

	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	lineNo := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		lineNo++
		if rule, ok := validateLine(line, id, own, removal); !ok {
			return validationError("%s: line %d violates rule %s", filepath.Base(path), lineNo, rule)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// validateLine returns the violated rule name, if any.
func validateLine(line, id string, own, removal *denySet) (string, bool) {
	// The file is JSON Lines: a line that is not a record this exporter could
	// have written is refused before anything else is looked at.
	f, rule := decodeRecord(line)
	if rule != "" {
		return rule, false
	}
	if len(f) < 3 || !parseClock(f[0]) {
		return "unparsed", false
	}
	if f[1] != id {
		return "component-id", false
	}
	tag, ok := nhpTag(f[2])
	if !ok {
		return "unknown-tag", false
	}
	// A PASS event in a file that is about to be committed means the file
	// did not come from this exporter's current rules (an older build, a
	// hand edit), so it is refused rather than published.
	if tag == "PASS" {
		return "pass-event", false
	}
	text := strings.Join(f, " ")
	if _, err := parseLine(text); err != nil {
		return "unparseable", false
	}

	if isBudgetLine(tag, f) {
		if len(f) > 5 {
			return "budget-free-text", false
		}
		if len(f) == 5 {
			if _, ok := budgetToken(f[4]); !ok {
				return "budget-free-text", false
			}
		}
	} else {
		keys := allowedKeys[tag]
		for _, tok := range f[3:] {
			k, v, ok := strings.Cut(tok, "=")
			if !ok || k == "" {
				return "malformed-token", false
			}
			kind, known := keys[k]
			if !known {
				return "unknown-key:" + k, false
			}
			if k == "DST" {
				return "dst-token", false
			}
			if !valueOK(kind, v) {
				return "bad-value:" + k, false
			}
			if k == "SRC" {
				a, err := netip.ParseAddr(v)
				if err != nil {
					return "bad-value:SRC", false
				}
				a = a.Unmap()
				if own.Contains(a) {
					return "own-address", false
				}
				if removal.Contains(a) {
					return "removed-address", false
				}
			}
		}
	}

	// The text rules run over the decoded fields, so an address or a hostname
	// hidden behind a JSON escape is scanned as the text it decodes to.
	if rule := own.textViolation(text); rule != "" {
		return "own-" + rule, false
	}
	if rule := removal.textViolation(text); rule != "" {
		return "removal-" + rule, false
	}
	return "", true
}

// runExportCheck implements `export -check`: validate a file that is about to
// be committed, without producing anything. When a manifest sits beside it,
// the file's size, digest and record count must match what the manifest
// claims, so a stale or hand-edited manifest cannot be published either.
func runExportCheck(in, day, id string, own, removal *denySet, stdout io.Writer) error {
	if err := validateExported(in, id, own, removal); err != nil {
		return err
	}
	if day == "" {
		day, _ = dateFromFilename(filepath.Base(in))
	}
	if day == "" {
		return fmt.Errorf("-day is required when the file name carries no date")
	}
	manifestPath := filepath.Join(filepath.Dir(in), day+".manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stdout, "ok records=unknown (no manifest beside %s)\n", filepath.Base(in))
			return nil
		}
		return err
	}
	var man exportManifest
	if err = json.Unmarshal(raw, &man); err != nil {
		return validationError("%s: not valid JSON", filepath.Base(manifestPath))
	}
	if man.Date != day {
		return validationError("%s: manifest date does not match the file", filepath.Base(manifestPath))
	}
	if len(man.Files) != 1 || man.Files[0].Name != filepath.Base(in) {
		return validationError("%s: manifest does not describe %s", filepath.Base(manifestPath), filepath.Base(in))
	}
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if man.Files[0].SHA256 != hex.EncodeToString(sum[:]) {
		return validationError("%s: sha256 does not match the data file", filepath.Base(manifestPath))
	}
	if man.Files[0].Bytes != int64(len(data)) {
		return validationError("%s: byte count does not match the data file", filepath.Base(manifestPath))
	}
	if man.RecordCount != man.Files[0].Records {
		return validationError("%s: record_count and files[0].records disagree", filepath.Base(manifestPath))
	}
	n, err := countLines(in)
	if err != nil {
		return err
	}
	if n != man.RecordCount {
		return validationError("%s: record_count %d but the file has %d non-empty lines",
			filepath.Base(manifestPath), man.RecordCount, n)
	}
	fmt.Fprintf(stdout, "ok records=%d sha256=%s\n", n, man.Files[0].SHA256)
	return nil
}

// countLines counts the non-empty lines of a plain or gzipped file.
func countLines(path string) (int, error) {
	rc, err := openLog(path)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	n := 0
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n, sc.Err()
}
