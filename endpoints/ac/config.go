package ac

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/OpenNHP/opennhp/nhp/common/clusterconfig"
	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/etcd"
	"github.com/OpenNHP/opennhp/nhp/log"
	"github.com/OpenNHP/opennhp/nhp/metrics"
	"github.com/OpenNHP/opennhp/nhp/utils"
	"github.com/OpenNHP/opennhp/nhp/utils/ebpf"
)

var (
	baseConfigWatch io.Closer
	httpConfigWatch io.Closer
	serverPeerWatch io.Closer

	errLoadConfig = fmt.Errorf("config load error")
)

const (
	FilterMode_IPTABLES = iota // 0
	FilterMode_EBPFXDP         // 1
)

// ACEtcdConfig is the remote-config (etcd) shape. Servers carries the
// shared cluster schema so the etcd value is identical to the on-disk
// server.toml. The previous Endpoints-string form lived only on this
// branch and is removed in the AC → ClusterConfig migration; redeploy
// any etcd values written under that schema.
type ACEtcdConfig struct {
	BaseConfig Config
	HttpConfig HttpConfig
	Servers    []*clusterconfig.ClusterConfig
}

type Config struct {
	AOPReplayCacheEntries   int             `json:"aopReplayCacheEntries"`   // Restart-only; zero selects 100000.
	AOPRecvStalenessSeconds int             `json:"aopRecvStalenessSeconds"` // Restart-only; zero selects 120 seconds, maximum 600.
	PrivateKeyBase64        string          `json:"privateKey"`
	ACId                    string          `json:"acId"`
	DefaultIp               string          `json:"defaultIp"`
	AuthServiceId           string          `json:"aspId"`
	ResourceIds             []string        `json:"resIds"`
	Servers                 []*core.UdpPeer `json:"servers"`
	IpPassMode              int             `json:"ipPassMode"` // 0: pass the knock source IP, 1: use pre-access mode and release the access source IP
	LogLevel                int             `json:"logLevel"`
	DefaultCipherScheme     int             `json:"defaultCipherScheme"`
	FilterMode              int             `json:"filterMode"`
	Metrics                 metrics.Config  `json:"metrics"`

	// FailCloseOnServerLoss decides what the AC does when it considers
	// every configured nhp-server unreachable. Restart-only; the zero
	// value keeps the behavior the AC has always had.
	//
	// false (default) — fail open. The AC installs unconditional ACCEPT
	// rules on INPUT and FORWARD for 0.0.0.0/0, so the host and everything
	// it forwards to become reachable from any address until a server
	// answers again. The reasoning is availability: losing the control
	// plane should not lock the protected services away. The cost is that
	// the component whose job is "nothing is visible until you knock"
	// becomes fully transparent exactly when it cannot authorize a knock,
	// and reaching that state only takes making the AC unable to talk to
	// its servers.
	//
	// true — fail closed. The AC leaves its rules as they are: whatever
	// live knocks admitted stays admitted until it expires, and nothing
	// new opens, because nothing can authorize a knock without a server.
	// Existing sessions are not cut.
	//
	// Only consulted in FilterMode 0 (iptables). FilterMode 1 (eBPF/XDP)
	// has never had this fallback and is unaffected either way.
	FailCloseOnServerLoss bool `json:"failCloseOnServerLoss"`

	// DisableIPv6Filter turns the XDP filter's IPv6 tree off: every IPv6
	// packet is passed to the host, the way it was before the tree existed.
	// Restart-only; the zero value keeps the tree on.
	//
	// The tree drops every IPv6 listener the AC was never meant to gate, and
	// it has to: the AC's whitelists are IPv4 tables, so "the peer that
	// knocked may reach this port" is a policy the filter cannot express
	// over IPv6. An operator whose host runs an IPv6 service has to be able
	// to say so -- and saying so is a decision with a cost, because every
	// IPv6 listener on the host then depends on the security group alone.
	// SSH is the exception: tcp/22 is passed on both families, because the
	// security group is what restricts it.
	DisableIPv6Filter bool `json:"disableIPv6Filter"`

	// AuditLogRetentionDays, AuditLogRetentionBytes and
	// AuditLogDailyEventBytes bound the AC's legacy audit logs --
	// nhp_deny-*.log and nhp_accept-*.log. Restart-only.
	//
	// Zero means unbounded for all three: the files are kept for as long as
	// the host lives, and the day's lines are never suppressed. That is what
	// those logs were before the bounds existed, and it is what a deployment
	// that reads them as a compliance or audit trail has to keep.
	//
	// The kernel-side rate limit is not one of these knobs and does not
	// depend on them: the audit ring is fed behind a budget whatever the
	// files are allowed to grow to, so the log is a rate-bounded sample
	// either way. What these three bound is how much of that sample is kept
	// and how much of it is written.
	AuditLogRetentionDays   int   `json:"auditLogRetentionDays"`
	AuditLogRetentionBytes  int64 `json:"auditLogRetentionBytes"`
	AuditLogDailyEventBytes int64 `json:"auditLogDailyEventBytes"`

	// DhcpServerIP and NtpServerIP narrow the two client-protocol pairs the
	// XDP filter admits: the DHCP answer (67 -> 68) and the NTP answer
	// (123 -> 123). Restart-only.
	//
	// A value is an IPv4 address ("169.254.169.253") or a CIDR prefix
	// ("169.254.169.0/24"); empty means the pair is not narrowed, which is
	// what the filter did before these settings existed and what it does on
	// a host whose security group is not open to the internet.
	//
	// The port pair says what the answer looks like, not who sent it, so
	// without a range the filter admits any packet wearing the right ports.
	// Nothing downstream trusts those packets -- a DHCP reply is matched
	// against the lease it answers, and chrony checks the server it asked --
	// but on a host whose group is open to the whole internet that is the
	// last exposure the pair rules leave, and only the operator knows which
	// addresses their own servers answer from.
	//
	// A value that cannot be parsed is an error, and the AC refuses to start
	// on it: an unreadable narrowing that was quietly ignored would leave the
	// pair open while the configuration said it was closed, and a narrowing
	// that was applied wrongly costs the host its DHCP lease -- and with it
	// its address, and with that its reachability.
	DhcpServerIP string `json:"dhcpServerIP"`
	NtpServerIP  string `json:"ntpServerIP"`
}

type RemoteConfig struct {
	Provider  string
	Key       string
	Endpoints []string
	Username  string
	Password  string

	// Optional TLS for the etcd connection. Unset means plaintext, which
	// is what every deployment has today. See nhp/etcd.EtcdConfig for why
	// turning it on matters: the value under Key is the trusted-peer
	// configuration, so whoever can rewrite it on the wire can install
	// their own nhp-server public key as trusted.
	CAFile   string
	CertFile string
	KeyFile  string
}

// acSourceNets parses the two source ranges the XDP filter's client-protocol
// pairs are narrowed to.
//
// An empty value is not an error: it means the pair is not narrowed, which is
// what the filter did before the settings existed. A value that is present
// but unusable is an error, and the caller stops the daemon on it: an
// unreadable narrowing that was quietly ignored would leave the pair open
// while the configuration said it was closed, and a narrowing that was
// applied wrongly costs the host its DHCP lease -- and with it its address,
// and with that its reachability.
//
// The AC stops rather than running unfiltered, which is the direction its
// failures run in: a daemon that is not enforcing is a protected resource
// that is open, and the backstop keeps the port shut until the daemon is
// back.
func acSourceNets(conf *Config) (ebpf.SourceNet, ebpf.SourceNet, error) {
	dhcp, err := ebpf.ParseSourceNet(conf.DhcpServerIP)
	if err != nil {
		return ebpf.SourceNet{}, ebpf.SourceNet{}, fmt.Errorf("invalid DhcpServerIP %q: %w", conf.DhcpServerIP, err)
	}

	ntp, err := ebpf.ParseSourceNet(conf.NtpServerIP)
	if err != nil {
		return ebpf.SourceNet{}, ebpf.SourceNet{}, fmt.Errorf("invalid NtpServerIP %q: %w", conf.NtpServerIP, err)
	}

	return dhcp, ntp, nil
}

type HttpConfig struct {
	EnableHttp     bool
	EnableTLS      bool
	HttpListenPort int
	TLSCertFile    string
	TLSKeyFile     string
}

// Peers is the top-level shape of server.toml. Each entry is one
// logical nhp-server identity (one pubkey) reachable at 1..N instances
// — same schema as nhp-agent's server.toml (see
// nhp/common/clusterconfig). nhp-ac doesn't run a multi-step handshake
// against any single instance, so LoadBalance / StickyInstance are
// loaded but ignored: AOL fan-out broadcasts to every instance for
// failover, not load-balancing.
type Peers struct {
	Servers []*clusterconfig.ClusterConfig
}

// expandServerPeers turns a parsed + normalized cluster list into the
// flat []*core.UdpPeer the rest of nhp-ac consumes. One cluster with N
// Instances becomes N UdpPeer rows sharing a pubkey — that fan-out is
// what lets the AC register (NHP_AOL) with every instance in a
// same-pubkey nhp-server cluster.
//
// The caller is responsible for running clusterconfig.Normalize on the
// input first; this helper trusts that every entry has at least one
// Instances row with a non-zero Port.
func expandServerPeers(clusters []*clusterconfig.ClusterConfig) []*core.UdpPeer {
	out := make([]*core.UdpPeer, 0, len(clusters))
	for _, c := range clusters {
		for _, inst := range c.Instances {
			out = append(out, &core.UdpPeer{
				PubKeyBase64: c.PubKeyBase64,
				Hostname:     inst.Host,
				Ip:           inst.Ip,
				Port:         inst.Port,
				ExpireTime:   c.ExpireTime,
			})
		}
	}
	return out
}

// normalizeAndExpand parses, validates, and flattens the [[Servers]]
// list in one step. Returns (nil, err) on any validation failure so
// callers can fail-close — leaving the running peerMap untouched on
// reload, or refusing to start on initial load.
func normalizeAndExpand(clusters []*clusterconfig.ClusterConfig) ([]*core.UdpPeer, error) {
	if err := clusterconfig.Normalize(clusters, clusterconfig.Options{
		ConsumerLabel: "ac",
		RequireName:   false,
	}, log.Warning); err != nil {
		return nil, err
	}
	return expandServerPeers(clusters), nil
}

func (a *UdpAC) loadBaseConfig() error {
	// config.toml
	fileName := filepath.Join(ExeDirPath, "etc", "config.toml")
	content, err := os.ReadFile(fileName)
	if err != nil {
		log.Error("failed to read base config: %v", err)
	}

	var conf Config
	if unmarshalErr := toml.Unmarshal(content, &conf); unmarshalErr != nil {
		log.Error("failed to unmarshal base config: %v", unmarshalErr)
	}
	if updateErr := a.updateBaseConfig(conf); updateErr != nil {
		// report base config error
		return updateErr
	}

	baseConfigWatch = utils.WatchFile(fileName, func() {
		log.Info("base config: %s has been updated", fileName)
		if content, err = a.loadConfigFile(fileName); err == nil {
			if err = toml.Unmarshal(content, &conf); err == nil {
				_ = a.updateBaseConfig(conf)
			}

		}
	})
	return nil
}

func (a *UdpAC) loadHttpConfig() error {
	// http.toml
	fileName := filepath.Join(ExeDirPath, "etc", "http.toml")
	content, err := os.ReadFile(fileName)
	if err != nil {
		a.setHTTPListenerStatus(nil, "failed")
		log.Critical("AC HTTP listener configuration is unavailable; UDP and network protection remain active: %v", err)
	}

	if err == nil {
		var httpConf HttpConfig
		if unmarshalErr := toml.Unmarshal(content, &httpConf); unmarshalErr != nil {
			if a.httpServer == nil || !a.httpServer.IsRunning() {
				a.setHTTPListenerStatus(nil, "failed")
			}
			log.Critical("failed to unmarshal AC http config, the HTTP listener will not start: %v", unmarshalErr)
		} else if updateErr := a.updateHttpConfig(httpConf); updateErr != nil {
			log.Error("http config was not applied: %v", updateErr)
		}
	}

	var reloadMu sync.Mutex
	httpConfigWatch = utils.WatchFile(fileName, func() {
		// Serialize the read with the apply: timer callbacks can overlap.
		reloadMu.Lock()
		defer reloadMu.Unlock()
		log.Info("http config: %s has been updated", fileName)
		newContent, loadErr := a.loadConfigFile(fileName)
		if loadErr != nil {
			return
		}
		var newConf HttpConfig
		if unmarshalErr := toml.Unmarshal(newContent, &newConf); unmarshalErr != nil {
			log.Error("failed to unmarshal AC http config on reload, keeping the running config: %v", unmarshalErr)
			return
		}
		if updateErr := a.updateHttpConfig(newConf); updateErr != nil {
			log.Error("http config was not applied on reload: %v", updateErr)
		}
	})
	return nil
}

func (a *UdpAC) loadPeers() error {
	// server.toml
	fileName := filepath.Join(ExeDirPath, "etc", "server.toml")
	content, readErr := os.ReadFile(fileName)
	if readErr != nil {
		log.Error("failed to read server peer config: %v", readErr)
	}

	// update
	var peers Peers
	var unmarshalErr error
	if unmarshalErr = toml.Unmarshal(content, &peers); unmarshalErr != nil {
		log.Error("failed to unmarshal server peer config: %v", unmarshalErr)
	}
	expanded, expandErr := normalizeAndExpand(peers.Servers)
	var initialErr error
	if expandErr != nil {
		// Initial load with a malformed file: refuse to start with an
		// empty peerMap. Previously this only logged Critical and fell
		// through; the daemon would come up with zero servers, AOL/AOP
		// fan-out would silently no-op, and the operator would have to
		// chase dropped packets back to a single log line. Propagating
		// the error to the caller turns the failure into a refusal-to-
		// start that's much easier to diagnose. The reload branch
		// below keeps its existing keep-previous-table discipline —
		// that's the right behavior mid-flight when a running
		// process already has a good peer table.
		log.Critical("loadPeers: %v; refusing to start with empty peer table", expandErr)
		initialErr = expandErr
	} else if updateErr := a.updateServerPeers(expanded); updateErr != nil {
		// ignore error
		_ = updateErr
	}

	serverPeerWatch = utils.WatchFile(fileName, func() {
		log.Info("server peer config: %s has been updated", fileName)
		reloadContent, reloadErr := a.loadConfigFile(fileName)
		if reloadErr != nil {
			return
		}
		var reloadPeers Peers
		if uerr := toml.Unmarshal(reloadContent, &reloadPeers); uerr != nil {
			log.Error("failed to unmarshal server peer config on reload: %v", uerr)
			return
		}
		expanded, expandErr := normalizeAndExpand(reloadPeers.Servers)
		if expandErr != nil {
			// Reload: do NOT call updateServerPeers — that
			// would rewrite the live peerMap. Keep the running
			// peer table and let the operator fix the file.
			log.Critical("loadPeers reload: %v; keeping previous peer table", expandErr)
			return
		}
		_ = a.updateServerPeers(expanded)
	})

	return initialErr
}

func (a *UdpAC) updateBaseConfig(conf Config) (err error) {
	utils.CatchPanicThenRun(func() {
		err = errLoadConfig
	})

	if a.config == nil {
		a.config = &conf
		a.log.SetLogLevel(conf.LogLevel)
		return err
	}

	// update
	if a.config.LogLevel != conf.LogLevel {
		log.Info("set base log level to %d", conf.LogLevel)
		a.log.SetLogLevel(conf.LogLevel)
		a.config.LogLevel = conf.LogLevel
	}

	if a.config.DefaultIp != conf.DefaultIp {
		log.Info("set default ip mode to %s", conf.DefaultIp)
		a.config.DefaultIp = conf.DefaultIp
	}

	if a.config.IpPassMode != conf.IpPassMode {
		log.Info("set ip pass mode to %d", conf.IpPassMode)
		a.config.IpPassMode = conf.IpPassMode
	}

	if a.config.DefaultCipherScheme != conf.DefaultCipherScheme {
		log.Info("set default cipher scheme to %d", conf.DefaultCipherScheme)
		a.config.DefaultCipherScheme = conf.DefaultCipherScheme
	}

	return err
}

func (a *UdpAC) updateHttpConfig(httpConf HttpConfig) (err error) {
	a.httpConfigMu.Lock()
	defer a.httpConfigMu.Unlock()
	if a.httpConfigClosed {
		return nil
	}
	utils.CatchPanicThenRun(func() {
		err = errLoadConfig
	})

	// A TLS upgrade retires a running plaintext listener before trying the
	// replacement. A bad certificate must leave no HTTP service behind.
	if httpConf.EnableHttp && httpConf.EnableTLS && a.httpServer != nil &&
		a.httpServer.IsRunning() && !a.httpServer.tlsEnabled {
		a.httpServer.Stop()
		a.httpServer = nil
		a.httpConfig = &httpConf
	}

	// update
	if httpConf.EnableHttp {
		// start http server
		if a.httpServer == nil || !a.httpServer.IsRunning() {
			if a.httpServer != nil {
				// stop old http server
				a.httpServer.Stop()
			}
			hs := &HttpAC{}
			a.httpServer = hs
			err = hs.Start(a, &httpConf)
			if err != nil {
				a.setHTTPListenerStatus(nil, "failed")
				a.httpConfig = &httpConf
				log.Critical("configured AC HTTP listener is unavailable; UDP and network protection remain active and plaintext fallback is disabled: %v", err)
				return err
			}
		}
	} else {
		a.setHTTPListenerStatus(nil, "disabled")
		// stop http server
		if a.httpServer != nil {
			a.httpServer.Stop()
			a.httpServer = nil
		}
	}

	a.httpConfig = &httpConf
	return err
}

func (a *UdpAC) updateServerPeers(peers []*core.UdpPeer) (err error) {
	utils.CatchPanicThenRun(func() {
		err = errLoadConfig
	})

	// One [[Servers]] entry may have N endpoints sharing a pubkey, so the
	// AC-side map is keyed by (pubkey, addr) to keep each endpoint distinct.
	// The device's peerMap is still keyed by pubkey alone (which is fine — its
	// only job is gating "is this pubkey in the whitelist?"; per-connection
	// state lives on ConnectionData since commit A). We collapse to a set of
	// pubkeys for the device add/remove diff.
	serverPeerMap := make(map[string]*core.UdpPeer, len(peers))
	pubKeyPresent := make(map[string]struct{})
	for _, p := range peers {
		p.Type = core.NHP_SERVER
		a.device.AddPeer(p)
		serverPeerMap[endpointKey(p)] = p
		pubKeyPresent[p.PublicKeyBase64()] = struct{}{}
	}

	a.serverPeerMutex.Lock()
	defer a.serverPeerMutex.Unlock()

	// a.config.Servers must be assigned under the same mutex that
	// guards a.serverPeerMap because the file/etcd watcher path
	// triggers this function concurrently with Start()'s eBPF init
	// loop (udpac.go: "if a.config.FilterMode == FilterMode_EBPFXDP")
	// and with any external GetConfig() reader. Before this lock
	// moved, the assignment raced with that loop and the race detector
	// would flag a write/read collision under any reload pressure.
	a.config.Servers = peers

	// Remove from device any pubkey that no longer appears in the new config.
	// Iterate the old map to find pubkeys that have fully disappeared.
	oldPubKeys := make(map[string]struct{})
	for _, oldPeer := range a.serverPeerMap {
		oldPubKeys[oldPeer.PublicKeyBase64()] = struct{}{}
	}
	for pubKey := range oldPubKeys {
		if _, stillPresent := pubKeyPresent[pubKey]; !stillPresent {
			a.device.RemovePeer(pubKey)
		}
	}
	a.serverPeerMap = serverPeerMap

	return err
}

// endpointKey is the AC-internal map key for a server peer. It must keep
// same-pubkey peers at different addresses distinct, so the discovery
// fan-out launches one routine per (pubkey, addr).
//
// Hostname is part of the key because legacy entries that use only
// Hostname (no Ip) leave p.Ip empty, so two same-pubkey entries with
// different hostnames would otherwise collide on "pk|:port" and one
// would silently overwrite the other in serverPeerMap — meaning AOL
// fan-out skips one of the instances. Including Hostname keeps each
// instance distinct until the hostname is resolved.
func endpointKey(p *core.UdpPeer) string {
	return "pk=" + p.PublicKeyBase64() +
		"|host=" + p.Hostname +
		"|ip=" + p.Ip +
		":" + strconv.Itoa(p.Port)
}
func (a *UdpAC) loadConfigFile(file string) (content []byte, err error) {
	utils.CatchPanicThenRun(func() {
		err = errLoadConfig
	})
	content, err = os.ReadFile(file)
	if err != nil {
		log.Error("failed to read base config: %v", err)
	}
	return
}

// resolveRemoteConfigPath makes a relative TLS file path relative to the
// install directory, the way xdpConfigFileName and the audit ledger do.
//
// remote.toml is read from ExeDirPath/etc, so an operator who writes
// "etc/etcd-ca.pem" there means the file next to it. Passed through
// unchanged it would resolve against the process's working directory
// instead, and a daemon started by systemd without WorkingDirectory=, or
// in a container, would refuse to start on a path that looks right.
func resolveRemoteConfigPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(ExeDirPath, p)
}

func (a *UdpAC) initRemoteConn() error {
	// remote.toml
	fileName := filepath.Join(ExeDirPath, "etc", "remote.toml")

	_, e := os.Stat(fileName)
	if os.IsNotExist(e) {
		//remote.toml file not found,use local config
		return nil
	}

	content, err := os.ReadFile(fileName)
	if err != nil {
		log.Error("failed to read remote config: %v", err)
		return err
	}

	var conf RemoteConfig
	if err = toml.Unmarshal(content, &conf); err != nil {
		log.Error("failed to unmarshal remote config: %v", err)
		return err
	}

	if strings.EqualFold(conf.Provider, "etcd") {
		if len(conf.Endpoints) == 0 {
			log.Error("remote config has no endpoints,open nhp server will startup with local configuration")
			return nil
		}

		if len(conf.Key) == 0 {
			log.Error("remote config has no key,open nhp server will startup with local configuration")
			return nil
		}

		a.etcdConn = &etcd.EtcdConn{
			Endpoints: conf.Endpoints,
			Username:  conf.Username,
			Password:  conf.Password,
			Key:       conf.Key,
			CAFile:    resolveRemoteConfigPath(conf.CAFile),
			CertFile:  resolveRemoteConfigPath(conf.CertFile),
			KeyFile:   resolveRemoteConfigPath(conf.KeyFile),
		}

		err = a.etcdConn.InitClient()
		return err
	} else {
		return errors.New("unknown remote provider")
	}

}

func (a *UdpAC) loadRemoteConfig() error {
	getValue := a.etcdConn.GetValue
	if a.getRemoteValue != nil {
		getValue = a.getRemoteValue
	}
	value, err := getValue()
	if err != nil {
		return err
	}
	//base config has been loaded and no secondary loading is required
	if err = a.updateEtcdConfig(value, false); err != nil {
		return err
	}

	go a.etcdConn.WatchValue(func(val []byte) {
		a.remoteConfigUpdateMutex.Lock()
		defer a.remoteConfigUpdateMutex.Unlock()
		_ = a.updateEtcdConfig(val, true)
	})

	return nil
}

func (a *UdpAC) loadRemoteBaseConfig() error {
	var acEtcdConfig ACEtcdConfig
	value, err := a.etcdConn.GetValue()
	if err != nil {
		return err
	}
	if err = toml.Unmarshal(value, &acEtcdConfig); err != nil {
		log.Error("failed to unmarshal remote config: %v", err)
		return err
	}

	err = a.updateBaseConfig(acEtcdConfig.BaseConfig)
	return err
}

func (a *UdpAC) updateEtcdConfig(content []byte, baseLoad bool) (err error) {
	var acEtcdConfig ACEtcdConfig
	if err = toml.Unmarshal(content, &acEtcdConfig); err != nil {
		log.Error("failed to unmarshal remote config: %v", err)
		return err
	}

	if baseLoad {
		_ = a.updateBaseConfig(acEtcdConfig.BaseConfig)
	}

	if httpErr := a.updateHttpConfig(acEtcdConfig.HttpConfig); httpErr != nil {
		log.Error("remote HTTP config was not applied: %v", httpErr)
	}
	expanded, expandErr := normalizeAndExpand(acEtcdConfig.Servers)
	if expandErr != nil {
		// baseLoad==false is the initial load (loadRemoteConfig); ==true is
		// a watch-triggered reload.
		if !baseLoad {
			// Initial load must fail-close, mirroring the file path's
			// loadPeers (config.go refuses to Start() on an empty/invalid
			// peer table). Returning the error propagates through
			// loadRemoteConfig so Start() aborts instead of booting an
			// etcd-backed AC with an empty peer table that silently
			// no-ops AOL/AOP fan-out.
			log.Critical("updateEtcdConfig: initial load failed: %v; refusing to start", expandErr)
			return expandErr
		}
		// Reload: keep the running peer table rather than swap in a config
		// that would silently drop a cluster from peerMap.
		log.Critical("updateEtcdConfig: %v; keeping previous peer table", expandErr)
		return nil
	}
	_ = a.updateServerPeers(expanded)
	return
}

func (a *UdpAC) IpPassMode() int {
	return a.config.IpPassMode
}

func (a *UdpAC) StopConfigWatch() {
	if baseConfigWatch != nil {
		baseConfigWatch.Close()
	}
	if httpConfigWatch != nil {
		httpConfigWatch.Close()
	}
	if serverPeerWatch != nil {
		serverPeerWatch.Close()
	}
}
