package main

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"
)

// denySet is a set of "our own infrastructure" rules loaded from a deny file
// (the host's own addresses, hostnames and instance identifiers) or from a
// removals file (addresses whose owner asked to be left out of the dataset).
//
// Three rule kinds are understood, one per whitespace-separated field:
//
//	<ip>            a single address
//	<cidr>          a prefix
//	host:<suffix>   a hostname suffix, matched case-insensitively anywhere
//	re:<regexp>     an arbitrary regular expression over the whole line
//
// A field that parses as none of them is an error: a deny list that silently
// drops a rule it could not read is a deny list that publishes the thing the
// rule was there to stop.
type denySet struct {
	nets  []netip.Prefix
	addrs []netip.Addr
	hosts []string
	res   []*regexp.Regexp
	// addrRes is the full-text scan for every single address in the set. The
	// address-token check below only covers tokens the sanitizer knows to be
	// addresses; this catches one written somewhere it does not expect.
	addrRes []*regexp.Regexp
	// rules counts every rule that was loaded, so an empty list can be refused.
	rules int
}

// loadDenySet reads a deny/removals file. When requireRules is set an empty
// file is an error: an empty own-address list would make both the sanitizer's
// drop rule and the validator's checks vacuous, and the failure would be
// invisible in the published data.
func loadDenySet(path string, requireRules bool) (*denySet, error) {
	if path == "" {
		if requireRules {
			return nil, fmt.Errorf("-own is required: an empty own-address list would make the check vacuous")
		}
		return &denySet{}, nil
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()

	d := &denySet{}
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := sc.Text()
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if err := d.add(field); err != nil {
				return nil, fmt.Errorf("%s:%d: %w", path, lineNo, err)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if requireRules && d.rules == 0 {
		return nil, fmt.Errorf("%s: no rules; refusing to run with an empty deny list", path)
	}
	return d, nil
}

func (d *denySet) add(field string) error {
	switch {
	case strings.HasPrefix(field, "host:"):
		suffix := strings.ToLower(strings.TrimPrefix(field, "host:"))
		if suffix == "" {
			return fmt.Errorf("empty host: rule")
		}
		d.hosts = append(d.hosts, suffix)
	case strings.HasPrefix(field, "re:"):
		re, err := regexp.Compile(strings.TrimPrefix(field, "re:"))
		if err != nil {
			return fmt.Errorf("bad re: rule: %w", err)
		}
		d.res = append(d.res, re)
	default:
		if strings.Contains(field, "/") {
			p, err := netip.ParsePrefix(field)
			if err != nil {
				return fmt.Errorf("bad CIDR %q", field)
			}
			d.nets = append(d.nets, p.Masked())
			d.rules++
			return nil
		}
		a, err := netip.ParseAddr(field)
		if err != nil {
			return fmt.Errorf("bad rule %q (expected an address, a CIDR, host:<suffix> or re:<regexp>)", field)
		}
		a = a.Unmap()
		bits := 32
		if a.Is6() {
			bits = 128
		}
		d.nets = append(d.nets, netip.PrefixFrom(a, bits))
		d.addrs = append(d.addrs, a)
		d.addrRes = append(d.addrRes, addrTextRe(a))
	}
	d.rules++
	return nil
}

// addrTextRe matches an address as a whole token of an address-shaped run, so
// that 10.0.1.10 does not match inside 10.0.1.100.
func addrTextRe(a netip.Addr) *regexp.Regexp {
	cls := "0-9A-Za-z.:"
	return regexp.MustCompile(`(^|[^` + cls + `])` + regexp.QuoteMeta(a.String()) + `($|[^` + cls + `])`)
}

// Contains reports whether an address falls in the set.
func (d *denySet) Contains(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range d.nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// textViolation returns the name of the first host:/re:/address rule the raw
// line text trips, or "" when it trips none.
func (d *denySet) textViolation(line string) string {
	lower := strings.ToLower(line)
	for _, h := range d.hosts {
		if strings.Contains(lower, h) {
			return "host:" + h
		}
	}
	for _, re := range d.res {
		if re.MatchString(line) {
			return "re:" + re.String()
		}
	}
	for i, re := range d.addrRes {
		if re.MatchString(line) {
			return "addr:" + d.addrs[i].String()
		}
	}
	return ""
}
