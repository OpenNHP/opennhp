package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/common/loadbalance"
	"github.com/OpenNHP/opennhp/nhp/core"
	wasmEngine "github.com/OpenNHP/opennhp/nhp/core/wasm/engine"
	ztdolib "github.com/OpenNHP/opennhp/nhp/core/ztdo"
	"github.com/OpenNHP/opennhp/nhp/keystore"
	"github.com/OpenNHP/opennhp/nhp/log"
	utils "github.com/OpenNHP/opennhp/nhp/utils"
	"github.com/OpenNHP/opennhp/nhp/version"
)

var (
	ExeDirPath                 string
	SmartDataPolicyRefreshTime = 15 * int64(time.Second)
)

type KnockUser struct {
	UserId         string
	OrganizationId string
	UserData       map[string]any
}

// KnockResource binds an (AuthServiceId, ResourceId) pair to the
// nhp-server cluster responsible for it. Exactly one of the two server
// reference fields below must be set; configuring both at load time is
// rejected. Picking one over the other:
//
//   - Cluster (preferred for resource.toml): a stable, operator-friendly
//     label that survives key rotation. The agent looks the cluster up
//     in server.toml's Name index, so rotating the cluster's pubkey
//     touches only server.toml.
//
//   - ServerPubKey (preferred for programmatic / SDK callers): the raw
//     base64 pubkey of the target cluster, used when the caller doesn't
//     have a name to reference (e.g. C export building a KnockResource
//     on the fly).
//
// The legacy ServerHostname/ServerIp/ServerPort fields were removed:
// they were ignored whenever ServerPubKey was set, which let
// resource.toml display addresses that the agent never dialed.
type KnockResource struct {
	AuthServiceId string `json:"aspId"`
	ResourceId    string `json:"resId"`

	// Cluster is the human-readable Name of an entry in server.toml.
	// Preferred form for resource.toml.
	Cluster string `json:"cluster,omitempty" toml:"Cluster"`

	// ServerPubKey is the base64-encoded pubkey of the target cluster.
	// Kept for programmatic callers (SDK) that build a KnockResource
	// without a config-file context. Mutually exclusive with Cluster
	// at load time.
	ServerPubKey string `json:"serverPubKey,omitempty" toml:"ServerPubKey"`
}

func (res *KnockResource) Id() string {
	return res.AuthServiceId + "/" + res.ResourceId
}

// ServerPubKeyBase64 returns the resource's configured pubkey, or "".
func (res *KnockResource) ServerPubKeyBase64() string {
	return res.ServerPubKey
}

type KnockTarget struct {
	sync.Mutex
	KnockResource

	// ServerPeer is the cluster's representative peer (used for
	// pubkey/identity lookups). Address-bearing operations should go
	// through ServerCluster + chosenInstance instead, so they honor
	// the cluster's load-balance policy.
	ServerPeer *core.UdpPeer

	// ServerCluster is the logical cluster this target is bound to.
	// Set by updateResources alongside ServerPeer; nil only on
	// targets created by code paths that pre-date the cluster
	// abstraction (legacy SDK calls).
	ServerCluster *ServerCluster

	// chosenInstance pins the per-target instance when the
	// cluster's Sticky flag is true. The first send routes through
	// the picker; subsequent sends (RKN after COK, retries) reuse
	// this pin so the cookie verification stays on the same nhp-
	// server. Cleared on knock-cycle teardown or when the
	// containing cluster reload no longer lists the instance.
	chosenInstance *ServerInstance

	// pendingCookie carries the 32-byte cookie just received from
	// the server's NHP-COK so the follow-up NHP-RKN can fold it into
	// its HMAC computation. The legacy path stored cookies on the
	// ConnectionData of whichever UDP conn the COK arrived through;
	// that breaks with Sticky=false multi-instance clusters, where
	// the agent picks a different instance (=> different conn =>
	// different ConnData) for the RKN and the cookie store on the
	// new conn is empty. Hanging the cookie off KnockTarget makes
	// the value travel with the knock attempt regardless of
	// instance.
	//
	// Nil until the server actually challenges with a cookie;
	// cleared after the RKN is built so a stale cookie never leaks
	// into a future fresh-KNK transaction.
	pendingCookie *[core.CookieSize]byte

	LastKnockSuccessTime time.Time
}

func (kt *KnockTarget) SetResource(res *KnockResource) {
	kt.Lock()
	defer kt.Unlock()

	kt.KnockResource = *res
}

func (kt *KnockTarget) SetServerPeer(peer *core.UdpPeer) {
	kt.Lock()
	defer kt.Unlock()

	kt.ServerPeer = peer
}

func (kt *KnockTarget) GetServerPeer() *core.UdpPeer {
	kt.Lock()
	defer kt.Unlock()

	return kt.ServerPeer
}

// GetServerPeerForScheme returns the cluster's representative peer (via
// ServerCluster.PeerForCipherScheme), or the legacy ServerPeer when no
// cluster is bound. The cipherScheme argument is currently advisory: the
// cluster exposes a single peer whose PubKeyBase64 already matches its
// DefaultCipherScheme, so there is no per-scheme selection yet. The
// parameter is kept so a future per-scheme peer table can be threaded
// through without touching call sites.
func (kt *KnockTarget) GetServerPeerForScheme(cipherScheme int) *core.UdpPeer {
	kt.Lock()
	defer kt.Unlock()

	if kt.ServerCluster != nil {
		return kt.ServerCluster.PeerForCipherScheme(cipherScheme)
	}
	return kt.ServerPeer
}

// SetServerCluster binds this target to a cluster. Idempotent; calling
// it again with a different cluster (e.g. on resource-config reload
// after the operator rehomed a resource to a new server identity)
// resets the sticky pin so the next send re-picks from the new
// cluster's instances.
func (kt *KnockTarget) SetServerCluster(sc *ServerCluster) {
	kt.Lock()
	defer kt.Unlock()
	if kt.ServerCluster != sc {
		kt.chosenInstance = nil
		// Drop any stashed COK cookie too: it was minted against the old
		// cluster's HMAC key + peer pubkey. If a KNK->COK->RKN cycle
		// straddles a server.toml reload, carrying it into the next RKN
		// would either pass within the cluster (CookieSigningKeyBase64
		// configured) or — after a cluster pubkey rotation — silently
		// fail the handshake instead of falling back to a fresh KNK.
		// Clearing it forces that clean KNK re-acquisition.
		kt.pendingCookie = nil
	}
	kt.ServerCluster = sc
}

// GetServerCluster returns the cluster this target is bound to.
func (kt *KnockTarget) GetServerCluster() *ServerCluster {
	kt.Lock()
	defer kt.Unlock()

	return kt.ServerCluster
}

// PickInstance returns the instance this target should send to next.
// Honors the cluster's Sticky flag: when sticky, the first call
// captures a pin and subsequent calls return the same instance; when
// non-sticky, every call re-runs the picker.
//
// Returns nil if the target has no cluster or the cluster is empty —
// callers must surface that as "no nhp-server available" rather than
// crashing on a nil SendAddr.
func (kt *KnockTarget) PickInstance() *ServerInstance {
	kt.Lock()
	defer kt.Unlock()
	sc := kt.ServerCluster
	if sc == nil {
		return nil
	}
	if sc.Sticky && kt.chosenInstance != nil {
		// Verify the pin is still in the cluster after any reload.
		// FindInstanceByAddr is O(N) but N is tiny (the typical
		// deployment is 1–3 instances per cluster). Adopt the
		// freshly-returned instance: a reload replaces every
		// *ServerInstance object even when its address is unchanged,
		// and the old object's *UdpPeer was already RemovePeer'd from
		// the device — sending through it would route via stale state.
		if fresh := sc.FindInstanceByAddr(kt.chosenInstance.hostPort); fresh != nil {
			kt.chosenInstance = fresh
			return fresh
		}
		kt.chosenInstance = nil
	}
	inst := sc.Pick()
	if inst != nil && sc.Sticky {
		kt.chosenInstance = inst
	}
	return inst
}

// ResetInstancePin drops any sticky instance choice so the next
// PickInstance call re-runs the load-balance picker. Called when the
// previous instance choice has failed (timeout, transport error) and
// we want the retry to spread to a sibling instance.
func (kt *KnockTarget) ResetInstancePin() {
	kt.Lock()
	defer kt.Unlock()
	kt.chosenInstance = nil
}

// StashCookie records the cookie the server sent in an NHP-COK so the
// follow-up NHP-RKN can fold it into its HMAC. The bytes are copied
// into a fresh array so the caller can reuse its decode buffer.
func (kt *KnockTarget) StashCookie(cookieBytes []byte) {
	kt.Lock()
	defer kt.Unlock()
	if len(cookieBytes) != core.CookieSize {
		// Defensive: an undersized cookie can never produce a
		// matching HMAC on the server side, so drop it loudly
		// rather than silently zero-padding into a bogus value.
		kt.pendingCookie = nil
		return
	}
	var c [core.CookieSize]byte
	copy(c[:], cookieBytes)
	kt.pendingCookie = &c
}

// ConsumePendingCookie returns the stashed cookie (if any) and clears
// the slot. Caller-must-consume semantics keep stale cookies from
// leaking into a later transaction that never asked for them.
func (kt *KnockTarget) ConsumePendingCookie() *[core.CookieSize]byte {
	kt.Lock()
	defer kt.Unlock()
	c := kt.pendingCookie
	kt.pendingCookie = nil
	return c
}

type UdpAgent struct {
	stats struct {
		totalRecvBytes uint64
		totalSendBytes uint64
	}

	config *Config
	log    *log.Logger

	// allowMissingConfig, when true, lets Start proceed even if
	// etc/config.toml is absent — it uses an empty config and mints a
	// throwaway key that the caller replaces via ReinitWithKey. This is
	// scoped to the interactive `register` flow (which bootstraps an agent
	// before any config exists). It stays false for `run`/`dhp`, so those
	// commands still fail loudly on a genuinely missing config rather than
	// silently starting with a random key and empty identity.
	allowMissingConfig bool

	// configSource selects where configuration comes from. The zero value,
	// ConfigSourceFile, preserves the historic behavior (read and watch
	// etc/*.toml). ConfigSourceMemory disables file loading and every config
	// watcher; set it with SetConfigSource / UseInMemoryConfig before Start.
	configSource ConfigSource
	// memConfig holds the base configuration for ConfigSourceMemory. It is the
	// authoritative template a restart (Stop->Start, which clears a.config)
	// rebuilds from, so it is kept current with the live programmatic state:
	// ReinitWithKey writes the rotated key material into it and SetKnockUser
	// writes the identity, both under memConfigMutex. Without that, a restart
	// would revert to the originally supplied values (or an empty config when
	// nil) and the agent would come back with a random key and empty identity.
	// A nil memConfig at the first Start means the caller installs the key and
	// identity afterward (the SDK registration path); the setters allocate it
	// on first write so those later installs still survive a restart.
	memConfig      *Config
	memConfigMutex sync.Mutex
	// memConfigSupplied is true when UseInMemoryConfig got a non-nil config.
	// memConfig alone cannot tell, since SetKnockUser/ReinitWithKey allocate it.
	memConfigSupplied bool
	// startedOnce is set after the first successful Start, so a restart can be
	// told apart from it (see checkMissingPrivateKey).
	startedOnce bool

	remoteConnectionMutex sync.Mutex
	remoteConnectionMap   map[string]*UdpConn // indexed by remote UDP address

	knockTargetMapMutex sync.Mutex
	knockTargetMap      map[string]*KnockTarget // indexed by aspId + resId

	// serverClusterMap holds one ServerCluster per logical nhp-server
	// identity (one pubkey). Each cluster wraps 1..N physical instances
	// behind a load-balance Picker. Indexed by PublicKeyBase64.
	//
	// The map is the agent's authoritative server registry. The core
	// device's peer map carries only the representative peer per
	// cluster (it keys on pubkey, so it can hold at most one per
	// cluster anyway); per-instance addresses live here and are used
	// at send time.
	serverPeerMutex     sync.Mutex
	serverClusterMap    map[string]*ServerCluster // indexed by PublicKeyBase64
	serverClusterByName map[string]*ServerCluster // indexed by ClusterConfig.Name; shares the same *ServerCluster values

	// deviceMutex guards device and recvMsgCh across ReinitWithKey, which
	// hot-swaps the device (and its DecryptedMsgQueue) after registration
	// generates a fresh key pair. Writers take Lock; the receive routine
	// takes RLock once to capture its channel at spawn time.
	deviceMutex sync.RWMutex
	device      *core.Device
	wg          sync.WaitGroup
	running     atomic.Bool

	signals struct {
		stop                  chan struct{}
		knockTargetStop       chan struct{}
		knockTargetMapUpdated chan struct{}
	}
	// knockTargetStopOnce guards close(knockTargetStop). Both
	// StopKnockLoop() (an exported SDK entry point) and Stop() close
	// this channel; the documented RestartAgent flow calls the former
	// before the latter, so an unguarded close double-closes and panics.
	knockTargetStopOnce sync.Once

	recvMsgCh <-chan *core.PacketParserData
	sendMsgCh chan *core.MsgData

	// one agent should serve only one specific user at a time
	knockUserMutex sync.RWMutex
	knockUser      *KnockUser
	deviceId       string
	checkResults   map[string]any

	// dhp
	//
	// dataAccess holds the per-data-object caches (policy refresh times,
	// decrypted paths, policy ids, policy engines) behind its own lock;
	// nothing outside its accessors may touch them. See dataaccess.go for
	// why these cannot be bare maps on the agent.
	dataAccess dataAccessCache
	// dataAccessRefreshMutex serializes the refresh itself, so two
	// overlapping console requests for the same data object do not both
	// fetch and decrypt it. It protects no shared map.
	dataAccessRefreshMutex sync.Mutex

	safeTee            atomic.Bool
	trustedByNHPServer atomic.Bool
	trustedByNHPDB     atomic.Bool

	// DHP web console state, set once by PrepareDHPWebConsole before the
	// console starts serving and read-only afterwards.
	consoleConf     *ConsoleConfig
	consoleNotices  []consoleNotice
	consoleListener net.Listener
	consoleServer   *http.Server
	// consoleFailed receives the error if the console server stops on its
	// own after ServeDHPWebConsole (anything but a shutdown).
	consoleFailed chan error

	// consoleLifecycleMu serializes console-triggered restarts and key
	// rotations with each other and with StopDHP (write lock);
	// consoleStopping (guarded by it) refuses new ones once shutdown has
	// begun. Console handlers that read the loaded agent config take the
	// read lock, so a restart cannot clear a.config under them.
	consoleLifecycleMu sync.RWMutex
	consoleStopping    bool

	// serverConfigWriteMu serializes POST /config/server so two overlapping
	// in-place writes of server.toml cannot interleave (A truncate, B
	// truncate, A write, B write would leave B's content followed by A's
	// tail, which can still parse and be hot-reloaded). It is separate from
	// consoleLifecycleMu so a config write never waits on a long restart.
	serverConfigWriteMu sync.Mutex
	// taRegisterMu makes the TA dedup lookup and the index write in
	// POST /ta/register one step, so two concurrent uploads of the same
	// binary cannot both miss the index and each store their own copy.
	taRegisterMu sync.Mutex
}

type UdpConn struct {
	ConnData *core.ConnectionData
	netConn  *net.UDPConn
}

func (c *UdpConn) Close() {
	c.netConn.Close()
	c.ConnData.Close()
}

/*
dirPath: the path of app or shared library entry point
logLevel: 0: silent, 1: error, 2: info, 3: debug, 4: verbose
*/
func (a *UdpAgent) Start(dirPath string, logLevel int) (err error) {
	// If Start fails it returns before the agent is marked running, so a
	// later Stop() is a no-op (see Stop). Release the config watchers that
	// loadBaseConfig/loadDHPConfig may already have installed, or they keep
	// firing and are orphaned when the next Start replaces the handles.
	// StopConfigWatch closes every handle; closing an already closed
	// watcher is a no-op.
	//
	// Everything else a failed Start may leave allocated: only the logger.
	// Every error return comes before core.NewDevice (which allocates
	// nothing when it returns nil), and nothing after device.Start() can
	// fail, so no device or packet goroutines are left behind. The logger is
	// the process-wide global one and is deliberately kept open: the process
	// keeps running and logging (e.g. the console after a failed restart),
	// and the next Start's SetGlobalLogger closes it.
	defer func() {
		if err != nil {
			a.StopConfigWatch()
		}
	}()

	common.ExeDirPath = dirPath
	ExeDirPath = dirPath
	// init logger
	a.log = log.NewLogger("NHP-Agent", logLevel, filepath.Join(ExeDirPath, "logs"), "agent")
	log.SetGlobalLogger(a.log)
	// A failed Start leaves the agent stopped, and Stop is then a no-op, so
	// release what this Start opened: its config watchers and its log. The
	// global logger still points at the closed log, so global log calls are
	// dropped until the next Start, the same as after Stop.
	defer func() {
		if err != nil {
			a.stopOwnConfigWatch()
			a.log.Close()
		}
	}()

	log.Info("=========================================================")
	log.Info("=== NHP-Agent %s started                           ===", version.Version)
	log.Info("=== REVISION %s ===", version.CommitId)
	log.Info("=== RELEASE %s                       ===", version.BuildTime)
	log.Info("=========================================================")
	err = a.loadBaseConfig()
	if err != nil {
		return err
	}
	err = a.loadDHPConfig()
	if err != nil {
		return err
	}

	var prk []byte
	if a.config.PrivateKeyBase64 == "" {
		// Fail loudly unless the caller installs the real key after Start.
		if err = a.checkMissingPrivateKey(); err != nil {
			return err
		}
		log.Warning("no private key configured; starting with a throwaway key until ReinitWithKey installs the real one")
		prk = core.NewECDH(core.ECC_CURVE25519).PrivateKey()
	} else {
		var sealed bool
		prk, sealed, err = keystore.ResolvePrivateKeyAuto(a.config.PrivateKeyBase64)
		if err != nil {
			log.Error("private key parse error %v\n", err)
			return fmt.Errorf("private key parse error %v", err)
		}
		if sealed {
			log.Info("agent private key is sealed; unsealed at startup with the configured passphrase")
			if path, mode, permissive := keystore.PassphraseFilePermissive(); permissive {
				log.Warning("passphrase file %s is mode %o — restrict it to 0600", path, mode)
			}
		}
	}

	// Cache the resolved key so GetAgentEcdh (the /publicKey handler) reports
	// the real device key without re-decoding — important when the config
	// holds a sealed blob that a plain base64 decode would reject.
	a.config.SetResolvedPrivateKey(prk)

	a.device = core.NewDevice(core.NHP_AGENT, prk, nil)
	if a.device == nil {
		log.Critical("failed to create device %v\n", err)
		return fmt.Errorf("failed to create device %v", err)
	}

	// start device routines
	a.device.Start()

	// serverClusterMap must be non-nil before loadPeers runs (so
	// updateServerPeers' map-swap has a base value) and before
	// callers like AddServer / GetFirstServerPeer touch it on
	// agents that haven't loaded a server.toml yet.
	//
	// Memory mode has no server.toml for loadPeers to reload from, so a
	// restart (Stop->Start) must keep the peers added programmatically via
	// AddServer rather than wiping them. Start always builds a fresh device
	// above, so re-register each surviving cluster's representative peer with
	// it (the same re-add ReinitWithKey does). A nil map is the first Start.
	// Re-adding only the representative peer is enough because AddServer
	// builds single-instance clusters; multi-instance clusters come only from
	// server.toml, which memory mode never loads.
	if a.configSource == ConfigSourceMemory && a.serverClusterMap != nil {
		a.serverPeerMutex.Lock()
		for _, sc := range a.serverClusterMap {
			if peer := sc.RepresentativePeer(); peer != nil {
				a.device.AddPeer(peer)
			}
		}
		a.serverPeerMutex.Unlock()
	} else {
		a.serverClusterMap = make(map[string]*ServerCluster)
		a.serverClusterByName = make(map[string]*ServerCluster)
	}

	// load peers
	_ = a.loadPeers()

	a.remoteConnectionMap = make(map[string]*UdpConn)

	a.signals.stop = make(chan struct{})
	a.signals.knockTargetStop = make(chan struct{})
	// Re-arm the once alongside the channel it guards. RestartAgent reuses
	// the same *UdpAgent (Stop() -> Start()), and a sync.Once is spent
	// after its first Do. Without this reset, every post-restart
	// stopKnockLoop() (from both StopKnockLoop() and Stop()) would no-op,
	// leaving the new knockTargetStop never closed — so knockResourceRoutine
	// (which only selects on knockTargetStop / knockTargetMapUpdated, never
	// signals.stop) never stops and Stop()'s wg.Wait() deadlocks. Assigning
	// a fresh zero Once is the idiomatic re-arm (go vet does not flag it —
	// it isn't a copy of an in-use lock).
	a.knockTargetStopOnce = sync.Once{}
	a.signals.knockTargetMapUpdated = make(chan struct{}, 1)

	// load knock resources
	_ = a.loadResources()

	a.recvMsgCh = a.device.DecryptedMsgQueue
	a.sendMsgCh = make(chan *core.MsgData, core.SendQueueSize)

	// initialize dhp related stuff
	a.dataAccess.reset()
	a.trustedByNHPServer.Store(false)
	a.trustedByNHPDB.Store(false)

	// start agent routines
	a.wg.Add(2)
	go a.sendMessageRoutine()
	go a.recvMessageRoutine()

	a.running.Store(true)
	a.safeTee.Store(false)

	time.Sleep(1000 * time.Millisecond)

	a.startedOnce = true
	return nil
}

// checkMissingPrivateKey reports whether Start may run on a throwaway key that
// ReinitWithKey replaces later. File mode allows it only for the register
// bootstrap (allowMissingConfig). Memory mode allows it only on the first Start
// with no supplied config; an empty key in a supplied config, or a restart
// before ReinitWithKey, is a caller bug that would otherwise knock silently
// with a random key.
func (a *UdpAgent) checkMissingPrivateKey() error {
	if a.configSource != ConfigSourceMemory {
		if a.allowMissingConfig {
			return nil
		}
		log.Error("no private key configured in etc/config.toml")
		return fmt.Errorf("no private key configured; check etc/config.toml")
	}
	if a.memConfigSupplied {
		log.Error("no private key in the config passed to UseInMemoryConfig")
		return fmt.Errorf("no private key configured; UseInMemoryConfig was given a config with an empty PrivateKeyBase64")
	}
	if a.startedOnce {
		log.Error("no private key installed before restart; call ReinitWithKey, then restart")
		return fmt.Errorf("no private key configured; call ReinitWithKey, then restart")
	}
	return nil
}

func (a *UdpAgent) RestartAgent() error {
	a.Stop()
	a.config = nil // re-load config
	err := a.Start(common.ExeDirPath, 4)
	if err != nil {
		return err
	}

	a.StartDHPKnockLoop()
	return nil
}

func (a *UdpAgent) StartKnockLoop() int {
	a.knockTargetMapMutex.Lock()
	size := len(a.knockTargetMap)
	a.knockTargetMapMutex.Unlock()
	// start knock preset resources
	a.wg.Add(1)
	go a.knockResourceRoutine()

	return size
}

func (a *UdpAgent) StartDHPKnockLoop() {
	a.wg.Add(1)
	go a.dhpKnockResourceRoutine()
}

// stopKnockLoop closes knockTargetStop exactly once, so callers may
// invoke it from StopKnockLoop() and Stop() in any order (e.g. the
// RestartAgent flow stops the knock loop before tearing the agent down)
// without risking a double-close panic.
func (a *UdpAgent) stopKnockLoop() {
	a.knockTargetStopOnce.Do(func() {
		close(a.signals.knockTargetStop)
	})
}

func (a *UdpAgent) StopKnockLoop() {
	a.stopKnockLoop()
}

func (a *UdpAgent) SetKnockUser(usrId string, orgId string, userData map[string]any) {
	a.knockUserMutex.Lock()
	if a.knockUser == nil { // called before Start
		a.knockUser = &KnockUser{}
	}
	a.knockUser.UserId = usrId
	a.knockUser.OrganizationId = orgId
	a.knockUser.UserData = userData
	a.knockUserMutex.Unlock()

	// In memory mode, mirror the identity into the restart template so a
	// Stop/Start does not revert knockUser to the originally supplied (or
	// empty) value. No-op in file mode, where loadBaseConfig re-reads it.
	if a.configSource == ConfigSourceMemory {
		a.updateMemConfig(func(c *Config) {
			c.UserId = usrId
			c.OrganizationId = orgId
			c.UserData = maps.Clone(userData)
		})
	}
}

// updateMemConfig applies mutate to the in-memory restart template under
// memConfigMutex, allocating it on first write. It is how the live programmatic
// setters (ReinitWithKey, SetKnockUser) keep the template current in memory
// mode so a restart rebuilds the state the agent last held. Memory mode only.
func (a *UdpAgent) updateMemConfig(mutate func(*Config)) {
	a.memConfigMutex.Lock()
	if a.memConfig == nil {
		a.memConfig = &Config{}
	}
	mutate(a.memConfig)
	a.memConfigMutex.Unlock()
}

// SetAllowMissingConfig opts the agent into tolerating a missing
// etc/config.toml at Start (empty config + throwaway key). Call it before
// Start. Intended only for the interactive `register` bootstrap flow.
func (a *UdpAgent) SetAllowMissingConfig(allow bool) {
	a.allowMissingConfig = allow
}

// SetConfigSource selects where the agent reads configuration. Call it before
// Start. ConfigSourceMemory disables etc/*.toml loading and every config
// watcher, so nothing on disk can change the agent's identity, key, cipher
// scheme, peers, or resources after it starts. Use this when the caller
// installs the key and identity programmatically after Start (the SDK
// registration path); a restart fails until ReinitWithKey has installed the
// key. To also supply the base config up front, use UseInMemoryConfig. This is
// independent of SetAllowMissingConfig, which only softens a missing-file read
// in the file-based `register` bootstrap. A memory-mode agent never closes the
// package-global config watchers, so stopping it leaves a file-mode agent's
// live reload alone. Agents in one process still share the global logger:
// each Start replaces it and closes the previous agent's log. Memory mode
// covers agent config only: the DHP web console still reads its TLS
// certificate from etc/certs and stores trusted applications under etc/ta.
func (a *UdpAgent) SetConfigSource(src ConfigSource) {
	a.configSource = src
}

// UseInMemoryConfig switches the agent to ConfigSourceMemory and supplies the
// base configuration programmatically, so Start reads no etc/*.toml and arms no
// watcher. Call it before Start. The config is copied into a fresh Config
// (Config carries a lock and must not be copied by value), including UserData
// and DHPConfig, so later changes to cfg do not reach the agent. UserData is
// copied shallowly, so values nested inside it are still shared. A non-nil cfg
// must set PrivateKeyBase64 or Start fails. A nil cfg selects memory mode with
// an empty base config, for the install-after-Start path.
func (a *UdpAgent) UseInMemoryConfig(cfg *Config) {
	a.configSource = ConfigSourceMemory
	a.memConfigMutex.Lock()
	if cfg == nil {
		a.memConfig = nil
	} else {
		a.memConfig = cloneConfigData(cfg)
	}
	a.memConfigSupplied = cfg != nil
	a.memConfigMutex.Unlock()
}

func (a *UdpAgent) SetDeviceId(devId string) {
	// deviceId is read by the knock/OTP/register message builders under
	// knockUserMutex (knock.go, request.go); take the same lock on the write so
	// an SDK call that sets the device id never races the knock loop.
	a.knockUserMutex.Lock()
	a.deviceId = devId
	a.knockUserMutex.Unlock()
}

func (a *UdpAgent) SetCheckResults(results map[string]any) {
	a.checkResults = results
}

// export Stop
//
// Stop is a no-op unless the agent is running. running only becomes true
// at the very end of a successful Start, after every channel Stop closes
// has been created, so this makes Stop safe after a failed Start (e.g. a
// RestartAgent whose Start rejected the config) and against concurrent or
// repeated calls — any of which would otherwise close the same channels
// twice and panic.
func (a *UdpAgent) Stop() {
	if !a.running.CompareAndSwap(true, false) {
		return
	}
	a.stopKnockLoop()
	close(a.signals.stop)
	a.device.Stop()
	a.stopOwnConfigWatch()
	a.wg.Wait()
	close(a.sendMsgCh)
	// Deliberately NOT closing knockTargetMapUpdated. Its only consumer
	// (knockResourceRoutine) reads it in a select alongside
	// knockTargetStop and relies on the latter for shutdown, so the
	// close served no purpose — but a config file-watcher's debounced
	// callback (utils.WatchFile fires via time.AfterFunc, which
	// StopConfigWatch's WaitGroup does NOT track) can still run
	// ~100ms after StopConfigWatch returns and would panic on a send to
	// a closed channel. Leaving it open lets such a late send land
	// harmlessly in the buffer (or be dropped by the non-blocking send
	// in updateResources / refreshKnockTargetClusters).

	log.Info("=========================")
	log.Info("=== NHP-Agent stopped ===")
	log.Info("=========================")
	a.log.Close()
}

func (a *UdpAgent) IsRunning() bool {
	return a.running.Load()
}

// PublicKeyBase64 returns the agent's curve25519 public key in base64 encoding.
func (a *UdpAgent) PublicKeyBase64() string {
	return a.device.PublicKeyBase64()
}

// PublicKeyBase64ByCipherScheme returns the public key matching the active
// cipher scheme: SM2 for CIPHER_SCHEME_GMSM, curve25519 for CIPHER_SCHEME_CURVE.
//
// Both reads are synchronized: the scheme via keyMu (GetCipherScheme), against
// the config watcher's SetCipherScheme; the device via deviceMutex, against
// ReinitWithKey's device swap. GetCipherScheme releases keyMu before deviceMutex
// is taken, so the two are never held together, and no caller holds
// knockUserMutex across this call, so there is no lock-ordering cycle.
func (a *UdpAgent) PublicKeyBase64ByCipherScheme() string {
	scheme := a.config.GetCipherScheme()
	a.deviceMutex.RLock()
	defer a.deviceMutex.RUnlock()
	if a.device == nil {
		return ""
	}
	if scheme == common.CIPHER_SCHEME_GMSM {
		return a.device.PublicKeyExBase64()
	}
	return a.device.PublicKeyBase64()
}

// PrivateKeyBase64 returns the agent's private key in base64 encoding.
func (a *UdpAgent) PrivateKeyBase64() string {
	return a.config.GetPrivateKeyBase64()
}

// ReinitWithKey stops the current device, creates a new one from the given
// private key bytes, and re-adds all known server peers. Call this after
// Start() when a fresh key pair has been generated for registration.
//
// On a stopped agent (for example after a failed restart) there is no device
// to swap, and stopping the old one again would panic. In memory mode the key
// is recorded in the restart template instead, so the next Start comes up on
// it; file mode has no template and returns an error.
func (a *UdpAgent) ReinitWithKey(privKeyBytes []byte, cipherScheme int) error {
	// NewDevice also validates the key; it starts nothing until Start, so the
	// stopped path can simply drop it.
	newDev := core.NewDevice(core.NHP_AGENT, privKeyBytes, nil)
	if newDev == nil {
		return fmt.Errorf("failed to create device from new key")
	}
	keyB64 := base64.StdEncoding.EncodeToString(privKeyBytes)
	if !a.running.Load() {
		if a.configSource != ConfigSourceMemory {
			return fmt.Errorf("agent is not running")
		}
		a.updateMemConfig(func(c *Config) {
			c.PrivateKeyBase64 = keyB64
			c.DefaultCipherScheme = cipherScheme
		})
		return nil
	}
	newDev.Start()

	// Swap in the new device and repoint the receive channel atomically.
	// Without repointing recvMsgCh, the old routine keeps reading the old
	// (about-to-be-closed) DecryptedMsgQueue and nothing drains the new
	// device's queue — cookie challenges and generic replies would be
	// silently dropped after a reinit.
	//
	// Scope note: deviceMutex only synchronizes this swap window and the
	// receive routine's channel capture. The send/knock/request paths and
	// packetReceiveRoutine read a.device WITHOUT the lock. That is safe for
	// the current one-shot register flow — ReinitWithKey runs right after
	// Start() while senders are idle, and a.device is never rewritten
	// afterward. If ReinitWithKey is ever called with active traffic, those
	// readers must also take deviceMutex. For the same reason it must not run
	// concurrently with Stop or RestartAgent: the running check above is not
	// held across the swap, so a Stop in between would stop the old device
	// twice.
	a.deviceMutex.Lock()
	oldDev := a.device
	a.device = newDev
	a.recvMsgCh = newDev.DecryptedMsgQueue
	a.deviceMutex.Unlock()

	a.config.SetPrivateKeyMaterial(keyB64, cipherScheme, privKeyBytes)

	// In memory mode, record the rotated key in the restart template so a
	// Stop/Start rebuilds from it instead of reverting to the key the agent
	// was first given (or minting a random throwaway key when none was). No-op
	// in file mode, where RotateAgentKey persists to etc/config.toml.
	if a.configSource == ConfigSourceMemory {
		a.updateMemConfig(func(c *Config) {
			c.PrivateKeyBase64 = keyB64
			c.DefaultCipherScheme = cipherScheme
		})
	}

	// Stopping the old device closes its DecryptedMsgQueue, so the
	// existing recvMessageRoutine (blocked on the old channel) observes a
	// closed channel and exits. Spawn a fresh routine bound to the new
	// queue to replace it.
	oldDev.Stop()
	a.wg.Add(1)
	go a.recvMessageRoutine()

	// Re-register all known server peers with the new device so outgoing
	// packets are encrypted to their public keys.
	a.serverPeerMutex.Lock()
	defer a.serverPeerMutex.Unlock()
	for _, sc := range a.serverClusterMap {
		newDev.AddPeer(sc.RepresentativePeer())
	}
	return nil
}

// OrganizationId returns the organization ID from the loaded config.
func (a *UdpAgent) OrganizationId() string {
	a.knockUserMutex.RLock()
	defer a.knockUserMutex.RUnlock()
	if a.knockUser == nil {
		return ""
	}
	return a.knockUser.OrganizationId
}

// FindKnockTarget looks up the KnockTarget for (aspId, resId) from the
// loaded resource.toml entries. Returns nil if not found.
func (a *UdpAgent) FindKnockTarget(aspId, resId string) *KnockTarget {
	key := aspId + "/" + resId
	a.knockTargetMapMutex.Lock()
	defer a.knockTargetMapMutex.Unlock()
	return a.knockTargetMap[key]
}

// FirstKnockTarget returns any one KnockTarget from the loaded resource.toml
// entries, or nil if none are loaded. Used to suggest a default asp-id when
// the user has not supplied one on the command line.
func (a *UdpAgent) FirstKnockTarget() *KnockTarget {
	a.knockTargetMapMutex.Lock()
	defer a.knockTargetMapMutex.Unlock()
	for _, kt := range a.knockTargetMap {
		return kt
	}
	return nil
}

// FindKnockTargetByAspId returns the first KnockTarget whose AuthServiceId
// matches aspId, regardless of ResourceId. Used during registration where
// ResourceId is not required.
func (a *UdpAgent) FindKnockTargetByAspId(aspId string) *KnockTarget {
	a.knockTargetMapMutex.Lock()
	defer a.knockTargetMapMutex.Unlock()
	for _, kt := range a.knockTargetMap {
		if kt.AuthServiceId == aspId {
			return kt
		}
	}
	return nil
}

func (a *UdpAgent) newConnection(addr *net.UDPAddr) (conn *UdpConn) {
	conn = &UdpConn{}
	var err error
	// unlike tcp, udp dial is fast (just socket bind), so no need to run in a thread
	conn.netConn, err = net.DialUDP("udp", nil, addr)
	if err != nil {
		log.Error("could not connect to remote addr %s", addr.String())
		return nil
	}

	// retrieve local port
	laddr := conn.netConn.LocalAddr()
	localAddr, err := net.ResolveUDPAddr(laddr.Network(), laddr.String())
	if err != nil {
		log.Error("resolve local UDPAddr error %v\n", err)
		return nil
	}

	log.Info("Dial up new UDP connection from %s to %s", localAddr.String(), addr.String())

	conn.ConnData = &core.ConnectionData{
		Device:               a.device,
		CookieStore:          &core.CookieStore{},
		RemoteTransactionMap: make(map[uint64]*core.RemoteTransaction),
		LocalAddr:            localAddr,
		RemoteAddr:           addr,
		TimeoutMs:            DefaultConnectionTimeoutMs,
		SendQueue:            make(chan *core.Packet, PacketQueueSizePerConnection),
		RecvQueue:            make(chan *core.Packet, PacketQueueSizePerConnection),
		BlockSignal:          make(chan struct{}),
		SetTimeoutSignal:     make(chan struct{}),
		StopSignal:           make(chan struct{}),
	}

	conn.ConnData.Add(1)
	go a.recvPacketRoutine(conn)

	return conn
}

func (a *UdpAgent) sendMessageRoutine() {
	defer a.wg.Done()
	defer log.Info("sendMessageRoutine stopped")

	log.Info("sendMessageRoutine started")

	for {
		select {
		case <-a.signals.stop:
			return

		case md, ok := <-a.sendMsgCh:
			if !ok {
				return
			}
			if md == nil || md.RemoteAddr == nil {
				log.Warning("Invalid initiator session starter")
				continue
			}

			addrStr := md.RemoteAddr.String()

			a.remoteConnectionMutex.Lock()
			conn, found := a.remoteConnectionMap[addrStr]
			a.remoteConnectionMutex.Unlock()

			if found {
				md.ConnData = conn.ConnData
			} else {
				conn = a.newConnection(md.RemoteAddr)
				if conn == nil {
					log.Error("Failed to dial to remote address: %s", addrStr)
					// The request never reaches the device, so no transaction
					// will answer for it. Tell the caller that is waiting on
					// the reply, or it waits forever.
					if md.ResponseMsgCh != nil {
						select {
						case md.ResponseMsgCh <- &core.PacketParserData{Error: common.ErrKnockServerNotFound}:
						case <-a.signals.stop:
							return
						}
					}
					continue
				}

				a.remoteConnectionMutex.Lock()
				a.remoteConnectionMap[addrStr] = conn
				a.remoteConnectionMutex.Unlock()

				md.ConnData = conn.ConnData

				// launch connection routine
				a.wg.Add(1)
				go a.connectionRoutine(conn)
			}

			a.device.SendMsgToPacket(md)
		}
	}

}

func (a *UdpAgent) SendPacket(pkt *core.Packet, conn *UdpConn) (n int, err error) {
	defer func() {
		atomic.AddUint64(&a.stats.totalSendBytes, uint64(n))
		atomic.StoreInt64(&conn.ConnData.LastLocalSendTime, time.Now().UnixNano())

		if !pkt.KeepAfterSend {
			a.device.ReleasePoolPacket(pkt)
		}
	}()

	pktType := core.HeaderTypeToString(pkt.HeaderType)
	//log.Debug("Send [%s] packet (%s -> %s): %+v", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), pkt.Content)
	// The "Send [" prefix is load-bearing: packet_lifetime_test.go hooks this call
	// as its pre-write seam. Reword it and that regression stops fencing anything.
	log.Info("Send [%s] packet (%s -> %s), %d bytes", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), len(pkt.Content))
	log.Evaluate("Send [%s] packet (%s -> %s), %d bytes", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), len(pkt.Content))
	return conn.netConn.Write(pkt.Content)
}

func (a *UdpAgent) recvPacketRoutine(conn *UdpConn) {
	addrStr := conn.ConnData.RemoteAddr.String()

	defer conn.ConnData.Done()
	defer log.Debug("recvPacketRoutine for %s stopped", addrStr)

	log.Debug("recvPacketRoutine for %s started", addrStr)

	for {
		select {
		case <-conn.ConnData.StopSignal:
			return

		default:
		}

		// udp recv, blocking until packet arrives or netConn.Close()
		pkt := a.device.AllocatePoolPacket()
		n, err := conn.netConn.Read(pkt.Buf[:])
		if err != nil {
			a.device.ReleasePoolPacket(pkt)
			if n == 0 {
				// udp connection closed, it is not an error
				return
			}
			log.Error("Failed to receive from remote address %s (%v)", addrStr, err)
			continue
		}

		// add total recv bytes
		atomic.AddUint64(&a.stats.totalRecvBytes, uint64(n))

		// check minimal length
		if n < pkt.MinimalLength() {
			a.device.ReleasePoolPacket(pkt)
			log.Error("Received UDP packet from %s is too short, discard", addrStr)
			continue
		}

		pkt.Content = pkt.Buf[:n]
		//log.Trace("receive udp packet (%s -> %s): %+v", conn.ConnData.RemoteAddr.String(), conn.ConnData.LocalAddr.String(), pkt.Content)

		typ, _, err := a.device.RecvPrecheck(pkt)
		msgType := core.HeaderTypeToString(typ)
		log.Info("Receive [%s] packet (%s -> %s), %d bytes", msgType, addrStr, conn.ConnData.LocalAddr.String(), n)
		log.Evaluate("Receive [%s] packet (%s -> %s), %d bytes", msgType, addrStr, conn.ConnData.LocalAddr.String(), n)
		if err != nil {
			a.device.ReleasePoolPacket(pkt)
			log.Warning("Receive [%s] packet (%s -> %s), precheck error: %v", msgType, addrStr, conn.ConnData.LocalAddr.String(), err)
			log.Evaluate("Receive [%s] packet (%s -> %s) precheck error: %v", msgType, addrStr, conn.ConnData.LocalAddr.String(), err)
			continue
		}

		atomic.StoreInt64(&conn.ConnData.LastLocalRecvTime, time.Now().UnixNano())

		conn.ConnData.ForwardInboundPacket(pkt)
	}
}

func (a *UdpAgent) connectionRoutine(conn *UdpConn) {
	addrStr := conn.ConnData.RemoteAddr.String()

	defer a.wg.Done()
	defer log.Debug("Connection routine: %s stopped", addrStr)

	log.Debug("Connection routine: %s started", addrStr)

	// stop receiving packets and clean up
	defer func() {
		a.remoteConnectionMutex.Lock()
		delete(a.remoteConnectionMap, addrStr)
		a.remoteConnectionMutex.Unlock()

		conn.Close()
	}()

	idleTimeout := time.Duration(conn.ConnData.TimeoutMs) * time.Millisecond
	idleTimer := time.NewTimer(idleTimeout)
	defer idleTimer.Stop()

	for {
		select {
		case <-a.signals.stop:
			return

		case _, ok := <-conn.ConnData.SetTimeoutSignal:
			if !ok {
				return
			}
			if conn.ConnData.TimeoutMs <= 0 {
				log.Debug("Connection routine closed immediately")
				return
			}
			idleTimeout = time.Duration(conn.ConnData.TimeoutMs) * time.Millisecond
			idleTimer.Reset(idleTimeout)

		case <-idleTimer.C:
			// timeout, quit routine
			log.Debug("Connection routine idle timeout")
			return

		case pkt, ok := <-conn.ConnData.SendQueue:
			if !ok {
				return
			}
			idleTimer.Reset(idleTimeout)
			if pkt == nil {
				continue
			}
			_, _ = a.SendPacket(pkt, conn)

		case pkt, ok := <-conn.ConnData.RecvQueue:
			if !ok {
				return
			}
			idleTimer.Reset(idleTimeout)
			if pkt == nil {
				continue
			}
			log.Debug("Received udp packet len [%d] from addr: %s\n", len(pkt.Content), addrStr)

			// process keepalive packet
			if pkt.HeaderType == core.NHP_KPL {
				a.device.ReleasePoolPacket(pkt)
				log.Info("Receive [NHP_KPL] message (%s -> %s)", addrStr, conn.ConnData.LocalAddr.String())
				continue
			}

			if a.device.IsTransactionResponse(pkt.HeaderType) {
				// forward to a specific transaction
				transactionId := pkt.Counter()
				transaction := a.device.FindLocalTransaction(transactionId)
				if transaction != nil {
					if err := transaction.SendPacket(pkt); err != nil {
						log.Warning("local transaction %d closed before packet forward: %v", transactionId, err)
						a.device.ReleasePoolPacket(pkt)
					}
					continue
				}
			}

			pd := &core.PacketData{
				BasePacket: pkt,
				ConnData:   conn.ConnData,
				InitTime:   atomic.LoadInt64(&conn.ConnData.LastLocalRecvTime),
			}
			// generic receive
			a.device.RecvPacketToMsg(pd)

		case _, ok := <-conn.ConnData.BlockSignal:
			if !ok {
				return
			}
			log.Critical("blocking address %s", addrStr)
			return
		}
	}
}

func (a *UdpAgent) recvMessageRoutine() {
	defer a.wg.Done()
	defer log.Info("recvMessageRoutine stopped")

	log.Info("recvMessageRoutine started")

	// Bind to the current receive channel once. ReinitWithKey repoints
	// a.recvMsgCh and spawns a fresh routine, so each routine instance
	// stays bound to the device that was current when it started.
	a.deviceMutex.RLock()
	ch := a.recvMsgCh
	a.deviceMutex.RUnlock()

	for {
		select {
		case <-a.signals.stop:
			return

		case ppd, ok := <-ch:
			if !ok {
				return
			}
			if ppd == nil {
				continue
			}

			switch ppd.HeaderType {
			case core.NHP_COK:
				// synchronously block and deal with cookie message to ensure future messages will be correctly processed. note cookie is not handled as a transaction, so it arrives in here
				a.HandleCookieMessage(ppd)

			}
		}
	}
}

func (a *UdpAgent) knockResourceRoutine() {
	defer a.wg.Done()
	defer log.Info("knockResourceRoutine stopped")

	log.Info("knockResourceRoutine started")

	var knockRoutineWg sync.WaitGroup
	defer knockRoutineWg.Wait()

	for {
		a.knockTargetMapMutex.Lock()
		targetSize := len(a.knockTargetMap)
		targetQuitArr := make([]chan struct{}, 0, targetSize)

		for k, r := range a.knockTargetMap {
			// launch knock routine for each knock target
			q := make(chan struct{})
			targetQuitArr = append(targetQuitArr, q)

			knockRoutineWg.Add(1)
			go func(knockStr string, res *KnockTarget, quit <-chan struct{}) {
				defer knockRoutineWg.Done()
				defer log.Info("knock %s sub-routine stopped", knockStr)
				defer func() {
					_, _ = a.ExitKnockRequest(res)
				}()

				log.Info("knock %s sub-routine started", knockStr)

				for {
					select {
					case <-a.signals.knockTargetStop:
						return
					case <-quit:
						return
					default:
					}

					ackMsg, err := a.Knock(res) // timeout in AgentLocalTransactionTimeoutMs
					if err != nil {
						// if error happens wait some time (total AgentLocalTransactionResponseTimeoutMs) to retry
						log.Error("failed to knock %s, error: %v", knockStr, err)
						// Drop any sticky instance pin before the retry so
						// the next PickInstance spreads to a sibling. Without
						// this, a dead instance in a Sticky=true cluster
						// would wedge the target forever — PickInstance
						// would keep handing back the same failed pin and
						// the failover story collapses. Safe to call on
						// non-sticky clusters too (it's idempotent on a
						// nil pin).
						res.ResetInstancePin()
						continue // retry knock
					}

					log.Info("knock %s succeeded, next knock in %d seconds", knockStr, ackMsg.OpenTime)
					select {
					case <-a.signals.knockTargetStop:
						return
					case <-quit:
						return
					case <-time.After(time.Second * time.Duration(ackMsg.OpenTime)):
						// continue knock
					}
				}
			}(k, r, q)
		}
		a.knockTargetMapMutex.Unlock()

		// block until knockTargetMap is updated
		select {
		case <-a.signals.knockTargetStop:
			return
		case <-a.signals.knockTargetMapUpdated:
			// stop all current knock routines
			for _, q := range targetQuitArr {
				close(q)
			}
			log.Info("restart knock cycle with updated targets")
			// continue and restart with new knock targets
		}
	}
}

func (a *UdpAgent) dhpKnockResourceRoutine() {
	defer a.wg.Done()
	defer log.Info("dhpKnockResourceRoutine stopped")

	log.Info("dhpKnockResourceRoutine started")

	for {
		select {
		case <-a.signals.stop:
			return
		default: // don't block for knock failure
		}
		ackMsg, err := a.KnockDHP()

		if err != nil {
			a.safeTee.Store(false)

			// if error happens wait some time (total AgentLocalTransactionResponseTimeoutMs) to retry
			log.Error("failed to knock, error: %v", err)
			// avoid flood attack from server side
			time.Sleep(core.FailureRetryInterval * time.Second)
			continue // retry knock
		}

		log.Info("knock succeeded, next knock in %d seconds", ackMsg.OpenTime)
		a.safeTee.Store(true)

		select {
		case <-a.signals.stop:
			return
		case <-time.After(time.Second * time.Duration(ackMsg.OpenTime)):
			// continue knock
		}
	}
}

// AddServer registers a single nhp-server peer. Kept for backward
// compatibility with SDK callers that hand-construct one *UdpPeer at a
// time — the peer is wrapped in a single-instance ServerCluster
// internally so the rest of the agent code sees the same shape that
// updateServerPeers builds from server.toml.
//
// Adding a peer whose pubkey is already known REPLACES the existing
// cluster's representative entry; this preserves the pre-cluster
// semantics where AddServer was idempotent on pubkey. Callers wanting
// true multi-instance semantics should populate server.toml's
// [[Servers.Instances]] form instead of calling AddServer repeatedly
// with the same pubkey.
func (a *UdpAgent) AddServer(server *core.UdpPeer) {
	if server == nil || server.DeviceType() != core.NHP_SERVER {
		return
	}
	a.device.AddPeer(server)

	displayHost := server.Hostname
	if displayHost == "" {
		displayHost = server.Ip
	}
	// SDK callers don't supply a Name; fall back to the pubkey itself
	// so the name index has a valid entry. Resource lookups from these
	// SDK-built clusters must use ServerPubKey, not Cluster name.
	sc := &ServerCluster{
		PublicKeyBase64: server.PublicKeyBase64(),
		Name:            server.PublicKeyBase64(),
		Sticky:          true,
		instances: []*ServerInstance{{
			peer:     server,
			weight:   1,
			hostPort: fmt.Sprintf("%s:%d", displayHost, server.Port),
		}},
		representativePeer: server,
	}
	sc.picker = loadbalance.NewPicker(loadbalance.DefaultScheme, sc.instances)

	a.serverPeerMutex.Lock()
	if prev, ok := a.serverClusterMap[server.PublicKeyBase64()]; ok {
		delete(a.serverClusterByName, prev.Name)
	}
	a.serverClusterMap[server.PublicKeyBase64()] = sc
	a.serverClusterByName[sc.Name] = sc
	a.serverPeerMutex.Unlock()
}

func (a *UdpAgent) RemoveServer(serverKey string) {
	a.serverPeerMutex.Lock()
	if prev, ok := a.serverClusterMap[serverKey]; ok {
		delete(a.serverClusterByName, prev.Name)
	}
	delete(a.serverClusterMap, serverKey)
	a.serverPeerMutex.Unlock()
	a.device.RemovePeer(serverKey)
}

func (a *UdpAgent) AddResource(res *KnockResource) error {
	sc, err := a.FindServerClusterFromResource(res)
	if sc == nil {
		// err is already specific (missing/ambiguous/unknown ref);
		// propagate it so SDK callers see the precise reason instead
		// of a generic "knock server not found".
		return err
	}
	peer := sc.representativePeer

	updated := false
	a.knockTargetMapMutex.Lock()
	target, found := a.knockTargetMap[res.Id()]
	if found {
		target.SetResource(res)
		target.SetServerPeer(peer)
		target.SetServerCluster(sc)
	} else {
		a.knockTargetMap[res.Id()] = &KnockTarget{
			KnockResource: *res,
			ServerPeer:    peer,
			ServerCluster: sc,
		}
		updated = true
	}
	a.knockTargetMapMutex.Unlock()

	if updated {
		// renew knock cycle. Non-blocking send (channel is buffered size
		// 1): coalesces with an already-queued update and, critically,
		// can't block forever or panic if Stop() raced us and closed the
		// consumer — same pattern as updateResources /
		// refreshKnockTargetClusters.
		select {
		case a.signals.knockTargetMapUpdated <- struct{}{}:
		default:
		}
	}

	return nil
}

func (a *UdpAgent) RemoveResource(aspId string, resId string) {
	res := &KnockResource{
		AuthServiceId: aspId,
		ResourceId:    resId,
	}

	a.knockTargetMapMutex.Lock()
	beforeSize := len(a.knockTargetMap)
	delete(a.knockTargetMap, res.Id())
	afterSize := len(a.knockTargetMap)
	a.knockTargetMapMutex.Unlock()

	if beforeSize != afterSize {
		// renew knock cycle. See AddResource: non-blocking send so a
		// concurrent caller or a racing Stop() can't block or panic.
		select {
		case a.signals.knockTargetMapUpdated <- struct{}{}:
		default:
		}
	}
}

// FindServerClusterFromResource returns the cluster a resource is
// bound to. Exactly one of res.Cluster (operator-friendly name from
// server.toml) or res.ServerPubKey (SDK programmatic ref) must be
// set; the other must be empty. The returned error is one of the
// sentinel values in nhp/common so SDK callers can map it to a
// stable errCode in the knock response without parsing the human-
// readable message:
//
//   - ErrKnockResourceMissingClusterRef:   neither set.
//   - ErrKnockResourceAmbiguousClusterRef: both set.
//   - ErrKnockResourceUnknownClusterName:  Cluster name unknown.
//   - ErrKnockResourceUnknownClusterPubKey: ServerPubKey unregistered.
//
// We don't silently fall through to a different lookup strategy
// (e.g. ignore ServerPubKey when Cluster is also set) because that
// would route a misconfigured resource to the wrong identity.
//
// Pre-v1.x this returned only *ServerCluster, collapsing all four
// failures into a single nil outcome that surfaced to C/iOS callers
// as the generic ErrKnockServerNotFound. Diagnosing a misuse
// required cross-referencing the agent logs, which C consumers
// typically can't. See docs/agent_sdk.md "Migration from v0.x to
// v1.x".
func (a *UdpAgent) FindServerClusterFromResource(res *KnockResource) (*ServerCluster, error) {
	a.serverPeerMutex.Lock()
	defer a.serverPeerMutex.Unlock()

	name := res.Cluster
	pk := res.ServerPubKey
	switch {
	case name == "" && pk == "":
		log.Error("resource %s has neither Cluster nor ServerPubKey set", res.Id())
		return nil, common.ErrKnockResourceMissingClusterRef
	case name != "" && pk != "":
		log.Error("resource %s sets both Cluster (%q) and ServerPubKey — pick one", res.Id(), name)
		return nil, common.ErrKnockResourceAmbiguousClusterRef
	case name != "":
		if sc, ok := a.serverClusterByName[name]; ok {
			return sc, nil
		}
		log.Error("resource %s references unknown cluster %q (check server.toml [[Servers]] Name fields)", res.Id(), name)
		return nil, common.ErrKnockResourceUnknownClusterName
	default: // pk != ""
		if sc, ok := a.serverClusterMap[pk]; ok {
			return sc, nil
		}
		log.Error("resource %s references unknown ServerPubKey (no cluster in server.toml has this pubkey)", res.Id())
		return nil, common.ErrKnockResourceUnknownClusterPubKey
	}
}

// FindServerPeerFromResource is kept for compatibility with the legacy
// pre-cluster API surface. It returns the chosen cluster's
// representative peer (the one registered with core.Device), which is
// sufficient for callers that only need the pubkey — but NOT the
// per-send destination address. Send paths should use
// FindServerClusterFromResource + Cluster.Pick() to honor
// load-balancing across instances.
func (a *UdpAgent) FindServerPeerFromResource(res *KnockResource) *core.UdpPeer {
	sc, _ := a.FindServerClusterFromResource(res)
	if sc == nil {
		return nil
	}
	return sc.representativePeer
}

func (a *UdpAgent) StartConfidentialComputing(ztdoId string, taId string, function string, params map[string]any) (any, error) {
	output, refreshSdp, _ := a.PreCheckDataAccess(ztdoId)

	if refreshSdp {
		var err error
		output, err = a.refreshDataAccessOnce(ztdoId)
		if err != nil {
			return nil, fmt.Errorf("Failed to refresh SDP: %s", err.Error())
		}
	}

	// inject data path to params
	params["path"] = output

	policyId, exist := a.dataAccess.policyFor(ztdoId)
	if !exist {
		return nil, fmt.Errorf("Error: fail to find policyId for ztdoId %s.\n", ztdoId)
	}

	taRes, err := a.CallTrustedApplication(taId, function, params, policyId)
	if err != nil {
		return nil, fmt.Errorf("fail to call trusted application with error: %s\n", err.Error())
	} else {
		var structResult map[string]any

		err := json.Unmarshal([]byte(taRes), &structResult)
		if err != nil {
			return nil, fmt.Errorf("fail to unmarshal confidential computing result: %s\n", err.Error())
		}

		return structResult, nil
	}
}

// PreCheckDataAccess reports whether a data object's smart data policy
// is stale and whether its plaintext is already on disk. Kept as an
// exported SDK entry point; the state itself lives in a.dataAccess.
func (a *UdpAgent) PreCheckDataAccess(ztdoId string) (output string, refreshSdp bool, decrypted bool) {
	return a.dataAccess.preCheck(ztdoId)
}

// refreshDataAccessOnce refreshes one data object's smart data policy
// with dataAccessRefreshMutex held, re-checking under the lock so that
// requests queued behind a refresh that already did the work do not
// repeat the round trip, the download and the decryption.
//
// The lock is released before the trusted application is called: it
// exists to make a refresh happen once, not to serialize TA calls, and a
// TA call has no timeout — holding it across one would let a single stuck
// call block every other data object's refresh.
func (a *UdpAgent) refreshDataAccessOnce(ztdoId string) (string, error) {
	a.dataAccessRefreshMutex.Lock()
	defer a.dataAccessRefreshMutex.Unlock()

	output, refreshSdp, decrypted := a.dataAccess.preCheck(ztdoId)
	if !refreshSdp {
		return output, nil
	}

	return a.RefreshDataAccess(ztdoId, decrypted, output)
}

func (a *UdpAgent) RefreshDataAccess(ztdoId string, decrypted bool, decryptedOutput string) (output string, err error) {
	ztdo := ztdolib.NewZtdo()

	consumerEphemeralEcdh := core.NewECDH(a.config.GetEccType())

	// GetTeeEcdh returns nil when TEEPrivateKeyBase64 is empty/unset (a DHP
	// agent that has never had RotateTeeKey run). Same guard as
	// getTeePublicKey — this path has no gin panic-recovery net.
	teeEcdh := a.config.GetTeeEcdh()
	if teeEcdh == nil {
		return "", fmt.Errorf("RefreshDataAccess: TEE private key is unavailable (run the DHP secret init)")
	}

	darMsg := common.DARMsg{
		DoId:                       ztdoId,
		UserId:                     a.config.UserId,
		TeePublicKey:               teeEcdh.PublicKeyBase64(),
		ConsumerEphemeralPublicKey: consumerEphemeralEcdh.PublicKeyBase64(),
	}
	serverPeer := a.GetFirstServerPeer()
	result, dagMsg := a.SendDARMsgToServer(serverPeer, darMsg)
	if result {
		a.trustedByNHPDB.Store(true) // agent has been trusted by NHP DB

		// update smart data policy refresh time
		a.dataAccess.markRefreshed(ztdoId)

		log.Info("[StartConfidentialComputing] Refresh smart data policy for data object which id is %q", common.TruncateDoIDForLog(ztdoId))

		if !decrypted {
			output, err = utils.GenerateTempFilePath("plaintext-*")
			if err != nil {
				return "", fmt.Errorf("Error: fail to generating temporary file path: %w", err)
			}

			dataPrkWrapping := ztdolib.DataPrivateKeyWrapping{}

			if err := json.Unmarshal([]byte(dagMsg.Kao.WrappedDataKey), &dataPrkWrapping); err != nil {
				log.Error("failed to unmarshal data private key wrapping: %v\n", err)
				return "", fmt.Errorf("failed to unmarshal data private key wrapping: %v", err)
			}

			providerPbk, _ := base64.StdEncoding.DecodeString(dataPrkWrapping.ProviderPublicKeyBase64)

			if dagMsg.AccessUrl == "" {
				log.Error("access url is empty, please check with data provider")
				return "", fmt.Errorf("access url is empty, please check with data provider")
			}

			var err error
			// AccessUrl comes from the server's DAG reply, so the
			// address it names is not ours to trust. DownloadFileToTemp
			// bounds the fetch (size, time, redirects, scheme, and which
			// addresses it may be pointed at) — see nhp/utils/download.go.
			ztdoPath, err := utils.DownloadFileToTemp(dagMsg.AccessUrl, "ztdo-")
			if err != nil {
				log.Error("failed to download ztdo: %v\n", err)
				return "", fmt.Errorf("failed to download ztdo: %v", err)
			}
			defer func() { _ = os.RemoveAll(filepath.Dir(ztdoPath)) }()

			if parseErr := ztdo.ParseHeader(ztdoPath); parseErr != nil {
				fmt.Printf("Error: failed to parse ztdo header:%s\n", parseErr)
				return "", fmt.Errorf("failed to parse ztdo header:%s", parseErr)
			}

			if ztdoId != ztdo.GetObjectID() {
				fmt.Printf("Error: ztdo id mismatch, please check with data provider\n")
				return "", fmt.Errorf("ztdo id mismatch, please check with data provider")
			}

			// decrypt data private key
			saDataPrk := ztdolib.NewSymmetricAgreement(ztdo.GetECCMode(), false)
			saDataPrk.SetMessagePatterns(ztdolib.DataPrivateKeyWrappingPatterns)
			saDataPrk.SetPsk([]byte(ztdolib.InitialDHPKeyWrappingString))
			saDataPrk.SetStaticKeyPair(teeEcdh)
			saDataPrk.SetEphemeralKeyPair(consumerEphemeralEcdh)
			saDataPrk.SetRemoteStaticPublicKey(providerPbk)

			gcmKey, ad := saDataPrk.AgreeSymmetricKey()

			dataPrkBase64, err := dataPrkWrapping.Unwrap(gcmKey[:], ad)
			if err != nil {
				return "", fmt.Errorf("failed to unwrap data private key: %s", err)
			}

			if ztdoPath == "" || output == "" {
				return "", fmt.Errorf("ztdo path or output is empty")
			}

			// decrypt data
			dataKeyPairEccMode := ztdo.GetECCMode()

			dataMsgPattern := [][]ztdolib.MessagePattern{
				{ztdolib.MessagePatternS, ztdolib.MessagePatternDHSS},
				{ztdolib.MessagePatternRS, ztdolib.MessagePatternDHSS},
			}

			dataPrk, _ := base64.StdEncoding.DecodeString(dataPrkBase64)
			saData := ztdolib.NewSymmetricAgreement(dataKeyPairEccMode, false)
			saData.SetMessagePatterns(dataMsgPattern)
			saData.SetStaticKeyPair(core.ECDHFromKey(dataKeyPairEccMode.ToEccType(), dataPrk))

			providerPublicKey, _ := base64.StdEncoding.DecodeString(dataPrkWrapping.ProviderPublicKeyBase64)
			saData.SetRemoteStaticPublicKey(providerPublicKey)

			gcmKey, ad = saData.AgreeSymmetricKey()

			if err := ztdo.DecryptZtdoFile(ztdoPath, output, gcmKey[:], ad); err != nil {
				return "", fmt.Errorf("Failed to decrypt ztdo file: %v", err)
			} else {
				a.dataAccess.setDecrypted(ztdoId, output)
			}
		} else {
			output = decryptedOutput
		}
	} else {
		teeNotAuthorizedCode, _ := strconv.Atoi(common.ErrTEENotAuthorized.ErrorCode())
		if dagMsg.ErrCode == teeNotAuthorizedCode {
			a.trustedByNHPDB.Store(false)
		}

		return "", fmt.Errorf("Error: fail to request ztdo with error: %s.", dagMsg.ErrMsg)
	}
	return output, nil
}

// GetFirstServerPeer returns the representative peer of an arbitrary
// configured cluster. Used by legacy resource-agnostic paths
// (registration, DHP) that don't have a KnockResource to route by.
//
// Semantics caveat: when multiple clusters are configured, map
// iteration order is intentionally unspecified — the result is "any
// configured cluster". Multi-cluster deployments that exercise these
// paths must either route via a KnockResource (so pubkey selection
// applies) or accept that registration/DHP land on whichever cluster
// happens to win the iteration. The caller logs at WARNING level when
// multiple clusters exist so this behavior is at least visible.
func (a *UdpAgent) GetFirstServerPeer() (serverPeer *core.UdpPeer) {
	a.serverPeerMutex.Lock()
	defer a.serverPeerMutex.Unlock()
	if len(a.serverClusterMap) > 1 {
		log.Warning("GetFirstServerPeer called with %d clusters configured; selection is non-deterministic — "+
			"prefer routing via a resource so pubkey-based selection applies",
			len(a.serverClusterMap))
	}
	for _, sc := range a.serverClusterMap {
		return sc.representativePeer
	}
	return nil
}

// GetFirstServerCluster is the cluster-aware counterpart to
// GetFirstServerPeer: returns any one configured cluster, with the
// same multi-cluster caveats. Prefer this in new code that wants to
// pick a per-send instance via Cluster.Pick().
func (a *UdpAgent) GetFirstServerCluster() *ServerCluster {
	a.serverPeerMutex.Lock()
	defer a.serverPeerMutex.Unlock()
	for _, sc := range a.serverClusterMap {
		return sc
	}
	return nil
}

func (a *UdpAgent) SendDARMsgToServer(server *core.UdpPeer, msg common.DARMsg) (bool, *common.DAGMsg) {
	result := false
	sendAddr, addrErr := server.SendAddrErr()
	if addrErr != nil {
		log.Critical("device(%v)[SendDARMsgToServer] cannot reach register server: %v", a, addrErr)
		// Must return: the nil-interface type assertion below would panic.
		return result, nil
	}
	drgMsg := msg
	drgBytes, _ := json.Marshal(drgMsg)
	drgMd := &core.MsgData{
		RemoteAddr:    sendAddr.(*net.UDPAddr),
		HeaderType:    core.NHP_DAR,
		TransactionId: a.device.NextCounterIndex(),
		Compress:      true,
		Message:       drgBytes,
		PeerPk:        server.PublicKey(),
		ResponseMsgCh: make(chan *core.PacketParserData),
	}

	currTime := time.Now().UnixNano()
	if !a.IsRunning() {
		log.Error("server-agentMsgData channel closed or being closed, skip sending")
		return result, nil
	}
	// device will create or find existing connection and sends the MsgAssembler via that connection
	a.sendMsgCh <- drgMd
	server.UpdateSend(currTime)
	// block until transaction completes
	serverPpd := <-drgMd.ResponseMsgCh
	close(drgMd.ResponseMsgCh)

	//Wait for NHP-Server response and implement reception and processing within the func() function below.
	var err error
	result, dsaMsg := func() (bool, *common.DSAMsg) {
		dsaMsg := &common.DSAMsg{}
		if serverPpd.Error != nil {
			log.Error("Agent(%q#%d)[SendDARMsgToServer] failed to receive response from server %s: %v", common.TruncateDoIDForLog(drgMsg.DoId), drgMd.TransactionId, server.Ip, serverPpd.Error)
			err = serverPpd.Error
			return false, dsaMsg
		}

		if serverPpd.HeaderType != core.NHP_DSA {
			log.Error("DB(%q#%d)[SendDARMsgToServer] response from server %s has wrong type: %s", common.TruncateDoIDForLog(drgMsg.DoId), drgMd.TransactionId, server.Ip, core.HeaderTypeToString(serverPpd.HeaderType))
			err = common.ErrTransactionRepliedWithWrongType
			return false, dsaMsg
		}
		//message []byte to DSAMSg Object
		err = json.Unmarshal(serverPpd.BodyMessage, dsaMsg)
		if err != nil {
			log.Error("Agent(%q#%d)[HandleDHPDAGMessage] failed to parse %s message: %v", common.TruncateDoIDForLog(drgMsg.DoId), serverPpd.SenderTrxId, core.HeaderTypeToString(serverPpd.HeaderType), err)
			return false, dsaMsg
		}
		dsaMsgString, err := json.Marshal(dsaMsg)
		if err != nil {
			log.Error("Agent(%q) DSAMsg failed to parse message: %v", common.TruncateDoIDForLog(dsaMsg.DoId), err)
			return false, dsaMsg
		}
		log.Info("SendDARMsgToServer response result: %v", dsaMsgString)
		if dsaMsg.ErrCode != 0 {
			log.Error("SendDARMsgToServer send failed, error: %s", dsaMsg.ErrMsg)
			return false, dsaMsg
		}
		return true, dsaMsg
	}()

	if result {
		// clear related resources when load new smart data policy
		a.dataAccess.setPolicy(dsaMsg.DoId, dsaMsg.Spo.PolicyId)

		// Collect attestation proofs with smart policy
		evidence, err := a.onAttestationCollect(dsaMsg.Spo)
		if err != nil {
			dagMsg := &common.DAGMsg{}
			dagMsg.DoId = dsaMsg.DoId
			dagMsg.ErrCode = 1
			dagMsg.ErrMsg = err.Error()

			return false, dagMsg
		}

		// avoid flood attack from server side
		time.Sleep(core.MinimalRecvIntervalMs * time.Millisecond)

		davMsg := common.DAVMsg{
			DoId:     msg.DoId,
			SpoId:    dsaMsg.SpoId,
			Evidence: evidence,
		}

		return a.SendDAVMsgToServer(server, davMsg)
	} else {
		dagMsg := &common.DAGMsg{}
		dagMsg.DoId = dsaMsg.DoId
		dagMsg.ErrCode = dsaMsg.ErrCode
		dagMsg.ErrMsg = dsaMsg.ErrMsg

		return result, dagMsg
	}
}

func (a *UdpAgent) SendDAVMsgToServer(server *core.UdpPeer, msg common.DAVMsg) (bool, *common.DAGMsg) {
	result := false
	sendAddr, addrErr := server.SendAddrErr()
	if addrErr != nil {
		log.Critical("device(%v)[SendDAVMsgToServer] cannot reach register server: %v", a, addrErr)
		// Must return: the nil-interface type assertion below would panic.
		return result, nil
	}
	davMsg := msg
	davBytes, _ := json.Marshal(davMsg)
	davMd := &core.MsgData{
		RemoteAddr:    sendAddr.(*net.UDPAddr),
		HeaderType:    core.NHP_DAV,
		TransactionId: a.device.NextCounterIndex(),
		Compress:      true,
		Message:       davBytes,
		PeerPk:        server.PublicKey(),
		ResponseMsgCh: make(chan *core.PacketParserData),
	}

	currTime := time.Now().UnixNano()
	if !a.IsRunning() {
		log.Error("server-agentMsgData channel closed or being closed, skip sending")
		return result, nil
	}
	// device will create or find existing connection and sends the MsgAssembler via that connection
	a.sendMsgCh <- davMd
	server.UpdateSend(currTime)
	// block until transaction completes
	serverPpd := <-davMd.ResponseMsgCh
	close(davMd.ResponseMsgCh)

	//Wait for NHP-Server response and implement reception and processing within the func() function below.
	var err error
	result, dagMsg := func() (bool, *common.DAGMsg) {
		dagMsg := &common.DAGMsg{}
		if serverPpd.Error != nil {
			log.Error("Agent(%q#%d)[SendDAVMsgToServer] failed to receive response from server %s: %v", common.TruncateDoIDForLog(davMsg.DoId), davMd.TransactionId, server.Ip, serverPpd.Error)
			err = serverPpd.Error
			return false, dagMsg
		}

		if serverPpd.HeaderType != core.NHP_DAG {
			log.Error("DB(%q#%d)[SendDAVMsgToServer] response from server %s has wrong type: %s", common.TruncateDoIDForLog(davMsg.DoId), davMd.TransactionId, server.Ip, core.HeaderTypeToString(serverPpd.HeaderType))
			err = common.ErrTransactionRepliedWithWrongType
			return false, dagMsg
		}
		//message []byte to DAGMSg Object
		err = json.Unmarshal(serverPpd.BodyMessage, dagMsg)
		if err != nil {
			log.Error("Agent(%q#%d)[HandleDHPDAVMessage] failed to parse %s message: %v", common.TruncateDoIDForLog(davMsg.DoId), serverPpd.SenderTrxId, core.HeaderTypeToString(serverPpd.HeaderType), err)
			return false, dagMsg
		}
		dagMsgString, err := json.Marshal(dagMsg)
		if err != nil {
			log.Error("Agent(%q) DAKMsg failed to parse message: %v", common.TruncateDoIDForLog(dagMsg.DoId), err)
			return false, dagMsg
		}
		log.Info("SendDAVMsgToServer response result: %v", dagMsgString)
		if dagMsg.ErrCode != 0 {
			log.Error("SendDAVMsgToServer send failed, error: %s", dagMsg.ErrMsg)
			return false, dagMsg
		}
		return true, dagMsg
	}()
	return result, dagMsg
}

func (s *UdpAgent) onAttestationCollect(spo *common.SmartPolicy) (string, error) {
	if spo.Policy == "" {
		return "", nil
	}

	wasmBytes, err := spo.GetPolicy()
	if err != nil {
		return "", err
	}

	engine := wasmEngine.NewEngine()
	err = engine.LoadWasm(wasmBytes)
	if err != nil {
		return "", err
	}

	s.dataAccess.putEngine(spo.PolicyId, engine)

	// Take a reference for the call itself: between the line above and
	// this one, a refresh for another data object bound to this policy
	// (or a restart's cache reset) can retire the engine, and the engine
	// is only guaranteed not to be closed under a call while a reference
	// is held.
	ce, exist := s.dataAccess.acquireEngine(spo.PolicyId)
	if !exist {
		return "", fmt.Errorf("smart policy %s was replaced before its attestation could be collected", spo.PolicyId)
	}
	defer s.dataAccess.releaseEngine(ce)

	attestation := ce.engine.OnAttestationCollect()

	return attestation, nil
}

func (a *UdpAgent) CallTrustedApplication(taId string, function string, params map[string]any, spoId string) (string, error) {
	ta, err := GetTrustedApplication(taId)
	if err != nil {
		return "", err
	}

	taRes, err := ta.CallFunction(function, params)
	if err != nil {
		return "", err
	} else {
		if ce, exist := a.dataAccess.acquireEngine(spoId); exist {
			defer a.dataAccess.releaseEngine(ce)
			resultWithPostProcess := ce.engine.OnDataPostprocess(taRes)
			return resultWithPostProcess, nil
		} else {
			return taRes, nil
		}
	}
}
