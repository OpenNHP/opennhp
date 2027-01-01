package pqknock

import (
	"crypto/mlkem"
	"sync"

	"github.com/OpenNHP/opennhp/nhp/common"
)

func permission(m common.AgentKnockMsg) map[[16]byte]common.AgentKnockMsg {
	ref, _ := reference(m)
	return map[[16]byte]common.AgentKnockMsg{ref: m}
}

// Test-only replay state. A process boundary requires durable storage.
type receiver struct {
	verifier
	mu   sync.Mutex
	seen map[locator]map[[16]byte]bool
}

func (r *receiver) accept(packet []byte, now int64) bool {
	v, ok := r.verify(packet, now)
	if !ok {
		return false
	}
	id, op := v.agent, v.operation
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = make(map[locator]map[[16]byte]bool)
	}
	if r.seen[id] == nil {
		r.seen[id] = make(map[[16]byte]bool)
	}
	seen := r.seen[id]
	if seen[op] || len(seen) >= 64 {
		return false
	}
	seen[op] = true
	return true
}

func seal(cmd [commandSize]byte, agent, recipient publicKey, ek *mlkem.EncapsulationKey768, ss secret) []byte {
	p, _ := encapsulate(cmd, agent, recipient, ek, ss)
	return p
}
