package core

import (
	"testing"
	"time"
)

// The first knock of a self-registered agent is accepted through
// PeerLookupFallback, before the agent is in the peer pool. It must still
// update the connection's watermark, so that a copy of it is dropped.
func TestFirstKnockAcceptedByFallbackIsTracked(t *testing.T) {
	agent := NewDevice(NHP_AGENT, sentinelPrivateKey(2), nil)
	server := NewDevice(NHP_SERVER, sentinelPrivateKey(34), nil)
	if agent == nil || server == nil {
		t.Fatal("failed to create devices")
	}
	t.Cleanup(agent.Stop)
	t.Cleanup(server.Stop)

	opt := server.GetOption()
	opt.PeerLookupFallback = func(string, int) bool {
		server.AddPeer(&UdpPeer{
			PubKeyBase64: agent.PublicKeyBase64(),
			Type:         NHP_AGENT,
			ExpireTime:   time.Now().Add(time.Hour).Unix(),
		})
		return true
	}
	server.SetOption(opt)

	serverPeer := &UdpPeer{PubKeyBase64: server.PublicKeyBase64(), Type: NHP_SERVER}
	mad, err := agent.MsgToPacket(&MsgData{
		ConnData:      sentinelConnection(agent, 12346, 12347),
		PeerPk:        serverPeer.PublicKey(),
		HeaderType:    NHP_KNK,
		TransactionId: 1,
		Message:       []byte("{}"),
	})
	if err != nil {
		t.Fatalf("MsgToPacket failed: %v", err)
	}
	raw := append([]byte(nil), mad.BasePacket.Content...)

	conn := sentinelConnection(server, 12347, 12346)
	deliver := func() error {
		_, err := server.PacketToMsg(&PacketData{
			BasePacket: &Packet{Content: append([]byte(nil), raw...), HeaderType: NHP_KNK},
			ConnData:   conn,
		})
		return err
	}
	if err := deliver(); err != nil {
		t.Fatalf("a genuine knock was refused: %v", err)
	}
	if err := deliver(); err == nil {
		t.Fatal("a copy of the first knock was accepted on the same connection")
	}
}
