//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

func TestForwardTCP(t *testing.T) {
	listen := func() *net.TCPListener {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	backend, local := listen(), listen()
	f := labPort(t, "tcp", backend.Addr().String())
	c, err := net.DialTCP("tcp4", nil, local.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	proxy, err := local.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	side := &portIO{conn: proxy, mode: stream}
	done := make(chan error, 1)
	go func() {
		defer side.close()
		done <- forwardPort(f.agent, f.public, f.address, "demo", f.op, side)
	}()
	end := time.Now().Add(6 * time.Second)
	if err = backend.SetDeadline(end); err != nil {
		t.Fatal(err)
	}
	service, err := backend.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, conn := range []*net.TCPConn{service, c} {
		if err = conn.SetDeadline(end); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = service.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	var greeting [2]byte
	if _, err = io.ReadFull(c, greeting[:]); err != nil || string(greeting[:]) != "hi" {
		t.Fatal("missing greeting", err)
	}
	msg := bytes.Repeat([]byte("test"), 1050)
	for _, pair := range [][2]*net.TCPConn{{c, service}, {service, c}} {
		if _, err = pair[0].Write(msg); err != nil {
			t.Fatal(err)
		}
		if err = pair[0].CloseWrite(); err != nil {
			t.Fatal(err)
		}
		got, e := io.ReadAll(pair[1])
		if e != nil || !bytes.Equal(got, msg) {
			t.Fatal("incomplete stream", e)
		}
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestForwardUDP(t *testing.T) {
	listen := func() *net.UDPConn {
		s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	service, local := listen(), listen()
	f := labPort(t, "udp", service.LocalAddr().String())
	c, err := net.DialUDP("udp4", nil, local.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		done <- forwardPort(f.agent, f.public, f.address, "demo", f.op, &portIO{conn: &localUDP{UDPConn: local}, mode: datagram})
	}()
	for _, s := range []*net.UDPConn{service, c} {
		if err = s.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	var buf [maxBody + 1]byte
	for _, size := range []int{5, 0, maxBody} {
		data := bytes.Repeat([]byte{7}, size)
		if _, err = c.Write(data); err != nil {
			t.Fatal(err)
		}
		n, peer, e := service.ReadFromUDP(buf[:])
		if e != nil || !bytes.Equal(buf[:n], data) {
			t.Fatal("incorrect request", e)
		}
		if _, err = service.WriteToUDP(data, peer); err != nil {
			t.Fatal(err)
		}
		n, err = c.Read(buf[:])
		if err != nil || !bytes.Equal(buf[:n], data) {
			t.Fatal("incorrect reply", err)
		}
	}
	if _, err = c.Write(buf[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("oversize datagram accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("oversize datagram did not stop forwarding")
	}
}
