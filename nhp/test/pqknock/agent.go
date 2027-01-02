//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"crypto/mlkem"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

// Both endpoints reconstruct the same fixed lab request from pinned inputs.
func labRequest(agent publicKey, resource string) common.AgentKnockMsg {
	id := locate(agent)
	return common.AgentKnockMsg{HeaderType: core.NHP_KNK, UserId: "lab", DeviceId: hex.EncodeToString(id[:]), AuthServiceId: "lab", ResourceId: resource}
}

func endpoint(address string) (string, *net.UDPAddr, error) {
	ap, err := netip.ParseAddrPort(address)
	ip := ap.Addr()
	if err != nil || ap.Port() == 0 || ip.Is4In6() || ip.Zone() != "" || !(ip.IsLoopback() || ip.IsPrivate()) {
		return "", nil, errors.New("use a numeric loopback or private IP and a nonzero port")
	}
	family := "udp4"
	if ip.Is6() {
		family = "udp6"
	}
	return family, net.UDPAddrFromAddrPort(ap), nil
}

// Knock sends one request and never waits for a response or retries.
func Knock(dir, serverFile, address, resource string) error {
	_, err := requestMode(dir, serverFile, address, resource, silent)
	return err
}

// KnockAck waits for confirmation of a local admission, with no retry.
func KnockAck(dir, serverFile, address, resource string) error {
	_, err := requestMode(dir, serverFile, address, resource, receipt)
	return err
}

// Request returns an operation ID only after the gateway confirms a grant.
func Request(dir, serverFile, address, resource string) (string, error) {
	return requestMode(dir, serverFile, address, resource, access)
}

func requestMode(dir, serverFile, address, resource string, mode byte) (string, error) {
	if resource == "" {
		return "", errors.New("expected resource")
	}
	link, err := openLink(dir, agentRole, serverFile, serverRole)
	if err != nil {
		return "", err
	}
	defer link.clear()
	cmd, ok := command(labRequest(link.from, resource), time.Now().Unix()+60)
	if !ok {
		return "", errors.New("invalid knock request")
	}
	cmd[3] = mode
	if err = link.send(address, cmd, 2*time.Second); err != nil {
		return "", err
	}
	return hex.EncodeToString(cmd[8:24]), nil
}

// A link holds the static result in process memory only.
type link struct {
	from, to publicKey
	ek       *mlkem.EncapsulationKey768
	shared   secret
}

func (l *link) clear() { clear(l.shared[:]) }

func openLink(dir, localRole, file, peerRole string) (*link, error) {
	agent, _, err := localKey(dir, localRole)
	if err != nil {
		return nil, err
	}
	defer clear(agent.private[:])
	var peer publicKey
	raw, err := readKey(file, peerRole, "public", len(peer)+mlkem.EncapsulationKeySize768)
	if err != nil {
		return nil, err
	}
	copy(peer[:], raw)
	ek, err := mlkem.NewEncapsulationKey768(raw[len(peer):])
	if err != nil {
		return nil, err
	}
	ss, ok := agent.exchange(peer)
	defer clear(ss[:])
	if !ok {
		return nil, errors.New("peer key agreement failed")
	}
	return &link{agent.public, peer, ek, ss}, nil
}

func (l *link) send(address string, cmd [commandSize]byte, timeout time.Duration) error {
	p, answer := encapsulate(cmd, l.from, l.to, l.ek, l.shared)
	return exchange(address, p, answer, timeout)
}

func exchange(address string, p []byte, answer *reply, timeout time.Duration) error {
	_, err := exchangeResult(address, p, answer, timeout)
	return err
}

func exchangeResult(address string, p []byte, answer *reply, timeout time.Duration) ([]byte, error) {
	sock, err := dialPeer(address)
	if err != nil {
		return nil, err
	}
	defer sock.Close()
	return exchangeOn(sock, p, answer, timeout)
}

func dialPeer(address string) (*net.UDPConn, error) {
	family, addr, err := endpoint(address)
	if err != nil {
		return nil, err
	}
	sock, err := net.DialUDP(family, nil, addr)
	if err != nil {
		return nil, err
	}
	if err = noFragment(sock, family); err != nil {
		sock.Close()
		return nil, err
	}
	return sock, nil
}

func exchangeOn(sock *net.UDPConn, p []byte, answer *reply, timeout time.Duration) ([]byte, error) {
	if len(p) != packetSize {
		return nil, errors.New("incorrect packet size")
	}
	if err := sock.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	n, err := sock.Write(p)
	if err != nil {
		return nil, err
	}
	if n != packetSize {
		return nil, errors.New("short UDP write")
	}
	if answer == nil {
		return nil, nil
	}
	var response [dataSize + 1]byte
	for {
		size, readErr := sock.Read(response[:])
		if readErr != nil {
			return nil, readErr
		}
		if body, ok := answer.decode(response[:size], time.Now().Unix()); ok {
			return body, nil
		}
	}
}

func noFragment(sock *net.UDPConn, family string) error {
	level, option, value := unix.IPPROTO_IP, ipv4Option, ipv4Value
	if family == "udp6" {
		level, option, value = unix.IPPROTO_IPV6, unix.IPV6_DONTFRAG, 1
	}
	raw, err := sock.SyscallConn()
	if err != nil {
		return err
	}
	var optErr error
	var actual int
	err = raw.Control(func(fd uintptr) {
		optErr = unix.SetsockoptInt(int(fd), level, option, value)
		if optErr == nil {
			actual, optErr = unix.GetsockoptInt(int(fd), level, option)
		}
	})
	if err != nil {
		return err
	}
	if optErr != nil {
		return optErr
	}
	if actual != value {
		return errors.New("cannot confirm no-fragment option")
	}
	return nil
}
