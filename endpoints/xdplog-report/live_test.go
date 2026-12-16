package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	tInst = "i-1234567890abcdef0"
	tGenA = "12345678-1234-1234-1234-123456789abc-1"
	tGenB = "12345678-1234-1234-1234-123456789abc-2"
)

func writeSnap(t *testing.T, dir, src, gen string, count int64, started, observed string) {
	t.Helper()
	p := filepath.Join(dir, src, tInst)
	if err := os.MkdirAll(p, 0o750); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"source":%q,"instance":%q,"generation":%q,"schemaVersion":1,"observedAt":%q,"startedAt":%q,"count":%d}`,
		src, tInst, gen, observed, started, count)
	if err := os.WriteFile(filepath.Join(p, gen+".json"), []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

func rmSnap(dir, src, gen string) { os.Remove(filepath.Join(dir, src, tInst, gen+".json")) }

func ts(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }

type liveEnv struct{ counter, out, state string }

func newLiveEnv(t *testing.T, index string) liveEnv {
	d := t.TempDir()
	e := liveEnv{filepath.Join(d, "counter"), filepath.Join(d, "web"), filepath.Join(d, "counter-state.json")}
	os.MkdirAll(e.out, 0o755)
	os.WriteFile(filepath.Join(e.out, "index.json"), []byte(index), 0o644)
	return e
}

func (e liveEnv) tick(t *testing.T, now string) uint64 {
	t.Helper()
	n, err := liveTick(e.counter, e.out, e.state, false, ts(now), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

const idx = `[{"source":"server","day":"2026-12-06","drop_pkts":1000},{"source":"server","day":"2026-12-07","drop_pkts":500}]`

func TestLiveSameDayTwoGenerations(t *testing.T) {
	e := newLiveEnv(t, `[{"source":"server","day":"2026-12-07","drop_pkts":500}]`)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-07T01:00:00Z", "2026-12-08T00:01:00Z")
	e.tick(t, "2026-12-08T00:01:00Z") // adopt A at 100
	writeSnap(t, e.counter, "server", tGenA, 160, "2026-12-07T01:00:00Z", "2026-12-08T09:59:00Z")
	e.tick(t, "2026-12-08T09:59:00Z")
	rmSnap(e.counter, "server", tGenA)
	writeSnap(t, e.counter, "server", tGenB, 30, "2026-12-08T10:00:00Z", "2026-12-08T10:10:00Z")
	// 500 (index) + (160-100) + 30
	if got := e.tick(t, "2026-12-08T10:10:00Z"); got != 590 {
		t.Fatalf("got %d, want 590", got)
	}
}

func TestLiveMidnightRestartAndNoRestart(t *testing.T) {
	// Missing yesterday row: counter carries it, once.
	e := newLiveEnv(t, `[{"source":"server","day":"2026-12-06","drop_pkts":1000}]`)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-07T00:00:00Z", "2026-12-07T23:59:50Z")
	e.tick(t, "2026-12-07T23:59:50Z") // started today(07) -> first 0
	rmSnap(e.counter, "server", tGenA)
	writeSnap(t, e.counter, "server", tGenB, 7, "2026-12-08T00:00:00Z", "2026-12-08T00:00:20Z")
	// 1000 + yesterday 100 + today 7
	if got := e.tick(t, "2026-12-08T00:00:20Z"); got != 1107 {
		t.Fatalf("restart: got %d, want 1107", got)
	}

	// No restart across midnight: packets after midnight belong to today.
	e = newLiveEnv(t, `[{"source":"server","day":"2026-12-06","drop_pkts":1000}]`)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-07T00:00:00Z", "2026-12-07T23:59:50Z")
	e.tick(t, "2026-12-07T23:59:50Z")
	writeSnap(t, e.counter, "server", tGenA, 130, "2026-12-07T00:00:00Z", "2026-12-08T00:00:20Z")
	e.tick(t, "2026-12-08T00:00:20Z")
	writeSnap(t, e.counter, "server", tGenA, 150, "2026-12-07T00:00:00Z", "2026-12-08T00:01:00Z")
	// yesterday = 130-0, today = 150-130
	if got := e.tick(t, "2026-12-08T00:01:00Z"); got != 1000+130+20 {
		t.Fatalf("no restart: got %d", got)
	}
}

func TestLiveIndexTakeoverCountsOnce(t *testing.T) {
	e := newLiveEnv(t, `[{"source":"server","day":"2026-12-06","drop_pkts":1000}]`)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-07T00:00:00Z", "2026-12-07T12:00:00Z")
	e.tick(t, "2026-12-07T12:00:00Z")
	// Index now carries 07 (log says 90, today row 08 is ignored).
	os.WriteFile(filepath.Join(e.out, "index.json"), []byte(`[{"source":"server","day":"2026-12-06","drop_pkts":1000},{"source":"server","day":"2026-12-07","drop_pkts":90},{"source":"server","day":"2026-12-08","drop_pkts":999,"partial":true}]`), 0o644)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-07T00:00:00Z", "2026-12-08T00:30:00Z")
	if got := e.tick(t, "2026-12-08T00:30:00Z"); got != 1090 {
		t.Fatalf("got %d, want 1090", got)
	}
}

func TestLiveFallbackAndNoWriteOnBadShape(t *testing.T) {
	e := newLiveEnv(t, `[{"source":"server","day":"2026-12-07","drop_pkts":500},{"source":"server","day":"2026-12-08","drop_pkts":40,"partial":true}]`)
	if got := e.tick(t, "2026-12-08T10:00:00Z"); got != 540 {
		t.Fatalf("fallback got %d, want 540", got)
	}
	js := "var NHP_TOTAL_ATTACK_BLOCKED = 5;\n"
	if _, ok := patchTotalNumberJS([]byte(js), 9, time.Now()); ok {
		t.Fatal("patched a file without the other constants")
	}
}

func TestLiveCorruptStateAborts(t *testing.T) {
	e := newLiveEnv(t, `[]`)
	os.WriteFile(e.state, []byte("{nope"), 0o640)
	if _, err := liveTick(e.counter, e.out, e.state, true, time.Now(), io.Discard); err == nil {
		t.Fatal("corrupt state accepted")
	}
	b, _ := os.ReadFile(e.state)
	if string(b) != "{nope" {
		t.Fatal("state was overwritten")
	}
}

func TestLiveCounterReset(t *testing.T) {
	e := newLiveEnv(t, `[]`)
	writeSnap(t, e.counter, "server", tGenA, 100, "2026-12-08T00:00:00Z", "2026-12-08T01:00:00Z")
	e.tick(t, "2026-12-08T01:00:00Z")
	writeSnap(t, e.counter, "server", tGenA, 5, "2026-12-08T00:00:00Z", "2026-12-08T02:00:00Z")
	if got := e.tick(t, "2026-12-08T02:00:00Z"); got != 0 {
		t.Fatalf("got %d, want 0 (no negative or stale increment)", got)
	}
}

func TestLivePatchTotalNumberAndHero(t *testing.T) {
	js := "// c\nconst NHP_TOTAL_ATTACK_BLOCKED = 5;\nconst NHP_TOTAL_ATTACK_SOURCE_IPS = 2;\nconst NHP_TOTAL_ATTACK_REGIONS = 3;\n"
	out, ok := patchTotalNumberJS([]byte(js), 1234, ts("2026-12-08T00:00:00Z"))
	if !ok || !strings.Contains(string(out), "var NHP_TOTAL_ATTACK_BLOCKED = 1234;") ||
		!strings.Contains(string(out), "NHP_TOTAL_ATTACK_SOURCE_IPS = 2;") {
		t.Fatalf("bad patch: %q", out)
	}
	again, _ := patchTotalNumberJS(out, 1300, ts("2026-12-08T00:00:30Z"))
	if strings.Count(string(again), "Live total updated") != 1 {
		t.Fatal("stamp duplicated")
	}
	html := `<span class="hero-num" id="total-attacks" data-total="5">5</span>`
	got, ok := patchIndexHTML([]byte(html), 1234567)
	if !ok || !strings.Contains(string(got), `data-total="1234567">1,234,567</span>`) {
		t.Fatalf("hero: %s", got)
	}
	if _, ok := patchIndexHTML([]byte(html+html), 1); ok {
		t.Fatal("patched two matches")
	}
	if _, ok := patchIndexHTML([]byte("x"), 1); ok {
		t.Fatal("patched zero matches")
	}
}
