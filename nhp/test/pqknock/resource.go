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
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ServeResource allows a single fixed GET on an operator-owned Unix socket.
// No request data is interpreted as an address, path or HTTP header.
func ServeResource(dir, issuerFile, policyFile, address, name, path string) error {
	rules, err := loadPolicy(policyFile)
	if err != nil {
		return err
	}
	s, err := resourceController(dir, issuerFile, rules, name, path)
	if err != nil {
		return err
	}
	defer s.close()
	return s.run(address)
}

type resource struct {
	transport   *http.Transport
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

func resourceController(dir, issuerFile string, rules policy, name, path string) (*server, error) {
	if !privateSocket(path) {
		return nil, errors.New("expected an absolute Unix socket path in a controller-owned private directory")
	}
	for _, device := range rules {
		for _, m := range device.allowed {
			if m.ResourceId != name {
				return nil, errors.New("controller policy must name only the configured resource")
			}
		}
	}
	s, err := controller(dir, issuerFile, rules)
	if err != nil {
		return nil, err
	}
	s.check.mode = fetch
	s.backend = &resource{
		slots: make(chan struct{}, 8),
		transport: &http.Transport{
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 4096,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				if !privateSocket(path) {
					return nil, errors.New("resource socket is no longer private")
				}
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
			},
		},
	}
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
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://resource.local/", nil)
		if err != nil {
			return
		}
		// RoundTrip does not follow redirects. There is no TCP dialer or proxy.
		resp, err := r.transport.RoundTrip(req)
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
