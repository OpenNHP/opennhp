package pqknock

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
)

const (
	silent   byte = 0
	receipt  byte = 1
	access   byte = 2
	issue    byte = 3
	redeem   byte = 4
	fetch    byte = 5
	maxBody       = 1024
	dataSize      = ackSize + 2 + maxBody
	ackSize       = commandSize + 12 + 16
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
	purpose := "responder-confirmation"
	if cmd[3] == fetch {
		purpose = "resource-response"
	}
	return &reply{aead(input[:], transcript, purpose), transcript, cmd}
}

func (r *reply) seal() []byte {
	return r.cipher.Seal(nil, nil, r.command[:], r.transcript)
}

func (r *reply) sealBody(body []byte) []byte {
	if r.command[3] != fetch || len(body) > maxBody {
		return nil
	}
	var msg [commandSize + 2 + maxBody]byte
	defer clear(msg[:])
	copy(msg[:], r.command[:])
	binary.BigEndian.PutUint16(msg[commandSize:], uint16(len(body)))
	copy(msg[commandSize+2:], body)
	return r.cipher.Seal(nil, nil, msg[:], r.transcript)
}

func (r *reply) decode(b []byte, now int64) ([]byte, bool) {
	expiry := int64(binary.BigEndian.Uint32(r.command[4:8]))
	size := ackSize
	if r.command[3] == fetch {
		size = dataSize
	}
	if len(b) != size || now < 0 || now >= expiry || expiry-now > lifetime {
		return nil, false
	}
	msg, err := r.cipher.Open(nil, nil, b, r.transcript)
	defer clear(msg)
	if err != nil || len(msg) < commandSize || !bytes.Equal(msg[:commandSize], r.command[:]) {
		return nil, false
	}
	if size == ackSize {
		return nil, true
	}
	n := int(binary.BigEndian.Uint16(msg[commandSize:]))
	if n > maxBody {
		return nil, false
	}
	return bytes.Clone(msg[commandSize+2 : commandSize+2+n]), true
}
