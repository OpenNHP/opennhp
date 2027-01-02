//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"slices"
	"sync"
	"testing"
	"time"

	etcd "go.etcd.io/etcd/client/v3"
)

func BenchmarkContention(b *testing.B) {
	for _, tc := range []struct {
		name   string
		stride byte
	}{{"spread", 1}, {"singleShard", shardCount}} {
		b.Run(tc.name, func(b *testing.B) { benchmarkWriters(b, tc.stride, 0) })
	}
}

// Use -benchtime=3600x for 75 seconds at 48 claims/s. This spans the
// 60-second expiry window and stays below both owner and shard limits.
func BenchmarkSustained(b *testing.B) {
	benchmarkWriters(b, shardCount, time.Second/6)
}

func benchmarkWriters(b *testing.B, stride byte, interval time.Duration) {
	peers := testMembers(b)
	var key publicKey
	rand.Read(key[:])
	var writers [8]*replayStore
	if b.N > deviceLimit*len(writers) {
		b.Skip("each writer has a 512-record budget, use -benchtime=512x")
	}
	for i := range writers {
		c, err := connectStore(peers[i%len(peers)], key)
		if err != nil {
			b.Fatal(err)
		}
		writers[i] = c
		b.Cleanup(func() { c.client.Close() })
	}
	if err := writers[0].initialize(); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := writers[0].client.Delete(ctx, writers[0].root, etcd.WithPrefix()); err != nil {
			b.Error(err)
		}
	})
	samples := make([]time.Duration, b.N)
	var group sync.WaitGroup
	b.ResetTimer()
	epoch := time.Now()
	for i, s := range writers {
		group.Go(func() {
			var owner locator
			owner[0] = byte(i) * stride
			shard := s.forDevice(owner)
			for j := i; j < b.N; j += len(writers) {
				var op [16]byte
				binary.BigEndian.PutUint64(op[:], uint64(j))
				clock := func() int64 { return 100 }
				if interval > 0 {
					time.Sleep(time.Until(epoch.Add(time.Duration(j/len(writers)) * interval)))
					clock = func() int64 { return time.Now().Unix() }
				}
				expiry := clock() + 60
				start := time.Now()
				end, e := shard.claim(replayKey(owner, op), nil, false, clock, expiry)
				samples[j] = time.Since(start)
				if e != nil || end != expiry {
					b.Errorf("writer %d got %d %v", i, end, e)
					return
				}
			}
		})
	}
	group.Wait()
	b.StopTimer()
	if b.Failed() {
		return
	}
	slices.Sort(samples)
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "commits/s")
	b.ReportMetric(float64(samples[(99*b.N-1)/100].Nanoseconds())/1000, "p99-us")
	b.ReportMetric(float64(samples[(95*b.N-1)/100].Nanoseconds())/1000, "p95-us")
}
