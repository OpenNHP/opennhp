package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readManifest(t *testing.T, path string) (exportManifest, []byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var man exportManifest
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	return man, raw
}

// TestExportIsIdempotent pins the property the removal-list re-export depends
// on: sanitizing an already-sanitized file (the published one, when the raw
// cache has aged out) must produce the same bytes.
func TestExportIsIdempotent(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-07.log.gz", strings.Join(realLines, "\n")+"\n")
	first := filepath.Join(dir, "out1")
	runExportOK(t, in, "2026-11-07", first, dir)

	second := filepath.Join(dir, "out2")
	runExportOK(t, filepath.Join(first, "2026-11-07.jsonl.gz"), "2026-11-07", second, dir)

	a, err := os.ReadFile(filepath.Join(first, "2026-11-07.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(second, "2026-11-07.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("re-sanitizing the published file changed its bytes")
	}
}

func TestExportIsDeterministic(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-08.log.gz", strings.Join(realLines, "\n")+"\n")
	outA, outB := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	runExportOK(t, in, "2026-11-08", outA, dir)
	runExportOK(t, in, "2026-11-08", outB, dir)

	dataA, _ := os.ReadFile(filepath.Join(outA, "2026-11-08.jsonl.gz"))
	dataB, _ := os.ReadFile(filepath.Join(outB, "2026-11-08.jsonl.gz"))
	if !bytes.Equal(dataA, dataB) {
		t.Fatal("two exports of the same input produced different gzip bytes")
	}
	manA, rawA := readManifest(t, filepath.Join(outA, "2026-11-08.manifest.json"))
	manB, rawB := readManifest(t, filepath.Join(outB, "2026-11-08.manifest.json"))
	manA.GeneratedAtUTC, manB.GeneratedAtUTC = "", ""
	if !bytes.Equal(mustJSON(t, manA), mustJSON(t, manB)) {
		t.Fatalf("manifests differ:\n%s\n%s", rawA, rawB)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExportManifestMatchesFile(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-09.log.gz", strings.Join(realLines, "\n")+"\n")
	out := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-09", out, dir)

	man, _ := readManifest(t, filepath.Join(out, "2026-11-09.manifest.json"))
	if man.ManifestVersion != "1.0" || man.SchemaVersion != "v1.0" {
		t.Errorf("versions = %q/%q", man.ManifestVersion, man.SchemaVersion)
	}
	if man.VendorID != "opennhp" || len(man.Components) != 1 || man.Components[0] != "nhp-server" {
		t.Errorf("vendor/components = %q/%v", man.VendorID, man.Components)
	}
	if man.Date != "2026-11-09" || man.RecordUnit != "log_line" {
		t.Errorf("date/record_unit = %q/%q", man.Date, man.RecordUnit)
	}
	if man.Coverage != "complete" || len(man.Flags) != 0 {
		t.Errorf("coverage/flags = %q/%v, want complete/[]", man.Coverage, man.Flags)
	}
	if man.Signature != nil {
		t.Errorf("unsigned export should carry signature null, got %+v", man.Signature)
	}
	if man.CollectorVersion != exportCollectorVersion {
		t.Errorf("collector_version = %q", man.CollectorVersion)
	}

	data, err := os.ReadFile(filepath.Join(out, "2026-11-09.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if man.Files[0].SHA256 != hex.EncodeToString(sum[:]) || man.Files[0].Bytes != int64(len(data)) {
		t.Errorf("files[0] does not describe the compressed file: %+v", man.Files[0])
	}
	if man.Files[0].Name != "2026-11-09.jsonl.gz" {
		t.Errorf("files[0].name = %q", man.Files[0].Name)
	}
	lines := strings.Count(readGz(t, filepath.Join(out, "2026-11-09.jsonl.gz")), "\n")
	if man.RecordCount != lines || man.Files[0].Records != lines {
		t.Errorf("record counts = %d/%d, file has %d lines", man.RecordCount, man.Files[0].Records, lines)
	}
	for _, r := range man.Redactions {
		for _, own := range []string{"203.0.113.10", "10.0.1.10", "opennhp.org"} {
			if strings.Contains(r, own) {
				t.Errorf("redaction note leaks %q: %q", own, r)
			}
		}
	}

	// -check on the staged pair must agree with it.
	var stdout bytes.Buffer
	if err := runExport([]string{
		"-check", "-in", filepath.Join(out, "2026-11-09.jsonl.gz"), "-day", "2026-11-09",
		"-own", filepath.Join(dir, "deny.txt"), "-removals", filepath.Join(dir, "removals.txt"),
	}, &stdout); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(stdout.String(), "ok records=8") {
		t.Errorf("check stdout = %q", stdout.String())
	}
}

func TestExportFlagsRestartsAndBudget(t *testing.T) {
	dir := setup(t)
	lines := []string{
		"00:01:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_OTHER WINDOW=60s PKTS=10 LOGGED=1 TOTAL=500",
		"00:02:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_OTHER WINDOW=60s PKTS=10 LOGGED=1 TOTAL=100",
	}
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-10.log.gz", strings.Join(lines, "\n")+"\n")
	out := filepath.Join(dir, "out")
	runExportOK(t, in, "2026-11-10", out, dir)
	man, _ := readManifest(t, filepath.Join(out, "2026-11-10.manifest.json"))
	if man.Coverage != "partial" || len(man.Flags) != 2 || man.Flags[0] != "partial" || man.Flags[1] != "restart" {
		t.Fatalf("coverage/flags = %q/%v, want partial/[partial restart]", man.Coverage, man.Flags)
	}
}

// TestExportIncompleteForcesPartial pins the one thing the records cannot
// show: a log that stops before the day does looks exactly like a quiet last
// hour, so a caller that knows its input is not the whole day says so with
// -incomplete and the manifest must not claim complete coverage.
func TestExportIncompleteForcesPartial(t *testing.T) {
	dir := setup(t)
	in := writeGz(t, dir, "nhp_server_xdp-2026-11-11.log.gz", strings.Join(realLines, "\n")+"\n")
	out := filepath.Join(dir, "out")
	stdout := runExportOK(t, in, "2026-11-11", out, dir, "-incomplete")
	man, _ := readManifest(t, filepath.Join(out, "2026-11-11.manifest.json"))
	if man.Coverage != "partial" || len(man.Flags) != 1 || man.Flags[0] != "partial" {
		t.Fatalf("coverage/flags = %q/%v, want partial/[partial]", man.Coverage, man.Flags)
	}
	if !strings.Contains(stdout, "coverage=partial") {
		t.Errorf("stdout does not report partial coverage: %q", stdout)
	}
	// Only the coverage label changes: the same input without -incomplete is
	// complete, and a day that is already partial for a restart stays
	// [partial restart] — "partial" is not duplicated.
	plain := filepath.Join(dir, "plain")
	runExportOK(t, in, "2026-11-11", plain, dir)
	manPlain, _ := readManifest(t, filepath.Join(plain, "2026-11-11.manifest.json"))
	if manPlain.Coverage != "complete" || len(manPlain.Flags) != 0 {
		t.Fatalf("without -incomplete: coverage/flags = %q/%v, want complete/[]", manPlain.Coverage, manPlain.Flags)
	}

	restartLines := []string{
		"00:01:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_OTHER WINDOW=60s PKTS=10 LOGGED=1 TOTAL=500",
		"00:02:00 server.opennhp.org [NHP-STAT] VERDICT=DROP REASON=TCP_OTHER WINDOW=60s PKTS=10 LOGGED=1 TOTAL=100",
	}
	in2 := writeGz(t, dir, "nhp_server_xdp-2026-11-12.log.gz", strings.Join(restartLines, "\n")+"\n")
	out2 := filepath.Join(dir, "out2")
	runExportOK(t, in2, "2026-11-12", out2, dir, "-incomplete")
	man2, _ := readManifest(t, filepath.Join(out2, "2026-11-12.manifest.json"))
	if man2.Coverage != "partial" || len(man2.Flags) != 2 || man2.Flags[0] != "partial" || man2.Flags[1] != "restart" {
		t.Fatalf("restart + -incomplete: coverage/flags = %q/%v, want partial/[partial restart]", man2.Coverage, man2.Flags)
	}
}

func TestExportSignsManifest(t *testing.T) {
	dir := setup(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := writeFile(t, dir, "sign.key", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))

	in := writeGz(t, dir, "nhp_server_xdp-2026-11-11.log.gz", strings.Join(realLines, "\n")+"\n")
	out := filepath.Join(dir, "out")
	pubOut := filepath.Join(dir, "signing-key.pub")
	runExportOK(t, in, "2026-11-11", out, dir, "-sign-key", keyPath, "-sign-pub-out", pubOut)

	man, raw := readManifest(t, filepath.Join(out, "2026-11-11.manifest.json"))
	if man.Signature == nil || man.Signature.Algorithm != "ed25519" || man.Signature.File != "2026-11-11.sig" {
		t.Fatalf("signature = %+v", man.Signature)
	}
	wantID := sha256.Sum256(pub)
	if man.Signature.KeyID != hex.EncodeToString(wantID[:]) {
		t.Errorf("key_id = %q", man.Signature.KeyID)
	}
	sig, err := os.ReadFile(filepath.Join(out, "2026-11-11.sig"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, raw, sig) {
		t.Fatal("signature does not verify over the manifest bytes")
	}
	pemPub, err := os.ReadFile(pubOut)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(pemPub)
	if blk == nil {
		t.Fatal("public key is not PEM")
	}
	if _, err := x509.ParsePKIXPublicKey(blk.Bytes); err != nil {
		t.Fatalf("public key is not a valid SPKI: %v", err)
	}
}

func TestExportBoundaries(t *testing.T) {
	dir := setup(t)

	t.Run("empty file", func(t *testing.T) {
		in := writeGz(t, dir, "nhp_server_xdp-2026-11-12.log.gz", "")
		out := filepath.Join(dir, "empty")
		stdout := runExportOK(t, in, "2026-11-12", out, dir)
		if !strings.Contains(stdout, "records=0") {
			t.Errorf("stdout = %q", stdout)
		}
	})

	t.Run("day mismatch", func(t *testing.T) {
		in := writeGz(t, dir, "nhp_server_xdp-2026-11-13.log.gz", realLines[0]+"\n")
		err := runExport([]string{
			"-in", in, "-day", "2026-11-14", "-out", filepath.Join(dir, "x"),
			"-own", filepath.Join(dir, "deny.txt"),
		}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("want a day/file-name mismatch refusal, got %v", err)
		}
	})

	t.Run("before the floor", func(t *testing.T) {
		in := writeGz(t, dir, "nhp_server_xdp-2026-10-01.log.gz", realLines[0]+"\n")
		err := runExport([]string{
			"-in", in, "-day", "2026-10-01", "-out", filepath.Join(dir, "y"),
			"-own", filepath.Join(dir, "deny.txt"),
		}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "publishing floor") {
			t.Fatalf("want a floor refusal, got %v", err)
		}
	})

	t.Run("empty deny list", func(t *testing.T) {
		empty := writeFile(t, dir, "empty-deny.txt", "# nothing here\n")
		in := writeGz(t, dir, "nhp_server_xdp-2026-11-15.log.gz", realLines[0]+"\n")
		err := runExport([]string{
			"-in", in, "-day", "2026-11-15", "-out", filepath.Join(dir, "z"), "-own", empty,
		}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "empty deny list") {
			t.Fatalf("want an empty-deny refusal, got %v", err)
		}
	})

	t.Run("over-long line", func(t *testing.T) {
		long := "00:00:01 server.opennhp.org [NHP-DROP] REASON=TCP_OTHER SRC=198.51.100.77 " +
			strings.Repeat("X", 1<<20) + "=1"
		in := writeGz(t, dir, "nhp_server_xdp-2026-11-16.log.gz", long+"\n")
		err := runExport([]string{
			"-in", in, "-day", "2026-11-16", "-out", filepath.Join(dir, "w"),
			"-own", filepath.Join(dir, "deny.txt"),
		}, &bytes.Buffer{})
		if err == nil {
			t.Fatal("an over-long line must fail the run, not be silently truncated")
		}
	})
}
