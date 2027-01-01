package pqknock

import (
	"encoding/hex"
	"math"
	"testing"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

func request() common.AgentKnockMsg {
	return common.AgentKnockMsg{HeaderType: core.NHP_KNK, UserId: "alice", DeviceId: "device",
		OrganizationId: "org", AuthServiceId: "svc", ResourceId: "app"}
}

func TestCommand(t *testing.T) {
	m := request()
	b, ok := command(m, 1000)
	if !ok || len(b) != 40 || !matches(b, m, 880) || matches(b, m, 879) || matches(b, m, 1000) {
		t.Fatal("bad command size or validity window")
	}
	// Only the operation ID changes between encodings of this request.
	if hex.EncodeToString(b[:8]) != "02010000000003e8" || hex.EncodeToString(b[24:]) != "b5a7337a9e37ceac70a6dc104b0d1e20" {
		t.Fatal("wire format changed")
	}
	for _, ts := range []int64{-1, 0, math.MaxUint32 + 1} {
		if _, ok := command(m, ts); ok {
			t.Errorf("encoded expiry %d", ts)
		}
	}
	for _, i := range []int{0, 1, 2, 3, 24, 39} {
		changed := b
		changed[i] ^= 1
		if matches(changed, m, 900) {
			t.Errorf("accepted changed byte %d", i)
		}
	}
	for _, edit := range []func(*common.AgentKnockMsg){
		func(m *common.AgentKnockMsg) { m.HeaderType = core.NHP_RKN },
		func(m *common.AgentKnockMsg) { m.UserId += "x" },
		func(m *common.AgentKnockMsg) { m.DeviceId += "x" },
		func(m *common.AgentKnockMsg) { m.OrganizationId += "x" },
		func(m *common.AgentKnockMsg) { m.AuthServiceId += "x" },
		func(m *common.AgentKnockMsg) { m.ResourceId += "x" },
	} {
		other := m
		edit(&other)
		if matches(b, other, 900) {
			t.Fatalf("accepted different policy %+v", other)
		}
	}
}

func TestUnsupportedRequests(t *testing.T) {
	for _, edit := range []func(*common.AgentKnockMsg){
		func(m *common.AgentKnockMsg) { m.HeaderType = core.NHP_RKN },
		func(m *common.AgentKnockMsg) { m.CheckResults = map[string]any{} },
		func(m *common.AgentKnockMsg) { m.UserData = map[string]any{"k": "v"} },
		func(m *common.AgentKnockMsg) { m.AuthServiceId = "" },
		func(m *common.AgentKnockMsg) { m.ResourceId = "" },
		func(m *common.AgentKnockMsg) { m.UserId = "" },
		func(m *common.AgentKnockMsg) { m.DeviceId = "" },
	} {
		m := request()
		edit(&m)
		if _, ok := command(m, 1000); ok {
			t.Fatalf("encoded unsupported request %+v", m)
		}
	}
}
