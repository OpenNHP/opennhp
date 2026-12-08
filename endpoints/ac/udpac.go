package ac

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenNHP/opennhp/nhp/etcd"

	ebpflocal "github.com/OpenNHP/opennhp/endpoints/ac/ebpf"
	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/keystore"
	"github.com/OpenNHP/opennhp/nhp/log"
	"github.com/OpenNHP/opennhp/nhp/metrics"
	"github.com/OpenNHP/opennhp/nhp/utils"
	"github.com/OpenNHP/opennhp/nhp/utils/ebpf"
	"github.com/OpenNHP/opennhp/nhp/version"
)

var (
	ExeDirPath string
)

// The XDP loader and its cleanup, as variables so tests can stand in for them:
// the real loader needs Linux and root.
var (
	ebpfEngineLoad  = ebpflocal.EbpfEngineLoad
	cleanupBPFFiles = ebpflocal.CleanupBPFFiles
)

type UdpAC struct {
	config     *Config
	httpConfig *HttpConfig
	iptables   *utils.IPTables
	ipset      *utils.IPSet

	stats struct {
		totalRecvBytes uint64
		totalSendBytes uint64
	}

	log *log.Logger

	remoteConnectionMutex sync.Mutex
	remoteConnectionMap   map[string]*UdpConn // indexed by remote UDP address

	serverPeerMutex sync.Mutex
	serverPeerMap   map[string]*core.UdpPeer // indexed by server's public key

	tokenStore *common.TokenStore[*AccessEntry]
	// aopReplay rejects a byte-identical NHP_AOP replay even when it arrives on
	// a fresh UDP connection, where per-connection timestamp state is empty.
	aopReplay *aopReplayCache

	device           *core.Device
	httpServer       *HttpAC
	httpConfigMu     sync.Mutex // serialize local and remote HTTP config reloads
	httpConfigClosed bool       // guarded by httpConfigMu; blocks late watcher callbacks on Stop
	// disabled, running, or failed; independent of UDP liveness.
	httpListenerState atomic.Value // httpListenerHealth
	wg                sync.WaitGroup
	running           atomic.Bool

	startTime       time.Time
	metrics         *acMetrics
	metricsEndpoint *metrics.Endpoint
	healthy         atomic.Bool // gates /healthz: true from Start until Stop

	signals struct {
		stop             chan struct{}
		serverMapUpdated chan struct{}
	}

	recvMsgCh <-chan *core.PacketParserData
	sendMsgCh chan *core.MsgData
	// etcd client
	etcdConn *etcd.EtcdConn
	// getRemoteValue overrides etcdConn.GetValue for the initial load; tests only.
	getRemoteValue func() ([]byte, error)
	// serverLossReported keeps the fail-closed notice to one line per
	// outage; the discovery check runs every few seconds. Cleared when a
	// server answers again, so a later outage is reported again.
	serverLossReported atomic.Bool
	// noServersReported keeps the "no servers configured" notice to one
	// line; the discovery check runs every few seconds.
	noServersReported       atomic.Bool
	remoteConfigUpdateMutex sync.Mutex
}

type UdpConn struct {
	ConnData     *core.ConnectionData
	netConn      *net.UDPConn
	connected    atomic.Bool
	externalAddr string
}

func (c *UdpConn) Close() {
	if c.netConn != nil {
		c.netConn.Close()
		c.ConnData.Close()
	}
}

/*
dirPath: the path of app or shared library entry point
logLevel: 0: silent, 1: error, 2: info, 3: debug, 4: verbose
*/
func (a *UdpAC) Start(dirPath string, logLevel int) (err error) {
	a.startTime = time.Now()
	common.ExeDirPath = dirPath
	ExeDirPath = dirPath
	// init logger
	a.log = log.NewLogger("NHP-AC", logLevel, filepath.Join(ExeDirPath, "logs"), "ac")
	log.SetGlobalLogger(a.log)

	log.Info("=========================================================")
	log.Info("=== NHP-AC %s started                              ===", version.Version)
	log.Info("=== REVISION %s ===", version.CommitId)
	log.Info("=== RELEASE %s                       ===", version.BuildTime)
	log.Info("=========================================================")

	// load remote config,init etcd client
	err = a.initRemoteConn()
	if err != nil {
		return fmt.Errorf("initialize remote configuration: %w", err)
	}
	// A failed Start has no normal Stop; release the persistent etcd client.
	var xdpLoaded bool
	defer func() {
		if err == nil {
			return
		}
		if a.etcdConn != nil {
			a.etcdConn.Close()
		}
		// The CLI only defers the eBPF cleanup after Start succeeds, so a
		// loaded XDP program would otherwise stay attached and pinned.
		if xdpLoaded {
			cleanupBPFFiles()
		}
		// The initial config load may already have started the HTTP knock
		// listener and the file watchers; nothing else stops them.
		if a.httpServer != nil {
			a.httpServer.Stop()
		}
		a.StopConfigWatch()
	}()
	if a.etcdConn == nil {
		// init config
		err = a.loadBaseConfig()
	} else {
		// nhp ac base config must be loaded first.
		err = a.loadRemoteBaseConfig()
	}
	if err != nil {
		return err
	}

	switch a.config.FilterMode {
	case FilterMode_IPTABLES:
		a.iptables, err = utils.NewIPTables()
		if err != nil {
			log.Error("iptables command not found")
			return
		}

		// Remove any 0.0.0.0/0 ACCEPT rules a previous run left behind.
		//
		// AcceptInputMode is in-memory and starts false, so it records what
		// this process did, not what is in the kernel. An AC that had
		// opened the filter and was then killed uncleanly never ran its
		// deferred ResetAllInput, and those rules outlive it; on the next
		// start ResetAllInput returns early on the false flag and, while
		// the servers are still unreachable, nothing else touches them. An
		// operator who has just set FailCloseOnServerLoss would be running
		// a host that is still wide open while the daemon reports a closed
		// posture. Deleting an absent rule is not an error, so this is
		// unconditional.
		a.iptables.ClearStaleAcceptAllInput()

		a.ipset, err = utils.NewIPSet(false)
		if err != nil {
			log.Error("ipset command not found")
			return
		}
	case FilterMode_EBPFXDP:
		// The two source ranges are parsed before anything is loaded, and an
		// unparsable one stops the daemon. It is not ignored, because an
		// ignored narrowing leaves the pair open while the configuration
		// says it is closed -- and it is not applied blindly, because a
		// narrowing that is wrong in the other direction costs the host its
		// DHCP lease, and with it its address.
		dhcpSource, ntpSource, sourceErr := acSourceNets(a.config)
		if sourceErr != nil {
			log.Error("%v", sourceErr)
			return sourceErr
		}

		err = ebpfEngineLoad(dirPath, logLevel, a.config.ACId, ebpflocal.LoadOptions{
			DisableIPv6Filter:       a.config.DisableIPv6Filter,
			AuditLogRetentionDays:   a.config.AuditLogRetentionDays,
			AuditLogRetentionBytes:  a.config.AuditLogRetentionBytes,
			AuditLogDailyEventBytes: a.config.AuditLogDailyEventBytes,
			DhcpSource:              dhcpSource,
			NtpSource:               ntpSource,
		})
		if err != nil {
			return err
		}
		xdpLoaded = true
	default:
		log.Error("[HandleAccessControl] unsupported FilterMode: %d (expected 0=IPTABLES or 1=EBPFXDP)", a.config.FilterMode)
		return
	}

	prk, sealed, err := keystore.ResolvePrivateKeyAuto(a.config.PrivateKeyBase64)
	if err != nil {
		log.Error("private key parse error %v\n", err)
		return fmt.Errorf("private key parse error %v", err)
	}
	if sealed {
		log.Info("AC private key is sealed; unsealed at startup with the configured passphrase")
		if path, mode, permissive := keystore.PassphraseFilePermissive(); permissive {
			log.Warning("passphrase file %s is mode %o — restrict it to 0600", path, mode)
		}
	}

	a.metrics = newACMetrics(a, a.startTime)

	// Keep NewDevice(t, prk, nil) so defaultDeviceOptions(NHP_AC) stays the
	// single source of truth for the device's security posture (it disables
	// agent peer validation for AC), then layer the dropped-packet
	// observation hook on top via read-modify-write.
	a.device = core.NewDevice(core.NHP_AC, prk, nil)
	if a.device == nil {
		log.Critical("failed to create device %v\n", err)
		return fmt.Errorf("failed to create device %v", err)
	}
	acOpt := a.device.GetOption()
	acOpt.OnPacketDropped = func(stage string) { a.metrics.recordDroppedPacket(stage) }
	a.device.SetOption(acOpt)

	a.remoteConnectionMap = make(map[string]*UdpConn)
	a.serverPeerMap = make(map[string]*core.UdpPeer)
	a.tokenStore = common.NewTokenStore[*AccessEntry]()
	if a.config.AOPRecvStalenessSeconds < 0 || a.config.AOPRecvStalenessSeconds > core.DefaultRecvStalenessFloorSeconds {
		return fmt.Errorf("AOPRecvStalenessSeconds must be between 0 and %d, got %d", core.DefaultRecvStalenessFloorSeconds, a.config.AOPRecvStalenessSeconds)
	}
	options := a.device.GetOption()
	options.AOPRecvStalenessSeconds = a.config.AOPRecvStalenessSeconds
	a.device.SetOption(options)
	if a.config.AOPReplayCacheEntries < 0 || a.config.AOPReplayCacheEntries > aopReplayCacheMaxSize {
		return fmt.Errorf("AOPReplayCacheEntries must be between 0 and %d, got %d", aopReplayCacheMaxSize, a.config.AOPReplayCacheEntries)
	}
	entries := a.config.AOPReplayCacheEntries
	if entries == 0 {
		entries = aopReplayCacheSize
	}
	a.aopReplay = newAOPReplayCacheWithParams(entries, aopReplayCacheTTL)

	if err = a.loadInitialConfig(); err != nil {
		return err
	}

	if a.config.FilterMode == FilterMode_EBPFXDP {
		// Snapshot the expanded peer list under serverPeerMutex so we
		// don't race the file/etcd watcher path that rewrites
		// a.config.Servers on reload (see config.go: updateServerPeers).
		// Keep the lock window minimal — copy the slice header, release,
		// then issue eBPF syscalls outside the lock so a slow kernel
		// syscall can't block a pending reload.
		a.serverPeerMutex.Lock()
		servers := make([]*core.UdpPeer, len(a.config.Servers))
		copy(servers, a.config.Servers)
		a.serverPeerMutex.Unlock()
		for _, server := range servers {
			// XDP rules key on the source IP; instances configured
			// with a DNS-only Host (Ip == "" — legitimate under the
			// new schema, see clusterconfig.Normalize) have nothing
			// to install at startup. Skip with a log line instead of
			// silently writing SrcIP="" into eBPF, which would either
			// be rejected by the kernel or — worse — match every
			// source. A host-only instance can still receive traffic
			// once it's resolved on the data path; this loop only
			// handles the boot-time static rule.
			if server.Ip == "" {
				log.Info("[EbpfRuleAdd] skipping peer %s: instance has no static Ip (Host=%q); add an Ip field to install a boot-time XDP rule",
					server.PublicKeyBase64(), server.Hostname)
				continue
			}
			ebpfHashStr := ebpf.EbpfRuleParams{
				SrcIP: server.Ip,
				DstIP: a.config.DefaultIp,
			}
			log.Info("server ip is %s", server.Ip)
			err = ebpf.EbpfRuleAdd(2, ebpfHashStr, 31536000)
			if err != nil {
				log.Error("[EbpfRuleAdd] add ebpf src: %s dst: %s, error: %v", ebpfHashStr.SrcIP, ebpfHashStr.DstIP, err)
				continue
			}
		}
	}

	a.signals.stop = make(chan struct{})
	a.signals.serverMapUpdated = make(chan struct{}, 1)

	a.recvMsgCh = a.device.DecryptedMsgQueue
	a.sendMsgCh = make(chan *core.MsgData, core.SendQueueSize)

	// start device routines
	a.device.Start()

	// start ac routines
	a.wg.Add(4)
	go a.tokenStore.RunRefreshRoutine(&a.wg, a.signals.stop, TokenStoreRefreshInterval)
	go a.sendMessageRoutine()
	go a.recvMessageRoutine()
	go a.maintainServerConnectionRoutine()

	a.running.Store(true)

	// opt-in Prometheus /metrics + /healthz endpoint, loopback by default.
	// Started after running=true so /healthz never reports "stopping" while
	// the daemon is coming up. StartEndpoint returns (nil,nil) when disabled.
	a.healthy.Store(true)
	ep, mErr := metrics.StartEndpoint(a.config.Metrics, metrics.EndpointOptions{
		Registry:           a.metrics.registry,
		Uptime:             func() time.Duration { return time.Since(a.startTime) },
		IsRunning:          a.healthy.Load,
		HTTPListenerStatus: a.httpListenerStatus,
		DefaultPort:        defaultACMetricsPort,
		OnListening:        func(addr string) { log.Info("[Metrics] endpoint listening on http://%s (/metrics, /healthz)", addr) },
		OnServeError:       func(e error) { log.Error("[Metrics] endpoint stopped unexpectedly: %v", e) },
		OnRenderError:      func(e error) { log.Error("[Metrics] failed to render exposition: %v", e) },
		OnInsecureBind: func(ip string) {
			log.Critical("[Metrics] ListenIp %s is not loopback — /metrics and /healthz will be reachable off-host, unauthenticated, and self-identifying via the nhp_ac_* series", ip)
		},
	})
	if mErr != nil {
		log.Error("[Metrics] endpoint disabled — failed to start: %v", mErr)
	}
	a.metricsEndpoint = ep

	return nil
}

// loadInitialConfig loads the server peers (and the HTTP config) at startup.
// An error means the peer table is empty or invalid, and Start must refuse to
// run: the daemon would otherwise drop all AOL/AOP traffic without any hint.
// Reloads keep the previous peer table on a parse error; that is right once a
// good table is live.
func (a *UdpAC) loadInitialConfig() error {
	if a.etcdConn != nil {
		if err := a.loadRemoteConfig(); err != nil {
			return fmt.Errorf("remote config invalid on initial load: %w", err)
		}
		return nil
	}
	// load http config and turn on http server if needed
	_ = a.loadHttpConfig()

	if err := a.loadPeers(); err != nil {
		return fmt.Errorf("server peer config invalid on initial load: %w", err)
	}
	return nil
}

func (ac *UdpAC) Stop() {
	ac.running.Store(false)
	ac.healthy.Store(false)
	close(ac.signals.stop)
	ac.metricsEndpoint.Stop()
	if ac.etcdConn != nil {
		ac.etcdConn.Close()
	}
	ac.StopConfigWatch()
	ac.httpConfigMu.Lock()
	ac.httpConfigClosed = true
	if ac.httpServer != nil {
		ac.httpServer.Stop()
	}
	ac.httpConfigMu.Unlock()
	ac.device.Stop()
	ac.wg.Wait()
	close(ac.sendMsgCh)
	close(ac.signals.serverMapUpdated)

	log.Info("==========================")
	log.Info("=== NHP-AC stopped ===")
	log.Info("==========================")
	ac.log.Close()
	if ebpflocal.DenyLogger != nil {
		ebpflocal.DenyLogger.Close()
	}
	if ebpflocal.AcLogger != nil {
		ebpflocal.AcLogger.Close()
	}
}

func (a *UdpAC) IsRunning() bool {
	return a.running.Load()
}

func (a *UdpAC) httpListenerStatus() string {
	if state := a.httpListenerState.Load(); state != nil {
		return state.(httpListenerHealth).status
	}
	return "disabled"
}

type httpListenerHealth struct {
	owner  *HttpAC
	status string
}

func (a *UdpAC) setHTTPListenerStatus(owner *HttpAC, status string) {
	a.httpListenerState.Store(httpListenerHealth{owner: owner, status: status})
}

func (a *UdpAC) markHTTPListenerFailed(owner *HttpAC) bool {
	value := a.httpListenerState.Load()
	if value == nil {
		return false
	}
	old := value.(httpListenerHealth)
	if old.owner == owner && old.status == "running" {
		return a.httpListenerState.CompareAndSwap(old, httpListenerHealth{owner: owner, status: "failed"})
	}
	return false
}

func (a *UdpAC) newConnection(addr *net.UDPAddr) (conn *UdpConn) {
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

	// start connection receive routine
	conn.ConnData.Add(1)
	go a.recvPacketRoutine(conn)

	return conn
}

func (a *UdpAC) sendMessageRoutine() {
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

func (a *UdpAC) SendPacket(pkt *core.Packet, conn *UdpConn) (n int, err error) {
	defer func() {
		atomic.AddUint64(&a.stats.totalSendBytes, uint64(n))
		atomic.StoreInt64(&conn.ConnData.LastLocalSendTime, time.Now().UnixNano())

		if !pkt.KeepAfterSend {
			a.device.ReleasePoolPacket(pkt)
		}
	}()

	pktType := core.HeaderTypeToString(pkt.HeaderType)
	//log.Debug("Send [%s] packet (%s -> %s): %+v", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), pkt.Content)
	log.Info("Send [%s] packet (%s -> %s), %d bytes", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), len(pkt.Content))
	log.Evaluate("Send [%s] packet (%s -> %s, %d bytes)", pktType, conn.ConnData.LocalAddr.String(), conn.ConnData.RemoteAddr.String(), len(pkt.Content))
	return conn.netConn.Write(pkt.Content)
}

func (a *UdpAC) recvPacketRoutine(conn *UdpConn) {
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
			a.metrics.recordDroppedPacket("too_short")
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
			a.metrics.recordDroppedPacket("precheck")
			log.Warning("Receive [%s] packet (%s -> %s), precheck error: %v", msgType, addrStr, conn.ConnData.LocalAddr.String(), err)
			log.Evaluate("Receive [%s] packet (%s -> %s) precheck error: %v", msgType, addrStr, conn.ConnData.LocalAddr.String(), err)
			continue
		}

		atomic.StoreInt64(&conn.ConnData.LastLocalRecvTime, time.Now().UnixNano())

		conn.ConnData.ForwardInboundPacket(pkt)
	}
}

func (a *UdpAC) connectionRoutine(conn *UdpConn) {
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

func (a *UdpAC) recvMessageRoutine() {
	defer a.wg.Done()
	defer log.Info("recvMessageRoutine stopped")

	log.Info("recvMessageRoutine started")

	for {
		select {
		case <-a.signals.stop:
			return

		case ppd, ok := <-a.recvMsgCh:
			if !ok {
				return
			}
			if ppd == nil {
				continue
			}

			a.metrics.recordMessageReceived(core.HeaderTypeToString(ppd.HeaderType))

			switch ppd.HeaderType {
			case core.NHP_AOP:
				// deal with NHP_AOP message
				p := ppd
				a.wg.Add(1)
				go a.runUDPHandler(p.HeaderType, func() {
					if err := a.HandleUdpACOperations(p); err != nil &&
						!errors.Is(err, common.ErrACDuplicateTransaction) &&
						!errors.Is(err, common.ErrACMissingPeerPubkey) {
						log.Error("HandleUdpACOperations failed: %v", err)
					}
				})
			}
		}
	}
}

// runUDPHandler contains panics from input-driven handler goroutines. A
// malformed packet or an unexpected nil in one handler must drop that request,
// not terminate the entire access-controller process.
func (a *UdpAC) runUDPHandler(headerType int, handler func()) {
	defer a.wg.Done()
	defer a.recoverUDPHandler(headerType)
	handler()
}

func (a *UdpAC) recoverUDPHandler(headerType int) {
	if recovered := recover(); recovered != nil {
		acID := "unknown"
		if a != nil && a.config != nil && a.config.ACId != "" {
			acID = a.config.ACId
		}
		log.Error("ac(%s)[%s] UDP handler panic recovered: %v\n%s",
			acID, core.HeaderTypeToString(headerType), recovered, debug.Stack())
	}
}

// keep interaction between ac and server in certain time interval to keep outwards ip path active
func (a *UdpAC) maintainServerConnectionRoutine() {
	defer a.wg.Done()
	defer log.Info("maintainServerConnectionRoutine stopped")

	log.Info("maintainServerConnectionRoutine started")

	// reset iptables before exiting
	if a.config.FilterMode == FilterMode_IPTABLES {
		defer a.iptables.ResetAllInput()
	}

	var discoveryRoutineWg sync.WaitGroup
	defer discoveryRoutineWg.Wait()

	for {
		// make a local copy of servers then iterate because next operations are time consuming (too long to use locked iteration)
		a.serverPeerMutex.Lock()
		var serverCount int32 = int32(len(a.serverPeerMap))
		discoveryQuitArr := make([]chan struct{}, 0, serverCount)
		discoveryFailStatusArr := make([]*int32, 0, serverCount)

		for _, server := range a.serverPeerMap {
			// launch discovery routine for each server
			fail := new(int32)
			discoveryFailStatusArr = append(discoveryFailStatusArr, fail)
			quit := make(chan struct{})
			discoveryQuitArr = append(discoveryQuitArr, quit)

			discoveryRoutineWg.Add(1)
			go a.serverDiscovery(server, &discoveryRoutineWg, fail, quit)
		}
		a.serverPeerMutex.Unlock()

		// check whether all server discovery failed.
		// If so, open all blocked input
		quitCheck := make(chan struct{})
		discoveryQuitArr = append(discoveryQuitArr, quitCheck)
		discoveryRoutineWg.Add(1)
		go func() {
			defer discoveryRoutineWg.Done()

			for {
				select {
				case <-a.signals.stop:
					return
				case <-quitCheck:
					return
				case <-time.After(MinialServerDiscoveryInterval * time.Second):
					var totalFail int32
					for _, status := range discoveryFailStatusArr {
						totalFail += atomic.LoadInt32(status)
					}

					if len(discoveryFailStatusArr) == 0 {
						// No servers configured at all. "every configured
						// server is unreachable" is vacuously true here,
						// and the arithmetic below treats it that way --
						// which in fail-open mode opened INPUT and FORWARD
						// on a host that was never given a control plane.
						// Say so instead, once, and change nothing.
						a.logNoServersConfigured()
					} else if totalFail < int32(len(discoveryFailStatusArr)) {
						a.serverLossReported.Store(false)
						if a.config.FilterMode == FilterMode_IPTABLES {
							a.iptables.ResetAllInput()
						}
					} else {
						a.onAllServersLost()
					}
				}
			}
		}()

		select {
		case <-a.signals.stop:
			return
		case _, ok := <-a.signals.serverMapUpdated:
			if !ok {
				return
			}
			// stop all current discovery routines
			for _, q := range discoveryQuitArr {
				close(q)
			}
			// continue and restart with new server discovery cycle
		}
	}
}

func (a *UdpAC) serverDiscovery(server *core.UdpPeer, discoveryRoutineWg *sync.WaitGroup, serverFailCount *int32, quit <-chan struct{}) {
	defer discoveryRoutineWg.Done()

	acId := a.config.ACId
	sendAddr := server.SendAddr()
	if sendAddr == nil {
		log.Error("Cannot connect to nil server address")
		return
	}

	addrStr := sendAddr.String()

	defer log.Info("server discovery sub-routine at %s stopped", addrStr)
	log.Info("server discovery sub-routine at %s started", addrStr)

	var failCount int

	for {
		var lastSendTime int64
		var lastRecvTime int64
		var connected bool

		// find whether connection is already connected
		a.remoteConnectionMutex.Lock()
		conn, found := a.remoteConnectionMap[addrStr]
		a.remoteConnectionMutex.Unlock()

		if found {
			// connection based timing
			lastSendTime = atomic.LoadInt64(&conn.ConnData.LastLocalSendTime)
			lastRecvTime = atomic.LoadInt64(&conn.ConnData.LastLocalRecvTime)
			connected = conn.connected.Load()
		} else {
			// peer based timing
			conn = nil
			lastSendTime = server.LastSendTime()
			lastRecvTime = server.LastRecvTime()
		}

		currTime := time.Now().UnixNano()
		peerPbk := server.PublicKey()

		// when a server is not connected, try to connect in every ACLocalTransactionResponseTimeoutMs
		// when a server is connected when ServerConnectionInterval is reached since last receive, try resend NHP_AOL for maintaining server connection
		if !connected || (currTime-lastRecvTime) > int64(ReportToServerInterval*time.Second) {
			// send NHP_AOL message to server
			aolMsg := &common.ACOnlineMsg{
				ACId:          acId,
				AuthServiceId: a.config.AuthServiceId,
				ResourceIds:   a.config.ResourceIds,
			}
			aolBytes, _ := json.Marshal(aolMsg)

			aolMd := &core.MsgData{
				RemoteAddr:    sendAddr.(*net.UDPAddr),
				HeaderType:    core.NHP_AOL,
				CipherScheme:  a.config.DefaultCipherScheme,
				TransactionId: a.device.NextCounterIndex(),
				Compress:      true,
				PeerPk:        peerPbk,
				Message:       aolBytes,
				ResponseMsgCh: make(chan *core.PacketParserData),
			}

			if !a.IsRunning() {
				log.Error("ac(%s#%d)[ACOnline] MsgData channel closed or being closed, skip sending", acId, aolMd.TransactionId)
				return
			}

			a.sendMsgCh <- aolMd // create new connection
			server.UpdateSend(currTime)

			// block until transaction completes or timeouts
			ppd := <-aolMd.ResponseMsgCh
			close(aolMd.ResponseMsgCh)

			var err error
			func() {
				defer func() {
					if err != nil {
						if conn != nil {
							conn.connected.Store(false)
						}

						failCount += 1
						if failCount%ServerDiscoveryRetryBeforeFail == 0 {
							atomic.StoreInt32(serverFailCount, 1)
							// remove failed connection. The map lookup can race
							// with another teardown path that already removed
							// the entry; conn==nil is the legitimate "already
							// gone" signal and Close() must be skipped to
							// avoid a nil deref.
							a.remoteConnectionMutex.Lock()
							conn = a.remoteConnectionMap[addrStr]
							if conn != nil {
								log.Info("server discovery failed, close local connection: %s", conn.ConnData.LocalAddr.String())
								delete(a.remoteConnectionMap, addrStr)
							}
							a.remoteConnectionMutex.Unlock()
							if conn != nil {
								conn.Close()
							}
						}
						log.Error("ac(%s#%d)[ACOnline] reporting to server %s failed", acId, aolMd.TransactionId, addrStr)
					}

				}()

				if ppd.Error != nil {
					log.Error("ac(%s#%d)[ACOnline] failed to receive response from server %s: %v", acId, aolMd.TransactionId, addrStr, ppd.Error)
					err = ppd.Error
					return
				}

				if ppd.HeaderType != core.NHP_AAK {
					log.Error("ac(%s#%d)[ACOnline] response from server %s has wrong type: %s", acId, aolMd.TransactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType))
					err = common.ErrTransactionRepliedWithWrongType
					return
				}

				aakMsg := &common.ServerACAckMsg{}
				err = json.Unmarshal(ppd.BodyMessage, aakMsg)
				if err != nil {
					log.Error("ac(%s#%d)[HandleACAck] failed to parse %s message: %v", acId, ppd.SenderTrxId, core.HeaderTypeToString(ppd.HeaderType), err)
					return
				}

				// server discovery succeeded
				failCount = 0
				atomic.StoreInt32(serverFailCount, 0)
				a.remoteConnectionMutex.Lock()
				conn = a.remoteConnectionMap[addrStr] // conn must be available at this point
				conn.connected.Store(true)
				conn.externalAddr = aakMsg.ACAddr
				a.remoteConnectionMutex.Unlock()
				log.Info("ac(%s#%d)[ACOnline] succeed. ac external address is %s, replied by server %s", acId, aolMd.TransactionId, aakMsg.ACAddr, addrStr)
			}()

		} else if connected {
			if (currTime - lastSendTime) > int64(ServerKeepaliveInterval*time.Second) {
				// send NHP_KPL to server if no send happens within ServerKeepaliveInterval
				md := &core.MsgData{
					RemoteAddr:   sendAddr.(*net.UDPAddr),
					HeaderType:   core.NHP_KPL,
					CipherScheme: a.config.DefaultCipherScheme,
					//PeerPk:        peerPbk, // pubkey not needed
					TransactionId: a.device.NextCounterIndex(),
				}

				a.sendMsgCh <- md // send NHP_KPL to server via existing connection
				server.UpdateSend(currTime)
			}
		}

		select {
		case <-a.signals.stop:
			return
		case <-quit:
			return
		case <-time.After(MinialServerDiscoveryInterval * time.Second):
			// wait for ServerConnectionDiscoveryInterval
		}
	}
}

// AddServerPeer registers one server endpoint with the AC. Multiple calls with
// the same pubkey but different (Ip, Port) co-exist — each addressable
// instance is tracked separately so the discovery routine can fan AOL out to
// all of them.
func (a *UdpAC) AddServerPeer(server *core.UdpPeer) {
	if server.DeviceType() == core.NHP_SERVER {
		a.device.AddPeer(server)

		a.serverPeerMutex.Lock()
		a.serverPeerMap[endpointKey(server)] = server
		a.serverPeerMutex.Unlock()

		// renew server connection cycle
		if len(a.signals.serverMapUpdated) == 0 {
			a.signals.serverMapUpdated <- struct{}{}
		}
	}
}

// RemoveServerPeer removes one specific server endpoint by its endpointKey.
// Other endpoints sharing the same pubkey are unaffected; the device-level
// peer entry is removed only when the last endpoint for that pubkey is gone.
func (a *UdpAC) RemoveServerPeer(serverEndpointKey string) {
	a.serverPeerMutex.Lock()
	removed, present := a.serverPeerMap[serverEndpointKey]
	if present {
		delete(a.serverPeerMap, serverEndpointKey)
	}
	// Did any other endpoint with the same pubkey remain?
	var pubKeyStillUsed bool
	if removed != nil {
		for _, p := range a.serverPeerMap {
			if p.PublicKeyBase64() == removed.PublicKeyBase64() {
				pubKeyStillUsed = true
				break
			}
		}
	}
	a.serverPeerMutex.Unlock()

	if !present {
		return
	}

	if !pubKeyStillUsed {
		a.device.RemovePeer(removed.PublicKeyBase64())
	}

	// renew server connection cycle
	if len(a.signals.serverMapUpdated) == 0 {
		a.signals.serverMapUpdated <- struct{}{}
	}
}

func (a *UdpAC) GetConfig() *Config {
	return a.config // return  config
}

// onAllServersLost is what the AC does once every configured server is
// unreachable: a deployment's choice between availability and containment.
// See Config.FailCloseOnServerLoss.
//
// Split out of the discovery loop so the decision can be tested as
// behavior. Testing it in place meant matching the source with a regex
// and a fixed look-back window, which breaks on a rename or a reflow and
// proves less than running it.
func (a *UdpAC) onAllServersLost() {
	if a.config == nil || a.config.FilterMode != FilterMode_IPTABLES {
		// FilterMode 1 (eBPF/XDP) has never had this fallback.
		return
	}
	if failOpenOnServerLoss(a.config) {
		// Said once per outage, like the fail-closed notice. The default
		// is the exposing one, so an operator who never touched the
		// setting is the one who most needs to see it in the log.
		if !a.serverLossReported.Swap(true) {
			log.Warning("all configured nhp-servers are unreachable: opening INPUT and FORWARD to 0.0.0.0/0 until one answers. " +
				"Set FailCloseOnServerLoss = true to keep the filter closed through an outage instead.")
		}
		a.iptables.AcceptAllInput()
		return
	}
	// Fail closed: leave the rules alone. Live knocks keep their grants
	// until they expire, and nothing new opens, because nothing can
	// authorize a knock without a server.
	a.logServerLossFailClosed()
}

// failOpenOnServerLoss reports whether losing every configured server
// should open the filter.
//
// A pure function of the config so the decision can be tested directly:
// a.iptables is a concrete *utils.IPTables, so onAllServersLost cannot be
// driven with a stand-in without changing that field's type everywhere it
// is used.
func failOpenOnServerLoss(cfg *Config) bool {
	if cfg == nil || cfg.FilterMode != FilterMode_IPTABLES {
		return false
	}
	return !cfg.FailCloseOnServerLoss
}

// logServerLossFailClosed says, once per outage, that the AC is holding
// its rules shut because every server is unreachable.
//
// Once and not every five seconds: this fires on a timer, and an operator
// debugging an outage should find one line that explains the posture, not
// a wall of them. The flag resets when a server answers again, so a second
// outage is reported again.
func (a *UdpAC) logServerLossFailClosed() {
	if a.serverLossReported.Swap(true) {
		return
	}
	log.Warning("all configured nhp-servers are unreachable and FailCloseOnServerLoss is set: the AC is keeping its filter closed. " +
		"Live knocks keep their grants until they expire; no new access can be authorized until a server answers.")
}

// logNoServersConfigured reports, once, that the discovery check has no
// servers to watch. Separate from the server-loss notice because it is a
// configuration problem, not an outage, and the remedy is different.
func (a *UdpAC) logNoServersConfigured() {
	if a.noServersReported.Swap(true) {
		return
	}
	log.Warning("no nhp-servers are configured: the AC cannot authorize any knock. " +
		"The filter is left as it is; add a server to etc/server.toml.")
}
