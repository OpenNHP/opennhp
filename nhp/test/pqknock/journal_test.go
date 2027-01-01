//go:build darwin || linux

package pqknock

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestJournal(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	key := publicKey{1}
	refuse := func(k publicKey) {
		t.Helper()
		if j, e := openJournal(root, k); e == nil {
			j.close()
			t.Fatal("opened invalid or busy journal")
		}
	}
	open := func() *journal {
		t.Helper()
		j, e := openJournal(root, key)
		if e != nil {
			t.Fatal(e)
		}
		return j
	}
	refuse(key)
	if err = root.WriteFile("journal", journalHeader(key), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(publicKey{2})
	j := open()
	refuse(key)
	v := verified{agent: locator{3}, operation: [16]byte{4}, expiry: 1000}
	if ok, e := j.reserve(v, 1000); ok || e != nil {
		t.Fatal("expired request admitted")
	}
	if ok, e := j.reserve(v, 950); !ok || e != nil {
		t.Fatalf("reserve failed %v", e)
	}
	j.close()
	j = open()
	if ok, e := j.reserve(v, 951); ok || e != nil {
		t.Fatal("replay after restart")
	}
	v.agent[0]++
	if ok, e := j.reserve(v, 951); !ok || e != nil {
		t.Fatal("unrelated agent blocked")
	}
	j.close()
	v.operation[0]++
	if ok, e := j.reserve(v, 951); ok || e == nil {
		t.Fatal("reported success after write failure")
	}
	if ok, e := j.reserve(verified{}, 951); ok || e == nil {
		t.Fatal("storage failure did not stop further admissions")
	}
	j = open()
	j.close()
	raw, err := root.ReadFile("journal")
	if err != nil {
		t.Fatal(err)
	}
	for _, broken := range [][]byte{raw[:len(raw)-1], append(raw, 1)} {
		if err = root.WriteFile("journal", broken, 0600); err != nil {
			t.Fatal(err)
		}
		refuse(key)
	}
	header := journalHeader(key)
	records := append(raw, raw[len(header):]...)
	if err = root.WriteFile("journal", records, 0600); err != nil {
		t.Fatal(err)
	}
	refuse(key)
	raw[len(raw)-1] ^= 1
	if err = root.WriteFile("journal", raw, 0600); err != nil {
		t.Fatal(err)
	}
	refuse(key)
}
func TestWindowIsolation(t *testing.T) {
	w := newWindow()
	for i := range journalLimit {
		var id replayID
		binary.BigEndian.PutUint64(id[:8], uint64(i/deviceLimit))
		binary.BigEndian.PutUint64(id[16:24], uint64(i))
		if !w.insert(id, 100, 200) {
			t.Fatalf("early rejection at %d", i)
		}
		if i == deviceLimit-1 && w.insert(replayID{16: 1}, 100, 200) {
			t.Fatal("device exceeded budget")
		}
	}
	if w.insert(replayID{1}, 150, 210) {
		t.Fatal("global budget exceeded")
	}
	if !w.insert(replayID{1}, 200, 210) || len(w.seen) != 1 || len(w.count) != 1 {
		t.Fatal("expired entries still occupy budget")
	}
	if w.insert(replayID{}, 199, 205) {
		t.Fatal("clock rollback accepted")
	}
}

func TestCompactOnReservation(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	key := publicKey{7}
	if err = root.WriteFile("journal", journalHeader(key), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *journal {
		j, e := openJournal(root, key)
		if e != nil {
			t.Fatal(e)
		}
		return j
	}
	j := open()
	first := verified{operation: [16]byte{1}, expiry: 110}
	second := verified{operation: [16]byte{2}, expiry: 150}
	third := verified{operation: [16]byte{3}, expiry: 160}
	for _, v := range []verified{first, second} {
		if ok, e := j.reserve(v, 100); !ok || e != nil {
			t.Fatalf("reserve %v", e)
		}
	}
	j.records = compactAt
	if ok, e := j.reserve(third, 120); !ok || e != nil {
		t.Fatalf("compact %v", e)
	}
	if other, e := openJournal(root, key); e == nil {
		other.close()
		t.Fatal("lost writer lock")
	}
	j.close()
	j = open()
	defer j.close()
	if j.records != 2 || j.last != 120 {
		t.Fatalf("records %d time %d", j.records, j.last)
	}
	if ok, _ := j.reserve(first, 105); ok {
		t.Fatal("rollback after restart")
	}
	for _, v := range []verified{second, third} {
		if ok, e := j.reserve(v, 130); ok || e != nil {
			t.Fatalf("lost live record: %v", e)
		}
	}
	if ok, e := j.reserve(verified{operation: [16]byte{4}, expiry: 220}, 161); !ok || e != nil {
		t.Fatal("fresh operation blocked")
	}
}
