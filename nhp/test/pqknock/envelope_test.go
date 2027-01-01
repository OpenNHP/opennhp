package pqknock

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/sha512"
	"sync"

	"github.com/OpenNHP/opennhp/nhp/common"
)

const (
	packetSize = 1200
	kemSize    = mlkem.CiphertextSize768
	suite      = "OpenNHP/lab/ML-KEM-768/MIKE-p566_77/v1/"
)

type publicKey [144]byte
type secret [32]byte
type locator [16]byte

func locate(pk publicKey) locator {
	return locator(digest([]byte(suite+"locator"), pk[:])[:16])
}

// All algorithms and key sizes are fixed by this fixture.
func aead(key, context []byte, purpose string) cipher.AEAD {
	raw, err := hkdf.Key(sha512.New384, key, nil, suite+purpose+string(context), 32)
	if err != nil {
		panic(err)
	}
	defer clear(raw)
	block, err := aes.NewCipher(raw)
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

func seal(cmd [commandSize]byte, agent, recipient publicKey, ek *mlkem.EncapsulationKey768, ss secret) []byte {
	defer clear(ss[:]) // Local copy only.
	es, ct := ek.Encapsulate()
	defer clear(es)
	context := digest(ek.Bytes(), ct)
	bound := digest(agent[:], recipient[:], context)
	id := locate(agent)
	inner := aead(ss[:], bound, "command").Seal(id[:], nil, cmd[:], bound)
	outer := aead(es, context, "envelope").Seal(nil, nil, inner, ct)
	return append(ct, outer...)
}

type entry struct {
	key     publicKey
	allowed common.AgentKnockMsg
}

type receiver struct {
	public    publicKey
	kem       *mlkem.DecapsulationKey768
	directory map[locator]entry // immutable after setup
	derive    func(publicKey) (secret, bool)

	mu   sync.Mutex
	seen map[locator]map[[16]byte]bool
}

// One decision only. No socket, error response, grant or legacy fallback.
func (r *receiver) accept(packet []byte, now int64) bool {
	if len(packet) != packetSize {
		return false
	}
	ct := packet[:kemSize]
	es, err := r.kem.Decapsulate(ct)
	if err != nil {
		return false
	}
	defer clear(es)
	context := digest(r.kem.EncapsulationKey().Bytes(), ct)
	inner, err := aead(es, context, "envelope").Open(nil, nil, packet[kemSize:], ct)
	if err != nil || len(inner) < 16 {
		return false
	}
	defer clear(inner)
	// Anyone can create the outer envelope. Only derive against a pinned key.
	id := locator(inner[:16])
	peer, ok := r.directory[id]
	if !ok || locate(peer.key) != id {
		return false
	}
	ss, ok := r.derive(peer.key)
	defer clear(ss[:]) // Local copy only.
	if !ok {
		return false
	}
	bound := digest(peer.key[:], r.public[:], context)
	plain, err := aead(ss[:], bound, "command").Open(nil, nil, inner[16:], bound)
	if err != nil || len(plain) != commandSize {
		return false
	}
	defer clear(plain)
	if !matches([commandSize]byte(plain), peer.allowed, now) {
		return false
	}

	// Reserve the authenticated operation ID once, even across re-encryption.
	// Each pinned agent gets its own budget. Never evict live operations.
	op := [16]byte(plain[8:24])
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
