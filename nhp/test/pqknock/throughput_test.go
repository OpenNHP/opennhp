//go:build pqmike && cgo && (darwin || linux)

package pqknock

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// Use a fixed iteration count. Automatic calibration can exhaust a device's
// live operation budget before its first command expires.
func BenchmarkUDP(b *testing.B) {
	benchmarkFlows(b, acRole, serverRole)
}

func BenchmarkReplicas(b *testing.B) {
	testMembers(b)
	b.Setenv("PQKNOCK_ETCD", os.Getenv("PQKNOCK_TEST_ETCD"))
	benchmarkFlows(b, "replica-ac", "replica-server")
}

func benchmarkFlows(b *testing.B, acKind, serverKind string) {
	for _, mode := range []byte{receipt, access} {
		name := "receipt"
		if mode == access {
			name = "grant-and-use"
		}
		for _, clients := range []int{1, 4} {
			b.Run(fmt.Sprintf("%s/%d", name, clients), func(b *testing.B) {
				// Bound the gateway, AC grant and AC use windows even for one worker.
				if b.N > deviceLimit {
					b.Skip("run with -benchtime=256x")
				}
				lab := newLabAC(b, acKind)
				dir := filepath.Join(b.TempDir(), "gateway")
				if err := Keygen(serverKind, dir); err != nil {
					b.Fatal(err)
				}
				measureUDP(b, lab, dir, mode, clients)
			})
		}
	}
}

func measureUDP(b *testing.B, lab acFixture, dir string, mode byte, clients int) {
	agents := []string{lab.phone, lab.laptop}
	for len(agents) < clients {
		agent := filepath.Join(b.TempDir(), "agent")
		if e := Keygen(agentRole, agent); e != nil {
			b.Fatal(e)
		}
		if e := lab.rules.add(filepath.Join(agent, "public"), "demo"); e != nil {
			b.Fatal(e)
		}
		agents = append(agents, agent)
	}
	acFile := filepath.Join(lab.ac, "public")
	var s *server
	var err error
	var target string
	if mode == access {
		ac, e := controller(lab.ac, filepath.Join(lab.issuer, "public"), lab.rules)
		if e != nil {
			b.Fatal(e)
		}
		target = startReceiver(b, ac)
		s, err = prepareGateway(dir, lab.rules, lab.issuer, acFile, target)
	} else {
		s, err = preparePolicy(dir, lab.rules)
	}
	if err != nil {
		b.Fatal(err)
	}
	s.check.mode = mode
	address := startReceiver(b, s)
	open := func(agent, file, role string) *link {
		l, e := openLink(agent, agentRole, file, role)
		if e != nil {
			b.Fatal(e)
		}
		b.Cleanup(l.clear)
		return l
	}
	gateways := make([]*link, clients)
	directLinks := make([]*link, clients)
	for i, agent := range agents[:clients] {
		gateways[i] = open(agent, filepath.Join(dir, "public"), serverRole)
		if mode == access {
			directLinks[i] = open(agent, acFile, acRole)
		}
	}
	sample := make([]time.Duration, b.N)
	var group sync.WaitGroup
	b.ResetTimer()
	for worker := range clients {
		gateway, direct := gateways[worker], directLinks[worker]
		group.Go(func() {
			for j := worker; j < len(sample); j += clients {
				start := time.Now()
				cmd, ok := command(labRequest(gateway.from, "demo"), start.Unix()+60)
				if !ok {
					b.Error("invalid benchmark command")
					return
				}
				cmd[3] = mode
				if e := gateway.send(address, cmd, 2*time.Second); e != nil {
					b.Error(e)
					return
				}
				if mode == access {
					cmd[3] = redeem
					if e := direct.send(target, cmd, 2*time.Second); e != nil {
						b.Error(e)
						return
					}
				}
				sample[j] = time.Since(start)
			}
		})
	}
	group.Wait()
	b.StopTimer()
	if b.Failed() {
		return
	}
	slices.Sort(sample)
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "flows/s")
	b.ReportMetric(float64(sample[(b.N-1)/2].Nanoseconds())/1000, "p50-us")
	b.ReportMetric(float64(sample[(95*b.N-1)/100].Nanoseconds())/1000, "p95-us")
}

func BenchmarkOpenLink(b *testing.B) {
	lab := labAC(b)
	file := filepath.Join(lab.ac, "public")
	b.ResetTimer()
	for range b.N {
		l, err := openLink(lab.phone, agentRole, file, acRole)
		if err != nil {
			b.Fatal(err)
		}
		l.clear()
	}
}
