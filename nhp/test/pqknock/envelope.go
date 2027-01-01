package pqknock

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/sha512"
	"encoding/binary"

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

func encapsulate(cmd [commandSize]byte, agent, recipient publicKey, ek *mlkem.EncapsulationKey768, ss secret) ([]byte, *reply) {
	defer clear(ss[:]) // Local copy only.
	es, ct := ek.Encapsulate()
	defer clear(es)
	context := digest(ek.Bytes(), ct)
	bound := digest(agent[:], recipient[:], context)
	id := locate(agent)
	inner := aead(ss[:], bound, "command").Seal(id[:], nil, cmd[:], bound)
	outer := aead(es, context, "envelope").Seal(nil, nil, inner, ct)
	packet := append(ct, outer...)
	return packet, newReply(cmd, ss[:], es, bound, packet)
}

type entry struct {
	key     publicKey
	allowed map[[16]byte]common.AgentKnockMsg
}

type verifier struct {
	issuer    *locator // Only a controller accepts grant instructions.
	mode      byte
	public    publicKey
	kem       *mlkem.DecapsulationKey768
	directory map[locator]entry // immutable after setup
	derive    func(publicKey) (secret, bool)
}
type verified struct {
	reply     *reply
	agent     locator
	operation [16]byte
	expiry    int64
	resource  [16]byte
}

// The caller must reserve the operation before any effect.
func (r *verifier) verify(packet []byte, now int64) (verified, bool) {
	if len(packet) != packetSize {
		return verified{}, false
	}
	ct := packet[:kemSize]
	es, err := r.kem.Decapsulate(ct)
	if err != nil {
		return verified{}, false
	}
	defer clear(es)
	context := digest(r.kem.EncapsulationKey().Bytes(), ct)
	inner, err := aead(es, context, "envelope").Open(nil, nil, packet[kemSize:], ct)
	if err != nil || len(inner) < 16 {
		return verified{}, false
	}
	defer clear(inner)
	// Anyone can create the outer envelope. Only derive against a pinned key.
	id := locator(inner[:16])
	peer, ok := r.directory[id]
	if !ok || locate(peer.key) != id {
		return verified{}, false
	}
	ss, ok := r.derive(peer.key)
	defer clear(ss[:]) // Local copy only.
	if !ok {
		return verified{}, false
	}
	bound := digest(peer.key[:], r.public[:], context)
	plain, err := aead(ss[:], bound, "command").Open(nil, nil, inner[16:], bound)
	if err != nil || len(plain) != commandSize {
		return verified{}, false
	}
	defer clear(plain)
	ref := [16]byte(plain[24:])
	allowed, ok := peer.allowed[ref]
	cmd := [commandSize]byte(plain)
	expected := r.mode
	if r.issuer != nil && id == *r.issuer {
		expected = issue
	}
	if !ok || cmd[3] != expected {
		return verified{}, false
	}
	cmd[3] = silent // Mode was checked separately, check the canonical operation.
	if !matches(cmd, allowed, now) {
		return verified{}, false
	}

	return verified{reply: newReply([commandSize]byte(plain), ss[:], es, bound, packet), agent: id, operation: [16]byte(plain[8:24]), expiry: int64(binary.BigEndian.Uint32(plain[4:8])), resource: ref}, true
}
