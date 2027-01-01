//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"encoding/hex"
	"errors"
	"maps"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
)

// ServeController enforces one-use, device-bound grants. It never changes host firewall rules.
func ServeController(dir, issuerFile, policyFile, address string) error {
	rules, err := loadPolicy(policyFile)
	if err != nil {
		return err
	}
	s, err := controller(dir, issuerFile, rules)
	if err != nil {
		return err
	}
	defer s.close()
	return s.run(address)
}

func controller(dir, issuerFile string, rules policy) (*server, error) {
	var issuer publicKey
	raw, err := readKey(issuerFile, issuerRole, "public", len(issuer))
	if err != nil {
		return nil, err
	}
	copy(issuer[:], raw)
	id := locate(issuer)
	if _, found := rules[id]; found || len(rules) == 0 {
		return nil, errors.New("invalid controller policy")
	}
	// Only this issuer can commit grants, and only for resources that
	// independently resolve to an authorized device on this controller.
	allowed := make(map[[16]byte]common.AgentKnockMsg)
	for _, device := range rules {
		for ref, m := range device.allowed {
			if _, found := allowed[ref]; found {
				return nil, errors.New("ambiguous controller resource")
			}
			allowed[ref] = m
		}
	}
	rules = maps.Clone(rules)
	rules[id] = entry{issuer, allowed}
	s, err := prepareRole(dir, acRole, rules)
	if err != nil {
		return nil, err
	}
	s.check.issuer = &id
	s.check.mode = redeem
	return s, nil
}

func grantID(device locator, op, ref [16]byte) [16]byte {
	return [16]byte(digest([]byte(suite+"grant"), device[:], op[:], ref[:])[:16])
}

// A durable issuer record is the grant. A separate durable device
// reservation consumes it. Both decisions occur on the single writer.
func (s *server) permitted(v *verified, now int64) bool {
	issuer := *s.check.issuer
	if v.agent == issuer {
		return true
	}
	id := grantID(v.agent, v.operation, v.resource)
	var key replayID
	copy(key[:16], issuer[:])
	copy(key[16:], id[:])
	end := s.history.seen[key]
	if end <= now || v.expiry < end {
		return false
	}
	// Keep the redemption marker through the entire remaining grant.
	v.expiry = end
	return true
}

// Use proves possession of the same agent key for a separate protected
// operation. Knowing the local request ID is insufficient.
func Use(dir, acFile, address, resource, operation string) error {
	var op [16]byte
	if len(operation) != 2*len(op) {
		return errors.New("expected 32 hexadecimal digits")
	}
	if _, err := hex.Decode(op[:], []byte(operation)); err != nil {
		return err
	}
	peer, err := openLink(dir, agentRole, acFile, acRole)
	if err != nil {
		return err
	}
	defer peer.clear()
	cmd, ok := command(labRequest(peer.from, resource), time.Now().Unix()+60)
	if !ok {
		return errors.New("invalid access request")
	}
	cmd[3] = redeem
	copy(cmd[8:24], op[:])
	return peer.send(address, cmd, 2*time.Second)
}
