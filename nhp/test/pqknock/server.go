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
	family, addr, err := endpoint(address)
	if err != nil {
		return err
	}
	s, err := prepare(dir, agentFile, resource)
	if err != nil {
		return err
	}
	defer s.close()
	sock, err := net.ListenUDP(family, addr)
	if err != nil {
		return err
	}
	defer sock.Close()
	fmt.Fprintln(os.Stderr, "lab listener ready", sock.LocalAddr())
	return s.listen(sock, os.Stdout)
}

type server struct {
	check   verifier
	shared  secret
	history *journal
}

func (s *server) close() {
	clear(s.shared[:])
	s.history.file.Close()
}

func prepare(dir, agentFile, resource string) (*server, error) {
	if resource == "" {
		return nil, errors.New("expected an authorized resource")
	}
	var agent publicKey
	raw, err := readKey(agentFile, agentRole, "public", len(agent))
	if err != nil {
		return nil, err
	}
	copy(agent[:], raw)
	self, kem, err := localKey(dir, serverRole)
	if err != nil {
		return nil, err
	}
	defer clear(self.private[:])
	home, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer home.Close()
	history, err := openJournal(home, self.public)
	if err != nil {
		return nil, err
	}
	s := &server{history: history}
	// A single trusted peer. No network input reaches the native provider.
	var ok bool
	s.shared, ok = self.exchange(agent)
	if !ok {
		s.close()
		return nil, errors.New("agent key agreement failed")
	}
	s.check = verifier{
		public: self.public, kem: kem,
		directory: map[locator]entry{locate(agent): {agent, labRequest(agent, resource)}},
		derive: func(pk publicKey) (secret, bool) {
			if pk != agent {
				return secret{}, false
			}
			return s.shared, true
		},
	}
	return s, nil
}

// The receive loop has no send path. Read an extra byte so that a longer
// datagram with a valid prefix can never pass the exact-length check.
func (s *server) listen(sock *net.UDPConn, log io.Writer) error {
	var buf [packetSize + 1]byte
	disabled := false
	for {
		n, _, err := sock.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			return err
		}
		if disabled {
			continue
		}
		v, verifiedOK := s.check.verify(buf[:n], time.Now().Unix())
		if !verifiedOK {
			continue
		}
		accepted, err := s.history.reserve(v, time.Now().Unix())
		if err != nil {
			// Keep the port bound. Closing it could produce ICMP errors.
			disabled = true
			fmt.Fprintln(os.Stderr, "admission disabled until restart:", err)
			continue
		}
		// A slow sync may consume an ID past expiry. Never report it as valid.
		if accepted && time.Now().Unix() < v.expiry {
			if _, err = fmt.Fprintln(log, "accepted"); err != nil {
				disabled = true
				fmt.Fprintln(os.Stderr, "admission disabled after local output failure")
			}
		}
	}
}
