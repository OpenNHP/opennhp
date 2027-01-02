//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// Serve accepts one pinned agent and resource. Its only effect after
// recording the operation is a line on the local output stream.
func Serve(dir, agentFile, address, resource string) error {
	rules := make(policy)
	if err := rules.add(agentFile, resource); err != nil {
		return err
	}
	return serve(dir, rules, address, silent)
}

func serve(dir string, rules policy, address string, mode byte) error {
	s, err := preparePolicy(dir, rules)
	if err != nil {
		return err
	}
	defer s.close()
	s.check.mode = mode
	return s.run(address)
}

func (s *server) run(address string) error {
	family, addr, err := endpoint(address)
	if err != nil {
		return err
	}
	sock, err := net.ListenUDP(family, addr)
	if err != nil {
		return err
	}
	defer sock.Close()
	fmt.Fprintln(os.Stderr, "lab listener ready", sock.LocalAddr())
	return s.listen(sock, os.Stdout)
}

type server struct {
	check        verifier
	shared       map[publicKey]*secret
	history      *journal
	store        *replayStore
	gateway      *forwarder
	backend      *resource
	ports        *portServer
	grantBuckets map[[16]byte]grantBucket
}

func (s *server) close() {
	if s.gateway != nil {
		s.gateway.peer.clear()
	}
	for _, ss := range s.shared {
		clear(ss[:])
	}
	if s.store != nil {
		s.store.client.Close()
	} else {
		s.history.close()
	}
}

func preparePolicy(dir string, rules policy) (*server, error) {
	return prepareRole(dir, serverRole, rules)
}

func prepareRole(dir, role string, rules policy) (*server, error) {
	if len(rules) == 0 {
		return nil, errors.New("empty policy")
	}
	// A distinct private-file checksum prevents accidental mode changes.
	address, replica := os.LookupEnv("PQKNOCK_ETCD")
	file := "private"
	if replica {
		file = replicaFile
	}
	self, kem, err := readPair(dir, role, file)
	if err != nil {
		return nil, err
	}
	defer clear(self.private[:])
	s := &server{shared: make(map[publicKey]*secret, len(rules))}
	if replica {
		s.store, err = connectStore(address, self.public)
		if err != nil {
			return nil, err
		}
		if err = s.store.ready(); err != nil {
			s.close()
			return nil, err
		}
	} else {
		home, e := os.OpenRoot(dir)
		if e != nil {
			return nil, e
		}
		defer home.Close()
		s.history, err = openJournal(home, self.public)
		if err != nil {
			return nil, err
		}
	}
	// Precompute once per device, even for a device with many resources.
	for _, peer := range rules {
		ss, ok := self.exchange(peer.key)
		if !ok {
			clear(ss[:])
			s.close()
			return nil, errors.New("agent key agreement failed")
		}
		s.shared[peer.key] = (*secret)(&ss)
	}
	s.check = verifier{public: self.public, kem: kem, directory: rules,
		derive: func(pk publicKey) (secret, bool) {
			ss, ok := s.shared[pk]
			if !ok {
				return secret{}, false
			}
			return *ss, true
		}}
	return s, nil
}

// Read an extra byte so that a longer
// datagram with a valid prefix can never pass the exact-length check.
func (s *server) listen(sock *net.UDPConn, log io.Writer) error {
	if s.check.mode == access {
		if s.gateway == nil {
			return errors.New("missing controller")
		}
		defer s.gateway.work.Wait()
	}
	if s.check.mode == fetch {
		if s.backend == nil || s.check.issuer == nil {
			return errors.New("missing private resource")
		}
		defer s.backend.work.Wait()
	}
	if s.check.mode == stream || s.check.mode == datagram {
		if s.ports == nil || s.check.issuer == nil {
			return errors.New("missing private port")
		}
		defer s.ports.shutdown()
	}
	var buf [packetSize + 1]byte
	disabled := false
	var lastStoreError time.Time
	for {
		n, src, err := sock.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			return err
		}
		if disabled || (s.gateway != nil && len(s.gateway.slots) == cap(s.gateway.slots)) {
			continue
		}
		if s.ports != nil && n == recordSize {
			s.ports.receive(src, buf[:n])
			continue
		}
		v, verifiedOK := s.check.verify(buf[:n], time.Now().Unix())
		if !verifiedOK || (s.gateway != nil && s.gateway.full(v.agent)) {
			continue
		}
		openPort := s.ports != nil && v.agent != *s.check.issuer
		if openPort && s.ports.full(src) {
			continue
		}
		read := s.backend != nil && v.agent != *s.check.issuer
		if read && len(s.backend.slots) == cap(s.backend.slots) {
			continue
		}
		now := time.Now().Unix()
		accepted, err := s.admit(&v, now)
		if err != nil && s.store != nil {
			// Unknown outcome. Do not retry this datagram or use local state.
			// A later fresh request can succeed when quorum returns.
			if time.Since(lastStoreError) >= time.Minute {
				fmt.Fprintln(os.Stderr, "shared replay decision unavailable:", err)
				lastStoreError = time.Now()
			}
			continue
		}
		if err != nil {
			// Keep the port bound. Closing it could produce ICMP errors.
			disabled = true
			fmt.Fprintln(os.Stderr, "admission disabled:", err)
			continue
		}
		// A slow sync may consume an ID past expiry. Never report it as valid.
		if accepted && time.Now().Unix() < v.expiry {
			if s.check.mode == access {
				s.gateway.forward(v, sock, src)
				continue
			}
			if openPort {
				s.ports.start(sock, src, v)
				continue
			}
			if read {
				s.backend.dispatch(v, sock, src)
				continue
			}
			if _, err = fmt.Fprintln(log, "accepted"); err != nil {
				disabled = true
				fmt.Fprintln(os.Stderr, "admission disabled after local output failure:", err)
				continue
			}
			if v.reply != nil && time.Now().Unix() < v.expiry {
				// No retries, error datagrams or response before a durable decision.
				_, _ = sock.WriteToUDPAddrPort(v.reply.seal(), src)
			}
		}
	}
}
