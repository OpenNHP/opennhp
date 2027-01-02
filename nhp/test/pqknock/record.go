package pqknock

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
)

const (
	poll byte = iota
	payload
	finish
	recordSize  = 3 + maxBody + 12 + 16
	recordLimit = 65536
)

type recordKeys struct {
	toService, toAgent cipher.AEAD
}

type record struct {
	kind byte
	body []byte
}

// One request and at most one response per step. The direction keys bind
// the exact proof packet. The receiver supplies the expected step as AAD.
func (m record) seal(key cipher.AEAD, step uint32) []byte {
	if step >= recordLimit || !m.valid() {
		return nil
	}
	var buf [3 + maxBody]byte
	defer clear(buf[:])
	buf[0] = m.kind
	binary.BigEndian.PutUint16(buf[1:], uint16(len(m.body)))
	copy(buf[3:], m.body)
	return key.Seal(nil, nil, buf[:], binary.BigEndian.AppendUint32(nil, step))
}

func (m record) valid() bool {
	return m.kind == payload && len(m.body) <= maxBody ||
		(m.kind == poll || m.kind == finish) && len(m.body) == 0
}

func openRecord(key cipher.AEAD, step uint32, packet []byte) (record, bool) {
	if len(packet) != recordSize || step >= recordLimit {
		return record{}, false
	}
	buf, err := key.Open(nil, nil, packet, binary.BigEndian.AppendUint32(nil, step))
	defer clear(buf)
	if err != nil {
		return record{}, false
	}
	size := int(binary.BigEndian.Uint16(buf[1:]))
	if size > maxBody {
		return record{}, false
	}
	m := record{buf[0], buf[3 : 3+size]}
	if !m.valid() {
		return record{}, false
	}
	m.body = bytes.Clone(m.body)
	return m, true
}
