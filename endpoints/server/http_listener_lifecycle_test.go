package server

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/log"
)

func newHTTPReloadTestServer(t *testing.T) *UdpServer {
	t.Helper()
	logger := log.NewLogger("test", 0, t.TempDir(), "server")
	t.Cleanup(logger.Close)
	return &UdpServer{listenAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}, log: logger}
}

func waitForHTTPFailure(t *testing.T, running func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for running() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if running() {
		t.Fatal("listener did not report its serving failure")
	}
}

func TestServerHTTPToHTTPSReloadFailsClosedAndRecovers(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	s := newHTTPReloadTestServer(t)
	plain := HttpConfig{EnableHttp: true, HttpListenIp: "127.0.0.1"}
	if err := s.updateHttpConfig(plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.updateHttpConfig(HttpConfig{}) })
	port := s.httpServer.listenAddr.Port
	addr := s.httpServer.listenAddr.String()
	plain.HttpListenPort = port
	upgrade := plain
	upgrade.EnableTLS = true
	upgrade.TLSCertFile = "cert.pem"
	upgrade.TLSKeyFile = "key.pem"
	if err := s.updateHttpConfig(upgrade); err == nil {
		t.Fatal("HTTPS upgrade with missing certificate succeeded")
	}
	if s.httpListenerStatus() != "failed" || s.httpServer.IsRunning() || s.GetHttpTLSStatus() != "enabled" {
		t.Fatalf("state=%s, running=%t after failed HTTPS upgrade", s.httpListenerStatus(), s.httpServer.IsRunning())
	}
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext listener survived the failed HTTPS upgrade")
	}
	cert, key := writeSelfSignedTLSPair(t, dir)
	upgrade.TLSCertFile, upgrade.TLSKeyFile = cert, key
	if err := s.updateHttpConfig(upgrade); err != nil {
		t.Fatal(err)
	}
	if s.httpListenerStatus() != "running" || !s.httpServer.tlsEnabled {
		t.Fatalf("recovered state=%s, TLS=%t", s.httpListenerStatus(), s.httpServer.tlsEnabled)
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", s.httpServer.listenAddr.String(), &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // test certificate
	if err != nil {
		t.Fatalf("HTTPS listener did not recover: %v", err)
	}
	conn.Close()
}

func TestServerHTTPConfigWatcherFailsClosedAndRecovers(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	s := newHTTPReloadTestServer(t)
	path := writeHttpToml(t, dir, "EnableHttp = true\nHttpListenIp = \"127.0.0.1\"\n")
	if err := s.loadHttpConfig(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if httpConfigWatch != nil {
			_ = httpConfigWatch.Close()
			httpConfigWatch = nil
		}
		_ = s.updateHttpConfig(HttpConfig{})
	})
	s.httpConfigMu.Lock()
	addr := s.httpServer.listenAddr.String()
	port := s.httpServer.listenAddr.Port
	s.httpConfigMu.Unlock()
	upgrade := fmt.Sprintf("EnableHttp = true\nEnableTLS = true\nHttpListenIp = \"127.0.0.1\"\nHttpListenPort = %d\nTLSCertFile = \"cert/cert.pem\"\nTLSKeyFile = \"cert/cert.key\"\n", port)
	if err := os.WriteFile(path, []byte(upgrade), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForListenerStatus(t, s.httpListenerStatus, "failed")
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext listener survived the watched TLS upgrade")
	}
	writeSelfSignedTLSPair(t, dir)
	if err := os.WriteFile(path, []byte(upgrade), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForListenerStatus(t, s.httpListenerStatus, "running")
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // local test certificate
	if err != nil {
		t.Fatalf("watched HTTPS listener did not recover: %v", err)
	}
	conn.Close()
}

func TestServerMissingHTTPConfigReportsFailedListener(t *testing.T) {
	oldDir := ExeDirPath
	ExeDirPath = t.TempDir()
	t.Cleanup(func() { ExeDirPath = oldDir })
	s := newHTTPReloadTestServer(t)
	if err := s.loadHttpConfig(); err == nil {
		t.Fatal("missing http.toml was accepted")
	}
	if s.httpListenerStatus() != "failed" || s.httpServer != nil {
		t.Fatalf("missing http.toml: status=%s, listener=%v", s.httpListenerStatus(), s.httpServer)
	}
}

func waitForListenerStatus(t *testing.T, status func() string, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for status() != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := status(); got != want {
		t.Fatalf("HTTP listener status = %q, want %q", got, want)
	}
}

func TestServerLateHTTPReloadCannotRestartStoppedListener(t *testing.T) {
	s := newHTTPReloadTestServer(t)
	conf := HttpConfig{EnableHttp: true, HttpListenIp: "127.0.0.1"}
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	addr := s.httpServer.listenAddr.String()
	s.httpConfigMu.Lock()
	s.httpConfigClosed = true
	s.httpServer.Stop()
	s.httpConfigMu.Unlock()
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("late reload restarted the stopped HTTP listener")
	}
}

func TestServerTLSListenerFailureReportsHealthAndRecovers(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	cert, key := writeSelfSignedTLSPair(t, dir)
	s := newHTTPReloadTestServer(t)
	conf := HttpConfig{EnableHttp: true, EnableTLS: true, HttpListenIp: "127.0.0.1", TLSCertFile: cert, TLSKeyFile: key}
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.updateHttpConfig(HttpConfig{}) })
	old := s.httpServer
	conf.HttpListenPort = old.listenAddr.Port
	if err := old.listener.Close(); err != nil {
		t.Fatal(err)
	}
	waitForListenerStatus(t, s.httpListenerStatus, "failed")
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	if s.httpListenerStatus() != "running" || s.httpServer == old {
		t.Fatal("failed TLS listener did not recover with new health owner")
	}
}

func TestServerHTTPSBindFailureDoesNotRestorePlaintext(t *testing.T) {
	dir := t.TempDir()
	oldDir := ExeDirPath
	ExeDirPath = dir
	t.Cleanup(func() { ExeDirPath = oldDir })
	s := newHTTPReloadTestServer(t)
	plain := HttpConfig{EnableHttp: true, HttpListenIp: "127.0.0.1"}
	if err := s.updateHttpConfig(plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.updateHttpConfig(HttpConfig{}) })
	oldAddr := s.httpServer.listenAddr.String()
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	cert, key := writeSelfSignedTLSPair(t, dir)
	upgrade := HttpConfig{EnableHttp: true, EnableTLS: true, HttpListenIp: "127.0.0.1", HttpListenPort: blocker.Addr().(*net.TCPAddr).Port, TLSCertFile: cert, TLSKeyFile: key}
	if err := s.updateHttpConfig(upgrade); err == nil {
		t.Fatal("occupied HTTPS port unexpectedly bound")
	}
	if s.httpListenerStatus() != "failed" {
		t.Fatalf("failed HTTPS bind state=%s", s.httpListenerStatus())
	}
	if conn, err := net.DialTimeout("tcp", oldAddr, 100*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("plaintext listener survived the HTTPS bind failure")
	}
}

func TestServerFailedListenerCleansConnectionsAndCannotOverwriteReplacement(t *testing.T) {
	s := newHTTPReloadTestServer(t)
	conf := HttpConfig{EnableHttp: true, HttpListenIp: "127.0.0.1"}
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.updateHttpConfig(HttpConfig{}) })
	old := s.httpServer
	conf.HttpListenPort = old.listenAddr.Port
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
	waitForHTTPFailure(t, old.IsRunning)
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatalf("replacement failed to bind old port: %v", err)
	}
	if s.httpListenerStatus() != "running" || s.httpServer == old {
		t.Fatal("replacement listener was not reported as running")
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
	if s.httpListenerStatus() != "running" {
		t.Fatal("old listener overwrote replacement health")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); old.Stop() }()
	}
	wg.Wait()
}

func TestServerHTTPDisableEnableAndConcurrentReload(t *testing.T) {
	s := newHTTPReloadTestServer(t)
	conf := HttpConfig{EnableHttp: true, HttpListenIp: "127.0.0.1"}
	if err := s.updateHttpConfig(conf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.updateHttpConfig(HttpConfig{}) })
	conf.HttpListenPort = s.httpServer.listenAddr.Port
	if err := s.updateHttpConfig(HttpConfig{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for i := 0; i < cap(errCh); i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errCh <- s.updateHttpConfig(conf) }()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	if s.httpListenerStatus() != "running" || !s.httpServer.IsRunning() {
		t.Fatal("immediate re-enable did not restore the listener")
	}
}

func TestServerStopClosesStuckHandlerAfterGracePeriod(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	finished := make(chan struct{})
	hs := &HttpServer{listener: listener}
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
		t.Fatal("handler did not start")
	}
	hs.Stop()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("forced close did not cancel the active handler")
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("client request remained blocked after Stop")
	}
}
