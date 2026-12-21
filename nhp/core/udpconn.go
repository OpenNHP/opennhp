package core

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenNHP/opennhp/nhp/log"
)

type ConnectionData struct {
	// atomic data, keep 64bit(8-bytes) alignment for 32-bit system compatibility
	InitTime                 int64 // local connection setup time. immutable after created
	LastRemoteSendTime       int64
	LastRemoteCookieSendTime int64
	// lastForeignSendTime is LastRemoteSendTime for packets that do not
	// speak for this connection's peer; see packetSpeaksForConn.
	lastForeignSendTime int64
	LastLocalSendTime   int64
	LastLocalRecvTime   int64

	sync.Mutex
	sync.WaitGroup

	// channelSendMu serializes channelSendWg.Add with Close's transition to
	// closed, so Close can wait for every in-flight channel send before it
	// closes the queues and signals.
	channelSendMu sync.Mutex
	channelSendWg sync.WaitGroup

	// common
	Device             *Device
	LocalAddr          *net.UDPAddr
	RemoteAddr         *net.UDPAddr
	RealRemoteAddr     *net.UDPAddr // set for relay-forwarded connections: the real client address behind the relay
	RequireKnockCookie bool         // Set on direct and relay-forwarded access connections.
	CookieStore        *CookieStore
	TimeoutMs          int
	SendQueue          chan *Packet
	RecvQueue          chan *Packet
	BlockSignal        chan struct{}
	SetTimeoutSignal   chan struct{}
	StopSignal         chan struct{}

	closed atomic.Bool

	// remote transactions
	RemoteTransactionMutex sync.Mutex
	RemoteTransactionMap   map[uint64]*RemoteTransaction

	// stickyRecvMu guards stickyRecvAddr and stickyRecvTime. Recv stickiness
	// used to live on the peer (keyed by pubkey), but multiple connections can
	// share one pubkey (e.g. an AC fans out AOL to N nhp-server instances that
	// share an ECDH keypair). Sticking by pubkey would then bounce between
	// instances and falsely reject packets. Stickiness belongs to the
	// connection: source addr must stay stable within MinimalPeerAddressHoldTime.
	stickyRecvMu   sync.Mutex
	stickyRecvAddr *net.UDPAddr
	stickyRecvTime int64

	// specific
	RecvThreatCount int32

	// infraPeerKey is the static key of the AC, DB or relay that
	// authenticated on this connection; nil for any other connection. Set
	// once, on nhp-server only.
	infraPeerKey atomic.Pointer[string]
}

// packetSpeaksForConn reports whether a packet may change what this connection
// remembers about its peer: the replay watermark and the threat count.
//
// A connection is found by source address alone, and a UDP source can be
// forged. NHP_REG and NHP_OTP are accepted from any key, so without this check
// anyone could send one from an AC's address and have the AC's own packets
// rejected as replays, or its address blocked.
//
// authenticated is whether the sender's key was found in the peer pool.
func (c *ConnectionData) packetSpeaksForConn(authenticated bool, peerPk []byte) bool {
	if !authenticated {
		return false
	}
	owner := c.infraPeerKey.Load()
	return owner == nil || *owner == string(peerPk)
}

// bindInfraPeer records the AC, DB or relay that owns this connection.
func (c *ConnectionData) bindInfraPeer(peerPk []byte) {
	if c.infraPeerKey.Load() != nil {
		return
	}
	key := string(peerPk)
	c.infraPeerKey.CompareAndSwap(nil, &key)
}

// recordThreat counts a rejected packet and blocks the source address once
// there are too many. It must only be called for packets that speak for the
// connection. An AC, DB or relay address is never blocked: every agent depends
// on it, and a captured packet replayed from its address would be enough. The
// packets themselves are still dropped by the caller.
func (c *ConnectionData) recordThreat() {
	if c.infraPeerKey.Load() != nil {
		return
	}
	threat := atomic.AddInt32(&c.RecvThreatCount, 1)
	if threat > ThreatCountBeforeBlock && !c.IsClosed() {
		// clamp threat count to avoid overflow
		atomic.StoreInt32(&c.RecvThreatCount, ThreatCountBeforeBlock)
		c.SendBlockSignal()
	}
}

func (c *ConnectionData) Equal(other *ConnectionData) bool {
	// use nanosecond timestamp for comparison
	return c.InitTime == other.InitTime
	//return c.RemoteAddr.String() == other.RemoteAddr.String()
}

func (c *ConnectionData) SetTimeout(ms int) {
	if !c.beginChannelSend() {
		log.Warning("connection %s is closed, discard timeout update", c.RemoteAddr.String())
		return
	}
	defer c.channelSendWg.Done()

	c.TimeoutMs = ms
	select {
	case c.SetTimeoutSignal <- struct{}{}:
	case <-c.StopSignal:
		log.Warning("connection %s stopped, discard timeout update", c.RemoteAddr.String())
	}
}

func (c *ConnectionData) Close() {
	c.channelSendMu.Lock()
	if !c.closed.CompareAndSwap(false, true) {
		c.channelSendMu.Unlock()
		return
	}

	// close all running transactions
	close(c.StopSignal)
	c.channelSendMu.Unlock()

	// No sender can start after closed becomes true. Wait for senders that
	// started before that transition to leave their channel select.
	c.channelSendWg.Wait()

	// flush connection remaining packet and close connection thread channels
flush:
	for {
		select {
		case pkt := <-c.SendQueue:
			c.Device.ReleasePoolPacket(pkt)
		case pkt := <-c.RecvQueue:
			c.Device.ReleasePoolPacket(pkt)
		case <-c.BlockSignal:
		default:
			break flush
		}
	}

	close(c.SendQueue)
	close(c.RecvQueue)
	close(c.BlockSignal)
	close(c.SetTimeoutSignal)

	c.Wait()
}

func (c *ConnectionData) IsClosed() bool {
	return c.closed.Load()
}

func (c *ConnectionData) beginChannelSend() bool {
	c.channelSendMu.Lock()
	defer c.channelSendMu.Unlock()
	if c.closed.Load() {
		return false
	}
	c.channelSendWg.Add(1)
	return true
}

func (c *ConnectionData) ForwardOutboundPacket(pkt *Packet) {
	if !c.beginChannelSend() {
		log.Warning("connection %s is closed, discard outbound packet", c.RemoteAddr.String())
		c.Device.ReleasePoolPacket(pkt)
		return
	}
	defer c.channelSendWg.Done()

	select {
	case c.SendQueue <- pkt:
		// fully encrypted packet will be forwarded to higher level entity for physical sending
		// may block when send queue is full
	case <-c.StopSignal:
		// discard pending packets when connection is closed
		log.Warning("connection %s stopped, discard pending outbound packet", c.RemoteAddr.String())
		c.Device.ReleasePoolPacket(pkt)
	}
}

func (c *ConnectionData) ForwardInboundPacket(pkt *Packet) {
	if !c.beginChannelSend() {
		log.Warning("connection %s is closed, discard inbound packet", c.RemoteAddr.String())
		c.Device.ReleasePoolPacket(pkt)
		return
	}
	defer c.channelSendWg.Done()

	select {
	case c.RecvQueue <- pkt:
		// raw packet will be forwarded to connection routine for packet parsing and decrytion
		// may block when recv queue is full
	case <-c.StopSignal:
		// discard pending packets when connection is closed
		log.Warning("connection %s stopped, discard pending inbound packet", c.RemoteAddr.String())
		c.Device.ReleasePoolPacket(pkt)
	}
}

// CheckRecvAddress enforces source-address stickiness on this connection:
// within MinimalPeerAddressHoldTime of the last accepted packet, currAddr
// must match the previously seen source. After the hold time elapses, a new
// address is accepted.
func (c *ConnectionData) CheckRecvAddress(currTime int64, currAddr net.Addr) bool {
	c.stickyRecvMu.Lock()
	defer c.stickyRecvMu.Unlock()

	if c.stickyRecvAddr == nil {
		return true
	}
	if currTime > c.stickyRecvTime+MinimalPeerAddressHoldTime*int64(time.Second) {
		return true
	}
	return c.stickyRecvAddr.String() == currAddr.String()
}

// UpdateRecvAddress records the latest accepted source address for this
// connection. Call only after CheckRecvAddress has approved currAddr.
func (c *ConnectionData) UpdateRecvAddress(currTime int64, currAddr net.Addr) {
	udpAddr, ok := currAddr.(*net.UDPAddr)
	if !ok {
		return
	}
	c.stickyRecvMu.Lock()
	c.stickyRecvAddr = udpAddr
	c.stickyRecvTime = currTime
	c.stickyRecvMu.Unlock()
}

func (c *ConnectionData) SendBlockSignal() {
	if !c.beginChannelSend() {
		log.Warning("connection is closed, discard block signal")
		return
	}
	defer c.channelSendWg.Done()

	select {
	case c.BlockSignal <- struct{}{}:
		// trigger connection to close itself immediately and ask higher level entity to record the blocking connection
	default:
		log.Warning("old block signal not processed")
	}
}
