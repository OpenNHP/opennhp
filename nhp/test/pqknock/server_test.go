//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Real socket, real keys and the same journal across two opens. A fresh
// final request is a positive control for each group of rejected messages.
func TestSilentServer(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "agent"), filepath.Join(dir, "server")
	if err := Keygen(agentRole, a); err != nil {
		t.Fatal(err)
	}
	if err := Keygen(serverRole, b); err != nil {
		t.Fatal(err)
	}
	agent, _, err := localKey(a, agentRole)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(agent.private[:])
	var first []byte
	for run := range 3 {
		func() {
			s, e := prepare(b, filepath.Join(a, "public"), "demo")
			if e != nil {
				t.Fatal(e)
			}
			defer s.close()
			if run == 2 {
				s.history.file.Close()
			} // Simulate a storage fault on the next new request.
			dst, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if e != nil {
				t.Fatal(e)
			}
			defer dst.Close()
			src, e := net.DialUDP("udp4", nil, dst.LocalAddr().(*net.UDPAddr))
			if e != nil {
				t.Fatal(e)
			}
			defer src.Close()
			ss, ok := agent.exchange(s.check.public)
			defer clear(ss[:])
			if !ok {
				t.Fatal("agent exchange failed")
			}
			packet := func(resource string) []byte {
				cmd, valid := command(labRequest(agent.public, resource), time.Now().Unix()+60)
				if !valid {
					t.Fatal("invalid fixture")
				}
				return seal(cmd, agent.public, s.check.public, s.check.kem.EncapsulationKey(), ss)
			}
			if run == 0 {
				first = packet("demo")
			}
			damaged := bytes.Clone(first)
			damaged[len(damaged)-1] ^= 1
			for _, p := range [][]byte{first[:100], append(bytes.Clone(first), 0), damaged, packet("other"), first, first} {
				if _, e = src.Write(p); e != nil {
					t.Fatal(e)
				}
			}
			if e = Knock(a, filepath.Join(b, "public"), dst.LocalAddr().String(), "demo"); e != nil {
				t.Fatal(e)
			}
			if e = dst.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); e != nil {
				t.Fatal(e)
			}
			var log bytes.Buffer
			if e = s.listen(dst, &log); !errors.Is(e, os.ErrDeadlineExceeded) {
				t.Fatalf("listener stopped: %v", e)
			}
			want := "accepted\n"
			if run == 0 {
				want += want
			}
			if run == 2 {
				want = ""
				if s.history.failed == nil {
					t.Fatal("expected journal failure")
				}
			}
			if log.String() != want {
				t.Fatalf("pass %d: unexpected admissions %q", run, log.String())
			}
			if e = src.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); e != nil {
				t.Fatal(e)
			}
			if _, e = src.Read(make([]byte, 1)); !errors.Is(e, os.ErrDeadlineExceeded) {
				t.Fatalf("unexpected response: %v", e)
			}
		}()
	}
}

func TestReplacePin(t *testing.T) {
	dir := t.TempDir()
	old, next, site := filepath.Join(dir, "old"), filepath.Join(dir, "next"), filepath.Join(dir, "site")
	for _, name := range []string{old, next} {
		if err := Keygen(agentRole, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := Keygen(serverRole, site); err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{old, next} {
		s, err := prepare(site, filepath.Join(pin, "public"), "demo")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{old, next} {
			agent, _, e := localKey(name, agentRole)
			if e != nil {
				t.Fatal(e)
			}
			ss, ok := agent.exchange(s.check.public)
			clear(agent.private[:])
			if !ok {
				t.Fatal("key agreement failed")
			}
			cmd, ok := command(labRequest(agent.public, "demo"), 1000)
			if !ok {
				t.Fatal("command failed")
			}
			packet := seal(cmd, agent.public, s.check.public, s.check.kem.EncapsulationKey(), ss)
			clear(ss[:])
			if _, admitted := s.check.verify(packet, 950); admitted != (name == pin) {
				t.Fatal("incorrect pin after restart")
			}
		}
		s.close()
	}
}

type failedOutput struct{}

func (failedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestOutputFailureDisablesAdmission(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "agent"), filepath.Join(dir, "server")
	if err := Keygen(agentRole, a); err != nil {
		t.Fatal(err)
	}
	if err := Keygen(serverRole, b); err != nil {
		t.Fatal(err)
	}
	s, err := prepare(b, filepath.Join(a, "public"), "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	dst, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	for range 2 {
		if err = Knock(a, filepath.Join(b, "public"), dst.LocalAddr().String(), "demo"); err != nil {
			t.Fatal(err)
		}
	}
	if err = dst.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err = s.listen(dst, failedOutput{}); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("listener stopped: %v", err)
	}
	if len(s.history.seen) != 1 || s.history.failed != nil {
		t.Fatal("expected exactly one durable reservation after local output failed")
	}
}

func prepare(dir, file, resource string) (*server, error) {
	rules := make(policy)
	if err := rules.add(file, resource); err != nil {
		return nil, err
	}
	return preparePolicy(dir, rules)
}
