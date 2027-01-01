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
	return requestMode(dir, serverFile, address, resource, silent)
}

// KnockAck waits for confirmation of a local admission, with no retry.
func KnockAck(dir, serverFile, address, resource string) error {
	return requestMode(dir, serverFile, address, resource, receipt)
}

func requestMode(dir, serverFile, address, resource string, mode byte) error {
	if resource == "" {
		return errors.New("expected resource")
	}
	agent, _, err := localKey(dir, agentRole)
	if err != nil {
		return err
	}
	defer clear(agent.private[:])
	var peer publicKey
	raw, err := readKey(serverFile, serverRole, "public", len(peer)+mlkem.EncapsulationKeySize768)
	if err != nil {
		return err
	}
	copy(peer[:], raw)
	ek, err := mlkem.NewEncapsulationKey768(raw[len(peer):])
	if err != nil {
		return err
	}
	ss, ok := agent.exchange(peer)
	defer clear(ss[:])
	if !ok {
		return errors.New("server key agreement failed")
	}
	cmd, ok := command(labRequest(agent.public, resource), time.Now().Unix()+60)
	if !ok {
		return errors.New("invalid knock request")
	}
	cmd[3] = mode
	p, answer := encapsulate(cmd, agent.public, peer, ek, ss)
	return exchange(address, p, answer, 2*time.Second)
}

func exchange(address string, p []byte, answer *reply, timeout time.Duration) error {
	family, addr, err := endpoint(address)
	if err != nil {
		return err
	}
	if len(p) != packetSize {
		return errors.New("incorrect packet size")
	}
	sock, err := net.DialUDP(family, nil, addr)
	if err != nil {
		return err
	}
	defer sock.Close()
	if err = noFragment(sock, family); err != nil {
		return err
	}
	if err = sock.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	n, err := sock.Write(p)
	if err != nil {
		return err
	}
	if n != packetSize {
		return errors.New("short UDP write")
	}
	if answer == nil {
		return nil
	}
	var response [ackSize + 1]byte
	for {
		size, readErr := sock.Read(response[:])
		if readErr != nil {
			return readErr
		}
		if answer.confirms(response[:size], time.Now().Unix()) {
			return nil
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
