//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"time"
)

func portMode(network, address string) (byte, error) {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !ap.Addr().IsLoopback() || ap.Addr().Is4In6() || ap.Addr().Zone() != "" || ap.Port() == 0 {
		return 0, errors.New("expected a numeric loopback address and a nonzero port")
	}
	switch network {
	case "tcp":
		return stream, nil
	case "udp":
		return datagram, nil
	default:
		return 0, errors.New("expected tcp or udp")
	}
}

// The same adapter runs on both ends. Never split or truncate a datagram.
// TCP EOF closes only the sending half. Polls let the other side keep reading.
type portIO struct {
	conn            net.Conn
	mode            byte
	sentFIN, gotFIN bool
	expiry          time.Time
}

// Use a reset on an incomplete stream so local readers can distinguish a
// transport failure from an authenticated end of stream.
func (p *portIO) close() {
	if c, ok := p.conn.(*net.TCPConn); ok && !p.gotFIN {
		_ = c.SetLinger(0)
	}
	p.conn.Close()
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (p *portIO) next(wait time.Duration) (record, error) {
	if p.sentFIN {
		return record{kind: poll}, nil
	}
	if err := p.conn.SetReadDeadline(earlier(p.expiry, time.Now().Add(wait))); err != nil {
		return record{}, err
	}
	var buf [maxBody + 1]byte
	input := buf[:maxBody]
	if p.mode == datagram {
		input = buf[:]
	}
	n, err := p.conn.Read(input)
	if n > maxBody {
		return record{}, errors.New("UDP datagram exceeds 1024 bytes")
	}
	if n > 0 || (p.mode == datagram && err == nil) {
		return record{payload, buf[:n]}, nil
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return record{kind: poll}, nil
	}
	if p.mode == stream && errors.Is(err, io.EOF) {
		p.sentFIN = true
		return record{kind: finish}, nil
	}
	if err == nil {
		return record{}, io.ErrNoProgress
	}
	return record{}, err
}

func (p *portIO) apply(m record) error {
	if !time.Now().Before(p.expiry) {
		return os.ErrDeadlineExceeded
	}
	if m.kind == poll {
		return nil
	}
	if p.gotFIN {
		return errors.New("data after stream end")
	}
	if m.kind == finish {
		p.gotFIN = true
		if p.mode == datagram {
			return nil
		}
		return p.conn.(*net.TCPConn).CloseWrite()
	}
	if p.mode == stream && len(m.body) == 0 {
		return errors.New("empty stream payload")
	}
	if err := p.conn.SetWriteDeadline(earlier(p.expiry, time.Now().Add(time.Second))); err != nil {
		return err
	}
	n, err := p.conn.Write(m.body)
	if err == nil && n != len(m.body) {
		return io.ErrShortWrite
	}
	return err
}
