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
	"strings"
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
	if _, err = resourceController(lab.ac, issuer, lab.rules, Route{"demo", path, "/"}); err == nil {
		t.Fatal("accepted exposed socket directory")
	}
	if err = os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = resourceController(lab.ac, issuer, lab.rules, Route{"other", path, "/"}); err == nil {
		t.Fatal("accepted a different resource")
	}
	ac, err := resourceController(lab.ac, issuer, lab.rules, Route{"demo", path, "/"})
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
	op := request()
	silentAttempt(t, acFile, target, lab.laptop, "demo", op, fetch)
	silentAttempt(t, acFile, target, lab.phone, "demo", op, redeem)
	if hits.Load() != 0 {
		t.Fatal("access before device proof")
	}
	body, err := Fetch(lab.phone, acFile, target, "demo", op)
	if err != nil || !bytes.Equal(body, []byte("only for this device")) {
		t.Fatal("missing private result", err)
	}
	silentAttempt(t, acFile, target, lab.phone, "demo", op, fetch)
	if hits.Load() != 1 {
		t.Fatal("second read")
	}
	for i := range 2 {
		op = request()
		silentAttempt(t, acFile, target, lab.phone, "demo", op, fetch)
		silentAttempt(t, acFile, target, lab.phone, "demo", op, fetch)
		if hits.Load() != int32(i+2) {
			t.Fatal("failed read was repeated")
		}
	}
}

func silentAttempt(t *testing.T, acFile, target, dir, name, operation string, mode byte) {
	t.Helper()
	peer, e := openLink(dir, agentRole, acFile, acRole)
	if e != nil {
		t.Fatal(e)
	}
	defer peer.clear()
	cmd, _ := command(labRequest(peer.from, name), time.Now().Unix()+60)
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

func TestPrivateRoutes(t *testing.T) {
	for _, bad := range []string{"", "relative", "//host", "/../health", "/a/./b", "/a?x", "/x#y", "/%2e", "/a b", "/a\r\n", "/a\\b", "/" + strings.Repeat("a", 1024)} {
		if validPath(bad) {
			t.Errorf("accepted path %q", bad)
		}
	}
	lab := labAC(t)
	if err := lab.rules.add(filepath.Join(lab.phone, "public"), "status"); err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	demo := Route{"demo", filepath.Join(root, "a"), "/v1/summary"}
	status := Route{"status", filepath.Join(root, "b"), "/health"}
	var hits [2]atomic.Int32
	for i, route := range []Route{demo, status} {
		l, listenErr := net.Listen("unix", route.Socket)
		if listenErr != nil {
			t.Fatal(listenErr)
		}
		srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[i].Add(1)
			if r.Method != http.MethodGet || r.RequestURI != route.Path || r.Host != "resource.local" {
				t.Error("wrong private route")
			}
			_, _ = io.WriteString(w, route.Name)
		})}
		go func() { _ = srv.Serve(l) }()
		t.Cleanup(func() { srv.Close() })
	}
	issuer := filepath.Join(lab.issuer, "public")
	for _, invalid := range [][]Route{
		{demo},
		{demo, status, demo},
		{demo, status, {"extra", demo.Socket, "/"}},
		{demo, {"status", status.Socket, "//other"}},
	} {
		if s, routeErr := resourceController(lab.ac, issuer, lab.rules, invalid...); routeErr == nil {
			s.close()
			t.Fatal("accepted invalid route table")
		}
	}
	ac, err := resourceController(lab.ac, issuer, lab.rules, demo, status)
	if err != nil {
		t.Fatal(err)
	}
	target := startReceiver(t, ac)
	public := filepath.Join(lab.ac, "public")
	gw := filepath.Join(root, "gw")
	if err = Keygen(serverRole, gw); err != nil {
		t.Fatal(err)
	}
	s, err := prepareGateway(gw, lab.rules, lab.issuer, public, target)
	if err != nil {
		t.Fatal(err)
	}
	addr := startReceiver(t, s)
	for _, name := range []string{"status", "demo"} {
		op, err := Request(lab.phone, filepath.Join(gw, "public"), addr, name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "status" {
			// The same device may use both routes, but grants cannot move between them.
			silentAttempt(t, public, target, lab.phone, "demo", op, fetch)
			silentAttempt(t, public, target, lab.laptop, "status", op, fetch)
			if hits[0].Load()+hits[1].Load() != 0 {
				t.Fatal("unauthorized read")
			}
		}
		body, err := Fetch(lab.phone, public, target, name, op)
		if err != nil || string(body) != name {
			t.Fatalf("route %s failed: %v", name, err)
		}
	}
	if hits[0].Load() != 1 || hits[1].Load() != 1 {
		t.Fatal("unexpected service call count")
	}
}
