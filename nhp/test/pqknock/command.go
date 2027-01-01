package pqknock

import (
	"crypto/rand"
	"crypto/sha512"
	"encoding/binary"
	"math"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

const (
	commandSize     = 40
	versionAndKnock = 0x02010000 // lab version 2, knock, reserved zero, mode 0
	lifetime        = 120        // seconds
)

// Length prefixes keep field boundaries unambiguous, even for IDs containing '/'.
func digest(fields ...[]byte) []byte {
	h := sha512.New384()
	for _, field := range fields {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(field)))
		h.Write(size[:])
		h.Write(field)
	}
	return h.Sum(nil)
}

func reference(m common.AgentKnockMsg) ([16]byte, bool) {
	if m.HeaderType != core.NHP_KNK || m.UserId == "" || m.DeviceId == "" ||
		m.AuthServiceId == "" || m.ResourceId == "" || m.CheckResults != nil || m.UserData != nil {
		return [16]byte{}, false
	}
	sum := digest([]byte("OpenNHP/lab/knock/request"), []byte(m.UserId), []byte(m.DeviceId),
		[]byte(m.OrganizationId), []byte(m.AuthServiceId), []byte(m.ResourceId))
	return [16]byte(sum[:16]), true
}

func command(m common.AgentKnockMsg, expiry int64) ([commandSize]byte, bool) {
	var b [commandSize]byte
	ref, ok := reference(m)
	if !ok || expiry <= 0 || expiry > math.MaxUint32 {
		return b, false
	}
	binary.BigEndian.PutUint32(b[:4], versionAndKnock)
	binary.BigEndian.PutUint32(b[4:8], uint32(expiry))
	rand.Read(b[8:24])
	copy(b[24:], ref[:])
	return b, true
}

// Call only after sender verification. The allowed request comes from local policy.
func matches(b [commandSize]byte, allowed common.AgentKnockMsg, now int64) bool {
	expiry := int64(binary.BigEndian.Uint32(b[4:8]))
	ref, ok := reference(allowed)
	return ok && binary.BigEndian.Uint32(b[:4]) == versionAndKnock &&
		now >= 0 && expiry > now && expiry-now <= lifetime && [16]byte(b[24:]) == ref
}
