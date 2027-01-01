package pqknock

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestOnlyTheExactRequestCanBeConfirmed(t *testing.T) {
	var agent, site publicKey
	var ss secret
	rand.Read(agent[:])
	rand.Read(site[:])
	rand.Read(ss[:])
	r := verifier{kem: newKEM(t), public: site, directory: map[locator]entry{locate(agent): {agent, permission(request())}}, derive: func(publicKey) (secret, bool) { return ss, true }}
	cmd := newCommand(t, 1000)
	quiet, noReply := encapsulate(cmd, agent, site, r.kem.EncapsulationKey(), ss)
	if noReply != nil {
		t.Fatal("silent caller expected an ACK")
	}
	cmd[3] = receipt
	p, expect := encapsulate(cmd, agent, site, r.kem.EncapsulationKey(), ss)
	if _, ok := r.verify(p, 950); ok {
		t.Fatal("silent receiver accepted an ACK request")
	}
	r.mode = receipt
	if _, ok := r.verify(quiet, 950); ok {
		t.Fatal("accepted a silent downgrade")
	}
	v, ok := r.verify(p, 950)
	if !ok || v.reply == nil || len(p) != 1200 {
		t.Fatal("no receipt context")
	}
	ack := v.reply.seal()
	if len(ack) != 68 || !expect.confirms(ack, 950) || expect.confirms(ack, 1000) {
		t.Fatal("bad receipt or expiry")
	}
	_, retry := encapsulate(cmd, agent, site, r.kem.EncapsulationKey(), ss)
	if retry.confirms(ack, 950) || expect.confirms(append(bytes.Clone(ack), 0), 950) {
		t.Fatal("accepted unrelated or oversized ACK")
	}
	ack[0] ^= 1
	if expect.confirms(ack, 950) {
		t.Fatal("accepted modified ACK")
	}
}
