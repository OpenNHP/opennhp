//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type portFixture struct {
	agent, public, address, op string
	request                    func() string
}

func labPort(t *testing.T, network, target string) portFixture {
	t.Helper()
	lab := labAC(t)
	issuer := filepath.Join(lab.issuer, "public")
	ac, err := portController(lab.ac, issuer, lab.rules, "demo", network, target)
	if err != nil {
		t.Fatal(err)
	}
	address := startReceiver(t, ac)
	public := filepath.Join(lab.ac, "public")
	gw := filepath.Join(t.TempDir(), "gateway")
	if err = Keygen(serverRole, gw); err != nil {
		t.Fatal(err)
	}
	s, err := prepareGateway(gw, lab.rules, lab.issuer, public, address)
	if err != nil {
		t.Fatal(err)
	}
	gateway := startReceiver(t, s)
	request := func() string {
		op, e := Request(lab.phone, filepath.Join(gw, "public"), gateway, "demo")
		if e != nil {
			t.Fatal(e)
		}
		return op
	}
	return portFixture{lab.phone, public, address, request(), request}
}

func TestPortAdmission(t *testing.T) {
	for _, bad := range []string{"localhost:80", "127.0.0.1:0", "0.0.0.0:53", "10.0.0.1:80", "[::]:80", "[::1%eth0]:80", "[::ffff:127.0.0.1]:80"} {
		if _, err := portMode("udp", bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, err := portMode("other", "127.0.0.1:80"); err == nil {
		t.Fatal("unknown transport")
	}
	service, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f := labPort(t, "udp", service.LocalAddr().String())
	connect := func() *net.UDPConn {
		c, e := dialPeer(f.address)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	silentPacket := func(c *net.UDPConn, packet []byte) {
		t.Helper()
		if e := c.SetDeadline(time.Now().Add(120 * time.Millisecond)); e != nil {
			t.Fatal(e)
		}
		if _, e := c.Write(packet); e != nil {
			t.Fatal(e)
		}
		if _, e := c.Read(make([]byte, 1)); !errors.Is(e, os.ErrDeadlineExceeded) {
			t.Fatal("unexpected response", e)
		}
	}
	proof := func(mode byte) ([]byte, *reply) {
		p, r, e := buildProof(f.agent, f.public, "demo", f.op, mode)
		if e != nil {
			t.Fatal(e)
		}
		return p, r
	}
	a, b := connect(), connect()
	wrong, _ := proof(stream)
	silentPacket(a, wrong)
	packet, r := proof(datagram)
	if _, err = exchangeOn(a, packet, r, time.Second); err != nil {
		t.Fatal(err)
	}
	retry, _ := proof(datagram)
	silentPacket(b, retry)
	frame := (record{payload, []byte("private")}).seal(r.records.toService, 0)
	bad := bytes.Clone(frame)
	bad[10] ^= 1
	silentPacket(a, bad)
	silentPacket(b, frame)
	var buf [recordSize + 1]byte
	if err = service.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = service.ReadFromUDP(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("unexpected service traffic", err)
	}
	if err = a.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Write(frame); err != nil {
		t.Fatal(err)
	}
	if err = service.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	n, _, err := service.ReadFromUDP(buf[:])
	if err != nil || string(buf[:n]) != "private" {
		t.Fatal("missing datagram", err)
	}
	n, err = a.Read(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := openRecord(r.records.toAgent, 0, buf[:n]); !ok {
		t.Fatal("no authenticated result")
	}
	silentPacket(a, frame)
	if err = service.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = service.ReadFromUDP(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("repeated service call", err)
	}
}

// Prepare every proof before opening the first session. This keeps key
// agreement outside the two-second idle window.
func TestPortCapacity(t *testing.T) {
	f := labPort(t, "tcp", "127.0.0.1:1")
	var packets [9][]byte
	var answers [9]*reply
	for i := range packets {
		id := f.op
		if i != 0 {
			id = f.request()
		}
		p, r, err := buildProof(f.agent, f.public, "demo", id, stream)
		if err != nil {
			t.Fatal(err)
		}
		packets[i], answers[i] = p, r
	}
	for i := range 8 {
		sock, err := dialPeer(f.address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sock.Close() })
		if _, err = exchangeOn(sock, packets[i], answers[i], time.Second); err != nil {
			t.Fatal(err)
		}
	}
	last, err := dialPeer(f.address)
	if err != nil {
		t.Fatal(err)
	}
	defer last.Close()
	if _, err = exchangeOn(last, packets[8], answers[8], 150*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("ninth proof was not dropped", err)
	}
	time.Sleep(2 * time.Second)
	if _, err = exchangeOn(last, packets[8], answers[8], time.Second); err != nil {
		t.Fatal("capacity rejection spent the grant", err)
	}
}

func TestPortClosedStream(t *testing.T) {
	p := portIO{mode: stream, expiry: time.Now().Add(time.Minute)}
	if p.apply(record{kind: payload}) == nil {
		t.Fatal("empty stream write")
	}
	p.gotFIN = true
	if p.apply(record{payload, []byte("late")}) == nil {
		t.Fatal("data after FIN")
	}
	p.expiry = time.Now().Add(-time.Second)
	if !errors.Is(p.apply(record{kind: poll}), os.ErrDeadlineExceeded) {
		t.Fatal("expired stream accepted a poll")
	}
}
