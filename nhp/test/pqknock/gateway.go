//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

// Gateway confirms only a grant that the pinned controller has accepted.
func Gateway(dir, policyFile, address, issuerDir, acFile, acAddress string) error {
	rules, err := loadPolicy(policyFile)
	if err != nil {
		return err
	}
	s, err := prepareGateway(dir, rules, issuerDir, acFile, acAddress)
	if err != nil {
		return err
	}
	defer s.close()
	return s.run(address)
}

type forwarder struct {
	peer    *link
	address string
	slots   chan struct{}
	devices map[locator]chan struct{}
	work    sync.WaitGroup
}

func prepareGateway(dir string, rules policy, issuerDir, acFile, acAddress string) (*server, error) {
	if _, _, err := endpoint(acAddress); err != nil {
		return nil, err
	}
	peer, err := openLink(issuerDir, issuerRole, acFile, acRole)
	if err != nil {
		return nil, err
	}
	s, err := preparePolicy(dir, rules)
	if err != nil {
		peer.clear()
		return nil, err
	}
	s.check.mode = access
	devices := make(map[locator]chan struct{}, len(rules))
	for id := range rules {
		devices[id] = make(chan struct{}, 4)
	}
	s.gateway = &forwarder{peer: peer, address: acAddress, slots: make(chan struct{}, 16), devices: devices}
	return s, nil
}

func (f *forwarder) full(id locator) bool {
	slots := f.devices[id]
	return len(slots) == cap(slots)
}

// Only the listener adds work, after checking capacity and syncing the
// request. Workers own their replies and never access the journal.
func (f *forwarder) forward(v verified, sock *net.UDPConn, src netip.AddrPort) {
	device := f.devices[v.agent]
	device <- struct{}{}
	f.slots <- struct{}{}
	f.work.Go(func() {
		defer func() { <-device; <-f.slots }()
		cmd := v.reply.command // Copy the authenticated reference and original deadline.
		cmd[3] = issue
		id := grantID(v.agent, v.operation, v.resource)
		copy(cmd[8:24], id[:])
		if err := f.peer.send(f.address, cmd, 750*time.Millisecond); err != nil {
			return
		}
		if time.Now().Unix() < v.expiry {
			_, _ = sock.WriteToUDPAddrPort(v.reply.seal(), src)
		}
	})
}
