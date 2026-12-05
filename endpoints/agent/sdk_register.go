package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
)

// RegistrationResult is the OTP and device-registration outcome shared by the
// iOS and Android SDK wrappers. It deliberately carries no private key: the
// result is serialized to JSON and handed to the platform layer, where it may
// be logged or captured in a crash report, so a secret must never travel in it.
type RegistrationResult struct {
	ErrCode       string `json:"errCode"`
	ErrMsg        string `json:"errMsg,omitempty"`
	PublicKey     string `json:"publicKey,omitempty"`
	AuthServiceId string `json:"aspId,omitempty"`
	ExpiresAt     *int64 `json:"expiresAt,omitempty"`
}

// JSON encodes the result. A marshal failure becomes a fixed error object.
func (r RegistrationResult) JSON() string {
	bytes, err := json.Marshal(r)
	if err != nil {
		return `{"errCode":"1","errMsg":"failed to encode registration result"}`
	}
	return string(bytes)
}

func registrationErrorCode(err error) string {
	type coder interface{ ErrorCode() string }
	if coded, ok := err.(coder); ok {
		if code := coded.ErrorCode(); code != "" {
			return code
		}
	}
	return "1"
}

func cipherSchemeFor(cipherType int) int {
	if core.EccTypeEnum(cipherType) == core.ECC_SM2 {
		return common.CIPHER_SCHEME_GMSM
	}
	return common.CIPHER_SCHEME_CURVE
}

// validRegistrationCipherType accepts only the two schemes the SDK documents:
// 0 = Curve25519, 1 = SM2. cipherSchemeFor maps everything else (ECC_UMI,
// garbage) to Curve silently, so callers reject the rest up front rather than
// start an agent under a scheme the caller never asked for.
func validRegistrationCipherType(cipherType int) bool {
	return cipherType == int(core.ECC_CURVE25519) || cipherType == int(core.ECC_SM2)
}

// AgentHoldsRegistrationKey reports whether a's current device identity is the
// one that privateKeyBase64 + cipherType would produce. It compares derived
// PUBLIC keys, not the raw config string, so an agent started from a sealed key
// still matches the plaintext key the caller supplies, and the SDK init-with-key
// path (AgentStartedWithKey) can tell "already holds this key" from "holds a
// different key". Any uncertainty (nil agent/config, bad base64, unsupported
// key, scheme mismatch, or no device yet) returns false, which routes callers
// to the safe "close the agent first" path. The device is read only through
// the deviceMutex-guarded
// PublicKeyBase64ByCipherScheme (which returns "" when there is none), never
// directly here, so this stays race-free against a device swap.
func AgentHoldsRegistrationKey(a *UdpAgent, privateKeyBase64 string, cipherType int) bool {
	if a == nil || a.config == nil || privateKeyBase64 == "" {
		return false
	}
	if !validRegistrationCipherType(cipherType) {
		return false
	}
	if agentCipherScheme(a) != cipherSchemeFor(cipherType) {
		return false
	}
	priv, err := base64.StdEncoding.DecodeString(privateKeyBase64)
	if err != nil {
		return false
	}
	ecc := core.ECC_CURVE25519
	if core.EccTypeEnum(cipherType) == core.ECC_SM2 {
		ecc = core.ECC_SM2
	}
	e := core.ECDHFromKey(ecc, priv)
	if e == nil {
		return false
	}
	pub := e.PublicKeyBase64()
	return pub != "" && pub == a.PublicKeyBase64ByCipherScheme()
}

// AgentStartedWithKey reports whether a is what StartWithKey(privateKeyBase64,
// cipherType) would have produced: a memory-mode agent holding exactly that key
// and cipher scheme. It is the SDK init-with-key answer for an agent that
// already exists. Holding the key is not enough: a file-configured agent
// (ConfigSourceFile, the nhp_agent_init path) reads etc/config.toml and keeps a
// watcher on it, so a file on disk can still replace its key, scheme and
// identity, which is exactly what starting with a key promises cannot happen.
func AgentStartedWithKey(a *UdpAgent, privateKeyBase64 string, cipherType int) bool {
	// configSource is set before Start and not written afterwards.
	if a == nil || a.configSource != ConfigSourceMemory {
		return false
	}
	return AgentHoldsRegistrationKey(a, privateKeyBase64, cipherType)
}

// StartWithKey starts an agent in memory config mode with privateKey (base64)
// and cipherType (0 Curve25519, 1 SM2), for an SDK that keeps the key in the
// platform secure store. Nothing in workingDir/etc is read and no watcher is
// armed, so no config.toml can replace the key, scheme or identity later;
// workingDir is used only for logs. Servers and resources are added in code
// afterwards (AddServer, AddResource), as is the knock identity (SetKnockUser).
func StartWithKey(workingDir string, logLevel int, privateKey string, cipherType int) (*UdpAgent, error) {
	if workingDir == "" {
		return nil, fmt.Errorf("working directory is required")
	}
	if privateKey == "" {
		return nil, fmt.Errorf("privateKey is required")
	}
	if !validRegistrationCipherType(cipherType) {
		return nil, fmt.Errorf("cipherType must be 0 (Curve25519) or 1 (SM2)")
	}
	if _, err := base64.StdEncoding.DecodeString(privateKey); err != nil {
		return nil, fmt.Errorf("private key is not valid base64")
	}
	instance := &UdpAgent{}
	instance.UseInMemoryConfig(&Config{
		LogLevel:            logLevel,
		DefaultCipherScheme: cipherSchemeFor(cipherType),
		PrivateKeyBase64:    privateKey,
	})
	if err := instance.Start(workingDir, logLevel); err != nil {
		return nil, err
	}
	return instance, nil
}

func agentCipherScheme(a *UdpAgent) int {
	if a == nil || a.config == nil {
		return common.CIPHER_SCHEME_CURVE
	}
	// GetCipherScheme reads under keyMu; ReinitWithKey and, in file mode, the
	// config watcher (updateBaseConfig -> SetCipherScheme) write
	// DefaultCipherScheme under the same lock, so a bare field read would race.
	return a.config.GetCipherScheme()
}

func invalidRegistration(msg string) RegistrationResult {
	return RegistrationResult{
		ErrCode: common.ErrInvalidInput.ErrorCode(),
		ErrMsg:  msg,
	}
}

// registrationIdentity builds the identity an OTP or register message is sent
// under: email is the user id and is also merged into userData (a JSON object,
// or empty). It only builds a value. The agent's own knock identity is never
// written, so the knock loop keeps its identity while a registration is in
// flight and overlapping registration calls cannot interfere with each other.
func registrationIdentity(email string, deviceId string, orgId string, userData string) (requestIdentity, error) {
	data := map[string]any{}
	if userData != "" {
		if err := json.Unmarshal([]byte(userData), &data); err != nil {
			return requestIdentity{}, fmt.Errorf("userData is not valid JSON")
		}
		if data == nil {
			// userData was the JSON literal null.
			data = map[string]any{}
		}
	}
	if email != "" {
		data["email"] = email
	}
	return requestIdentity{
		userId:   email,
		deviceId: deviceId,
		orgId:    orgId,
		userData: data,
	}, nil
}

// registrationTarget resolves the server a registration request goes to.
// cluster is a cluster name, as in AddResource: the [[Servers]] Name from
// server.toml, or, for a server added with AddServer, its public key (AddServer
// names a cluster after its key).
func registrationTarget(a *UdpAgent, aspId string, resId string, cluster string) (*KnockTarget, error) {
	resource := &KnockResource{
		AuthServiceId: aspId,
		ResourceId:    resId,
		Cluster:       cluster,
	}
	sc, err := a.FindServerClusterFromResource(resource)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, common.ErrKnockServerNotFound
	}
	return &KnockTarget{
		KnockResource: *resource,
		ServerPeer:    sc.RepresentativePeer(),
		ServerCluster: sc,
	}, nil
}

// prepareRegistration checks the inputs, builds the registration identity, and
// resolves the target server. Registration always runs on the caller's
// initialized agent (StartWithKey, then AddServer): it never starts a second
// agent, never re-keys the one it is given, and never changes its knock
// identity.
func prepareRegistration(a *UdpAgent, email string, deviceId string, orgId string, userData string, aspId string, resId string, cluster string) (RegistrationResult, requestIdentity, *KnockTarget) {
	if email == "" || aspId == "" || resId == "" || cluster == "" {
		return invalidRegistration("email, aspId, resId, and cluster are required"), requestIdentity{}, nil
	}
	if a == nil || !a.IsRunning() {
		return invalidRegistration("initialize the agent with its key and add its server before registering"), requestIdentity{}, nil
	}
	id, err := registrationIdentity(email, deviceId, orgId, userData)
	if err != nil {
		return invalidRegistration(err.Error()), requestIdentity{}, nil
	}
	result := RegistrationResult{
		PublicKey: a.PublicKeyBase64ByCipherScheme(),
	}
	target, err := registrationTarget(a, aspId, resId, cluster)
	if err != nil {
		result.ErrCode = registrationErrorCode(err)
		result.ErrMsg = err.Error()
		return result, requestIdentity{}, nil
	}
	return result, id, target
}

// RequestRegistrationOtp sends NHP-OTP for the running agent's key; the server
// emails the code to email. The registration identity travels only in this
// request: the agent's knock identity is not read or written, so the call is
// safe alongside the knock loop and alongside other registration calls.
func RequestRegistrationOtp(a *UdpAgent, email string, deviceId string, orgId string, userData string, aspId string, resId string, cluster string) RegistrationResult {
	result, id, target := prepareRegistration(a, email, deviceId, orgId, userData, aspId, resId, cluster)
	if target == nil {
		return result
	}
	if err := a.requestOtpAs(id, target); err != nil {
		result.ErrCode = registrationErrorCode(err)
		result.ErrMsg = err.Error()
		return result
	}
	result.ErrCode = common.ErrSuccess.ErrorCode()
	return result
}

// RegisterDevice submits the one-time password from RequestRegistrationOtp to
// register the running agent's public key. Like RequestRegistrationOtp, it
// leaves the agent's knock identity untouched. It blocks until the server
// replies, the transaction times out, or the agent stops; a server address
// that cannot be dialed fails at once. See awaitResponseWithin for the bound.
func RegisterDevice(a *UdpAgent, email string, deviceId string, orgId string, userData string, aspId string, resId string, cluster string, otp string) RegistrationResult {
	if otp == "" {
		return invalidRegistration("otp is required")
	}
	result, id, target := prepareRegistration(a, email, deviceId, orgId, userData, aspId, resId, cluster)
	if target == nil {
		return result
	}
	ack, err := a.registerPublicKeyAs(id, otp, target)
	if ack != nil {
		result.ErrCode = ack.ErrCode
		result.ErrMsg = ack.ErrMsg
		result.AuthServiceId = ack.AuthServiceId
		result.ExpiresAt = ack.ExpiresAt
	}
	if err != nil && result.ErrCode == "" {
		result.ErrCode = registrationErrorCode(err)
		result.ErrMsg = err.Error()
	}
	if result.ErrCode == "" {
		result.ErrCode = common.ErrSuccess.ErrorCode()
	}
	return result
}
