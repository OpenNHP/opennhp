//go:build darwin || linux

package pqknock

const (
	deviceLimit  = 512
	journalLimit = 65536
	compactAt    = 2 * journalLimit
)

type replayID [32]byte

// One writer. Expire whole seconds, never scan all live operations on a knock.
type window struct {
	last    int64
	seen    map[replayID]int64
	count   map[locator]int
	expires map[int64][]replayID
}

func newWindow() window {
	return window{seen: make(map[replayID]int64), count: make(map[locator]int), expires: make(map[int64][]replayID)}
}

// Never move time backwards. The persisted timestamp prevents a restart
// after compaction from making an expired packet valid again.
func (w *window) insert(id replayID, now, expiry int64) bool {
	if expiry > 1<<32-1 || now < w.last || expiry <= now || expiry-now > lifetime {
		return false
	}
	if now-w.last > lifetime {
		clear(w.seen)
		clear(w.count)
		clear(w.expires)
	} else {
		for second := w.last + 1; second <= now; second++ {
			for _, old := range w.expires[second] {
				device := locator(old[:16])
				delete(w.seen, old)
				w.count[device]--
				if w.count[device] == 0 {
					delete(w.count, device)
				}
			}
			delete(w.expires, second)
		}
	}
	w.last = now
	device := locator(id[:16])
	if w.seen[id] != 0 || len(w.seen) >= journalLimit || w.count[device] >= deviceLimit {
		return false
	}
	w.seen[id] = expiry
	w.count[device]++
	w.expires[expiry] = append(w.expires[expiry], id)
	return true
}
