//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// ServePort binds one private service to one resource. Never accept a
// destination address or transport from a network packet.
func ServePort(dir, issuer, policyFile, address, name, network, target string) error {
	rules, err := loadPolicy(policyFile)
	if err != nil {
		return err
	}
	s, err := portController(dir, issuer, rules, name, network, target)
	if err != nil {
		return err
	}
	defer s.close()
	return s.run(address)
}

func portController(dir, issuer string, rules policy, name, network, target string) (*server, error) {
	mode, err := portMode(network, target)
	if err != nil {
		return nil, err
	}
	for _, peer := range rules {
		for _, m := range peer.allowed {
			if m.ResourceId != name {
				return nil, errors.New("port policy must name only the configured resource")
			}
		}
	}
	s, err := controller(dir, issuer, rules)
	if err != nil {
		return nil, err
	}
	s.check.mode = mode
	s.ports = &portServer{network: network, target: target, active: make(map[netip.AddrPort]*portSession), stop: make(chan struct{})}
	return s, nil
}

type portServer struct {
	network, target string
	mu              sync.Mutex
	active          map[netip.AddrPort]*portSession
	stop            chan struct{}
	work            sync.WaitGroup
}

type portSession struct {
	keys *recordKeys
	step uint32 // Only the listener advances the input step.
	in   chan record
}

func (p *portServer) shutdown() {
	close(p.stop)
	p.work.Wait()
}

// Only the listener creates sessions. Check capacity before spending a grant.
func (p *portServer) full(src netip.AddrPort) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.active) >= 8 || p.active[src] != nil
}

func (p *portServer) receive(src netip.AddrPort, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.active[src]
	if s == nil {
		return
	}
	m, ok := openRecord(s.keys.toService, s.step, b)
	if !ok {
		return
	}
	select {
	case s.in <- m:
		s.step++
	default:
		clear(m.body)
	}
}

// The proof has spent the grant. A second, authenticated record on the
// same socket is required before any connection to the local service.
func (p *portServer) start(sock *net.UDPConn, src netip.AddrPort, v verified) {
	s := &portSession{keys: v.reply.records, in: make(chan record, 1)}
	p.mu.Lock()
	p.active[src] = s
	p.mu.Unlock()
	p.work.Go(func() {
		defer func() {
			p.mu.Lock()
			delete(p.active, src)
			p.mu.Unlock()
		}()
		until := time.Unix(v.expiry, 0)
		if !time.Now().Before(until) {
			return
		}
		if _, err := sock.WriteToUDPAddrPort(v.reply.seal(), src); err != nil {
			return
		}
		var local *portIO
		for step := uint32(0); step < recordLimit; step++ {
			var m record
			select {
			case <-p.stop:
				return
			case <-time.After(min(2*time.Second, time.Until(until))):
				return
			case m = <-s.in:
			}
			if !time.Now().Before(until) {
				return
			}
			if local == nil {
				d := net.Dialer{Deadline: earlier(until, time.Now().Add(time.Second))}
				conn, err := d.Dial(p.network, p.target)
				if err != nil {
					return
				}
				local = &portIO{conn: conn, mode: v.reply.command[3], expiry: until}
				defer local.close()
			}
			err := local.apply(m)
			clear(m.body)
			if err != nil {
				return
			}
			out, err := local.next(10 * time.Millisecond)
			if err != nil || !time.Now().Before(until) {
				return
			}
			b := out.seal(s.keys.toAgent, step)
			clear(out.body)
			if _, err = sock.WriteToUDPAddrPort(b, src); err != nil {
				return
			}
			if local.gotFIN && (local.sentFIN || local.mode == datagram) {
				return
			}
		}
	})
}
