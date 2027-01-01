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

func TestLabKeys(t *testing.T) {
	dir := t.TempDir()
	agent, server := filepath.Join(dir, "agent"), filepath.Join(dir, "server")
	if err := Keygen(agentRole, agent); err != nil {
		t.Fatal(err)
	}
	if err := Keygen(serverRole, server); err != nil {
		t.Fatal(err)
	}
	if Keygen(agentRole, agent) == nil || Keygen(serverRole, server) == nil {
		t.Fatal("overwrote existing directory")
	}
	if _, _, err := localKey(agent, serverRole); err == nil {
		t.Fatal("accepted wrong role")
	}
	pub := filepath.Join(server, "public")
	addr := "127.0.0.1:12345"
	for _, bad := range []string{"example.com:12345", "0.0.0.0:12345", "127.0.0.1:0", "[::ffff:127.0.0.1]:1", "192.0.2.1:1"} {
		if _, _, err := endpoint(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if Knock(agent, filepath.Join(agent, "public"), addr, "app") == nil {
		t.Fatal("accepted wrong public role")
	}
	if err := os.Chmod(filepath.Join(agent, "private"), 0644); err != nil {
		t.Fatal(err)
	}
	if Knock(agent, pub, addr, "app") == nil {
		t.Fatal("accepted exposed private key")
	}
	if err := os.Chmod(filepath.Join(agent, "private"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	if err = os.WriteFile(pub, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if Knock(agent, pub, addr, "app") == nil {
		t.Fatal("accepted corrupted descriptor")
	}
}

func TestOneWrite(t *testing.T) {
	dir := t.TempDir()
	agent, server := filepath.Join(dir, "agent"), filepath.Join(dir, "server")
	if err := Keygen(agentRole, agent); err != nil {
		t.Fatal(err)
	}
	if err := Keygen(serverRole, server); err != nil {
		t.Fatal(err)
	}
	dst, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err = Knock(agent, filepath.Join(server, "public"), dst.LocalAddr().String(), "app"); err != nil {
		t.Fatal(err)
	}
	if err = dst.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [packetSize + 1]byte
	if n, e := dst.Read(buf[:]); n != packetSize || e != nil {
		t.Fatalf("read %d bytes, %v", n, e)
	}
	if err = dst.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, e := dst.Read(buf[:]); !errors.Is(e, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected second read %v", e)
	}
}
