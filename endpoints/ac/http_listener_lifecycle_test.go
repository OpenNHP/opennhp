package ac

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/endpoints/ac/ebpf"
	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/log"
)

func newHTTPReloadTestAC(t *testing.T) *UdpAC {
	t.Helper()
	logger := log.NewLogger("test", 0, t.TempDir(), "ac")
	t.Cleanup(logger.Close)
	return &UdpAC{log: logger}
}

func TestACHTTPToHTTPSReloadFailsClosedAndRecovers(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	a := newHTTPReloadTestAC(t)
	plain := HttpConfig{EnableHttp: true, HttpListenPort: freeTCPPort(t)}
	if err := a.updateHttpConfig(plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.updateHttpConfig(HttpConfig{}) })
	addr := a.httpServer.listenAddr.String()
	upgrade := plain
	upgrade.EnableTLS = true
	upgrade.TLSCertFile = "cert.pem"
	upgrade.TLSKeyFile = "key.pem"
	if err := a.updateHttpConfig(upgrade); err == nil {
		t.Fatal("HTTPS upgrade with missing certificate succeeded")
	}
	if a.httpListenerStatus() != "failed" || a.httpServer.IsRunning() {
		t.Fatalf("state=%s, running=%t after failed HTTPS upgrade", a.httpListenerStatus(), a.httpServer.IsRunning())
	}
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext listener survived the failed HTTPS upgrade")
	}
	writeSelfSignedCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err := a.updateHttpConfig(upgrade); err != nil {
		t.Fatal(err)
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // test certificate
	if err != nil {
		t.Fatalf("HTTPS listener did not recover: %v", err)
	}
	conn.Close()
}

func TestACHTTPConfigWatcherFailsClosedAndRecovers(t *testing.T) {
	dir := t.TempDir()
	etc := filepath.Join(dir, "etc")
	if err := os.Mkdir(etc, 0o700); err != nil {
		t.Fatal(err)
	}
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	a := newHTTPReloadTestAC(t)
	path := filepath.Join(etc, "http.toml")
	if err := os.WriteFile(path, []byte("EnableHttp = true\nnot valid toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.loadHttpConfig(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if httpConfigWatch != nil {
			_ = httpConfigWatch.Close()
			httpConfigWatch = nil
		}
		_ = a.updateHttpConfig(HttpConfig{})
	})
	if a.httpListenerStatus() != "failed" || a.httpServer != nil {
		t.Fatal("malformed startup config started an HTTP listener")
	}
	port := freeTCPPort(t)
	plain := fmt.Sprintf("EnableHttp = true\nHttpListenPort = %d\n", port)
	if err := os.WriteFile(path, []byte(plain), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForACListenerStatus(t, a.httpListenerStatus, "running")
	a.httpConfigMu.Lock()
	addr := a.httpServer.listenAddr.String()
	a.httpConfigMu.Unlock()
	upgrade := fmt.Sprintf("EnableHttp = true\nEnableTLS = true\nHttpListenPort = %d\nTLSCertFile = \"cert.pem\"\nTLSKeyFile = \"key.pem\"\n", port)
	if err := os.WriteFile(path, []byte(upgrade), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForACListenerStatus(t, a.httpListenerStatus, "failed")
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext AC listener survived the watched TLS upgrade")
	}
	writeSelfSignedCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err := os.WriteFile(path, []byte(upgrade), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForACListenerStatus(t, a.httpListenerStatus, "running")
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // local test certificate
	if err != nil {
		t.Fatalf("watched AC HTTPS listener did not recover: %v", err)
	}
	conn.Close()
}

func TestACMissingHTTPConfigReportsFailureAndRecovers(t *testing.T) {
	dir := t.TempDir()
	etc := filepath.Join(dir, "etc")
	if err := os.Mkdir(etc, 0o700); err != nil {
		t.Fatal(err)
	}
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	a := newHTTPReloadTestAC(t)
	if err := a.loadHttpConfig(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if httpConfigWatch != nil {
			_ = httpConfigWatch.Close()
			httpConfigWatch = nil
		}
		_ = a.updateHttpConfig(HttpConfig{})
	})
	if a.httpListenerStatus() != "failed" || a.httpServer != nil {
		t.Fatal("missing http.toml did not report a failed listener")
	}
	path := filepath.Join(etc, "http.toml")
	content := fmt.Sprintf("EnableHttp = true\nHttpListenPort = %d\n", freeTCPPort(t))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForACListenerStatus(t, a.httpListenerStatus, "running")
}

func waitForACListenerStatus(t *testing.T, status func() string, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for status() != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := status(); got != want {
		t.Fatalf("AC HTTP listener status = %q, want %q", got, want)
	}
}

func TestACLateHTTPReloadCannotRestartStoppedListener(t *testing.T) {
	a := newHTTPReloadTestAC(t)
	conf := HttpConfig{EnableHttp: true, HttpListenPort: freeTCPPort(t)}
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	addr := a.httpServer.listenAddr.String()
	a.httpConfigMu.Lock()
	a.httpConfigClosed = true
	a.httpServer.Stop()
	a.httpConfigMu.Unlock()
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("late reload restarted the stopped AC HTTP listener")
	}
}

func TestACTLSListenerFailureReportsHealthAndRecovers(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	writeSelfSignedCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	a := newHTTPReloadTestAC(t)
	conf := HttpConfig{EnableHttp: true, EnableTLS: true, HttpListenPort: freeTCPPort(t), TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.updateHttpConfig(HttpConfig{}) })
	old := a.httpServer
	if err := old.listener.Close(); err != nil {
		t.Fatal(err)
	}
	waitForACListenerStatus(t, a.httpListenerStatus, "failed")
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	if a.httpListenerStatus() != "running" || a.httpServer == old {
		t.Fatal("failed AC TLS listener did not recover with new health owner")
	}
}

func TestACHTTPSBindFailureDoesNotRestorePlaintext(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	a := newHTTPReloadTestAC(t)
	plain := HttpConfig{EnableHttp: true, HttpListenPort: freeTCPPort(t)}
	if err := a.updateHttpConfig(plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.updateHttpConfig(HttpConfig{}) })
	oldAddr := a.httpServer.listenAddr.String()
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	writeSelfSignedCert(t, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	upgrade := HttpConfig{EnableHttp: true, EnableTLS: true, HttpListenPort: blocker.Addr().(*net.TCPAddr).Port, TLSCertFile: "cert.pem", TLSKeyFile: "key.pem"}
	if err := a.updateHttpConfig(upgrade); err == nil {
		t.Fatal("occupied HTTPS port unexpectedly bound")
	}
	if a.httpListenerStatus() != "failed" {
		t.Fatalf("failed HTTPS bind state=%s", a.httpListenerStatus())
	}
	if conn, err := net.DialTimeout("tcp", oldAddr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext listener survived the HTTPS bind failure")
	}
}

func TestACFailedListenerCleansConnectionsAndCannotOverwriteReplacement(t *testing.T) {
	a := newHTTPReloadTestAC(t)
	conf := HttpConfig{EnableHttp: true, HttpListenPort: freeTCPPort(t)}
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.updateHttpConfig(HttpConfig{}) })
	old := a.httpServer
	conn, err := net.DialTimeout("tcp", old.listenAddr.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, writeErr := io.WriteString(conn, "GET /missing HTTP/1.1\r\nHost: localhost\r\n\r\n"); writeErr != nil {
		t.Fatal(writeErr)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err := old.listener.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for old.IsRunning() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if old.IsRunning() {
		t.Fatal("listener did not report serving failure")
	}
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatalf("replacement failed to bind old port: %v", err)
	}
	select {
	case <-old.signals.stop:
	default:
		t.Fatal("failed listener did not close its stop signal")
	}
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("old idle connection remained open after replacement")
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatalf("old idle connection was not closed: %v", err)
	}
	old.listenerFailed(errors.New("late failure"))
	if a.httpListenerStatus() != "running" || a.httpServer == old {
		t.Fatal("old listener overwrote replacement health")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); old.Stop() }()
	}
	wg.Wait()
}

func TestACHTTPDisableEnableAndConcurrentReload(t *testing.T) {
	a := newHTTPReloadTestAC(t)
	conf := HttpConfig{EnableHttp: true, HttpListenPort: freeTCPPort(t)}
	if err := a.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.updateHttpConfig(HttpConfig{}) })
	if err := a.updateHttpConfig(HttpConfig{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for i := 0; i < cap(errCh); i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errCh <- a.updateHttpConfig(conf) }()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	if a.httpListenerStatus() != "running" || !a.httpServer.IsRunning() {
		t.Fatal("immediate re-enable did not restore the listener")
	}
}

func TestACDaemonStopClosesHTTPListener(t *testing.T) {
	dir := t.TempDir()
	etc := filepath.Join(dir, "etc")
	if err := os.Mkdir(etc, 0o700); err != nil {
		t.Fatal(err)
	}
	port := freeTCPPort(t)
	key := core.NewECDH(core.ECC_CURVE25519).PrivateKeyBase64()
	for name, value := range map[string]string{
		"config.toml": "PrivateKeyBase64 = \"" + key + "\"\nACId = \"ac-1\"\nFilterMode = 1\n",
		"http.toml":   "EnableHttp = true\nEnableTLS = false\nHttpListenPort = " + fmt.Sprint(port) + "\n",
		"server.toml": "[[Servers]]\nPubKeyBase64 = \"WqJxe+Z4+wLen3VRgZx6YnbjvJFmptz99zkONCt/7gc=\"\nIp = \"127.0.0.1\"\nPort = 62206\n",
	} {
		if err := os.WriteFile(filepath.Join(etc, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldDir := ExeDirPath
	t.Cleanup(func() { ExeDirPath = oldDir })
	origLoad, origCleanup := ebpfEngineLoad, cleanupBPFFiles
	ebpfEngineLoad = func(string, int, string, ebpf.LoadOptions) error { return nil }
	cleanupBPFFiles = func() {}
	t.Cleanup(func() { ebpfEngineLoad, cleanupBPFFiles = origLoad, origCleanup })
	a := &UdpAC{}
	if err := a.Start(dir, 0); err != nil {
		t.Fatal(err)
	}
	if a.httpServer == nil || !a.httpServer.IsRunning() {
		a.Stop()
		t.Fatal("AC HTTP listener did not start")
	}
	addr := a.httpServer.listenAddr.String()
	a.Stop()
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("AC daemon stop left its HTTP listener bound")
	}
}

func TestACStopClosesStuckHandlerAfterGracePeriod(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	finished := make(chan struct{})
	hs := &HttpAC{listener: listener}
	hs.signals.stop = make(chan struct{})
	hs.httpServer = &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(finished)
	})}
	hs.wg.Add(1)
	hs.running.Store(true)
	go func() {
		defer hs.wg.Done()
		_ = hs.httpServer.Serve(listener)
	}()
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		client := &http.Client{Timeout: 9 * time.Second}
		resp, err := client.Get("http://" + listener.Addr().String())
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		hs.Stop()
		t.Fatal("AC handler did not start")
	}
	hs.Stop()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("forced close did not cancel the AC handler")
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("AC client request remained blocked after Stop")
	}
}
