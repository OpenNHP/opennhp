package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

// NHP_REG is accepted from any key. Neither its contents nor its size may reach
// the logs, at any log level.
func TestMessageContentsAreNotLogged(t *testing.T) {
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
		"config.toml": fmt.Sprintf("PrivateKeyBase64 = %q\nListenIp = \"127.0.0.1\"\nListenPort = 0\nHostname = \"localhost\"\nLogLevel = 5\nDatabasePath = %q\n",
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
	if err := s.Start(dir, 5); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			s.Stop()
		}
	}
	t.Cleanup(stop)

	serverKey, err := base64.StdEncoding.DecodeString(s.device.PublicKeyBase64())
	if err != nil {
		t.Fatal(err)
	}
	socket, err := net.DialUDP("udp", nil, s.listenConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()

	const secret = "one-time-code-483920"
	agent := core.NewDevice(core.NHP_AGENT, newKey(), nil)
	body, err := json.Marshal(common.AgentRegisterMsg{
		UserId: "alice", AuthServiceId: "unknown", OTP: secret,
		UserData: map[string]any{"padding": strings.Repeat("a", 900_000)},
	})
	if err != nil {
		t.Fatal(err)
	}
	mad, err := agent.MsgToPacket(&core.MsgData{
		HeaderType: core.NHP_REG, CipherScheme: common.CIPHER_SCHEME_CURVE, TransactionId: agent.NextCounterIndex(),
		PeerPk: serverKey, Compress: true, Message: body, ConnData: &core.ConnectionData{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = socket.Write(mad.BasePacket.Content); err != nil {
		t.Fatal(err)
	}
	// The reply shows that the server read the message.
	if err = socket.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = socket.Read(make([]byte, core.PacketBufferSize)); err != nil {
		t.Fatalf("no reply to the registration: %v", err)
	}
	stop() // flushes the logs

	var total int
	var sawMessage bool
	err = filepath.WalkDir(filepath.Join(dir, "logs"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		total += len(content)
		sawMessage = sawMessage || strings.Contains(string(content), fmt.Sprintf("decrypting [NHP-REG] message, %d bytes", len(body)))
		if strings.Contains(string(content), secret) {
			t.Errorf("%s contains the one-time code", filepath.Base(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawMessage {
		t.Error("the logs do not record that the message arrived")
	}
	if total > 100_000 {
		t.Errorf("one %d byte packet wrote %d bytes of logs", len(mad.BasePacket.Content), total)
	}
}
