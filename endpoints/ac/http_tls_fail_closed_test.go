package ac

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/endpoints/ac/ebpf"
	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/log"
)

func TestUdpACStartupKeepsXDPAndUDPRunningWithoutTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	etc := filepath.Join(dir, "etc")
	if err := os.Mkdir(etc, 0o700); err != nil {
		t.Fatal(err)
	}
	key := core.NewECDH(core.ECC_CURVE25519).PrivateKeyBase64()
	for name, value := range map[string]string{
		"config.toml": fmt.Sprintf("PrivateKeyBase64 = %q\nACId = \"ac-1\"\nFilterMode = 1\n", key),
		"http.toml":   "EnableHttp = true\nEnableTLS = true\nTLSCertFile = \"cert.pem\"\nTLSKeyFile = \"key.pem\"\n",
		"server.toml": "[[Servers]]\nPubKeyBase64 = \"WqJxe+Z4+wLen3VRgZx6YnbjvJFmptz99zkONCt/7gc=\"\nIp = \"127.0.0.1\"\nPort = 62206\n",
	} {
		if err := os.WriteFile(filepath.Join(etc, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := ExeDirPath
	t.Cleanup(func() { ExeDirPath = old })
	origLoad, origCleanup := ebpfEngineLoad, cleanupBPFFiles
	ebpfEngineLoad = func(string, int, string, ebpf.LoadOptions) error { return nil }
	cleaned := false
	cleanupBPFFiles = func() { cleaned = true }
	t.Cleanup(func() { ebpfEngineLoad, cleanupBPFFiles = origLoad, origCleanup })
	a := &UdpAC{}
	err := a.Start(dir, 0)
	if a.log != nil {
		t.Cleanup(a.log.Close)
	}
	if err != nil {
		t.Fatalf("UdpAC.Start error = %v, want AC to remain available", err)
	}
	defer a.Stop()
	if cleaned || !a.IsRunning() || a.httpListenerStatus() != "failed" || a.httpServer.IsRunning() {
		t.Fatalf("XDP cleaned=%t, UDP running=%t, HTTP state=%s, HTTP running=%t", cleaned, a.IsRunning(), a.httpListenerStatus(), a.httpServer.IsRunning())
	}
}

func TestInitialRemoteACConfigKeepsUDPActionsAvailableWithoutTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	old := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = old })
	logger := log.NewLogger("test", 0, dir, "ac")
	t.Cleanup(logger.Close)
	a := &UdpAC{
		log:    logger,
		config: &Config{},
		device: core.NewDevice(core.NHP_AC, core.NewECDH(core.ECC_CURVE25519).PrivateKey(), nil),
	}
	config := []byte("[HttpConfig]\nEnableHttp = true\nEnableTLS = true\nTLSCertFile = \"cert.pem\"\nTLSKeyFile = \"key.pem\"\n[[Servers]]\nPubKeyBase64 = \"WqJxe+Z4+wLen3VRgZx6YnbjvJFmptz99zkONCt/7gc=\"\nIp = \"127.0.0.1\"\nPort = 62206\n")
	if err := a.updateEtcdConfig(config, false); err != nil {
		t.Fatalf("initial remote config error = %v", err)
	}
	if got := a.httpListenerStatus(); got != "failed" {
		t.Fatalf("HTTP state = %s, want failed", got)
	}
}

func TestHttpACTLSCertificateFailureDoesNotStartHTTP(t *testing.T) {
	for _, tc := range []struct {
		name       string
		malformed  bool
		unreadable bool
	}{
		{name: "missing pair"},
		{name: "malformed pair", malformed: true},
		{name: "unreadable pair", unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			old := ExeDirPath
			ExeDirPath = dir
			t.Cleanup(func() { ExeDirPath = old })
			if tc.malformed {
				for _, name := range []string{"cert.pem", "key.pem"} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte("not PEM"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.unreadable {
				if err := os.Mkdir(filepath.Join(dir, "cert.pem"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			logger := log.NewLogger("test", 0, dir, "ac")
			t.Cleanup(logger.Close)
			hs := &HttpAC{}
			err := hs.Start(&UdpAC{log: logger}, &HttpConfig{EnableTLS: true, TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"})
			if err == nil || !strings.Contains(err.Error(), "TLS enabled") {
				if hs.IsRunning() {
					hs.Stop()
				}
				t.Fatalf("Start error = %v, want TLS certificate error", err)
			}
			if hs.IsRunning() || hs.httpServer != nil {
				t.Fatal("failed TLS setup created an HTTP listener")
			}
		})
	}
}

func TestHttpACExpiredCertificateStillStartsTLS(t *testing.T) {
	dir := t.TempDir()
	old := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = old })
	writeExpiredACPair(t, dir)
	logger := log.NewLogger("test", 0, dir, "ac")
	t.Cleanup(logger.Close)
	uac := &UdpAC{log: logger}
	hs := &HttpAC{}
	if err := hs.Start(uac, &HttpConfig{EnableTLS: true, TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}); err != nil {
		t.Fatal(err)
	}
	hs.Stop()
}

func TestHttpACUsesLoadedCertificateAfterFilesAreRemoved(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	writeSelfSignedCert(t, cert, key)
	old := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = old })
	logger := log.NewLogger("test", 0, dir, "ac")
	t.Cleanup(logger.Close)
	uac := &UdpAC{log: logger}
	hs := &HttpAC{}
	if err := hs.Start(uac, &HttpConfig{EnableTLS: true, TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}); err != nil {
		t.Fatal(err)
	}
	defer hs.Stop()
	for _, name := range []string{cert, key} {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", hs.listenAddr.String(), &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // test confirms the loaded certificate is served
	if err != nil {
		t.Fatalf("TLS handshake after certificate files were removed: %v", err)
	}
	conn.Close()
}

func TestACHTTPListenerStateRecoversWithoutRestartingAC(t *testing.T) {
	dir := t.TempDir()
	old := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = old })
	logger := log.NewLogger("test", 0, dir, "ac")
	t.Cleanup(logger.Close)
	a := &UdpAC{log: logger}
	conf := HttpConfig{EnableHttp: true, EnableTLS: true, HttpListenPort: freeTCPPort(t), TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}
	if err := a.updateHttpConfig(conf); err == nil || a.httpListenerStatus() != "failed" {
		t.Fatalf("missing certificate: err=%v, state=%s", err, a.httpListenerStatus())
	}
	if err := a.updateHttpConfig(HttpConfig{EnableHttp: false}); err != nil || a.httpListenerStatus() != "disabled" {
		t.Fatalf("disabled listener: err=%v, state=%s", err, a.httpListenerStatus())
	}
	writeSelfSignedCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err := a.updateHttpConfig(conf); err != nil || a.httpListenerStatus() != "running" {
		t.Fatalf("restarted listener: err=%v, state=%s", err, a.httpListenerStatus())
	}
	a.httpServer.Stop()
}

func writeExpiredACPair(t *testing.T, dir string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(-24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"cert.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"key.pem":  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
