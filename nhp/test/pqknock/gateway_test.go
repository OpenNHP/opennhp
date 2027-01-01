//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestGatewayConfirmation(t *testing.T) {
	lab := labAC(t)
	ac, err := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
	if err != nil {
		t.Fatal(err)
	}
	// Registered before startReceiver so this runs after its listener stops.
	t.Cleanup(func() {
		if ac.history.records != 9 {
			t.Errorf("expected five grants and four uses, got %d records", ac.history.records)
		}
	})
	target := startReceiver(t, ac)
	gateway := filepath.Join(t.TempDir(), "gateway")
	if err = Keygen(serverRole, gateway); err != nil {
		t.Fatal(err)
	}
	rules := make(policy)
	for _, name := range []string{"demo", "gateway-only"} {
		if err = rules.add(filepath.Join(lab.phone, "public"), name); err != nil {
			t.Fatal(err)
		}
	}
	if err = rules.add(filepath.Join(lab.laptop, "public"), "demo"); err != nil {
		t.Fatal(err)
	}
	acFile := filepath.Join(lab.ac, "public")
	pub := filepath.Join(gateway, "public")
	s, err := prepareGateway(gateway, rules, lab.issuer, acFile, target)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate four pending AC calls for another authorized device.
	busy := s.gateway.devices[deviceUse(t, lab.laptop, "demo").agent]
	if cap(busy) != 4 {
		t.Fatal("expected four device slots")
	}
	for range cap(busy) {
		busy <- struct{}{}
	}
	t.Cleanup(func() {
		if s.history.records != 6 {
			t.Errorf("expected five approvals and an AC veto, got %d reservations", s.history.records)
		}
	})
	address := startReceiver(t, s)
	laptop, err := openLink(lab.laptop, agentRole, pub, serverRole)
	if err != nil {
		t.Fatal(err)
	}
	defer laptop.clear()
	blocked, _ := command(labRequest(laptop.from, "demo"), time.Now().Unix()+60)
	blocked[3] = access
	if err = laptop.send(address, blocked, 100*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("overloaded device got %v", err)
	}
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			op, e := Request(lab.phone, pub, address, "demo")
			if e != nil {
				t.Error(e)
				return
			}
			if e = Use(lab.phone, acFile, target, "demo", op); e != nil {
				t.Error(e)
			}
		})
	}
	group.Wait()
	peer, err := openLink(lab.phone, agentRole, pub, serverRole)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.clear()
	cmd, _ := command(labRequest(peer.from, "demo"), time.Now().Unix()+60)
	cmd[3] = access
	packet, answer := encapsulate(cmd, peer.from, peer.to, peer.ek, peer.shared)
	if err = exchange(address, packet, answer, 2*time.Second); err != nil {
		t.Fatal(err)
	}

	// Observe raw datagrams, including any unexpected error response.
	sock, err := net.Dial("udp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	if _, err = sock.Write(packet); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		resource string
		mode     byte
	}{{"gateway-only", access}, {"demo", receipt}} {
		cmd, _ = command(labRequest(peer.from, test.resource), time.Now().Unix()+60)
		cmd[3] = test.mode
		packet, _ = encapsulate(cmd, peer.from, peer.to, peer.ek, peer.shared)
		if _, err = sock.Write(packet); err != nil {
			t.Fatal(err)
		}
	}
	if err = sock.SetReadDeadline(time.Now().Add(1500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err = sock.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected gateway reply: %v", err)
	}
}
