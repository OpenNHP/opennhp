package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

type relaySlotServer struct {
	*UdpServer
	t     *testing.T
	inner string
}

func newRelaySlotServer(t *testing.T) *relaySlotServer {
	t.Helper()
	newKey := func() []byte {
		key := make([]byte, core.PrivateKeySize)
		if _, err := rand.Read(key); err != nil {
			t.Fatal(err)
		}
		key[0] &= 0x7f // keep it valid for SM2 too
		return key
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"config.toml": fmt.Sprintf("PrivateKeyBase64 = %q\nListenIp = \"127.0.0.1\"\nListenPort = 0\nHostname = \"localhost\"\nLogLevel = 1\nDatabasePath = %q\n",
			base64.StdEncoding.EncodeToString(newKey()), filepath.Join(dir, "db", "keys.db")),
		"http.toml": "", "srcip.toml": "", "resource.toml": "", "tee.toml": "",
		"agent.toml": "", "ac.toml": "", "db.toml": "", "relay.toml": "",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, "etc", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &UdpServer{}
	if err := s.Start(dir, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	s.packetLimiter = nil // reach the cap at once instead of over many seconds

	serverKey, err := base64.StdEncoding.DecodeString(s.device.PublicKeyBase64())
	if err != nil {
		t.Fatal(err)
	}
	// The slot is taken before the inner packet is authenticated, so any
	// well-formed packet will do.
	agent := core.NewDevice(core.NHP_AGENT, newKey(), nil)
	mad, err := agent.MsgToPacket(&core.MsgData{
		HeaderType: core.NHP_KNK, CipherScheme: common.CIPHER_SCHEME_CURVE, TransactionId: agent.NextCounterIndex(),
		PeerPk: serverKey, Compress: true, Message: []byte("{}"), ConnData: &core.ConnectionData{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &relaySlotServer{UdpServer: s, t: t, inner: base64.StdEncoding.EncodeToString(mad.BasePacket.Content)}
}

// request forwards one client request through the relay at relayPort.
func (s *relaySlotServer) request(relayPort int, ip string, port int) error {
	s.t.Helper()
	body, err := json.Marshal(common.RelayForwardMsg{SourceAddr: &common.NetAddress{Ip: ip, Port: port}, InnerPacket: s.inner})
	if err != nil {
		s.t.Fatal(err)
	}
	return s.HandleRelayForward(&core.PacketParserData{
		ConnData:    &core.ConnectionData{RemoteAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort}},
		BodyMessage: body,
	})
}

func (s *relaySlotServer) mustRequest(relayPort int, ip string, port int) {
	s.t.Helper()
	if err := s.request(relayPort, ip, port); err != nil {
		s.t.Fatalf("request from %s:%d refused: %v", ip, port, err)
	}
}

func (s *relaySlotServer) conn(relayPort int, ip string, port int) *UdpConn {
	s.remoteConnectionMapMutex.Lock()
	defer s.remoteConnectionMapMutex.Unlock()
	return s.remoteConnectionMap[fmt.Sprintf("relay|127.0.0.1:%d|%s", relayPort, net.JoinHostPort(ip, fmt.Sprint(port)))]
}

// checkCount waits for evicted connections to finish and compares every record
// of how many slots the relay uses.
func (s *relaySlotServer) checkCount(relayPort, want int) {
	s.t.Helper()
	relay := fmt.Sprintf("127.0.0.1:%d", relayPort)
	var count, tracked, mapped int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		count, tracked, mapped = s.getRelayConnCount(relay), 0, 0
		s.remoteConnectionMapMutex.Lock()
		for _, conns := range s.relaySlotsByAddr[relay] {
			tracked += conns.Len()
		}
		for key := range s.remoteConnectionMap {
			if relayAddrFromConnKey(key) == relay {
				mapped++
			}
		}
		s.remoteConnectionMapMutex.Unlock()
		if count == want && tracked == want && mapped == want {
			return
		}
	}
	s.t.Fatalf("relay %s: count=%d tracked=%d mapped=%d, want %d", relay, count, tracked, mapped, want)
}

func TestRelayFloodDoesNotLockOutOtherClients(t *testing.T) {
	s := newRelaySlotServer(t)
	const relay, otherRelay, flood = 40001, 40002, MaxConnectionsPerRelay + 200

	s.mustRequest(relay, "8.8.4.4", 1000)
	s.mustRequest(otherRelay, "8.8.4.4", 1000)
	early, other := s.conn(relay, "8.8.4.4", 1000), s.conn(otherRelay, "8.8.4.4", 1000)

	for port := 1; port <= flood; port++ {
		s.mustRequest(relay, "9.9.9.9", port)
	}
	s.mustRequest(relay, "1.1.1.1", 1000)
	late := s.conn(relay, "1.1.1.1", 1000)
	for port := flood + 1; port <= flood+200; port++ {
		s.mustRequest(relay, "9.9.9.9", port)
	}

	if early == nil || s.conn(relay, "8.8.4.4", 1000) != early || early.ConnData.IsClosed() {
		t.Error("the flood evicted a client that was connected before it")
	}
	if late == nil || s.conn(relay, "1.1.1.1", 1000) != late || late.ConnData.IsClosed() {
		t.Error("the flood evicted a client that connected during it")
	}
	if other == nil || s.conn(otherRelay, "8.8.4.4", 1000) != other || other.ConnData.IsClosed() {
		t.Error("the flood evicted a client of another relay")
	}
	s.checkCount(relay, MaxConnectionsPerRelay)
	s.checkCount(otherRelay, 1)
}

// An attacker rotating addresses inside one IPv6 /64 counts as one client.
func TestRelayFloodFromOneIPv6Network(t *testing.T) {
	s := newRelaySlotServer(t)
	const relay = 40001
	s.mustRequest(relay, "2606:4700::1", 1000)
	victim := s.conn(relay, "2606:4700::1", 1000)
	for i := 1; i <= MaxConnectionsPerRelay+100; i++ {
		s.mustRequest(relay, fmt.Sprintf("2620:fe::%x", i), 1000)
	}
	if victim == nil || s.conn(relay, "2606:4700::1", 1000) != victim {
		t.Error("addresses from one /64 evicted another client")
	}
	s.checkCount(relay, MaxConnectionsPerRelay)
}

func TestRelayEvictionOrder(t *testing.T) {
	s := newRelaySlotServer(t)
	const relay = 40001
	ip := func(i int) string { return fmt.Sprintf("9.9.%d.%d", i/200, i%200+1) }
	for i := 0; i < MaxConnectionsPerRelay; i++ {
		s.mustRequest(relay, ip(i), 1000)
	}

	// Everyone holds one slot. A client asking for a second gives up its own.
	s.mustRequest(relay, ip(5), 2000)
	if s.conn(relay, ip(5), 1000) != nil || s.conn(relay, ip(5), 2000) == nil {
		t.Error("a client at the maximum did not replace its own connection")
	}
	// A new client takes the longest unused one: not ip(0), just used again.
	s.mustRequest(relay, ip(0), 1000)
	s.mustRequest(relay, "8.8.4.4", 1000)
	if s.conn(relay, ip(0), 1000) == nil || s.conn(relay, ip(1), 1000) != nil {
		t.Error("a new client did not take the longest unused slot")
	}
	s.checkCount(relay, MaxConnectionsPerRelay)
}

func TestRelayEvictionSparesControlConnections(t *testing.T) {
	s := newRelaySlotServer(t)
	const relay = 40001
	s.mustRequest(relay, "9.9.9.9", 60000)
	ac := s.conn(relay, "9.9.9.9", 60000)
	if ac == nil || !s.promoteControlConnection(ac.ConnData, controlConnectionAC) {
		t.Fatal("could not promote the connection")
	}
	for port := 1; port <= MaxConnectionsPerRelay+100; port++ {
		s.mustRequest(relay, "9.9.9.9", port)
	}
	if s.conn(relay, "9.9.9.9", 60000) != ac || ac.ConnData.IsClosed() {
		t.Error("an AC connection was evicted")
	}
}

// Worst case for choosing a victim: every slot belongs to another client.
func BenchmarkEvictRelaySlot(b *testing.B) {
	s := &UdpServer{remoteConnectionMap: make(map[string]*UdpConn)}
	relay := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40001}
	add := func(i int) {
		conn := &UdpConn{mapKey: fmt.Sprint(i), evicted: make(chan struct{}), ConnData: &core.ConnectionData{
			RemoteAddr: relay, RealRemoteAddr: &net.UDPAddr{IP: net.IPv4(9, byte(i>>16), byte(i>>8), byte(i))}, LastLocalRecvTime: int64(i)}}
		s.remoteConnectionMap[conn.mapKey] = conn
		s.trackRelaySlot(conn)
	}
	for i := 0; i < MaxConnectionsPerRelay; i++ {
		add(i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.evictRelaySlot(relay.String(), "new")
		add(MaxConnectionsPerRelay + i)
	}
}
