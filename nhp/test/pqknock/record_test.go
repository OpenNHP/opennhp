package pqknock

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestPortRecords(t *testing.T) {
	var ss, es secret
	rand.Read(ss[:])
	rand.Read(es[:])
	cmd := newCommand(t, 1000)
	cmd[3] = stream
	first := newReply(cmd, ss[:], es[:], []byte("peer"), []byte("proof"))
	other := newReply(cmd, ss[:], es[:], []byte("peer"), []byte("other proof"))
	key := first.records.toService
	data := bytes.Repeat([]byte{17}, maxBody)
	for _, m := range []record{{kind: poll}, {kind: finish}, {kind: payload}, {payload, data}} {
		packet := m.seal(key, 3)
		v, ok := openRecord(key, 3, packet)
		if !ok || v.kind != m.kind || !bytes.Equal(v.body, m.body) || len(packet) != 1055 || bytes.Contains(packet, data) {
			t.Fatal("invalid round trip")
		}
		if _, ok = openRecord(key, 4, packet); ok {
			t.Fatal("duplicate step")
		}
		if _, ok = openRecord(first.records.toAgent, 3, packet); ok {
			t.Fatal("reflected record")
		}
		if _, ok = openRecord(other.records.toService, 3, packet); ok {
			t.Fatal("wrong proof")
		}
		for _, bad := range [][]byte{packet[:len(packet)-1], append(bytes.Clone(packet), 0), first.seal()} {
			if _, ok = openRecord(key, 3, bad); ok {
				t.Fatal("incorrect length")
			}
		}
		packet[40] ^= 1
		if _, ok = openRecord(key, 3, packet); ok {
			t.Fatal("modified record")
		}
	}
	for _, invalid := range []record{{kind: 255}, {finish, data}, {poll, data}, {payload, make([]byte, maxBody+1)}} {
		if invalid.seal(key, 0) != nil {
			t.Fatal("invalid record")
		}
	}
	if (record{kind: poll}).seal(key, recordLimit) != nil {
		t.Fatal("step limit ignored")
	}
}
