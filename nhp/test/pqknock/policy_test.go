//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeparatePermissions(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"phone", "laptop"} {
		if err := Keygen(agentRole, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	site := filepath.Join(root, "site")
	if err := Keygen(serverRole, site); err != nil {
		t.Fatal(err)
	}
	load := func(text string) (policy, error) {
		file := filepath.Join(root, "policy")
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return loadPolicy(file)
	}
	for _, bad := range []string{"", "../key app", "phone/public", "phone/public app extra", "phone/public x\nphone/public x", "phone/public x\nsite/public y"} {
		if _, err := load(bad); err == nil {
			t.Fatalf("accepted invalid policy %q", bad)
		}
	}
	rules, err := load("phone/public photos\nlaptop/public docs\nlaptop/public photos\n")
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "link")
	if err = os.Symlink(filepath.Join(root, "policy"), alias); err != nil {
		t.Fatal(err)
	}
	if _, err = loadPolicy(alias); err == nil {
		t.Fatal("followed policy symlink")
	}
	s, err := preparePolicy(site, rules)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if len(s.shared) != 2 {
		t.Fatal("expected one secret per device")
	}
	for _, name := range []string{"phone", "laptop"} {
		agent, _, e := localKey(filepath.Join(root, name), agentRole)
		if e != nil {
			t.Fatal(e)
		}
		ss, ok := agent.exchange(s.check.public)
		clear(agent.private[:])
		if !ok {
			t.Fatal("key agreement failed")
		}
		for _, resource := range []string{"docs", "photos", "unknown"} {
			cmd, valid := command(labRequest(agent.public, resource), 1000)
			if !valid {
				t.Fatal("invalid fixture")
			}
			packet := seal(cmd, agent.public, s.check.public, s.check.kem.EncapsulationKey(), ss)
			_, accepted := s.check.verify(packet, 950)
			want := resource == "photos" || name == "laptop" && resource == "docs"
			if accepted != want {
				t.Fatalf("wrong decision for %s %s", name, resource)
			}
		}
		clear(ss[:])
	}
}
