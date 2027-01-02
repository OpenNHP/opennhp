//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type acFixture struct {
	issuer, ac, phone, laptop string
	rules                     policy
}

func labAC(t testing.TB) acFixture {
	t.Helper()
	return newLabAC(t, acRole)
}

func newLabAC(t testing.TB, role string) acFixture {
	t.Helper()
	root := t.TempDir()
	lab := acFixture{filepath.Join(root, "issuer"), filepath.Join(root, "ac"), filepath.Join(root, "phone"), filepath.Join(root, "laptop"), make(policy)}
	for dir, role := range map[string]string{lab.issuer: issuerRole, lab.ac: role, lab.phone: agentRole, lab.laptop: agentRole} {
		if err := Keygen(role, dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{lab.phone, lab.laptop} {
		if err := lab.rules.add(filepath.Join(dir, "public"), "demo"); err != nil {
			t.Fatal(err)
		}
	}
	return lab
}

func TestControllerRequiresGrantAndDevice(t *testing.T) {
	lab := labAC(t)
	ac, err := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
	if err != nil {
		t.Fatal(err)
	}
	addr := startReceiver(t, ac)
	connect := func(dir, role string) *link {
		l, e := openLink(dir, role, filepath.Join(lab.ac, "public"), acRole)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(l.clear)
		return l
	}
	phone := connect(lab.phone, agentRole)
	laptop := connect(lab.laptop, agentRole)
	issuer := connect(lab.issuer, issuerRole)
	now := time.Now().Unix()
	cmd, _ := command(labRequest(phone.from, "demo"), now+60)
	cmd[3] = redeem
	op := [16]byte(cmd[8:24])
	ref := [16]byte(cmd[24:])
	denied := func(peer *link, msg [commandSize]byte) {
		t.Helper()
		if e := peer.send(addr, msg, 100*time.Millisecond); !errors.Is(e, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected result: %v", e)
		}
	}
	denied(phone, cmd)
	grant := cmd
	grant[3] = issue
	g := grantID(locate(phone.from), op, ref)
	copy(grant[8:24], g[:])
	denied(phone, grant)
	if err = issuer.send(addr, grant, time.Second); err != nil {
		t.Fatal(err)
	}
	denied(issuer, grant)
	other, _ := command(labRequest(laptop.from, "demo"), now+60)
	other[3] = redeem
	copy(other[8:24], op[:])
	denied(laptop, other)
	if err = Use(lab.phone, filepath.Join(lab.ac, "public"), addr, "demo", hex.EncodeToString(op[:])); err != nil {
		t.Fatal(err)
	}
	denied(phone, cmd)
}

func deviceUse(t *testing.T, dir, resource string) verified {
	t.Helper()
	var key publicKey
	raw, err := readKey(filepath.Join(dir, "public"), agentRole, "public", len(key))
	if err != nil {
		t.Fatal(err)
	}
	copy(key[:], raw)
	ref, ok := reference(labRequest(key, resource))
	if !ok {
		t.Fatal("invalid request")
	}
	return verified{agent: locate(key), resource: ref}
}

func TestControllerRestart(t *testing.T) {
	lab := labAC(t)
	reopen := func() *server {
		s, err := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	use := deviceUse(t, lab.phone, "demo")
	ref := use.resource
	use.operation[0] = 42
	use.expiry = 1090
	ac := reopen()
	grant := verified{agent: *ac.check.issuer, resource: ref, operation: grantID(use.agent, use.operation, use.resource), expiry: 1060}
	if _, ok := ac.plan(&grant, 1000); !ok {
		t.Fatal("grant denied")
	}
	accepted, err := ac.history.reserve(grant, 1000)
	ac.close()
	if !accepted || err != nil {
		t.Fatal("grant not recorded", err)
	}
	ac = reopen()
	_, expired := ac.plan(&use, 1060)
	_, valid := ac.plan(&use, 1001)
	if expired || !valid || use.expiry != grant.expiry {
		t.Fatal("wrong grant lifetime")
	}
	accepted, err = ac.history.reserve(use, 1001)
	ac.close()
	if !accepted || err != nil {
		t.Fatal("use not recorded", err)
	}
	ac = reopen()
	defer ac.close()
	if accepted, err = ac.history.reserve(use, 1002); accepted || err != nil {
		t.Fatal("consumption lost on restart", err)
	}
}

func TestGrantBudgets(t *testing.T) {
	lab := labAC(t)
	if err := lab.rules.add(filepath.Join(lab.phone, "public"), "photos"); err != nil {
		t.Fatal(err)
	}
	ac, err := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
	if err != nil {
		t.Fatal(err)
	}
	defer ac.close()
	phone := deviceUse(t, lab.phone, "demo").resource
	photos := deviceUse(t, lab.phone, "photos").resource
	use := deviceUse(t, lab.laptop, "demo")
	laptop := use.resource
	issuer := *ac.check.issuer
	admit := func(ref [16]byte, i int) bool {
		v := verified{agent: issuer, resource: ref, expiry: 1060}
		binary.BigEndian.PutUint64(v.operation[:8], uint64(i))
		_, ok := ac.plan(&v, 1000)
		return ok && ac.history.insert(replayKey(v.agent, v.operation), 1000, v.expiry)
	}
	for i := range deviceLimit {
		if !admit(phone, i) {
			t.Fatalf("early rejection %d", i)
		}
	}
	if admit(photos, deviceLimit) || !admit(laptop, deviceLimit) {
		t.Fatal("device budget not isolated")
	}
	use.expiry = 1090
	id := grantID(use.agent, use.operation, laptop)
	if !ac.history.insert(replayKey(issuer, id), 1000, 1060) {
		t.Fatal("missing legacy grant")
	}
	retry := verified{agent: issuer, operation: id, resource: laptop, expiry: 1060}
	_, duplicate := ac.plan(&retry, 1001)
	_, valid := ac.plan(&use, 1001)
	if duplicate || !valid {
		t.Fatal("prior grant lost on upgrade")
	}
}
