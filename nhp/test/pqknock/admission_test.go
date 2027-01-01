package pqknock

import (
	"bytes"
	"crypto/mlkem"
	"crypto/rand"
	"testing"
)

func newKEM(t *testing.T) *mlkem.DecapsulationKey768 {
	t.Helper()
	key, err := mlkem.GenerateKey768()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newCommand(t *testing.T, expiry int64) [commandSize]byte {
	t.Helper()
	cmd, ok := command(request(), expiry)
	if !ok {
		t.Fatal("fixture request failed")
	}
	return cmd
}

// Inject only the static secret so these tests need no external NIKE library.
func TestAdmission(t *testing.T) {
	var agent, second, server publicKey
	var ss secret
	rand.Read(agent[:])
	rand.Read(second[:])
	rand.Read(server[:])
	rand.Read(ss[:])
	defer clear(ss[:])
	id := locate(agent)
	dir := map[locator]entry{id: {agent, permission(request())}, locate(second): {second, permission(request())}}
	r := receiver{verifier: verifier{public: server, kem: newKEM(t), directory: dir,
		derive: func(pk publicKey) (secret, bool) { return ss, pk == agent || pk == second }}}
	ek := r.kem.EncapsulationKey()
	cmd := newCommand(t, 1000)
	p := seal(cmd, agent, server, ek, ss)
	retry := seal(cmd, agent, server, ek, ss)
	if len(p) != packetSize || bytes.Equal(p[:kemSize], retry[:kemSize]) {
		t.Fatal("wrong packet size or repeated encapsulation")
	}
	reject := func(name string, b []byte) {
		t.Helper()
		if r.accept(b, 950) || len(r.seen) != 0 {
			t.Fatalf("%s passed or consumed replay state", name)
		}
	}
	reject("short", p[:len(p)-1])
	reject("trailing data", append(bytes.Clone(p), 0))
	for _, i := range []int{0, kemSize - 1, kemSize, packetSize - 1} {
		changed := bytes.Clone(p)
		changed[i] ^= 1
		reject("tamper", changed)
	}
	// An intact inner command must fail under a different, valid encapsulation.
	ct := p[:kemSize]
	es, err := r.kem.Decapsulate(ct)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(es)
	inner, err := aead(es, digest(ek.Bytes(), ct), "envelope").Open(nil, nil, p[kemSize:], ct)
	if err != nil {
		t.Fatal(err)
	}
	fresh, newCT := ek.Encapsulate()
	defer clear(fresh)
	rewrapped := aead(fresh, digest(ek.Bytes(), newCT), "envelope").Seal(nil, nil, inner, newCT)
	reject("re-wrapped inner command", append(newCT, rewrapped...))
	reject("wrong static secret", seal(cmd, agent, server, ek, secret{}))
	reject("unknown agent", seal(cmd, publicKey{}, server, ek, ss))
	reject("wrong recipient", seal(cmd, agent, publicKey{}, ek, ss))
	reject("other KEM", seal(cmd, agent, server, newKEM(t).EncapsulationKey(), ss))
	reject("expired", seal(newCommand(t, 950), agent, server, ek, ss))
	changed := cmd
	changed[24] ^= 1
	reject("request reference mismatch", seal(changed, agent, server, ek, ss))

	derive := r.derive
	r.derive = func(publicKey) (secret, bool) { return ss, false }
	reject("failed derivation", p)
	r.derive = derive
	const copies = 8
	results := make(chan bool, copies)
	for range copies {
		go func() { results <- r.accept(p, 950) }()
	}
	accepted := 0
	for range copies {
		if <-results {
			accepted++
		}
	}
	if accepted != 1 || r.accept(retry, 950) || len(r.seen[id]) != 1 {
		t.Fatal("expected exactly one admission across simultaneous copies and a re-sealed retry")
	}
	if !r.accept(seal(newCommand(t, 1000), agent, server, ek, ss), 950) {
		t.Fatal("rejected a distinct operation")
	}
	for range 62 {
		if !r.accept(seal(newCommand(t, 1000), agent, server, ek, ss), 950) {
			t.Fatal("early capacity rejection")
		}
	}
	if r.accept(seal(newCommand(t, 1000), agent, server, ek, ss), 950) || !r.seen[id][[16]byte(cmd[8:24])] {
		t.Fatal("capacity limit failed or evicted a live operation")
	}

	// Same synthetic secret and same operation ID isolate the agent binding.
	if !r.accept(seal(cmd, second, server, ek, ss), 950) {
		t.Fatal("one agent exhausted another agent's budget")
	}
}
