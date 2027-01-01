//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"fmt"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/OpenNHP/opennhp/nhp/core"
)

func generate(t *testing.T) *mikePair {
	t.Helper()
	p := new(mikePair)
	if !p.generate() {
		t.Fatal("MIKE key generation failed")
	}
	t.Cleanup(func() { clear(p.private[:]) })
	return p
}

func TestMIKEKnock(t *testing.T) {
	agent := generate(t)
	id := locate(agent.public)
	directory := map[locator]entry{id: {agent.public, request()}}
	var sites []*receiver
	for range 2 {
		server := generate(t)
		sites = append(sites, &receiver{verifier: verifier{
			public: server.public, kem: newKEM(t), directory: directory,
			derive: func(pk publicKey) (secret, bool) { return server.exchange(pk) },
		}})
	}
	if sites[0].public == sites[1].public {
		t.Fatal("repeated server key")
	}
	for i, r := range sites {
		for _, network := range []string{"udp4", "udp6"} {
			t.Run(fmt.Sprintf("server%d/%s", i+1, network), func(t *testing.T) {
				ss, ok := agent.exchange(r.public)
				defer clear(ss[:])
				if !ok {
					t.Fatal("agent derivation failed")
				}
				cmd := newCommand(t, time.Now().Unix()+60)
				ek := r.kem.EncapsulationKey()
				other, ok := agent.exchange(sites[1-i].public)
				defer clear(other[:])
				if !ok || other == ss {
					t.Fatal("expected independent pair secrets")
				}
				bad := seal(cmd, agent.public, r.public, ek, other)
				if r.accept(bad, time.Now().Unix()) {
					t.Fatal("accepted proof for a different server")
				}
				p := seal(cmd, agent.public, r.public, ek, ss)
				got := loopback(t, network, p)
				now := time.Now().Unix()
				// Even the right keys cannot authorize a different operation.
				allowed := request()
				allowed.HeaderType = core.NHP_RKN
				wrongPolicy := receiver{verifier: verifier{
					public: r.public, kem: r.kem, derive: r.derive,
					directory: map[locator]entry{id: {agent.public, allowed}},
				}}
				if wrongPolicy.accept(got, now) {
					t.Fatal("admitted a knock under reknock-only policy")
				}
				if sites[1-i].accept(got, now) || !r.accept(got, now) || r.accept(got, now) {
					t.Fatal("expected one admission at the intended recipient only")
				}
				t.Logf("server %d received one %d-byte UDP payload with fragmentation disabled", i+1, len(got))
			})
		}
	}
}

func loopback(t *testing.T, network string, p []byte) []byte {
	t.Helper()
	ip := net.IPv4(127, 0, 0, 1)
	level, option, value := unix.IPPROTO_IP, ipv4Option, ipv4Value
	if network == "udp6" {
		ip = net.IPv6loopback
		level, option, value = unix.IPPROTO_IPV6, unix.IPV6_DONTFRAG, 1
	}
	dst, err := net.ListenUDP(network, &net.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	src, err := net.DialUDP(network, nil, dst.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	raw, err := src.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var optErr error
	var actual int
	err = raw.Control(func(fd uintptr) {
		optErr = unix.SetsockoptInt(int(fd), level, option, value)
		if optErr == nil {
			actual, optErr = unix.GetsockoptInt(int(fd), level, option)
		}
	})
	if err != nil || optErr != nil || actual != value {
		t.Fatalf("cannot confirm fragmentation setting %d, got %d (%v, %v)", value, actual, err, optErr)
	}
	if err = dst.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, writeErr := src.Write(p); n != packetSize || writeErr != nil {
		t.Fatalf("write %d bytes (%v)", n, writeErr)
	}
	var buf [packetSize + 1]byte
	n, err := dst.Read(buf[:])
	if err != nil || n != packetSize || !bytes.Equal(p, buf[:n]) {
		t.Fatalf("unexpected datagram, read %d bytes (%v)", n, err)
	}
	return buf[:n]
}
