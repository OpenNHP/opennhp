//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrivateResource(t *testing.T) {
	lab := labAC(t)
	// Stay below the Darwin Unix socket path length limit.
	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	path := filepath.Join(root, "app")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/" || r.Host != "resource.local" {
			t.Error("unexpected backend request")
		}
		switch hits.Add(1) {
		case 1:
			_, _ = io.WriteString(w, "only for this device")
		case 2:
			w.WriteHeader(http.StatusFound)
		default:
			_, _ = w.Write(make([]byte, maxBody+1))
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	issuer := filepath.Join(lab.issuer, "public")
	if err = os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = resourceController(lab.ac, issuer, lab.rules, "demo", path); err == nil {
		t.Fatal("accepted exposed socket directory")
	}
	if err = os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = resourceController(lab.ac, issuer, lab.rules, "other", path); err == nil {
		t.Fatal("accepted a different resource")
	}
	ac, err := resourceController(lab.ac, issuer, lab.rules, "demo", path)
	if err != nil {
		t.Fatal(err)
	}
	target := startReceiver(t, ac)
	acFile := filepath.Join(lab.ac, "public")
	gateway := filepath.Join(t.TempDir(), "gateway")
	if err = Keygen(serverRole, gateway); err != nil {
		t.Fatal(err)
	}
	s, err := prepareGateway(gateway, lab.rules, lab.issuer, acFile, target)
	if err != nil {
		t.Fatal(err)
	}
	addr := startReceiver(t, s)
	request := func() string {
		op, e := Request(lab.phone, filepath.Join(gateway, "public"), addr, "demo")
		if e != nil {
			t.Fatal(e)
		}
		return op
	}
	silentAttempt := func(dir, operation string, mode byte) {
		t.Helper()
		peer, e := openLink(dir, agentRole, acFile, acRole)
		if e != nil {
			t.Fatal(e)
		}
		defer peer.clear()
		cmd, _ := command(labRequest(peer.from, "demo"), time.Now().Unix()+60)
		cmd[3] = mode
		if _, e = hex.Decode(cmd[8:24], []byte(operation)); e != nil {
			t.Fatal(e)
		}
		p, _ := encapsulate(cmd, peer.from, peer.to, peer.ek, peer.shared)
		sock, e := net.Dial("udp4", target)
		if e != nil {
			t.Fatal(e)
		}
		defer sock.Close()
		if _, e = sock.Write(p); e != nil {
			t.Fatal(e)
		}
		if e = sock.SetReadDeadline(time.Now().Add(300 * time.Millisecond)); e != nil {
			t.Fatal(e)
		}
		if _, e = sock.Read(make([]byte, 1)); !errors.Is(e, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected reply %v", e)
		}
	}
	op := request()
	silentAttempt(lab.laptop, op, fetch)
	silentAttempt(lab.phone, op, redeem)
	if hits.Load() != 0 {
		t.Fatal("access before device proof")
	}
	body, err := Fetch(lab.phone, acFile, target, "demo", op)
	if err != nil || !bytes.Equal(body, []byte("only for this device")) {
		t.Fatal("missing private result", err)
	}
	silentAttempt(lab.phone, op, fetch)
	if hits.Load() != 1 {
		t.Fatal("second read")
	}
	for i := range 2 {
		op = request()
		silentAttempt(lab.phone, op, fetch)
		silentAttempt(lab.phone, op, fetch)
		if hits.Load() != int32(i+2) {
			t.Fatal("failed read was repeated")
		}
	}
}
