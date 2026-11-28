//go:build linux

package ebpf

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cilium/ebpf"
)

func TestBlockedPacketsAreCountedOnceForBothIngressFilters(t *testing.T) {
	for _, component := range []struct{ directory, file, program string }{
		{"nhp-server", "nhp_server_xdp.o", "xdp_server_prog"},
		{"nhp-ac", "nhp_ac_xdp.o", "xdp_white_prog"},
	} {
		t.Run(component.directory, func(t *testing.T) {
			path := filepath.Join("..", "..", "..", "release", component.directory, "etc", component.file)
			spec, err := ebpf.LoadCollectionSpec(path)
			if err != nil {
				if os.IsNotExist(err) && os.Getenv("NHP_REQUIRE_BPF_TESTS") != "1" {
					t.Skip("run make ebpf-objs first")
				}
				t.Fatal(err)
			}
			for _, m := range spec.Maps {
				m.Pinning = ebpf.PinNone
				if m.MaxEntries > 128 {
					m.MaxEntries = 128
				}
			}
			coll, err := ebpf.NewCollection(spec)
			if err != nil {
				if os.Getenv("NHP_REQUIRE_BPF_TESTS") == "1" {
					t.Fatal(err)
				}
				t.Skipf("kernel BPF unavailable: %v", err)
			}
			defer coll.Close()
			prog := coll.Programs[component.program]
			dropped := make([]byte, 14)
			passed := make([]byte, 14)
			passed[12], passed[13] = 0x08, 0x06
			for i := 0; i < 2100; i++ {
				verdict, _, err := prog.Test(dropped)
				if err != nil || verdict != 1 {
					t.Fatalf("drop: verdict=%d err=%v", verdict, err)
				}
			}
			verdict, _, err := prog.Test(passed)
			if err != nil || verdict != 2 {
				t.Fatalf("ARP: verdict=%d err=%v", verdict, err)
			}
			var values []uint64
			if err := coll.Maps["blocked_pkts"].Lookup(uint32(0), &values); err != nil {
				t.Fatal(err)
			}
			var total uint64
			for _, value := range values {
				total += value
			}
			if total != 2100 {
				t.Fatalf("blocked count=%d, want 2100", total)
			}
		})
	}
}
