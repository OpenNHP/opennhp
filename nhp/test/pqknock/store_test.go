//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	etcd "go.etcd.io/etcd/client/v3"
)

func TestStoreInputs(t *testing.T) {
	for _, bad := range []string{"", "localhost:123", "10.0.0.1:123", "127.0.0.1:0", "127.0.0.1:123,"} {
		if s, err := connectStore(bad, publicKey{}); err == nil {
			s.client.Close()
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"-1/0", "0/4097", "42", "1/-1", "x/y", "4294967296/1"} {
		if _, _, err := state([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func testMembers(t testing.TB) []string {
	t.Helper()
	address := os.Getenv("PQKNOCK_TEST_ETCD")
	if address == "" {
		t.Skip("set PQKNOCK_TEST_ETCD to isolated loopback etcd members")
	}
	peers := strings.Split(address, ",")
	if peers[0] == peers[len(peers)-1] {
		t.Fatal("supply at least two distinct etcd endpoints")
	}
	return peers
}

func TestSharedClaims(t *testing.T) {
	fixed := func(second int64) func() int64 { return func() int64 { return second } }
	peers := testMembers(t)
	var key publicKey
	rand.Read(key[:])
	connect := func(peer string) *replayStore {
		s, err := connectStore(peer, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.client.Close() })
		return s
	}
	first, peer := connect(peers[0]), connect(peers[len(peers)-1])
	a, b := first.forDevice(locator{}), peer.forDevice(locator{})
	grant, use := replayID{1}, replayID{2}
	if end, err := a.claim(grant, nil, true, fixed(100), 160); err == nil || end != 0 {
		t.Fatal("initialized during admission")
	}
	if err := first.initialize(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := a.client.Delete(ctx, first.root, etcd.WithPrefix()); err != nil {
			t.Error(err)
		}
	})
	if err := peer.initialize(); err == nil {
		t.Fatal("reset a live namespace")
	}
	expect := func(s *replayShard, id replayID, required *replayID, now, expiry, want int64) {
		t.Helper()
		got, err := s.claim(id, required, id == grant, fixed(now), expiry)
		if err != nil || got != want {
			t.Fatalf("deadline %d, want %d: %v", got, want, err)
		}
	}
	expect(a, use, &grant, 100, 170, 0)
	race := func(id replayID, required *replayID, expiry int64) {
		t.Helper()
		out := make(chan int64, 16)
		var wg sync.WaitGroup
		for i := range cap(out) {
			store := []*replayShard{a, b}[i%2]
			wg.Go(func() {
				got, err := store.claim(id, required, id == grant, fixed(100), expiry)
				if err != nil {
					t.Error(err)
				}
				out <- got
			})
		}
		wg.Wait()
		close(out)
		winners := 0
		for end := range out {
			if end != 0 {
				if end != 160 {
					t.Fatal("incorrect grant deadline")
				}
				winners++
			}
		}
		if winners != 1 {
			t.Fatalf("%d winners", winners)
		}
	}
	race(grant, nil, 160)
	expect(b, use, &grant, 100, 159, 0)
	race(use, &grant, 170)
	expect(a, replayID{6}, &use, 100, 170, 0)
	fresh := connect(peers[0]).forDevice(locator{})
	expect(fresh, use, &grant, 105, 170, 0)
	for i := range 35 {
		expect(a, replayID{3, 16: byte(i)}, nil, 105, 130, 130)
	}
	expect(b, replayID{4}, nil, 131, 160, 160)
	expect(a, replayID{5}, nil, 130, 160, 0)
	// The peer committed in second 131 after our first clock sample.
	// Reject genuine rollback, allow a fresh operation after catching up.
	second := int64(130)
	advance := func() int64 { v := second; second = 131; return v }
	if end, err := a.claim(replayID{5}, nil, false, advance, 160); err != nil || end != 160 {
		t.Fatal("stale sample blocked a fresh request", err)
	}
	second = 130
	if end, err := a.claim(replayID{6}, nil, false, advance, 131); err != nil || end != 0 {
		t.Fatal("accepted across expiry", err)
	}
	expect(a, use, &grant, 160, 170, 0)
	expect(b, grant, nil, 159, 160, 0)
	expect(b, grant, nil, 160, 220, 220)
	for i := range deviceLimit {
		expect(a, replayID{9, 16: byte(i >> 8), 17: byte(i)}, nil, 160, 220, 220)
	}
	expect(b, replayID{9, 18: 1}, nil, 160, 220, 0)
	expect(b, replayID{10}, nil, 160, 220, 220)
	other := peer.forDevice(locator{1})
	if other.root == a.root || first.forDevice(locator{16}).root != a.root {
		t.Fatal("incorrect shard selection")
	}
	expect(other, replayID{11}, nil, 120, 160, 160)
	expect(a, replayID{9, 18: 1}, nil, 220, 280, 280)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := a.client.Put(ctx, a.root+"/until/0000000221/bad", "invalid"); err != nil {
		t.Fatal(err)
	}
	if end, err := b.claim(replayID{7}, nil, false, fixed(222), 280); err == nil || end != 0 {
		t.Fatal("accepted corrupt expiry index")
	}
	if err := peer.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.Delete(ctx, a.root); err != nil {
		t.Fatal(err)
	}
	if peer.ready() == nil || peer.initialize() == nil {
		t.Fatal("accepted partial namespace")
	}
}
