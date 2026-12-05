package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/common/loadbalance"
	"github.com/OpenNHP/opennhp/nhp/core"
)

func TestCipherSchemeFor(t *testing.T) {
	tests := []struct {
		name       string
		cipherType int
		want       int
	}{
		{"curve25519 (0)", int(core.ECC_CURVE25519), common.CIPHER_SCHEME_CURVE},
		{"sm2 (1)", int(core.ECC_SM2), common.CIPHER_SCHEME_GMSM},
		{"umi (2) falls back to curve", int(core.ECC_UMI), common.CIPHER_SCHEME_CURVE},
		{"unknown falls back to curve", 99, common.CIPHER_SCHEME_CURVE},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cipherSchemeFor(tt.cipherType); got != tt.want {
				t.Fatalf("cipherSchemeFor(%d) = %d, want %d", tt.cipherType, got, tt.want)
			}
		})
	}
}

func TestRegistrationResultJSON(t *testing.T) {
	// Optional fields must be omitted when empty so a minimal result stays small
	// and, critically, so no private key or stray field leaks into the blob the
	// platform layer may log.
	minimal := RegistrationResult{ErrCode: "0"}.JSON()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(minimal), &decoded); err != nil {
		t.Fatalf("minimal JSON did not parse: %v", err)
	}
	if decoded["errCode"] != "0" {
		t.Fatalf("errCode = %v, want 0", decoded["errCode"])
	}
	for _, absent := range []string{"errMsg", "publicKey", "aspId", "expiresAt"} {
		if _, ok := decoded[absent]; ok {
			t.Errorf("expected %q to be omitted from minimal result, got %v", absent, decoded[absent])
		}
	}

	// A fully populated result round-trips every field, including the expiresAt
	// pointer.
	exp := int64(1893456000)
	full := RegistrationResult{
		ErrCode:       "0",
		ErrMsg:        "",
		PublicKey:     "pub==",
		AuthServiceId: "asp-1",
		ExpiresAt:     &exp,
	}.JSON()
	var r RegistrationResult
	if err := json.Unmarshal([]byte(full), &r); err != nil {
		t.Fatalf("full JSON did not parse: %v", err)
	}
	if r.PublicKey != "pub==" || r.AuthServiceId != "asp-1" {
		t.Fatalf("round-trip lost fields: %+v", r)
	}
	if r.ExpiresAt == nil || *r.ExpiresAt != exp {
		t.Fatalf("expiresAt = %v, want %d", r.ExpiresAt, exp)
	}
}

// codedErr implements the ErrorCode() interface that registrationErrorCode
// probes for, without depending on common.Error internals.
type codedErr struct{ code string }

func (e codedErr) Error() string     { return "coded: " + e.code }
func (e codedErr) ErrorCode() string { return e.code }

func TestRegistrationErrorCode(t *testing.T) {
	if got := registrationErrorCode(common.ErrInvalidInput); got != common.ErrInvalidInput.ErrorCode() {
		t.Errorf("common.Error: got %q, want %q", got, common.ErrInvalidInput.ErrorCode())
	}
	if got := registrationErrorCode(codedErr{code: "51234"}); got != "51234" {
		t.Errorf("coded error: got %q, want 51234", got)
	}
	// An error with no code of its own is coded the way the knock path codes
	// it: a reply that does not parse is a JSON failure, anything else is a
	// failure to encrypt or send. Never "", which a caller would read as
	// success, and never "1", which errors.go defines as "must exit".
	sendFailed := common.ErrPacketEncryptionFailed.ErrorCode()
	if got := registrationErrorCode(codedErr{code: ""}); got != sendFailed {
		t.Errorf("empty-coded error: got %q, want %q", got, sendFailed)
	}
	if got := registrationErrorCode(errors.New("boom")); got != sendFailed {
		t.Errorf("plain error: got %q, want %q", got, sendFailed)
	}
	parseFailed := common.ErrJsonParseFailed.ErrorCode()
	for _, body := range []string{`{"errCode":`, `{"errCode":7}`, ``} {
		err := json.Unmarshal([]byte(body), &common.ServerRegisterAckMsg{})
		if err == nil {
			t.Fatalf("reply %q parsed, want a decode error", body)
		}
		if got := registrationErrorCode(err); got != parseFailed {
			t.Errorf("reply %q: got %q, want %q", body, got, parseFailed)
		}
	}
}

func TestInvalidRegistration(t *testing.T) {
	r := invalidRegistration("bad input")
	if r.ErrCode != common.ErrInvalidInput.ErrorCode() {
		t.Errorf("ErrCode = %q, want %q", r.ErrCode, common.ErrInvalidInput.ErrorCode())
	}
	if r.ErrMsg != "bad input" {
		t.Errorf("ErrMsg = %q, want \"bad input\"", r.ErrMsg)
	}
}

func TestAgentCipherScheme(t *testing.T) {
	if got := agentCipherScheme(nil); got != common.CIPHER_SCHEME_CURVE {
		t.Errorf("nil agent: got %d, want CURVE", got)
	}
	if got := agentCipherScheme(&UdpAgent{}); got != common.CIPHER_SCHEME_CURVE {
		t.Errorf("nil config: got %d, want CURVE", got)
	}
	a := &UdpAgent{config: &Config{DefaultCipherScheme: common.CIPHER_SCHEME_GMSM}}
	if got := agentCipherScheme(a); got != common.CIPHER_SCHEME_GMSM {
		t.Errorf("GMSM config: got %d, want GMSM", got)
	}
}

func TestRegistrationIdentity(t *testing.T) {
	t.Run("merges email into user data", func(t *testing.T) {
		id, err := registrationIdentity("user@example.com", "dev-1", "org-1", `{"role":"admin"}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id.deviceId != "dev-1" {
			t.Errorf("deviceId = %q, want dev-1", id.deviceId)
		}
		if id.userId != "user@example.com" {
			t.Errorf("userId = %q, want user@example.com", id.userId)
		}
		if id.orgId != "org-1" {
			t.Errorf("orgId = %q, want org-1", id.orgId)
		}
		if id.userData["email"] != "user@example.com" {
			t.Errorf("userData[email] = %v, want user@example.com", id.userData["email"])
		}
		if id.userData["role"] != "admin" {
			t.Errorf("userData[role] = %v, want admin", id.userData["role"])
		}
	})

	// "null" is valid JSON and decodes to a nil map; writing the email into
	// it would panic.
	for _, userData := range []string{"", "null"} {
		t.Run(fmt.Sprintf("user data %q is allowed", userData), func(t *testing.T) {
			id, err := registrationIdentity("u@e.com", "dev", "org", userData)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if id.userData["email"] != "u@e.com" {
				t.Errorf("userData[email] = %v, want u@e.com", id.userData["email"])
			}
		})
	}

	t.Run("invalid user data JSON is rejected", func(t *testing.T) {
		if _, err := registrationIdentity("u@e.com", "dev", "org", "{not json"); err == nil {
			t.Fatal("expected an error for malformed userData")
		}
	})
}

// buildTestAgentWithCluster mirrors the fixture used by the cluster-resource
// tests: one known cluster "good-cluster" with representative pubkey "k1".
func buildTestAgentWithCluster(t *testing.T) *UdpAgent {
	t.Helper()
	cfg := &ClusterConfig{
		Name:         "good-cluster",
		PubKeyBase64: "k1",
		LoadBalance:  loadbalance.SchemeRoundRobin,
		Instances:    []InstanceConfig{{Ip: "10.0.0.1", Port: 62206}},
	}
	if err := normalizeClusters([]*ClusterConfig{cfg}, (&recordingDeprecate{}).Warn); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	sc, err := buildCluster(cfg)
	if err != nil {
		t.Fatalf("buildCluster: %v", err)
	}
	return &UdpAgent{
		serverClusterMap:    map[string]*ServerCluster{"k1": sc},
		serverClusterByName: map[string]*ServerCluster{"good-cluster": sc},
	}
}

func TestRegistrationTarget(t *testing.T) {
	a := buildTestAgentWithCluster(t)

	t.Run("known cluster resolves to a target", func(t *testing.T) {
		target, err := registrationTarget(a, "asp", "res", "good-cluster")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if target == nil {
			t.Fatal("expected a non-nil target")
		}
		if target.ServerCluster == nil || target.ServerPeer == nil {
			t.Fatalf("target missing cluster/peer: %+v", target)
		}
		if target.AuthServiceId != "asp" || target.ResourceId != "res" || target.Cluster != "good-cluster" {
			t.Fatalf("target resource fields wrong: %+v", target.KnockResource)
		}
	})

	t.Run("unknown cluster is an error, nil target", func(t *testing.T) {
		target, err := registrationTarget(a, "asp", "res", "no-such-cluster")
		if err == nil {
			t.Fatal("expected an error for an unknown cluster")
		}
		if target != nil {
			t.Fatalf("expected nil target on error, got %+v", target)
		}
	})
}

func TestPrepareRegistrationInputValidation(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	tests := []struct {
		name                         string
		email, aspId, resId, cluster string
	}{
		{"missing email", "", "asp", "res", "cl"},
		{"missing aspId", "u@e.com", "", "res", "cl"},
		{"missing resId", "u@e.com", "asp", "", "cl"},
		{"missing cluster", "u@e.com", "asp", "res", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, _, target := prepareRegistration(a, tt.email, "dev", "org", "", tt.aspId, tt.resId, tt.cluster)
			if result.ErrCode != common.ErrInvalidInput.ErrorCode() {
				t.Errorf("ErrCode = %q, want %q", result.ErrCode, common.ErrInvalidInput.ErrorCode())
			}
			if target != nil {
				t.Errorf("expected nil target, got %+v", target)
			}
		})
	}
}

// TestPrepareRegistrationRequiresRunningAgent verifies registration never starts
// an agent of its own: with no agent, or a stopped one, it refuses with the
// code the knock exports return for a missing agent.
func TestPrepareRegistrationRequiresRunningAgent(t *testing.T) {
	for name, a := range map[string]*UdpAgent{"nil agent": nil, "stopped agent": {}} {
		t.Run(name, func(t *testing.T) {
			result, _, target := prepareRegistration(a, "u@e.com", "dev", "org", "", "asp", "res", "cl")
			if result.ErrCode != common.ErrNoAgentInstance.ErrorCode() || target != nil {
				t.Fatalf("expected refusal, got code=%q msg=%q target=%v", result.ErrCode, result.ErrMsg, target)
			}
		})
	}
}

// newRunningReusableAgent builds a started-enough running agent for the
// register flow: it holds a real device (so PublicKeyBase64ByCipherScheme
// works) and a known knock identity, but its cluster maps are empty so
// registrationTarget fails and nothing is sent. Tests that need a send add a
// server with addCapturedServer. It also returns the base64 of the key its
// device holds.
func newRunningReusableAgent(t *testing.T) (*UdpAgent, string) {
	t.Helper()
	priv := core.NewECDH(core.ECC_CURVE25519).PrivateKey()
	keyB64 := base64.StdEncoding.EncodeToString(priv)
	dev := core.NewDevice(core.NHP_AGENT, priv, nil)
	if dev == nil {
		t.Fatal("NewDevice returned nil")
	}
	dev.Start()
	t.Cleanup(dev.Stop)

	a := &UdpAgent{
		config:              &Config{PrivateKeyBase64: keyB64, DefaultCipherScheme: common.CIPHER_SCHEME_CURVE},
		device:              dev,
		deviceId:            "orig-device",
		knockUser:           &KnockUser{UserId: "orig@user", OrganizationId: "orig-org", UserData: map[string]any{"k": "v"}},
		serverClusterMap:    map[string]*ServerCluster{},
		serverClusterByName: map[string]*ServerCluster{},
	}
	a.running.Store(true)
	return a, keyB64
}

func assertOriginalIdentity(t *testing.T, a *UdpAgent) {
	t.Helper()
	a.knockUserMutex.RLock()
	defer a.knockUserMutex.RUnlock()
	if a.deviceId != "orig-device" {
		t.Errorf("deviceId = %q, want orig-device (registration leaked its identity into the live agent)", a.deviceId)
	}
	if a.knockUser.UserId != "orig@user" {
		t.Errorf("UserId = %q, want orig@user", a.knockUser.UserId)
	}
	if a.knockUser.OrganizationId != "orig-org" {
		t.Errorf("OrganizationId = %q, want orig-org", a.knockUser.OrganizationId)
	}
	if len(a.knockUser.UserData) != 1 || a.knockUser.UserData["k"] != "v" {
		t.Errorf("UserData = %v, want map[k:v] (registration data must not persist)", a.knockUser.UserData)
	}
}

// TestRegistrationRefusesUnknownCluster verifies both calls refuse a cluster the
// agent does not know, with the cluster lookup's own error code. The result
// still names the agent's public key and the agent keeps its identity. The
// fixture has no send queue, so a call that got as far as sending would block;
// the calls run on their own goroutine so that shows up as a failure here.
func TestRegistrationRefusesUnknownCluster(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	done := make(chan map[string]RegistrationResult, 1)
	go func() {
		done <- map[string]RegistrationResult{
			"RequestRegistrationOtp": RequestRegistrationOtp(a, "new@user", "new-device", "new-org", `{"x":1}`, "asp", "res", "missing-cluster"),
			"RegisterDevice":         RegisterDevice(a, "new@user", "new-device", "new-org", `{"x":1}`, "asp", "res", "missing-cluster", "123456"),
		}
	}()
	var results map[string]RegistrationResult
	select {
	case results = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a registration call for an unknown cluster did not return")
	}
	for name, res := range results {
		if res.ErrCode != common.ErrKnockResourceUnknownClusterName.ErrorCode() {
			t.Errorf("%s: ErrCode = %q, want the unknown-cluster code: %+v", name, res.ErrCode, res)
		}
		if res.PublicKey == "" || res.PublicKey != a.PublicKeyBase64ByCipherScheme() {
			t.Errorf("%s: PublicKey = %q, want the agent's public key", name, res.PublicKey)
		}
	}
	assertOriginalIdentity(t, a)
}

// TestRegistrationRequestsDoNotRaceTheKnockIdentity builds and queues
// registration requests while one goroutine reads the agent's identity the way
// the knock path does, under knockUserMutex, and another replaces it with
// SetKnockUser. Run under -race it proves a registration request touches the
// agent's identity only under that lock, if at all. That it does not write the
// identity is what TestRequestRegistrationOtpSendsRegistrationIdentity and
// TestOverlappingRegisterDeviceCallsKeepAgentIdentity check; the final
// assertion here can only catch a leftover device id, because this test's own
// writer keeps reinstalling the knock user.
func TestRegistrationRequestsDoNotRaceTheKnockIdentity(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	serverPub := addCapturedServer(t, a)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				a.knockUserMutex.RLock()
				_ = a.deviceId
				_ = a.knockUser.UserId
				a.knockUserMutex.RUnlock()
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				a.SetKnockUser("orig@user", "orig-org", map[string]any{"k": "v"})
			}
		}
	}()
	var failed *RegistrationResult
	for i := 0; i < 50 && failed == nil; i++ {
		res := RequestRegistrationOtp(a, "new@user", "new-device", "new-org", `{"x":1}`, "example", "demo", serverPub)
		if res.ErrCode != common.ErrSuccess.ErrorCode() {
			failed = &res
			break
		}
		// Take the request off the queue so the next one has room.
		nextCapturedMsg(t, a)
	}
	close(stop)
	wg.Wait()
	if failed != nil {
		t.Fatalf("RequestRegistrationOtp: %+v", *failed)
	}
	assertOriginalIdentity(t, a)
}

// addCapturedServer gives a (from newRunningReusableAgent) one server and a
// buffered send queue that nothing drains, so a request the agent builds can
// be read back from the queue instead of going to the network. It returns the
// server's public key, which is the cluster reference for that server.
func addCapturedServer(t *testing.T, a *UdpAgent) string {
	t.Helper()
	a.sendMsgCh = make(chan *core.MsgData, 4)
	a.signals.stop = make(chan struct{})
	serverPub := core.NewECDH(core.ECC_CURVE25519).PublicKeyBase64()
	a.AddServer(&core.UdpPeer{
		Type:         int(core.NHP_SERVER),
		PubKeyBase64: serverPub,
		Ip:           "127.0.0.1",
		Port:         62206,
	})
	return serverPub
}

// nextCapturedMsg returns the next request the agent queued for sending.
func nextCapturedMsg(t *testing.T, a *UdpAgent) *core.MsgData {
	t.Helper()
	select {
	case md := <-a.sendMsgCh:
		return md
	case <-time.After(3 * time.Second):
		t.Fatal("the agent queued no request")
		return nil
	}
}

// TestRequestRegistrationOtpSendsRegistrationIdentity verifies the OTP request
// carries the identity the caller passed, not the agent's knock identity, and
// that the agent's own identity is not written to carry it.
func TestRequestRegistrationOtpSendsRegistrationIdentity(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	serverPub := addCapturedServer(t, a)

	res := RequestRegistrationOtp(a, "new@user", "new-device", "new-org", `{"x":1}`, "example", "demo", serverPub)
	if res.ErrCode != common.ErrSuccess.ErrorCode() {
		t.Fatalf("RequestRegistrationOtp: %+v", res)
	}
	md := nextCapturedMsg(t, a)
	if md.HeaderType != core.NHP_OTP {
		t.Fatalf("HeaderType = %d, want NHP_OTP", md.HeaderType)
	}
	var msg common.AgentOTPMsg
	if err := json.Unmarshal(md.Message, &msg); err != nil {
		t.Fatalf("OTP message did not parse: %v", err)
	}
	if msg.UserId != "new@user" || msg.DeviceId != "new-device" || msg.OrganizationId != "new-org" {
		t.Errorf("OTP message identity = %q/%q/%q, want the registration identity", msg.UserId, msg.DeviceId, msg.OrganizationId)
	}
	if msg.UserData["email"] != "new@user" || msg.UserData["x"] != float64(1) {
		t.Errorf("OTP message UserData = %v, want the caller's data plus the email", msg.UserData)
	}
	if msg.AuthServiceId != "example" || msg.PublicKey != a.PublicKeyBase64ByCipherScheme() {
		t.Errorf("OTP message aspId/pubKey = %q/%q", msg.AuthServiceId, msg.PublicKey)
	}
	assertOriginalIdentity(t, a)
}

// TestOverlappingRegisterDeviceCallsKeepAgentIdentity runs two RegisterDevice
// calls that are in flight at the same time. Each must send its own identity,
// and the agent must hold its own knock identity both while they wait for the
// server and after they return. When registration installed its identity on
// the agent and restored it afterwards, the second call saved the first call's
// identity and put it back last, so the agent kept knocking under a
// registration identity (and, in memory mode, restarted with it).
func TestOverlappingRegisterDeviceCallsKeepAgentIdentity(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	serverPub := addCapturedServer(t, a)

	type call struct{ email, device, org, otp string }
	calls := []call{
		{"a@reg", "dev-a", "org-a", "111111"},
		{"b@reg", "dev-b", "org-b", "222222"},
	}
	results := make(chan RegistrationResult, len(calls))
	for _, c := range calls {
		go func() {
			results <- RegisterDevice(a, c.email, c.device, c.org, "", "example", "demo", serverPub, c.otp)
		}()
	}

	// Both requests are queued and both calls are now blocked on the reply.
	pending := make([]*core.MsgData, 0, len(calls))
	sent := map[string]common.AgentRegisterMsg{}
	for range calls {
		md := nextCapturedMsg(t, a)
		if md.HeaderType != core.NHP_REG {
			t.Fatalf("HeaderType = %d, want NHP_REG", md.HeaderType)
		}
		var msg common.AgentRegisterMsg
		if err := json.Unmarshal(md.Message, &msg); err != nil {
			t.Fatalf("register message did not parse: %v", err)
		}
		sent[msg.UserId] = msg
		pending = append(pending, md)
	}
	for _, c := range calls {
		msg, ok := sent[c.email]
		if !ok {
			t.Fatalf("no register message was sent as %q; sent %v", c.email, sent)
		}
		if msg.DeviceId != c.device || msg.OrganizationId != c.org || msg.OTP != c.otp || msg.UserData["email"] != c.email {
			t.Errorf("register message for %q mixes identities: %+v", c.email, msg)
		}
	}
	// The knock loop reads the identity at this point, with both calls in flight.
	assertOriginalIdentity(t, a)

	// Let the calls finish in the order they were queued.
	for _, md := range pending {
		md.ResponseMsgCh <- &core.PacketParserData{Error: common.ErrTransactionRepliedWithWrongType}
	}
	for range calls {
		select {
		case res := <-results:
			if res.ErrCode != common.ErrTransactionRepliedWithWrongType.ErrorCode() {
				t.Errorf("RegisterDevice result = %+v, want the transaction error", res)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("RegisterDevice did not return after its reply")
		}
	}
	assertOriginalIdentity(t, a)
}

// TestAwaitResponseTimesOut covers a request the device never answers (the
// server address could not be dialed, or a full msgToPacketQueue dropped it:
// neither leaves a transaction to answer). The wait ends on its own timer.
func TestAwaitResponseTimesOut(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	a.signals.stop = make(chan struct{})
	md := &core.MsgData{ResponseMsgCh: make(chan *core.PacketParserData, 1)}

	start := time.Now()
	ppd, err := a.awaitResponseWithin(md, 50*time.Millisecond)
	if !errors.Is(err, common.ErrTransactionFailedByTimeout) || ppd != nil {
		t.Fatalf("awaitResponseWithin = (%v, %v), want the timeout error", ppd, err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("awaitResponseWithin took %v for a 50ms timeout", waited)
	}
}

// TestAwaitResponsePrefersAReplyThatHasArrived covers a reply that is already
// waiting when the agent stops or the timer runs out. select picks among ready
// cases at random, so without the second look the reply would be dropped about
// half the time, and the caller told the request failed after the server had
// registered the key. Repeated so that a random pick shows.
func TestAwaitResponsePrefersAReplyThatHasArrived(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	reply := &core.PacketParserData{HeaderType: core.NHP_RAK}
	await := func(t *testing.T, timeout time.Duration) {
		t.Helper()
		for i := 0; i < 200; i++ {
			md := &core.MsgData{ResponseMsgCh: make(chan *core.PacketParserData, 1)}
			md.ResponseMsgCh <- reply
			if ppd, err := a.awaitResponseWithin(md, timeout); err != nil || ppd != reply {
				t.Fatalf("round %d: got (%v, %v), want the reply", i, ppd, err)
			}
		}
	}

	// A timeout of zero is already due when the select runs, so the timer case
	// is ready together with the reply. The agent is not stopped.
	t.Run("timer", func(t *testing.T) {
		a.signals.stop = make(chan struct{})
		await(t, 0)
	})
	t.Run("stop", func(t *testing.T) {
		a.signals.stop = make(chan struct{})
		close(a.signals.stop)
		await(t, time.Minute)
	})
}

// TestRegisterDeviceReturnsWhenAgentStops covers a request that is still
// waiting for its reply when the agent is stopped: the call returns instead of
// holding the app's thread, and the answer the device writes on its way down
// does not block.
func TestRegisterDeviceReturnsWhenAgentStops(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	serverPub := addCapturedServer(t, a)

	result := make(chan RegistrationResult, 1)
	go func() {
		result <- RegisterDevice(a, "new@user", "new-device", "new-org", "", "example", "demo", serverPub, "123456")
	}()
	md := nextCapturedMsg(t, a)

	close(a.signals.stop)
	select {
	case res := <-result:
		if res.ErrCode != common.ErrPacketToMessageRoutineStopped.ErrorCode() {
			t.Errorf("RegisterDevice result = %+v, want the stopped error", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RegisterDevice did not return after the agent stopped")
	}

	select {
	case md.ResponseMsgCh <- &core.PacketParserData{Error: common.ErrTransactionFailedByClosedDevice}:
	default:
		t.Fatal("the device's answer found no room after the caller left")
	}
	assertOriginalIdentity(t, a)
}

// TestRequestOtpAndRegisterPublicKeySendTheAgentIdentity covers the two request
// methods the command line uses. They build their message from an identity
// value, so called directly they must still send the agent's own knock
// identity, and an agent with no knock user yet must send an empty one instead
// of panicking.
func TestRequestOtpAndRegisterPublicKeySendTheAgentIdentity(t *testing.T) {
	a, _ := newRunningReusableAgent(t)
	serverPub := addCapturedServer(t, a)
	target, err := registrationTarget(a, "example", "demo", serverPub)
	if err != nil {
		t.Fatalf("registrationTarget: %v", err)
	}

	if err = a.RequestOtp(target); err != nil {
		t.Fatalf("RequestOtp: %v", err)
	}
	var otpMsg common.AgentOTPMsg
	if err = json.Unmarshal(nextCapturedMsg(t, a).Message, &otpMsg); err != nil {
		t.Fatalf("OTP message did not parse: %v", err)
	}
	if otpMsg.UserId != "orig@user" || otpMsg.DeviceId != "orig-device" || otpMsg.OrganizationId != "orig-org" || otpMsg.UserData["k"] != "v" {
		t.Errorf("RequestOtp sent %+v, want the agent's own identity", otpMsg)
	}

	done := make(chan error, 1)
	go func() {
		_, regErr := a.RegisterPublicKey("123456", target)
		done <- regErr
	}()
	md := nextCapturedMsg(t, a)
	var regMsg common.AgentRegisterMsg
	if err = json.Unmarshal(md.Message, &regMsg); err != nil {
		t.Fatalf("register message did not parse: %v", err)
	}
	if regMsg.UserId != "orig@user" || regMsg.DeviceId != "orig-device" || regMsg.OrganizationId != "orig-org" || regMsg.UserData["k"] != "v" || regMsg.OTP != "123456" {
		t.Errorf("RegisterPublicKey sent %+v, want the agent's own identity and the code", regMsg)
	}
	md.ResponseMsgCh <- &core.PacketParserData{Error: common.ErrTransactionFailedByTimeout}
	select {
	case regErr := <-done:
		if !errors.Is(regErr, common.ErrTransactionFailedByTimeout) {
			t.Errorf("RegisterPublicKey error = %v, want the transaction error it was answered with", regErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RegisterPublicKey did not return after its reply")
	}

	a.knockUserMutex.Lock()
	a.knockUser = nil
	a.knockUserMutex.Unlock()
	if err = a.RequestOtp(target); err != nil {
		t.Fatalf("RequestOtp with no knock user: %v", err)
	}
	otpMsg = common.AgentOTPMsg{}
	if err = json.Unmarshal(nextCapturedMsg(t, a).Message, &otpMsg); err != nil {
		t.Fatalf("OTP message did not parse: %v", err)
	}
	if otpMsg.UserId != "" || otpMsg.DeviceId != "orig-device" {
		t.Errorf("RequestOtp with no knock user sent %+v, want an empty user and the device id", otpMsg)
	}
}

// TestRegisterDeviceReportsTheServersReply drives RegisterDevice through each
// kind of answer it can get and checks the result the SDK caller sees: the
// server's own code and message when it replied, and otherwise the code of
// what went wrong, never an empty code.
func TestRegisterDeviceReportsTheServersReply(t *testing.T) {
	expires := int64(1893456000)
	mustJSON := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	refused := common.ErrAuthHandlerNotFound.ErrorCode()
	tests := []struct {
		name        string
		reply       *core.PacketParserData
		wantCode    string
		wantMsg     string
		wantAsp     string
		wantExpires bool
	}{
		{
			name: "registered",
			reply: &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: mustJSON(common.ServerRegisterAckMsg{
				ErrCode: common.ErrSuccess.ErrorCode(), AuthServiceId: "example", ExpiresAt: &expires,
			})},
			wantCode: common.ErrSuccess.ErrorCode(), wantAsp: "example", wantExpires: true,
		},
		{
			name: "refused by the server",
			reply: &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: mustJSON(common.ServerRegisterAckMsg{
				ErrCode: refused, ErrMsg: "the server said no", AuthServiceId: "example",
			})},
			wantCode: refused, wantMsg: "the server said no", wantAsp: "example",
		},
		{
			name:     "refused with a code and no message",
			reply:    &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: []byte(`{"errCode":"` + refused + `"}`)},
			wantCode: refused,
			wantMsg:  common.ErrAuthHandlerNotFound.Error(),
		},
		{
			name:     "empty reply",
			reply:    &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: []byte(`null`)},
			wantCode: common.ErrJsonParseFailed.ErrorCode(),
			wantMsg:  "server reply carries no error code",
		},
		{
			name:     "reply with an empty error code",
			reply:    &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: []byte(`{"errCode":"","aspId":"example"}`)},
			wantCode: common.ErrJsonParseFailed.ErrorCode(),
			wantMsg:  "server reply carries no error code",
			wantAsp:  "example",
		},
		{
			name:     "reply with a message and no error code",
			reply:    &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: []byte(`{"errCode":"","errMsg":"otp expired"}`)},
			wantCode: common.ErrJsonParseFailed.ErrorCode(),
			wantMsg:  "otp expired",
		},
		{
			name:     "reply of another type",
			reply:    &core.PacketParserData{HeaderType: core.NHP_ACK, BodyMessage: []byte(`{}`)},
			wantCode: common.ErrTransactionRepliedWithWrongType.ErrorCode(),
			wantMsg:  common.ErrTransactionRepliedWithWrongType.Error(),
		},
		{
			name:     "reply that does not parse",
			reply:    &core.PacketParserData{HeaderType: core.NHP_RAK, BodyMessage: []byte(`{"errCode":`)},
			wantCode: common.ErrJsonParseFailed.ErrorCode(),
			wantMsg:  "unexpected end of JSON input",
		},
		{
			name:     "transaction timed out",
			reply:    &core.PacketParserData{Error: common.ErrTransactionFailedByTimeout},
			wantCode: common.ErrTransactionFailedByTimeout.ErrorCode(),
			wantMsg:  common.ErrTransactionFailedByTimeout.Error(),
		},
		{
			name:     "request could not be encrypted",
			reply:    &core.PacketParserData{Error: errors.New("no cipher for this peer")},
			wantCode: common.ErrPacketEncryptionFailed.ErrorCode(),
			wantMsg:  "no cipher for this peer",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _ := newRunningReusableAgent(t)
			serverPub := addCapturedServer(t, a)
			result := make(chan RegistrationResult, 1)
			go func() {
				result <- RegisterDevice(a, "new@user", "new-device", "new-org", "", "example", "demo", serverPub, "123456")
			}()
			nextCapturedMsg(t, a).ResponseMsgCh <- tt.reply

			var res RegistrationResult
			select {
			case res = <-result:
			case <-time.After(3 * time.Second):
				t.Fatal("RegisterDevice did not return after its reply")
			}
			if res.ErrCode != tt.wantCode || res.ErrMsg != tt.wantMsg || res.AuthServiceId != tt.wantAsp {
				t.Errorf("result = %+v, want code %q, message %q, aspId %q", res, tt.wantCode, tt.wantMsg, tt.wantAsp)
			}
			if tt.wantExpires != (res.ExpiresAt != nil) || (res.ExpiresAt != nil && *res.ExpiresAt != expires) {
				t.Errorf("ExpiresAt = %v, want set=%v", res.ExpiresAt, tt.wantExpires)
			}
			if res.PublicKey == "" || res.PublicKey != a.PublicKeyBase64ByCipherScheme() {
				t.Errorf("PublicKey = %q, want the agent's public key", res.PublicKey)
			}
			assertOriginalIdentity(t, a)
		})
	}
}

func TestAgentHoldsRegistrationKey(t *testing.T) {
	priv := core.NewECDH(core.ECC_CURVE25519).PrivateKey()
	keyB64 := base64.StdEncoding.EncodeToString(priv)
	dev := core.NewDevice(core.NHP_AGENT, priv, nil)
	if dev == nil {
		t.Fatal("NewDevice returned nil")
	}
	dev.Start()
	t.Cleanup(dev.Stop)
	a := &UdpAgent{
		config: &Config{DefaultCipherScheme: common.CIPHER_SCHEME_CURVE},
		device: dev,
	}

	if !agentHoldsRegistrationKey(a, keyB64, int(core.ECC_CURVE25519)) {
		t.Error("expected true for the agent's own key and scheme")
	}
	other := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())
	if agentHoldsRegistrationKey(a, other, int(core.ECC_CURVE25519)) {
		t.Error("expected false for a different key")
	}
	if agentHoldsRegistrationKey(a, keyB64, int(core.ECC_SM2)) {
		t.Error("expected false for a mismatched cipher scheme")
	}
	for _, bad := range []string{"", "@@not base64@@"} {
		if agentHoldsRegistrationKey(a, bad, int(core.ECC_CURVE25519)) {
			t.Errorf("expected false for invalid key %q", bad)
		}
	}
	if agentHoldsRegistrationKey(nil, keyB64, int(core.ECC_CURVE25519)) {
		t.Error("expected false for a nil agent")
	}
	// A key StartWithKey refuses is never the key an agent holds, even when it
	// begins with the agent's key (Curve25519 alone would read the first 32
	// bytes and match).
	padded := base64.StdEncoding.EncodeToString(append(append([]byte{}, priv...), make([]byte, 32)...))
	if agentHoldsRegistrationKey(a, padded, int(core.ECC_CURVE25519)) {
		t.Error("expected false for an over-long key that starts with the agent's key")
	}
	if agentHoldsRegistrationKey(&UdpAgent{config: &Config{}}, keyB64, int(core.ECC_CURVE25519)) {
		t.Error("expected false for an agent with no device")
	}

	// The config string need not be the plaintext key (here it stands in for a
	// sealed blob): the match is made on the derived public key.
	sealed := &UdpAgent{
		config: &Config{PrivateKeyBase64: "AQIDBA==sealed-blob-not-the-plaintext", DefaultCipherScheme: common.CIPHER_SCHEME_CURVE},
		device: dev,
	}
	if !agentHoldsRegistrationKey(sealed, keyB64, int(core.ECC_CURVE25519)) {
		t.Error("expected true comparing by public key even when the config string differs (sealed key)")
	}
}

// TestAgentStartedWithKeyRequiresMemoryMode verifies the init-with-key answer
// for an existing agent: the key has to match AND the agent has to be in memory
// mode. A file-configured agent on the very same key is refused, because
// etc/config.toml can still replace that key.
func TestAgentStartedWithKeyRequiresMemoryMode(t *testing.T) {
	a, keyB64 := newRunningReusableAgent(t)
	curve := int(core.ECC_CURVE25519)
	if !agentHoldsRegistrationKey(a, keyB64, curve) {
		t.Fatal("fixture agent does not hold its own key")
	}

	// The fixture's zero configSource is ConfigSourceFile.
	if AgentStartedWithKey(a, keyB64, curve) {
		t.Error("expected false for a file-configured agent, even on the same key")
	}

	a.configSource = ConfigSourceMemory
	if !AgentStartedWithKey(a, keyB64, curve) {
		t.Error("expected true for a memory-mode agent on the same key and scheme")
	}
	other := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())
	if AgentStartedWithKey(a, other, curve) {
		t.Error("expected false for a memory-mode agent on a different key")
	}
	if AgentStartedWithKey(a, keyB64, int(core.ECC_SM2)) {
		t.Error("expected false for a mismatched cipher scheme")
	}
	if AgentStartedWithKey(nil, keyB64, curve) {
		t.Error("expected false for a nil agent")
	}
}

// TestPublicKeyByCipherSchemeConcurrentReadsAreRaceFree exercises the two reads
// PublicKeyBase64ByCipherScheme / agentCipherScheme make (the cipher scheme and
// a.device) against the writers they race in production: the config watcher
// (SetCipherScheme, under keyMu) and ReinitWithKey's device swap (under
// deviceMutex). Run under -race it proves both reads are synchronized; before
// the fix both were bare field reads and the detector flagged them.
func TestPublicKeyByCipherSchemeConcurrentReadsAreRaceFree(t *testing.T) {
	mkDev := func() *core.Device {
		d := core.NewDevice(core.NHP_AGENT, core.NewECDH(core.ECC_CURVE25519).PrivateKey(), nil)
		if d == nil {
			t.Fatal("NewDevice returned nil")
		}
		d.Start()
		t.Cleanup(d.Stop)
		return d
	}
	dev1, dev2 := mkDev(), mkDev()
	a := &UdpAgent{
		config: &Config{DefaultCipherScheme: common.CIPHER_SCHEME_CURVE},
		device: dev1,
	}
	someKey := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Scheme writer under keyMu: mimics the config.toml watcher.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				a.config.SetCipherScheme(common.CIPHER_SCHEME_GMSM)
				a.config.SetCipherScheme(common.CIPHER_SCHEME_CURVE)
			}
		}
	}()

	// Device writer under deviceMutex: mimics ReinitWithKey's swap window.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				a.deviceMutex.Lock()
				a.device = dev2
				a.deviceMutex.Unlock()
				a.deviceMutex.Lock()
				a.device = dev1
				a.deviceMutex.Unlock()
			}
		}
	}()

	// Readers through the guarded accessors.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = a.PublicKeyBase64ByCipherScheme()
					_ = agentCipherScheme(a)
					_ = agentHoldsRegistrationKey(a, someKey, int(core.ECC_CURVE25519))
				}
			}
		}()
	}

	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// TestStartWithKeyRejectsBadInput verifies StartWithKey refuses a missing or
// malformed argument before it starts anything: no agent comes back, and
// nothing is created under the working directory, not even the log directory
// a started agent leaves there.
func TestStartWithKeyRejectsBadInput(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())
	sized := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	curve, sm2 := int(core.ECC_CURVE25519), int(core.ECC_SM2)
	tests := []struct {
		name       string
		noDir      bool
		key        string
		cipherType int
	}{
		{"missing working dir", true, key, curve},
		{"missing key", false, "", curve},
		{"unsupported cipher (UMI)", false, key, int(core.ECC_UMI)},
		{"garbage cipher", false, key, 99},
		{"key is not base64", false, "@@ not base64 @@", curve},
		{"key too short, Curve25519", false, sized(31), curve},
		{"key too long, Curve25519", false, sized(33), curve},
		{"key too short, SM2", false, sized(31), sm2},
		{"key too long, SM2", false, sized(64), sm2},
		{"all-zero key", false, sized(32), curve},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := ""
			if !tt.noDir {
				dir = t.TempDir()
			}
			a, err := StartWithKey(dir, 3, tt.key, tt.cipherType)
			if err == nil || a != nil {
				if a != nil {
					a.Stop()
				}
				t.Fatalf("expected an error and no agent, got agent=%v err=%v", a, err)
			}
			if tt.noDir {
				return
			}
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(entries) != 0 {
				t.Errorf("a refused StartWithKey left %d entries in the working directory", len(entries))
			}
		})
	}
}

// TestStartWithKeyIgnoresConfigFile verifies the SDK agent runs on the key it
// was given, in memory mode: a config.toml on disk with a different key and
// identity is not read, and no config watcher is armed.
func TestStartWithKeyIgnoresConfigFile(t *testing.T) {
	for _, cipherType := range []int{int(core.ECC_CURVE25519), int(core.ECC_SM2)} {
		t.Run(fmt.Sprintf("cipherType %d", cipherType), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "etc"), 0700); err != nil {
				t.Fatal(err)
			}
			onDisk := fmt.Sprintf("PrivateKeyBase64 = %q\nDefaultCipherScheme = %d\nUserId = \"from-file\"\n",
				core.NewECDH(core.ECC_CURVE25519).PrivateKeyBase64(), common.CIPHER_SCHEME_CURVE)
			if err := os.WriteFile(filepath.Join(dir, "etc", "config.toml"), []byte(onDisk), 0600); err != nil {
				t.Fatal(err)
			}

			key := base64.StdEncoding.EncodeToString(core.NewECDH(core.EccTypeEnum(cipherType)).PrivateKey())
			resetConfigWatches()
			a, err := StartWithKey(dir, 0, key, cipherType)
			if err != nil {
				t.Fatalf("StartWithKey: %v", err)
			}
			defer a.Stop()

			if !AgentStartedWithKey(a, key, cipherType) {
				t.Fatal("agent does not count as started with the key it was started with")
			}
			if configWatchesArmed() {
				t.Fatal("StartWithKey armed a config watcher")
			}
			a.knockUserMutex.RLock()
			gotUser := a.knockUser.UserId
			a.knockUserMutex.RUnlock()
			if gotUser == "from-file" {
				t.Fatal("identity was read from etc/config.toml")
			}
		})
	}
}

// TestRequestRegistrationOtpSendsFromInitializedAgent runs the SDK flow end to
// end against a local UDP socket standing in for the server: start with a key,
// add the server in code, request the OTP. The request must reach the server,
// and the agent must keep its own knock identity afterwards.
func TestRequestRegistrationOtpSendsFromInitializedAgent(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer server.Close()

	resetConfigWatches()
	key := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())
	a, err := StartWithKey(t.TempDir(), 0, key, int(core.ECC_CURVE25519))
	if err != nil {
		t.Fatalf("StartWithKey: %v", err)
	}
	defer a.Stop()
	a.SetKnockUser("orig@user", "orig-org", nil)

	serverPub := core.NewECDH(core.ECC_CURVE25519).PublicKeyBase64()
	a.AddServer(&core.UdpPeer{
		Type:         int(core.NHP_SERVER),
		PubKeyBase64: serverPub,
		Ip:           "127.0.0.1",
		Port:         server.LocalAddr().(*net.UDPAddr).Port,
	})

	res := RequestRegistrationOtp(a, "new@user", "new-device", "new-org", "", "example", "demo", serverPub)
	if res.ErrCode != common.ErrSuccess.ErrorCode() {
		t.Fatalf("RequestRegistrationOtp: %+v", res)
	}
	if res.PublicKey == "" || res.PublicKey != a.PublicKeyBase64ByCipherScheme() {
		t.Fatalf("PublicKey = %q, want the agent's public key", res.PublicKey)
	}

	if err := server.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	if n, _, err := server.ReadFromUDP(buf); err != nil || n == 0 {
		t.Fatalf("server received no OTP request: n=%d err=%v", n, err)
	}

	a.knockUserMutex.RLock()
	defer a.knockUserMutex.RUnlock()
	if a.knockUser.UserId != "orig@user" || a.knockUser.OrganizationId != "orig-org" {
		t.Fatalf("registration changed the agent's identity: %+v", a.knockUser)
	}
}

// TestRegistrationKeepsIdentityAcrossRestart verifies registration does not
// reach memory mode's restart template either. SetKnockUser records an identity
// there, so a registration that went through it would leave a restart coming
// back as the registration email.
func TestRegistrationKeepsIdentityAcrossRestart(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer server.Close()

	resetConfigWatches()
	key := base64.StdEncoding.EncodeToString(core.NewECDH(core.ECC_CURVE25519).PrivateKey())
	a, err := StartWithKey(t.TempDir(), 0, key, int(core.ECC_CURVE25519))
	if err != nil {
		t.Fatalf("StartWithKey: %v", err)
	}
	a.SetKnockUser("orig@user", "orig-org", nil)

	// Send a real registration request under another identity, to a local
	// socket that never answers.
	serverPub := core.NewECDH(core.ECC_CURVE25519).PublicKeyBase64()
	a.AddServer(&core.UdpPeer{
		Type:         int(core.NHP_SERVER),
		PubKeyBase64: serverPub,
		Ip:           "127.0.0.1",
		Port:         server.LocalAddr().(*net.UDPAddr).Port,
	})
	if res := RequestRegistrationOtp(a, "new@user", "new-device", "new-org", "", "example", "demo", serverPub); res.ErrCode != common.ErrSuccess.ErrorCode() {
		a.Stop()
		t.Fatalf("RequestRegistrationOtp: %+v", res)
	}
	// Wait until the request has left the agent, so the restart below does not
	// stop it with a send still in flight.
	_ = server.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, _, readErr := server.ReadFromUDP(make([]byte, 4096)); readErr != nil || n == 0 {
		a.Stop()
		t.Fatalf("server received no OTP request: n=%d err=%v", n, readErr)
	}

	if err := a.RestartAgent(); err != nil {
		t.Fatalf("RestartAgent: %v", err)
	}
	defer a.Stop()
	a.knockUserMutex.RLock()
	defer a.knockUserMutex.RUnlock()
	if a.knockUser.UserId != "orig@user" || a.knockUser.OrganizationId != "orig-org" {
		t.Fatalf("restart came back with the registration identity: %+v", a.knockUser)
	}
}
