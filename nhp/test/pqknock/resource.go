//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ServeResource allows a single fixed GET on an operator-owned Unix socket.
// No request data is interpreted as an address, path or HTTP header.
func ServeResource(dir, issuerFile, policyFile, address, name, path string) error {
	return ServeResources(dir, issuerFile, policyFile, address, Route{name, path, "/"})
}

// Route binds a policy name to one operator-selected private GET.
type Route struct {
	Name, Socket, Path string
}

// ServeResources validates the complete routing table before listening.
func ServeResources(dir, issuerFile, policyFile, address string, routes ...Route) error {
	rules, err := loadPolicy(policyFile)
	if err != nil {
		return err
	}
	s, err := resourceController(dir, issuerFile, rules, routes...)
	if err != nil {
		return err
	}
	defer s.close()
	return s.run(address)
}

type privateGET struct {
	url       string
	transport *http.Transport
}

type resource struct {
	routes      map[[16]byte]*privateGET
	slots       chan struct{}
	work        sync.WaitGroup
	lastFailure atomic.Int64
}

// Keep the directory and its ancestors under operator control. Only the
// service account may access the socket's immediate parent.
func privateSocket(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return false
	}
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// Keep the request target literal. No escapes, query strings or dot segments.
func validPath(target string) bool {
	if !path.IsAbs(target) || path.Clean(target) != target || len(target) > 1024 {
		return false
	}
	for _, c := range target {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("/-._~", c)) {
			return false
		}
	}
	return true
}

func privateTransport(socket string) *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 4096,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if !privateSocket(socket) {
				return nil, errors.New("resource socket is no longer private")
			}
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
}

func resourceController(dir, issuerFile string, rules policy, routes ...Route) (*server, error) {
	byName := make(map[string]*privateGET, len(routes))
	for _, route := range routes {
		if route.Name == "" || byName[route.Name] != nil || !validPath(route.Path) {
			return nil, errors.New("expected a unique resource name and a clean absolute GET path")
		}
		if !privateSocket(route.Socket) {
			return nil, errors.New("expected an absolute Unix socket path in a controller-owned private directory")
		}
		byName[route.Name] = &privateGET{"http://resource.local" + route.Path, privateTransport(route.Socket)}
	}
	// References include device identity. Resolve them before binding so the
	// authenticated request never supplies a socket name or HTTP target.
	targets := make(map[[16]byte]*privateGET)
	used := make(map[string]bool)
	for _, device := range rules {
		for ref, m := range device.allowed {
			target := byName[m.ResourceId]
			if target == nil {
				return nil, errors.New("missing route for controller permission")
			}
			used[m.ResourceId] = true
			targets[ref] = target
		}
	}
	if len(used) != len(routes) {
		return nil, errors.New("route has no matching controller permission")
	}
	s, err := controller(dir, issuerFile, rules)
	if err != nil {
		return nil, err
	}
	s.check.mode = fetch
	s.backend = &resource{routes: targets, slots: make(chan struct{}, 8)}
	return s, nil
}

func (r *resource) failure(reason string) {
	now := time.Now().Unix()
	last := r.lastFailure.Load()
	if now-last >= 60 && r.lastFailure.CompareAndSwap(last, now) {
		log.Printf("private read failed after grant consumption (%s)", reason)
	}
}

// The single listener checks capacity and durably consumes the grant
// before dispatching. A failed read still consumes that grant.
func (r *resource) dispatch(v verified, sock *net.UDPConn, src netip.AddrPort) {
	target := r.routes[v.resource]
	if target == nil {
		r.failure("missing route")
		return
	}
	r.slots <- struct{}{}
	r.work.Go(func() {
		defer func() { <-r.slots }()
		deadline := time.Unix(v.expiry, 0)
		if !time.Now().Before(deadline) {
			return
		}
		if limit := time.Now().Add(500 * time.Millisecond); limit.Before(deadline) {
			deadline = limit
		}
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.url, nil)
		if err != nil {
			return
		}
		// RoundTrip does not follow redirects. There is no TCP dialer or proxy.
		resp, err := target.transport.RoundTrip(req)
		if err != nil {
			r.failure("backend unavailable")
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBody || resp.Header.Get("Content-Encoding") != "" {
			r.failure("unexpected response")
			return
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		defer clear(body)
		if err != nil || len(body) > maxBody || ctx.Err() != nil {
			r.failure("body or deadline")
			return
		}
		out := v.reply.sealBody(body)
		if len(out) == dataSize && time.Now().Before(deadline) {
			_, _ = sock.WriteToUDPAddrPort(out, src)
		}
	})
}
