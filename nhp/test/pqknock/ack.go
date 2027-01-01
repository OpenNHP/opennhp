package pqknock

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
)

const (
	silent  byte = 0
	receipt byte = 1
	access  byte = 2
	issue   byte = 3
	redeem  byte = 4
	ackSize      = commandSize + 12 + 16
)

// One response per authenticated command. Bind the exact packet, both
// identities and the recipient KEM context. The two secrets have fixed size.
type reply struct {
	cipher     cipher.AEAD
	transcript []byte
	command    [commandSize]byte
}

func newReply(cmd [commandSize]byte, static, fresh, bound, packet []byte) *reply {
	if cmd[3] == silent {
		return nil
	}
	transcript := digest(bound, packet)
	var input [64]byte
	copy(input[:32], static)
	copy(input[32:], fresh)
	defer clear(input[:])
	return &reply{aead(input[:], transcript, "responder-confirmation"), transcript, cmd}
}

func (r *reply) seal() []byte {
	return r.cipher.Seal(nil, nil, r.command[:], r.transcript)
}

func (r *reply) confirms(b []byte, now int64) bool {
	expiry := int64(binary.BigEndian.Uint32(r.command[4:8]))
	if len(b) != ackSize || now < 0 || now >= expiry || expiry-now > lifetime {
		return false
	}
	cmd, err := r.cipher.Open(nil, nil, b, r.transcript)
	defer clear(cmd)
	return err == nil && bytes.Equal(cmd, r.command[:])
}
