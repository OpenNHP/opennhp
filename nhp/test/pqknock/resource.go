//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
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
	transport *http.Transport
	slots     chan struct{}
	work      sync.WaitGroup
}

func resourceController(dir, issuerFile string, rules policy, name, path string) (*server, error) {
	info, err := os.Lstat(path)
	if !filepath.IsAbs(path) || err != nil || info.Mode()&os.ModeSocket == 0 {
		return nil, errors.New("expected absolute path to a private Unix socket")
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
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
			},
		},
	}
	return s, nil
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
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBody || resp.Header.Get("Content-Encoding") != "" {
			return
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		defer clear(body)
		if err != nil || len(body) > maxBody || ctx.Err() != nil {
			return
		}
		out := v.reply.sealBody(body)
		if len(out) == dataSize && time.Now().Before(deadline) {
			_, _ = sock.WriteToUDPAddrPort(out, src)
		}
	})
}
