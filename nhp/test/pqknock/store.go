//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	etcd "go.etcd.io/etcd/client/v3"
)

// One namespace per fresh receiver key. Only this protocol may write it.
// Each commit advances the root revision, including expiry collection.
type replayStore struct {
	client *etcd.Client
	root   string
}

const (
	storeTimeout = 500 * time.Millisecond
	shardCount   = 16
	shardLimit   = journalLimit / shardCount
)

type replayShard struct {
	client *etcd.Client
	root   string
}

// Choose only from the pinned device. Grants and uses must serialize on
// the same revision even though the issuer has a separate quota.
func (s *replayStore) forDevice(device locator) *replayShard {
	return &replayShard{s.client, fmt.Sprintf("%s/%02x", s.root, device[0]%shardCount)}
}

// Trust only a local lab member. Remote cluster administration and
// transport are outside the UDP experiment.
func connectStore(address string, key publicKey) (*replayStore, error) {
	var endpoints []string
	for _, peer := range strings.Split(address, ",") {
		ap, err := netip.ParseAddrPort(peer)
		if err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 || ap.Addr().Zone() != "" {
			return nil, errors.New("expected numeric loopback etcd endpoints")
		}
		// The local lab member is trusted. Never send this over a remote plaintext link.
		endpoints = append(endpoints, "http://"+ap.String())
	}
	c, err := etcd.New(etcd.Config{Endpoints: endpoints, DialTimeout: storeTimeout})
	if err != nil {
		return nil, err
	}
	return &replayStore{client: c, root: fmt.Sprintf("/opennhp/lab/replay/v2/%x", journalHeader(key))}, nil
}

// Only key generation can initialize the root. Admission never creates it.
func (s *replayStore) initialize() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var checks []etcd.Cmp
	var writes []etcd.Op
	for i := range shardCount {
		root := s.forDevice(locator{byte(i)}).root
		checks = append(checks, etcd.Compare(etcd.Version(root), "=", 0))
		writes = append(writes, etcd.OpPut(root, "0/0"))
	}
	r, err := s.client.Txn(ctx).If(checks...).Then(writes...).Commit()
	if err != nil {
		return err
	}
	if !r.Succeeded {
		return errors.New("replay namespace already exists")
	}
	return nil
}

func (s *replayShard) record(id replayID) string {
	return s.root + "/id/" + hex.EncodeToString(id[:])
}

func state(value []byte) (int64, int64, error) {
	a, b, _ := strings.Cut(string(value), "/")
	last, e1 := strconv.ParseInt(a, 10, 64)
	count, e2 := strconv.ParseInt(b, 10, 64)
	if e1 != nil || e2 != nil || last < 0 || last > 1<<32-1 || count < 0 || count > shardLimit {
		return 0, 0, errors.New("invalid replay state")
	}
	return last, count, nil
}

// A non-nil grant is a prerequisite for a device use. Return the actual
// deadline for the caller's final check, or zero for a rejected request.
func (s *replayShard) claim(id replayID, grant *replayID, issuing bool, clock func() int64, expiry int64) (int64, error) {
	now := clock()
	if (issuing && grant != nil) || now < 0 || expiry <= now || expiry > 1<<32-1 || expiry-now > lifetime {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	key := s.record(id)
	index := s.root + "/until/"
	reads := []etcd.Op{
		etcd.OpGet(s.root),
		{}, // Expiry range depends on the local clock for this attempt.
		etcd.OpGet(key),
		etcd.OpGet(s.root+"/id/"+hex.EncodeToString(id[:16]), etcd.WithPrefix(), etcd.WithCountOnly()),
	}
	if grant != nil {
		reads = append(reads, etcd.OpGet(s.record(*grant)))
	}
	for {
		reads[1] = etcd.OpGet(index, etcd.WithRange(fmt.Sprintf("%s%010d", index, now+1)), etcd.WithLimit(32))
		snapshot, err := s.client.Txn(ctx).Then(reads...).Commit()
		if err != nil {
			return 0, err
		}
		results := snapshot.Responses
		root := results[0].GetResponseRange().Kvs
		if len(root) != 1 {
			return 0, errors.New("missing replay namespace")
		}
		last, count, err := state(root[0].Value)
		if err != nil {
			return 0, err
		}
		// A peer can advance the floor while this snapshot is in flight.
		// Only the local clock may advance our time. Re-read the expiry
		// range on a second boundary without extending the original timeout.
		current := clock()
		if current < now || current < last || current >= expiry {
			return 0, nil
		}
		if current != now {
			now = current
			continue
		}
		compare := etcd.Compare(etcd.ModRevision(s.root), "=", root[0].ModRevision)
		expired := results[1].GetResponseRange().Kvs
		if len(expired) > 0 {
			// A bounded batch fits below the default etcd transaction limit.
			// Collect before checking quotas. A concurrent writer forces a reread.
			if int64(len(expired)) > count {
				return 0, errors.New("invalid replay count")
			}
			writes := []etcd.Op{etcd.OpPut(s.root, fmt.Sprintf("%d/%d", now, count-int64(len(expired))))}
			for _, kv := range expired {
				var old replayID
				if len(kv.Value) != len(old) || !strings.HasSuffix(string(kv.Key), fmt.Sprintf("/%x", kv.Value)) {
					return 0, errors.New("invalid expiry index")
				}
				copy(old[:], kv.Value)
				writes = append(writes, etcd.OpDelete(string(kv.Key)), etcd.OpDelete(s.record(old)))
			}
			if _, err = s.client.Txn(ctx).If(compare).Then(writes...).Commit(); err != nil {
				return 0, err
			}
			continue
		}
		if count >= shardLimit || results[2].GetResponseRange().Count != 0 || results[3].GetResponseRange().Count >= deviceLimit {
			return 0, nil
		}
		end := expiry
		if grant != nil {
			found := results[4].GetResponseRange().Kvs
			if len(found) != 1 {
				return 0, nil
			}
			value, isGrant := strings.CutPrefix(string(found[0].Value), "grant/")
			if !isGrant {
				return 0, nil
			}
			end, err = strconv.ParseInt(value, 10, 64)
			if err != nil || end <= now || end > expiry {
				return 0, err
			}
		}
		value := strconv.FormatInt(end, 10)
		if issuing {
			value = "grant/" + value
		}
		r, err := s.client.Txn(ctx).If(compare).Then(
			etcd.OpPut(s.root, fmt.Sprintf("%d/%d", now, count+1)),
			etcd.OpPut(key, value),
			etcd.OpPut(fmt.Sprintf("%s%010d/%x", index, end, id), string(id[:])),
		).Commit()
		if err != nil {
			return 0, err
		}
		if r.Succeeded {
			return end, nil
		}
		// Only a confirmed compare conflict can retry. Spread competing
		// writers over 0 to 10.2 ms without extending the original deadline.
		var jitter [1]byte
		rand.Read(jitter[:])
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Duration(jitter[0]) * 40 * time.Microsecond):
		}
	}
}

func (s *replayStore) ready() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var reads []etcd.Op
	for i := range shardCount {
		reads = append(reads, etcd.OpGet(s.forDevice(locator{byte(i)}).root))
	}
	r, err := s.client.Txn(ctx).Then(reads...).Commit()
	if err != nil {
		return err
	}
	for _, resp := range r.Responses {
		rows := resp.GetResponseRange().Kvs
		if len(rows) != 1 {
			return errors.New("missing replay shard")
		}
		if _, _, err = state(rows[0].Value); err != nil {
			return err
		}
	}
	return nil
}
