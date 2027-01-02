//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"
)

// ForwardPort accepts a single trusted local client. The local bind must
// be on loopback. Only the operator at the controller sets the destination.
func ForwardPort(dir, acFile, address, name, operation, network, bind string) error {
	mode, err := portMode(network, bind)
	if err != nil {
		return err
	}
	if _, _, err = endpoint(address); err != nil {
		return err
	}
	ap, err := netip.ParseAddrPort(bind)
	if err != nil {
		return err
	}
	until := time.Now().Add(30 * time.Second)
	if mode == stream {
		l, listenErr := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(ap))
		if listenErr != nil {
			return listenErr
		}
		defer l.Close()
		if err = l.SetDeadline(until); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "waiting for one local TCP client", bind)
		c, acceptErr := l.AcceptTCP()
		if acceptErr != nil {
			return acceptErr
		}
		l.Close()
		local := &portIO{conn: c, mode: mode}
		defer local.close()
		if !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
			return errors.New("expected a local client")
		}
		return forwardPort(dir, acFile, address, name, operation, local)
	}
	sock, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(ap))
	if err != nil {
		return err
	}
	defer sock.Close()
	if err = sock.SetReadDeadline(until); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "waiting for one local UDP client", bind)
	return forwardPort(dir, acFile, address, name, operation, &portIO{conn: &localUDP{UDPConn: sock}, mode: mode})
}

// The first local datagram pins the sender for this grant.
type localUDP struct {
	*net.UDPConn
	peer netip.AddrPort
}

func (u *localUDP) Read(buf []byte) (int, error) {
	for {
		n, from, err := u.ReadFromUDPAddrPort(buf)
		if err != nil {
			return 0, err
		}
		if !from.Addr().IsLoopback() {
			continue
		}
		if !u.peer.IsValid() {
			u.peer = from
		}
		if from == u.peer {
			return n, nil
		}
	}
}

func (u *localUDP) Write(buf []byte) (int, error) {
	return u.WriteToUDPAddrPort(buf, u.peer)
}

func forwardPort(dir, acFile, address, name, operation string, local *portIO) error {
	packet, proof, err := buildProof(dir, acFile, name, operation, local.mode)
	if err != nil {
		return err
	}
	local.expiry = time.Unix(int64(binary.BigEndian.Uint32(proof.command[4:8])), 0)
	var first record
	if local.mode == datagram {
		first, err = local.next(30 * time.Second)
		if err != nil {
			return err
		}
		if first.kind != payload {
			return os.ErrDeadlineExceeded
		}
		defer clear(first.body)
	}
	sock, err := dialPeer(address)
	if err != nil {
		return err
	}
	defer sock.Close()
	if _, err = exchangeOn(sock, packet, proof, 2*time.Second); err != nil {
		return err
	}
	keys := proof.records
	last := time.Now()
	for step := uint32(0); step < recordLimit; step++ {
		out := first
		if local.mode != datagram || step != 0 {
			out, err = local.next(10 * time.Millisecond)
			if err != nil {
				return err
			}
		}
		if local.mode == datagram && out.kind == poll && time.Since(last) >= 2*time.Second {
			out.kind = finish
		}
		if !time.Now().Before(local.expiry) {
			return os.ErrDeadlineExceeded
		}
		if err = sock.SetDeadline(earlier(local.expiry, time.Now().Add(2*time.Second))); err != nil {
			return err
		}
		b := out.seal(keys.toService, step)
		clear(out.body)
		if _, err = sock.Write(b); err != nil {
			return err
		}
		var buf [recordSize + 1]byte
		for {
			n, e := sock.Read(buf[:])
			if e != nil {
				return e
			}
			in, ok := openRecord(keys.toAgent, step, buf[:n])
			if !ok {
				continue
			}
			if in.kind == payload || out.kind == payload {
				last = time.Now()
			}
			err = local.apply(in)
			clear(in.body)
			if err != nil {
				return err
			}
			break
		}
		if local.sentFIN && local.gotFIN || local.mode == datagram && out.kind == finish {
			return nil
		}
	}
	return errors.New("private port record limit reached")
}
