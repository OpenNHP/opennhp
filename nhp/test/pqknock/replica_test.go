//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two gateway replicas submit to different AC replicas. All four processes
// are represented by independent listeners, key loads and etcd clients.
func TestReplicaAdmission(t *testing.T) {
	peers := testMembers(t)
	t.Setenv("PQKNOCK_ETCD", peers[0])
	lab := newLabAC(t, "replica-ac")
	dir := filepath.Join(t.TempDir(), "gateway")
	if err := Keygen("replica-server", dir); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "replica-private")
	if err := os.Link(filepath.Join(dir, replicaFile), old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readPair(dir, serverRole, "replica-private"); err == nil {
		t.Fatal("v2 receiver opened as a v1 replica")
	}
	if _, _, err := localKey(dir, serverRole); err == nil {
		t.Fatal("replica opened with local credentials")
	}
	if _, err := os.Stat(filepath.Join(dir, "journal")); !os.IsNotExist(err) {
		t.Fatal("unexpected local journal")
	}
	acFile := filepath.Join(lab.ac, "public")
	start := func(endpoint string) (string, string) {
		t.Setenv("PQKNOCK_ETCD", endpoint)
		ac, err := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
		if err != nil {
			t.Fatal(err)
		}
		target := startReceiver(t, ac)
		gateway, err := prepareGateway(dir, lab.rules, lab.issuer, acFile, target)
		if err != nil {
			t.Fatal(err)
		}
		return startReceiver(t, gateway), target
	}
	first, _ := start(peers[0])
	second, otherAC := start(peers[len(peers)-1])
	var op [16]byte
	send := func(file, role string, mode byte, target, duplicate string) {
		t.Helper()
		l, err := openLink(lab.phone, agentRole, file, role)
		if err != nil {
			t.Fatal(err)
		}
		defer l.clear()
		cmd, ok := command(labRequest(l.from, "demo"), time.Now().Unix()+60)
		if !ok {
			t.Fatal("invalid request")
		}
		cmd[3] = mode
		if mode == access {
			copy(op[:], cmd[8:24])
		} else {
			copy(cmd[8:24], op[:])
		}
		packet, answer := encapsulate(cmd, l.from, l.to, l.ek, l.shared)
		if len(packet) != 1200 {
			t.Fatal("packet size changed")
		}
		if err = exchange(target, packet, answer, 2*time.Second); err != nil {
			t.Fatal(err)
		}
		// Check raw silence for a byte-for-byte replay and a fresh envelope
		// carrying the same operation. Even an error datagram fails this test.
		sock, err := net.Dial("udp4", duplicate)
		if err != nil {
			t.Fatal(err)
		}
		defer sock.Close()
		retry, _ := encapsulate(cmd, l.from, l.to, l.ek, l.shared)
		for _, p := range [][]byte{packet, retry} {
			if _, err = sock.Write(p); err != nil {
				t.Fatal(err)
			}
		}
		if err = sock.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err = sock.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("reply to duplicate: %v", err)
		}
	}
	send(filepath.Join(dir, "public"), serverRole, access, first, second)
	_, thirdAC := start(peers[0])
	send(acFile, acRole, redeem, otherAC, thirdAC)
	// Check the second gateway and its AC can complete a fresh request.
	next, err := Request(lab.phone, filepath.Join(dir, "public"), second, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err = Use(lab.phone, acFile, thirdAC, "demo", next); err != nil {
		t.Fatal(err)
	}
}
