package ac

import (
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
		protocol, transport string
		port                int
		want                rule
	}{
		{"", "tcp", 443, port("tcp", 443)},
		{"", "udp", 443, port("udp", 443)},
		{"any", "tcp", 443, port("tcp", 443)},
		{"any", "udp", 443, port("udp", 443)},
		{"tcp", "tcp", 443, port("tcp", 443)},
		{"udp", "udp", 443, port("udp", 443)},
		{"", "tcp", 0, everything},
		{"any", "udp", 0, everything},
	} {
		mapType, params := ebpfAccessRule(src, &common.NetAddress{Ip: dst, Port: tt.port, Protocol: tt.protocol}, tt.transport)
		if got := (rule{mapType, params}); got != tt.want {
			t.Errorf("protocol %q, port %d, transport %s: got %+v, want %+v", tt.protocol, tt.port, tt.transport, got, tt.want)
		}
	}
	// One protocol without a port must not open the other protocol.
	if mapType, _ := ebpfAccessRule(src, &common.NetAddress{Ip: dst, Protocol: "tcp"}, "tcp"); mapType == ebpf.MapTypeSdWhitelist {
		t.Error("a tcp resource without a port opens everything")
	}
}

// The TCP pre-access handler must open its port whatever the protocol is
// called, or the agent has no access and the log does not say why.
func TestTCPPreAccessResource(t *testing.T) {
	for _, tt := range []struct {
		protocol string
		port     int
		want     bool
		mapType  int
	}{
		{"", 443, true, ebpf.MapTypeWhitelist},
		{"any", 443, true, ebpf.MapTypeWhitelist},
		{"tcp", 443, true, ebpf.MapTypeWhitelist},
		{"TCP", 443, true, ebpf.MapTypeWhitelist},
		{"icmp", 443, true, ebpf.MapTypeWhitelist},
		{"udp", 443, false, 0}, // left to the UDP handler
		{"tcp", 0, true, ebpf.MapTypeSdWhitelist},
		{"udp", 0, true, ebpf.MapTypeSdWhitelist},
	} {
		dst, ok := tcpPreAccessResource(common.NetAddress{Ip: "198.51.100.1", Port: tt.port, Protocol: tt.protocol})
		if ok != tt.want {
			t.Errorf("protocol %q, port %d: opened by the TCP handler = %v, want %v", tt.protocol, tt.port, ok, tt.want)
		}
		if !ok {
			continue
		}
		mapType, params := ebpfAccessRule("192.0.2.1", &dst, "tcp")
		if mapType != tt.mapType || params.DstPort != tt.port {
			t.Errorf("protocol %q, port %d: got map %d with port %d, want map %d", tt.protocol, tt.port, mapType, params.DstPort, tt.mapType)
		}
	}
}
