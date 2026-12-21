package core

import (
	"sync"
	"time"
)

// replayWatermarkTTL is how long an idle key's watermark is kept. It is twice
// the staleness floor, so by the time an entry is dropped every packet it would
// have rejected is refused as stale anyway.
const replayWatermarkTTL = 2 * DefaultRecvStalenessFloorSeconds * int64(time.Second)

// replayWatermarks remembers the newest authenticated send time accepted from
// each registered static key.
//
// It belongs to the Device rather than to the Peer because peer objects are
// replaced: a config reload builds new ones, and a self-registered agent has
// none until its first packet has been accepted. Each of those used to lose the
// watermark and let one captured packet through again.
//
// The zero value is ready to use. Only keys that passed peer validation may be
// recorded, which bounds the map by the number of registered peers.
type replayWatermarks struct {
	mu        sync.Mutex
	sendTimes map[string]int64
	lastSweep int64
}

// isReplayOtherwiseUpdate reports whether sendTime is not newer than the last
// one accepted from key, and records it if it is newer. The check and the
// update are one step, so concurrent copies of a packet cannot both pass.
func (w *replayWatermarks) isReplayOtherwiseUpdate(key []byte, sendTime int64, now int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	if last, ok := w.sendTimes[string(key)]; ok && sendTime <= last {
		return true
	}
	if w.sendTimes == nil {
		w.sendTimes = make(map[string]int64)
	}
	w.sendTimes[string(key)] = sendTime

	if now-w.lastSweep >= replayWatermarkTTL {
		w.lastSweep = now
		for k, last := range w.sendTimes {
			if last < now-replayWatermarkTTL {
				delete(w.sendTimes, k)
			}
		}
	}
	return false
}

// predatesStart reports whether an agent packet was sent before this server
// started. Watermarks are held in memory, so after a restart the server cannot
// tell such a packet from a replay of one it already accepted.
//
// An agent whose clock is behind the server's is therefore refused after a
// restart until its clock passes the start time.
func (d *Device) predatesStart(peerDeviceType int, sendTime int64) bool {
	return d.receivesFromAgent(peerDeviceType) && sendTime < d.startTime
}

// tooFarAhead reports whether an agent packet is dated further ahead of the
// receive time than AgentRecvFutureSkewSeconds allows. Accepting one would move
// the agent's watermark ahead with it, and the agent would be refused after
// correcting its clock.
func (d *Device) tooFarAhead(peerDeviceType int, sendTime int64, recvTime int64) bool {
	return d.receivesFromAgent(peerDeviceType) &&
		sendTime > recvTime+AgentRecvFutureSkewSeconds*int64(time.Second)
}

func (d *Device) receivesFromAgent(peerDeviceType int) bool {
	return d.deviceType == NHP_SERVER &&
		(peerDeviceType == NHP_AGENT || peerDeviceType == DHP_AGENT)
}
