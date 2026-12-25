package server

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

// Reloading agent.toml builds new peer objects. A knock captured before the
// reload must stay refused after it.
func TestReloadingAgentPeersKeepsReplayProtection(t *testing.T) {
	agent := core.NewDevice(core.NHP_AGENT, core.NewECDH(core.ECC_CURVE25519).PrivateKey(), nil)
	device := core.NewDevice(core.NHP_SERVER, core.NewECDH(core.ECC_CURVE25519).PrivateKey(), nil)
	if agent == nil || device == nil {
		t.Fatal("failed to create devices")
	}
	t.Cleanup(agent.Stop)
	t.Cleanup(device.Stop)
	s := &UdpServer{device: device, agentPeerMap: make(map[string]*core.UdpPeer)}
	reload := func() {
		t.Helper()
		if err := s.updateAgentPeers([]*core.UdpPeer{{
			PubKeyBase64: agent.PublicKeyBase64(),
			ExpireTime:   time.Now().Add(time.Hour).Unix(),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	reload()

	serverPeer := &core.UdpPeer{PubKeyBase64: device.PublicKeyBase64(), Type: core.NHP_SERVER}
	mad, err := agent.MsgToPacket(&core.MsgData{
		HeaderType:    core.NHP_KNK,
		CipherScheme:  common.CIPHER_SCHEME_CURVE,
		TransactionId: agent.NextCounterIndex(),
		Message:       []byte("{}"),
		PeerPk:        serverPeer.PublicKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := append([]byte(nil), mad.BasePacket.Content...)
	deliver := func(ip string) error {
		_, err := device.PacketToMsg(&core.PacketData{
			BasePacket: &core.Packet{Content: append([]byte(nil), raw...), HeaderType: core.NHP_KNK},
			ConnData: &core.ConnectionData{
				Device:      device,
				LocalAddr:   &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 62206},
				RemoteAddr:  &net.UDPAddr{IP: net.ParseIP(ip), Port: 5000},
				InitTime:    time.Now().UnixNano(),
				CookieStore: &core.CookieStore{},
				BlockSignal: make(chan struct{}, 1),
				StopSignal:  make(chan struct{}),
			},
		})
		return err
	}

	if err := deliver("192.0.2.10"); err != nil {
		t.Fatalf("a genuine knock was refused: %v", err)
	}
	reload()
	if err := deliver("198.51.100.20"); !errors.Is(err, core.ErrReplayPacketReceived) {
		t.Fatalf("replay after reload: err = %v, want %v", err, core.ErrReplayPacketReceived)
	}
}
