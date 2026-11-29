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
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) && !hasCaps(capBPF, capNetAdmin) {
				t.Skip("run make ebpf-objs first")
			}
			spec, loadErr := ebpf.LoadCollectionSpec(path)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			for _, m := range spec.Maps {
				m.Pinning = ebpf.PinNone
				if m.MaxEntries > 128 {
					m.MaxEntries = 128
				}
			}
			coll, collectionErr := ebpf.NewCollection(spec)
			requireCaps(t, collectionErr, "load blocked-packet counter filters", capBPF, capNetAdmin)
			defer coll.Close()
			prog := coll.Programs[component.program]
			dropped := make([]byte, 14)
			passed := make([]byte, 14)
			passed[12], passed[13] = 0x08, 0x06
			for i := 0; i < 2100; i++ {
				verdict, _, runErr := prog.Test(dropped)
				if runErr != nil || verdict != 1 {
					t.Fatalf("drop: verdict=%d err=%v", verdict, runErr)
				}
			}
			verdict, _, err := prog.Test(passed)
			if err != nil || verdict != 2 {
				t.Fatalf("ARP: verdict=%d err=%v", verdict, err)
			}
			var values []uint64
			if lookupErr := coll.Maps["blocked_pkts"].Lookup(uint32(0), &values); lookupErr != nil {
				t.Fatal(lookupErr)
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
