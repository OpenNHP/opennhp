//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/OpenNHP/opennhp/nhp/common"
)

type policy map[locator]entry

// Local trusted input. Only complete snapshots are installed, before binding.
func loadPolicy(path string) (policy, error) {
	f, err := os.OpenFile(filepath.Clean(path), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular policy file")
	}
	rules := make(policy)
	scan := bufio.NewScanner(f)
	for line := 1; scan.Scan(); line++ {
		if line > 65536 {
			return nil, errors.New("policy exceeds 65536 lines")
		}
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 || !filepath.IsLocal(fields[0]) {
			return nil, fmt.Errorf("policy line %d: expected relative public file and resource", line)
		}
		if err = rules.add(filepath.Join(filepath.Dir(path), fields[0]), fields[1]); err != nil {
			return nil, fmt.Errorf("policy line %d: %w", line, err)
		}
	}
	if err = scan.Err(); err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, errors.New("empty device policy")
	}
	return rules, nil
}

func (rules policy) add(file, resource string) error {
	var agent publicKey
	raw, err := readKey(file, agentRole, "public", len(agent))
	if err != nil {
		return err
	}
	copy(agent[:], raw)
	id := locate(agent)
	m := labRequest(agent, resource)
	ref, ok := reference(m)
	if !ok {
		return errors.New("invalid resource")
	}
	peer, exists := rules[id]
	if !exists {
		peer = entry{agent, make(map[[16]byte]common.AgentKnockMsg)}
		rules[id] = peer
	}
	if peer.key != agent {
		return errors.New("ambiguous device locator")
	}
	if _, dup := peer.allowed[ref]; dup {
		return errors.New("duplicate or ambiguous permission")
	}
	peer.allowed[ref] = m
	return nil
}

// ServePolicy pins every device and its resources before listening.
func ServePolicy(dir, path, address string) error {
	rules, err := loadPolicy(path)
	if err != nil {
		return err
	}
	return serve(dir, rules, address, silent)
}

// ServeAck permits only authenticated receipt requests.
func ServeAck(dir, path, address string) error {
	rules, err := loadPolicy(path)
	if err != nil {
		return err
	}
	return serve(dir, rules, address, receipt)
}
