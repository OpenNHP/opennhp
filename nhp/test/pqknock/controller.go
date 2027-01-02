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

type grantBucket struct{ issuer, device locator }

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
	buckets := make(map[[16]byte]grantBucket)
	for owner, device := range rules {
		// One issuance budget per device across all of its resources. Keep
		// this separate from the device's budget for consuming those grants.
		bucket := locator(digest([]byte(suite+"issuer/device"), id[:], owner[:])[:16])
		for ref, m := range device.allowed {
			if _, found := allowed[ref]; found {
				return nil, errors.New("ambiguous controller resource")
			}
			allowed[ref] = m
			buckets[ref] = grantBucket{bucket, owner}
		}
	}
	rules = maps.Clone(rules)
	rules[id] = entry{issuer, allowed}
	s, err := prepareRole(dir, acRole, rules)
	if err != nil {
		return nil, err
	}
	s.check.issuer = &id
	s.grantBuckets = buckets
	s.check.mode = redeem
	return s, nil
}

func grantID(device locator, op, ref [16]byte) [16]byte {
	return [16]byte(digest([]byte(suite+"grant"), device[:], op[:], ref[:])[:16])
}

// Plan the replay key only after authentication. For use, a replica
// must check the grant in the same snapshot as the reservation.
func (s *server) plan(v *verified, now int64) (*replayID, bool) {
	if s.check.issuer == nil {
		return nil, true
	}
	issuer := *s.check.issuer
	bucket, ok := s.grantBuckets[v.resource]
	if !ok {
		return nil, false
	}
	if v.agent == issuer {
		// Old local grants remain live for at most one expiry window.
		if s.history != nil && s.history.seen[replayKey(issuer, v.operation)] > now {
			return nil, false
		}
		v.agent = bucket.issuer
		return nil, true
	}
	id := grantID(v.agent, v.operation, v.resource)
	grant := replayKey(bucket.issuer, id)
	if s.store != nil {
		return &grant, true
	}
	end := s.history.seen[grant]
	if end == 0 {
		end = s.history.seen[replayKey(issuer, id)]
	}
	if end <= now || v.expiry < end {
		return nil, false
	}
	v.expiry = end
	return nil, true
}

func (s *server) admit(v *verified, now int64) (bool, error) {
	reservation := *v
	grant, ok := s.plan(&reservation, now)
	if !ok {
		return false, nil
	}
	if s.store == nil {
		v.expiry = reservation.expiry
		return s.history.reserve(reservation, now)
	}
	issuing := s.check.issuer != nil && v.agent == *s.check.issuer
	device := v.agent
	if issuing {
		device = s.grantBuckets[v.resource].device
	}
	end, err := s.store.forDevice(device).claim(replayKey(reservation.agent, reservation.operation), grant, issuing, func() int64 { return time.Now().Unix() }, reservation.expiry)
	if err != nil || end == 0 {
		return false, err
	}
	v.expiry = end
	return true, nil
}

// Use proves possession of the same agent key for a separate protected
// operation. Knowing the local request ID is insufficient.
func Use(dir, acFile, address, resource, operation string) error {
	_, err := redeemGrant(dir, acFile, address, resource, operation, redeem)
	return err
}

// Fetch uses one grant for a bounded read of the operator-selected service.
func Fetch(dir, acFile, address, resource, operation string) ([]byte, error) {
	return redeemGrant(dir, acFile, address, resource, operation, fetch)
}

func redeemGrant(dir, acFile, address, resource, operation string, mode byte) ([]byte, error) {
	packet, answer, err := buildProof(dir, acFile, resource, operation, mode)
	if err != nil {
		return nil, err
	}
	return exchangeResult(address, packet, answer, 2*time.Second)
}

func buildProof(dir, acFile, resource, operation string, mode byte) ([]byte, *reply, error) {
	var op [16]byte
	if len(operation) != 2*len(op) {
		return nil, nil, errors.New("expected 32 hexadecimal digits")
	}
	if _, err := hex.Decode(op[:], []byte(operation)); err != nil {
		return nil, nil, err
	}
	peer, err := openLink(dir, agentRole, acFile, acRole)
	if err != nil {
		return nil, nil, err
	}
	defer peer.clear()
	cmd, ok := command(labRequest(peer.from, resource), time.Now().Unix()+60)
	if !ok {
		return nil, nil, errors.New("invalid access request")
	}
	cmd[3] = mode
	copy(cmd[8:24], op[:])
	packet, answer := encapsulate(cmd, peer.from, peer.to, peer.ek, peer.shared)
	return packet, answer, nil
}
