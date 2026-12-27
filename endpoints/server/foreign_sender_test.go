package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

// These tests send packets for several senders through one socket. To the
// server that is what a forged UDP source looks like: another sender's packet
// arriving from the victim's address and port.

func foreignTestKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, core.PrivateKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	key[0] &= 0x7f // keep it valid for SM2 too
	return key
}

func startForeignTestServer(t *testing.T, peers map[string]string) *UdpServer {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"config.toml": fmt.Sprintf("PrivateKeyBase64 = %q\nListenIp = \"127.0.0.1\"\nListenPort = 0\nHostname = \"localhost\"\nLogLevel = 1\nDatabasePath = %q\n",
			base64.StdEncoding.EncodeToString(foreignTestKey(t)), filepath.Join(dir, "db", "keys.db")),
		"http.toml": "", "srcip.toml": "", "resource.toml": "", "tee.toml": "",
		"agent.toml": "", "ac.toml": "", "db.toml": "", "relay.toml": "",
	}
	for name, content := range peers {
		files[name] = content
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
	return s
}

func foreignTestPacket(t *testing.T, s *UdpServer, sender *core.Device, headerType int, body any) []byte {
	t.Helper()
	serverKey, err := base64.StdEncoding.DecodeString(s.device.PublicKeyBase64())
	if err != nil {
		t.Fatal(err)
	}
	message, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	mad, err := sender.MsgToPacket(&core.MsgData{
		HeaderType: headerType, CipherScheme: common.CIPHER_SCHEME_CURVE, TransactionId: sender.NextCounterIndex(),
		PeerPk: serverKey, Compress: true, Message: message, ConnData: &core.ConnectionData{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), mad.BasePacket.Content...)
}

func sendForeignTest(t *testing.T, socket *net.UDPConn, packet []byte) {
	t.Helper()
	if _, err := socket.Write(packet); err != nil {
		t.Fatal(err)
	}
}

func foreignTestConn(s *UdpServer, addr net.Addr) *UdpConn {
	s.remoteConnectionMapMutex.Lock()
	defer s.remoteConnectionMapMutex.Unlock()
	return s.remoteConnectionMap[addr.String()]
}

func TestForeignSenderCannotBlockInfrastructure(t *testing.T) {
	infra := []struct {
		name       string
		deviceType int
		file       string
		table      string
		hello      int
		body       any
	}{
		{"ac", core.NHP_AC, "ac.toml", "ACs", core.NHP_AOL, &common.ACOnlineMsg{ACId: "ac1"}},
		{"db", core.NHP_DB, "db.toml", "DBs", core.NHP_DOL, &common.DBOnlineMsg{DBId: "db1"}},
		{"relay", core.NHP_RELAY, "relay.toml", "Relays", core.NHP_RLY, struct{}{}},
	}
	foreign := []struct {
		name       string
		registered bool
		headerType int
	}{
		{"unregistered key REG", false, core.NHP_REG},
		{"unregistered key OTP", false, core.NHP_OTP},
		{"registered agent KNK", true, core.NHP_KNK},
	}

	for _, victim := range infra {
		t.Run(victim.name, func(t *testing.T) {
			victimDevice := core.NewDevice(victim.deviceType, foreignTestKey(t), nil)
			agentDevice := core.NewDevice(core.NHP_AGENT, foreignTestKey(t), nil)
			entry := "[[%s]]\nPubKeyBase64 = %q\nExpireTime = 4102444800\n"
			s := startForeignTestServer(t, map[string]string{
				victim.file:  fmt.Sprintf(entry, victim.table, victimDevice.PublicKeyBase64()),
				"agent.toml": fmt.Sprintf(entry, "Agents", agentDevice.PublicKeyBase64()),
			})

			for _, f := range foreign {
				t.Run(f.name, func(t *testing.T) {
					socket, err := net.DialUDP("udp", nil, s.listenConn.LocalAddr().(*net.UDPAddr))
					if err != nil {
						t.Fatal(err)
					}
					defer socket.Close()
					victimAddr := socket.LocalAddr().(*net.UDPAddr)

					sendForeignTest(t, socket, foreignTestPacket(t, s, victimDevice, victim.hello, victim.body))
					var conn *UdpConn
					var watermark int64
					deadline := time.Now().Add(3 * time.Second)
					for watermark == 0 {
						if time.Now().After(deadline) {
							t.Fatal("the server never accepted the victim's first packet")
						}
						time.Sleep(5 * time.Millisecond)
						if conn = foreignTestConn(s, victimAddr); conn != nil {
							watermark = atomic.LoadInt64(&conn.ConnData.LastRemoteSendTime)
						}
					}

					sender := agentDevice
					if !f.registered {
						sender = core.NewDevice(core.NHP_AGENT, foreignTestKey(t), nil)
					}
					packet := foreignTestPacket(t, s, sender, f.headerType, struct{}{})
					for i := 0; i < 6; i++ {
						sendForeignTest(t, socket, packet)
						time.Sleep(5 * time.Millisecond)
					}
					time.Sleep(150 * time.Millisecond)

					if s.IsBlockAddr(victimAddr) {
						t.Error("the victim's address was blocked")
					}
					if foreignTestConn(s, victimAddr) != conn {
						t.Error("the victim's connection was torn down")
					}
					// A foreign timestamp here would make the victim's next
					// packets look like replays.
					if got := atomic.LoadInt64(&conn.ConnData.LastRemoteSendTime); got != watermark {
						t.Errorf("foreign packets moved the victim's replay watermark by %v", time.Duration(got-watermark))
					}

					sendForeignTest(t, socket, foreignTestPacket(t, s, victimDevice, victim.hello, victim.body))
					deadline = time.Now().Add(time.Second)
					for atomic.LoadInt64(&conn.ConnData.LastRemoteSendTime) <= watermark {
						if time.Now().After(deadline) {
							t.Fatal("the victim's next packet was not accepted")
						}
						time.Sleep(5 * time.Millisecond)
					}
				})
			}
		})
	}
}

// The threat block still applies to an agent replaying its own packets.
func TestReplayingAgentIsStillBlocked(t *testing.T) {
	agent := core.NewDevice(core.NHP_AGENT, foreignTestKey(t), nil)
	s := startForeignTestServer(t, map[string]string{
		"agent.toml": fmt.Sprintf("[[Agents]]\nPubKeyBase64 = %q\nExpireTime = 4102444800\n", agent.PublicKeyBase64()),
	})
	socket, err := net.DialUDP("udp", nil, s.listenConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()

	packet := foreignTestPacket(t, s, agent, core.NHP_KNK, struct{}{})
	deadline := time.Now().Add(2 * time.Second)
	for !s.IsBlockAddr(socket.LocalAddr().(*net.UDPAddr)) {
		if time.Now().After(deadline) {
			t.Fatal("an agent replaying its own knock was not blocked")
		}
		sendForeignTest(t, socket, packet)
		time.Sleep(5 * time.Millisecond)
	}
}
