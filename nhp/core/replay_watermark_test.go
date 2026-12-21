package core

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// knockReplayFixture sends real encrypted knocks from an agent to a server.
type knockReplayFixture struct {
	agent, server *Device
	port          int
}

func newKnockReplayFixture(t *testing.T) *knockReplayFixture {
	t.Helper()
	f := &knockReplayFixture{
		agent: NewDevice(NHP_AGENT, sentinelPrivateKey(2), nil),
		port:  20000,
	}
	if f.agent == nil {
		t.Fatal("failed to create the agent device")
	}
	t.Cleanup(f.agent.Stop)
	f.startServer(t)
	return f
}

// startServer replaces the server with a new one holding the same key, as a
// restart does.
func (f *knockReplayFixture) startServer(t *testing.T) {
	t.Helper()
	f.server = NewDevice(NHP_SERVER, sentinelPrivateKey(34), nil)
	if f.server == nil {
		t.Fatal("failed to create the server device")
	}
	t.Cleanup(f.server.Stop)
}

func (f *knockReplayFixture) agentPeer() *UdpPeer {
	return &UdpPeer{PubKeyBase64: f.agent.PublicKeyBase64(), Type: NHP_AGENT, ExpireTime: time.Now().Add(time.Hour).Unix()}
}

// acceptUnlisted mimics nhp-server's keystore lookup, which adds a
// self-registered agent to the pool while its first packet is being validated.
func (f *knockReplayFixture) acceptUnlisted() {
	server := f.server
	opt := server.GetOption()
	opt.PeerLookupFallback = func(string, int) bool {
		server.AddPeer(f.agentPeer())
		return true
	}
	server.SetOption(opt)
}

func (f *knockReplayFixture) knock(t *testing.T) []byte {
	t.Helper()
	server := &UdpPeer{PubKeyBase64: f.server.PublicKeyBase64(), Type: NHP_SERVER}
	mad, err := f.agent.MsgToPacket(&MsgData{
		ConnData:      sentinelConnection(f.agent, 12346, 12347),
		PeerPk:        server.PublicKey(),
		HeaderType:    NHP_KNK,
		TransactionId: f.agent.NextCounterIndex(),
		Message:       []byte("{}"),
	})
	if err != nil {
		t.Fatalf("MsgToPacket failed: %v", err)
	}
	return append([]byte(nil), mad.BasePacket.Content...)
}

// deliver hands the packet to the server on a connection it has not seen.
func (f *knockReplayFixture) deliver(raw []byte) (*ConnectionData, error) {
	pd := f.packetData(raw)
	_, err := f.server.PacketToMsg(pd)
	return pd.ConnData, err
}

// validateAt runs peer validation with the server's clock reading now.
func (f *knockReplayFixture) validateAt(t *testing.T, raw []byte, now time.Time) (*ConnectionData, error) {
	t.Helper()
	pd := f.packetData(raw)
	pd.InitTime = now.UnixNano()
	ppd, err := f.server.createPacketParserData(pd)
	if err != nil {
		t.Fatalf("createPacketParserData failed: %v", err)
	}
	defer ppd.Destroy()
	return pd.ConnData, ppd.validatePeer()
}

func (f *knockReplayFixture) packetData(raw []byte) *PacketData {
	f.port++
	return &PacketData{
		BasePacket: &Packet{Content: append([]byte(nil), raw...), HeaderType: NHP_KNK},
		ConnData:   sentinelConnection(f.server, 12347, f.port),
	}
}

func (f *knockReplayFixture) mustAccept(t *testing.T, raw []byte) {
	t.Helper()
	if _, err := f.deliver(raw); err != nil {
		t.Fatalf("a genuine knock was refused: %v", err)
	}
}

func (f *knockReplayFixture) mustRefuse(t *testing.T, raw []byte, want error) *ConnectionData {
	t.Helper()
	conn, err := f.deliver(raw)
	if !errors.Is(err, want) {
		t.Fatalf("replayed knock: err = %v, want %v", err, want)
	}
	return conn
}

func TestKnockReplayRefusedForListedAgent(t *testing.T) {
	f := newKnockReplayFixture(t)
	f.server.AddPeer(f.agentPeer())
	raw := f.knock(t)
	f.mustAccept(t, raw)
	f.mustRefuse(t, raw, ErrReplayPacketReceived)
	f.mustAccept(t, f.knock(t))
}

func TestKnockReplayRefusedForFirstKnockOfSelfRegisteredAgent(t *testing.T) {
	f := newKnockReplayFixture(t)
	f.acceptUnlisted()
	raw := f.knock(t)
	f.mustAccept(t, raw)
	f.mustRefuse(t, raw, ErrReplayPacketReceived)
	f.mustAccept(t, f.knock(t))
}

func TestKnockReplayRefusedAfterPeerIsReplacedOrRemoved(t *testing.T) {
	f := newKnockReplayFixture(t)
	f.acceptUnlisted()
	f.server.AddPeer(f.agentPeer())
	raw := f.knock(t)
	f.mustAccept(t, raw)

	f.server.AddPeer(f.agentPeer())
	f.mustRefuse(t, raw, ErrReplayPacketReceived)

	f.server.RemovePeer(f.agent.PublicKeyBase64())
	f.mustRefuse(t, raw, ErrReplayPacketReceived)

	f.mustAccept(t, f.knock(t))
}

func TestKnockReplayRefusedAfterServerRestart(t *testing.T) {
	for name, register := range map[string]func(*knockReplayFixture){
		"listed":          func(f *knockReplayFixture) { f.server.AddPeer(f.agentPeer()) },
		"self-registered": (*knockReplayFixture).acceptUnlisted,
	} {
		t.Run(name, func(t *testing.T) {
			f := newKnockReplayFixture(t)
			register(f)
			raw := f.knock(t)
			f.mustAccept(t, raw)

			f.startServer(t)
			register(f)
			conn := f.mustRefuse(t, raw, ErrStalePacketReceived)
			// A slow clock looks the same, so it must not get the sender blocked.
			if got := atomic.LoadInt32(&conn.RecvThreatCount); got != 0 {
				t.Fatalf("RecvThreatCount = %d, want 0", got)
			}
			f.mustAccept(t, f.knock(t))
		})
	}
}

// An agent whose clock was far ahead must be able to knock again as soon as the
// clock is corrected.
func TestKnockDatedTooFarAheadDoesNotLockAgentOut(t *testing.T) {
	f := newKnockReplayFixture(t)
	f.server.AddPeer(f.agentPeer())
	now := time.Now()
	f.server.startTime = now.Add(-2 * time.Hour).UnixNano()

	// The agent stamps packets with the real time, so move the server's clock
	// back instead of the agent's forward.
	conn, err := f.validateAt(t, f.knock(t), now.Add(-time.Hour))
	if !errors.Is(err, ErrStalePacketReceived) {
		t.Fatalf("knock dated an hour ahead: err = %v, want %v", err, ErrStalePacketReceived)
	}
	if got := atomic.LoadInt32(&conn.RecvThreatCount); got != 0 {
		t.Fatalf("RecvThreatCount = %d, want 0", got)
	}
	if n := len(f.server.replayWatermarks.sendTimes); n != 0 {
		t.Fatalf("a refused knock left %d watermarks, want 0", n)
	}
	if _, err := f.validateAt(t, f.knock(t), now.Add(-5*time.Minute)); err != nil {
		t.Fatalf("a knock five minutes ahead was refused: %v", err)
	}
}

func TestTooFarAheadAppliesToAgentsOnServerOnly(t *testing.T) {
	const now = 1000
	const limit = now + AgentRecvFutureSkewSeconds*int64(time.Second)
	for _, tc := range []struct {
		device, peer int
		sendTime     int64
		want         bool
	}{
		{NHP_SERVER, NHP_AGENT, limit, false},
		{NHP_SERVER, NHP_AGENT, limit + 1, true},
		{NHP_SERVER, DHP_AGENT, limit + 1, true},
		{NHP_SERVER, NHP_AC, limit + 1, false},
		{NHP_AGENT, NHP_SERVER, limit + 1, false},
	} {
		d := &Device{deviceType: tc.device}
		if got := d.tooFarAhead(tc.peer, tc.sendTime, now); got != tc.want {
			t.Errorf("device %d, peer %d, sendTime %d: got %v, want %v", tc.device, tc.peer, tc.sendTime, got, tc.want)
		}
	}
}

func TestPredatesStartAppliesToAgentsOnServerOnly(t *testing.T) {
	const start = 1000
	for _, tc := range []struct {
		device, peer int
		sendTime     int64
		want         bool
	}{
		{NHP_SERVER, NHP_AGENT, start - 1, true},
		{NHP_SERVER, DHP_AGENT, start - 1, true},
		{NHP_SERVER, NHP_AGENT, start, false},
		{NHP_SERVER, NHP_AC, start - 1, false},
		{NHP_SERVER, NHP_RELAY, start - 1, false},
		{NHP_AC, NHP_SERVER, start - 1, false},
		{NHP_AGENT, NHP_SERVER, start - 1, false},
	} {
		d := &Device{deviceType: tc.device, startTime: start}
		if got := d.predatesStart(tc.peer, tc.sendTime); got != tc.want {
			t.Errorf("device %d, peer %d, sendTime %d: got %v, want %v", tc.device, tc.peer, tc.sendTime, got, tc.want)
		}
	}
}

func TestReplayWatermarksAcceptOneOfConcurrentCopies(t *testing.T) {
	var w replayWatermarks
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !w.isReplayOtherwiseUpdate([]byte("key"), 100, 100) {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := accepted.Load(); got != 1 {
		t.Fatalf("accepted %d copies, want 1", got)
	}
}

func TestReplayWatermarksForgetOnlyIdleKeys(t *testing.T) {
	var w replayWatermarks
	now := time.Now().UnixNano()
	w.isReplayOtherwiseUpdate([]byte("idle"), now, now)
	later := now + replayWatermarkTTL + 1
	recent := later - DefaultRecvStalenessFloorSeconds*int64(time.Second)
	w.isReplayOtherwiseUpdate([]byte("recent"), recent, now)
	w.isReplayOtherwiseUpdate([]byte("other"), later, later)

	if _, ok := w.sendTimes["idle"]; ok {
		t.Error("an idle key was kept, so the map would grow without bound")
	}
	if !w.isReplayOtherwiseUpdate([]byte("recent"), recent, later) {
		t.Error("a watermark was dropped while its packet still passes the staleness floor")
	}
}
