package ac

import (
	"slices"
	"testing"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/utils/ebpf"
)

// A resource that names a port must open that port only. The sdwhitelist map
// has no port in its key and opens all of them.
func TestEbpfAccessRuleKeepsThePort(t *testing.T) {
	const src, dst = "192.0.2.1", "198.51.100.1"
	type rule struct {
		mapType int
		params  ebpf.EbpfRuleParams
	}
	port := func(transport string, port int) rule {
		return rule{ebpf.MapTypeWhitelist, ebpf.EbpfRuleParams{SrcIP: src, DstIP: dst, DstPort: port, Protocol: transport}}
	}
	everything := rule{ebpf.MapTypeSdWhitelist, ebpf.EbpfRuleParams{SrcIP: src, DstIP: dst}}

	for _, tt := range []struct {
		protocol string
		port     int
		want     []rule
	}{
		{"", 443, []rule{port("tcp", 443), port("udp", 443)}},
		{"any", 443, []rule{port("tcp", 443), port("udp", 443)}},
		{"tcp", 443, []rule{port("tcp", 443)}},
		{"udp", 443, []rule{port("udp", 443)}},
		{"icmp", 443, nil},
		{"", 0, []rule{everything, everything}},
		{"any", 0, []rule{everything, everything}},
	} {
		addr := &common.NetAddress{Ip: dst, Port: tt.port, Protocol: tt.protocol}
		var got []rule
		for _, transport := range ebpfTransports(tt.protocol) {
			mapType, params := ebpfAccessRule(src, addr, transport)
			got = append(got, rule{mapType, params})
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("protocol %q, port %d: got %+v, want %+v", tt.protocol, tt.port, got, tt.want)
		}
	}
	// One protocol without a port must not open the other protocol.
	if mapType, _ := ebpfAccessRule(src, &common.NetAddress{Ip: dst, Protocol: "tcp"}, "tcp"); mapType == ebpf.MapTypeSdWhitelist {
		t.Error("a tcp resource without a port opens everything")
	}
}
