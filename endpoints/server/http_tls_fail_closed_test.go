package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/log"
	"github.com/OpenNHP/opennhp/nhp/plugins"
)

func TestUdpServerStartupRefusesMissingTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	etc := filepath.Join(dir, "etc")
	if err := os.Mkdir(etc, 0o700); err != nil {
		t.Fatal(err)
	}
	key := core.NewECDH(core.ECC_CURVE25519).PrivateKeyBase64()
	for name, value := range map[string]string{
		"config.toml": fmt.Sprintf("PrivateKeyBase64 = %q\nListenIp = \"127.0.0.1\"\nListenPort = 0\nDatabasePath = %q\n", key, filepath.Join(dir, "data", "server.db")),
		"http.toml":   "EnableHttp = true\nEnableTLS = true\nTLSCertFile = \"cert.pem\"\nTLSKeyFile = \"key.pem\"\n",
	} {
		if err := os.WriteFile(filepath.Join(etc, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, oldPlugins := ExeDirPath, plugins.ExeDirPath
	t.Cleanup(func() { ExeDirPath, plugins.ExeDirPath = old, oldPlugins })
	s := &UdpServer{}
	err := s.Start(dir, 0)
	if s.log != nil {
		t.Cleanup(s.log.Close)
	}
	if !errors.Is(err, errTLSCertificate) {
		if err == nil {
			s.Stop()
		}
		t.Fatalf("UdpServer.Start error = %v, want TLS certificate failure", err)
	}
}

func TestInitialRemoteServerConfigRefusesMissingTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	old := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = old })
	logger := log.NewLogger("test", 0, dir, "server")
	t.Cleanup(logger.Close)
	s := &UdpServer{listenAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 62206}, log: logger}
	config := []byte("[HttpConfig]\nEnableHttp = true\nEnableTLS = true\nTLSCertFile = \"cert.pem\"\nTLSKeyFile = \"key.pem\"\n")
	if err := s.updateEtcdConfig(config, false); !errors.Is(err, errTLSCertificate) {
		t.Fatalf("initial remote HTTP config error = %v, want TLS certificate failure", err)
	}
}

func TestHttpServerTLSCertificateFailureDoesNotStartHTTP(t *testing.T) {
	for _, tc := range []struct {
		name       string
		malformed  bool
		unreadable bool
		expired    bool
	}{
		{name: "missing pair"},
		{name: "malformed pair", malformed: true},
		{name: "unreadable pair", unreadable: true},
		{name: "expired pair", expired: true},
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
			if tc.expired {
				writeExpiredHTTPPair(t, dir)
			}
			logger := log.NewLogger("test", 0, dir, "server")
			t.Cleanup(logger.Close)
			us := &UdpServer{listenAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 62206}, log: logger}
			hs := &HttpServer{}
			err := hs.Start(us, &HttpConfig{EnableTLS: true, HttpListenIp: "127.0.0.1", TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"})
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

func writeExpiredHTTPPair(t *testing.T, dir string) {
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
