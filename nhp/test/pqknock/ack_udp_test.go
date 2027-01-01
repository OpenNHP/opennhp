//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startReceiver(t *testing.T, s *server) string {
	t.Helper()
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.listen(sock, io.Discard) }()
	t.Cleanup(func() {
		sock.Close()
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("unexpected listener exit %v", err)
		}
		s.close()
	})
	return sock.LocalAddr().String()
}

func TestReceiptRequiresFreshAdmission(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "agent"), filepath.Join(root, "server")
	if err := Keygen(agentRole, a); err != nil {
		t.Fatal(err)
	}
	if err := Keygen(serverRole, b); err != nil {
		t.Fatal(err)
	}
	s, err := prepare(b, filepath.Join(a, "public"), "demo")
	if err != nil {
		t.Fatal(err)
	}
	s.check.mode = receipt
	address := startReceiver(t, s)
	if err = KnockAck(a, filepath.Join(b, "public"), address, "demo"); err != nil {
		t.Fatal(err)
	}
	agent, _, err := localKey(a, agentRole)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(agent.private[:])
	ss, ok := agent.exchange(s.check.public)
	defer clear(ss[:])
	if !ok {
		t.Fatal("static key failed")
	}
	cmd, _ := command(labRequest(agent.public, "demo"), time.Now().Unix()+60)
	cmd[3] = receipt
	p, expected := encapsulate(cmd, agent.public, s.check.public, s.check.kem.EncapsulationKey(), ss)
	if err = exchange(address, p, expected, time.Second); err != nil {
		t.Fatal(err)
	}
	// Read the socket directly. Even an invalid error response would be visible.
	sock, err := net.Dial("udp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	if _, err = sock.Write(p); err != nil {
		t.Fatal(err)
	}
	cmd[24] ^= 1
	denied, _ := encapsulate(cmd, agent.public, s.check.public, s.check.kem.EncapsulationKey(), ss)
	if _, err = sock.Write(denied); err != nil {
		t.Fatal(err)
	}
	if err = sock.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err = sock.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected reply %v", err)
	}
}
