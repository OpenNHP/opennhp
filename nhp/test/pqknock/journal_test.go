//go:build darwin || linux

package pqknock

import (
	"bytes"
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
			j.file.Close()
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
	j.file.Close()
	j = open()
	if ok, e := j.reserve(v, 951); ok || e != nil {
		t.Fatal("replay after restart")
	}
	v.agent[0]++
	if ok, e := j.reserve(v, 951); !ok || e != nil {
		t.Fatal("unrelated agent blocked")
	}
	j.file.Close()
	v.operation[0]++
	if ok, e := j.reserve(v, 951); ok || e == nil {
		t.Fatal("reported success after write failure")
	}
	if ok, e := j.reserve(verified{}, 951); ok || e == nil {
		t.Fatal("storage failure did not stop further admissions")
	}
	j = open()
	for i := range journalLimit - 2 {
		var id replayID
		binary.BigEndian.PutUint32(id[:], uint32(i))
		j.seen[id] = true
	}
	if ok, e := j.reserve(v, 951); ok || e == nil {
		t.Fatal("capacity failure")
	}
	j.file.Close()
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
	oversized := bytes.NewBuffer(bytes.Clone(header))
	for i := range journalLimit + 1 {
		var id replayID
		binary.BigEndian.PutUint32(id[:], uint32(i))
		oversized.Write(id[:])
		oversized.Write(digest(header, id[:]))
	}
	if err = root.WriteFile("journal", oversized.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(key)
	raw[len(raw)-1] ^= 1
	if err = root.WriteFile("journal", raw, 0600); err != nil {
		t.Fatal(err)
	}
	refuse(key)
}
