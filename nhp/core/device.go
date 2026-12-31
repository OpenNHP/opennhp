package core

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	log "github.com/OpenNHP/opennhp/nhp/log"
)

type DeviceTypeEnum = int

const (
	NHP_NO_DEVICE = iota
	NHP_AGENT
	NHP_SERVER
	NHP_AC
	NHP_RELAY
	NHP_DB
	DHP_AGENT
)

// PeerLookupFallbackFunc is called when a peer is not found in the static
// peer pool. If it returns true, the peer is accepted as valid (used by
// the server to check dynamically-registered agent keys in SQLite).
type PeerLookupFallbackFunc func(pkBase64 string, headerType int) bool

type DeviceOptions struct {
	AOPRecvStalenessSeconds     int // Zero uses the protocol default. Set before Start.
	DisableAgentPeerValidation  bool
	DisableServerPeerValidation bool
	DisableACPeerValidation     bool
	DisableRelayPeerValidation  bool
	DisableDePeerValidation     bool
	PeerLookupFallback          PeerLookupFallbackFunc

	// OnPacketDropped, when set, is called whenever an inbound packet is
	// discarded before it becomes a decrypted message: a precheck/parse
	// failure ("parse"), a peer-validation failure ("validate"), a body
	// decryption failure ("decrypt"), or the decrypted-message queue being
	// full ("queue_full"). It is a pure observation hook for metrics — the
	// crypto path is unchanged — and must be cheap and non-blocking. It runs
	// on the packet routine goroutine; a panic in it is recovered.
	OnPacketDropped func(stage string)
}

type NhpError interface {
	Error() string
	ErrorCode() string
	ErrorNumber() int
}

func defaultDeviceOptions(t int) (option DeviceOptions) {
	switch t {
	case NHP_AGENT:
	case NHP_SERVER:
	case NHP_DB:
	case NHP_AC:
		// NHP_AC does not validate, nor store any agent peer. Related message: NHP-ACC (agent-ac pre-access)
		option.DisableAgentPeerValidation = true
	case NHP_RELAY:
	}

	return option
}

type Device struct {
	optionMutex sync.Mutex
	option      DeviceOptions

	counterIndex    uint64
	deviceType      int
	staticEcdhCurve Ecdh // for cipherscheme curve
	staticEcdhGmsm  Ecdh // for cipherscheme gmsm

	peerMapMutex sync.Mutex
	peerMap      map[string]Peer

	// startTime and replayWatermarks back the replay checks in validatePeer.
	startTime        int64 // immutable after created
	replayWatermarks replayWatermarks

	localTransactionMutex sync.Mutex
	localTransactionMap   map[uint64]*LocalTransaction

	pool     *PacketBufferPool
	Overload atomic.Bool

	// cookieSigningKey, when non-nil, switches overload-mode cookies onto a
	// stateless derivation path so any instance in a multi-server cluster
	// can mint and verify a peer's cookie without shared session state.
	// Only consulted on NHP_SERVER; safe to leave nil elsewhere.
	cookieSigningMu     sync.RWMutex
	cookieSigningKey    []byte // 32 bytes
	cookieTimeWindowSec int64  // seconds; 0 means "stateless cookies disabled"

	wg      sync.WaitGroup
	signals struct {
		stop chan struct{}
	}

	DecryptedMsgQueue chan *PacketParserData
	packetToMsgQueue  chan *PacketData
	msgToPacketQueue  chan *MsgData

	// queueMu orders the channel closes in Stop() against sends from callers
	// outside d.wg (e.g. connection routines owned by endpoints). Without it a
	// Stop that runs concurrently with RecvPacketToMsg/SendMsgToPacket is a
	// send-on-closed-channel data race: recover() keeps that from crashing the
	// process, but the race detector still reports it.
	queueMu sync.RWMutex

	// recvReplayDedupeFn runs after peer/timestamp authentication and before
	// body decryption. Endpoints can use this chokepoint to reject a response
	// replay whether or not transaction correlation matched it.
	recvReplayDedupeFn func(*PacketParserData) error
}

func NewDevice(t int, prk []byte, option *DeviceOptions) *Device {
	d := &Device{
		deviceType: t,
		startTime:  time.Now().UnixNano(),
	}

	if option != nil {
		d.option = *option
	} else {
		d.option = defaultDeviceOptions(t)
	}

	d.staticEcdhCurve = ECDHFromKey(ECC_CURVE25519, prk)
	if d.staticEcdhCurve == nil {
		log.Critical("Failed to set private key")
		return nil
	}
	d.staticEcdhGmsm = ECDHFromKey(ECC_SM2, prk)
	if d.staticEcdhGmsm == nil {
		log.Critical("Failed to set private key ex")
		return nil
	}

	// Randomize the transaction sequence across process/device replacement.
	var seed [8]byte
	if _, err := rand.Read(seed[:]); err != nil {
		log.Critical("Failed to initialize transaction sequence: %v", err)
		return nil
	}
	d.counterIndex = binary.BigEndian.Uint64(seed[:])

	d.pool = &PacketBufferPool{}
	d.pool.Init(PacketBufferPoolSize)

	d.peerMap = make(map[string]Peer)
	d.localTransactionMap = make(map[uint64]*LocalTransaction)

	d.DecryptedMsgQueue = make(chan *PacketParserData, RecvQueueSize)
	d.msgToPacketQueue = make(chan *MsgData, SendQueueSize)
	d.packetToMsgQueue = make(chan *PacketData, RecvQueueSize)
	d.signals.stop = make(chan struct{})

	return d
}

func (d *Device) SetOption(option DeviceOptions) {
	d.optionMutex.Lock()
	defer d.optionMutex.Unlock()

	d.option = option
}

// SetRecvReplayDedupe installs an endpoint-owned replay check. It must be
// called before Start so worker goroutines can read the hook without locking.
func (d *Device) SetRecvReplayDedupe(fn func(*PacketParserData) error) {
	d.recvReplayDedupeFn = fn
}

// GetOption returns a copy of the current device options.
func (d *Device) GetOption() DeviceOptions {
	d.optionMutex.Lock()
	defer d.optionMutex.Unlock()

	return d.option
}

// notifyPacketDropped invokes the OnPacketDropped observation hook if one is
// configured. Only reached on a drop, so the per-call lock is off the hot
// path; a panicking hook cannot take down the packet routine.
func (d *Device) notifyPacketDropped(stage string) {
	d.optionMutex.Lock()
	hook := d.option.OnPacketDropped
	d.optionMutex.Unlock()
	if hook == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Error("OnPacketDropped hook panicked (stage=%s): %v", stage, r)
		}
	}()
	hook(stage)
}

// SetStatelessCookieParams installs the cluster-wide cookie HMAC key and the
// time window (in seconds) used for derivation. Passing a nil/zero-length key
// or non-positive window disables the stateless path; the device falls back
// to per-connection CookieStore behavior (single-instance only).
func (d *Device) SetStatelessCookieParams(key []byte, windowSec int) {
	d.cookieSigningMu.Lock()
	defer d.cookieSigningMu.Unlock()

	if len(key) == 0 || windowSec <= 0 {
		d.cookieSigningKey = nil
		d.cookieTimeWindowSec = 0
		return
	}
	d.cookieSigningKey = append([]byte(nil), key...)
	d.cookieTimeWindowSec = int64(windowSec)
}

// StatelessCookieParams returns the configured signing key and window, or
// (nil, 0) when stateless cookies are disabled. The key is copied out
// under the read lock so the caller holds an independent buffer: returning
// the internal slice header would alias d.cookieSigningKey, and a
// concurrent SetStatelessCookieParams (the hot-reload path) rebinds that
// field non-atomically against this read. The copy makes the getter
// self-contained and the "read-only" caller invariant unnecessary.
func (d *Device) StatelessCookieParams() ([]byte, int64) {
	d.cookieSigningMu.RLock()
	defer d.cookieSigningMu.RUnlock()
	if d.cookieSigningKey == nil {
		return nil, d.cookieTimeWindowSec
	}
	return append([]byte(nil), d.cookieSigningKey...), d.cookieTimeWindowSec
}

func (d *Device) Start() {
	cpus := runtime.NumCPU()
	d.wg.Add(2 * cpus)
	for i := 0; i < cpus; i++ {
		go d.msgToPacketRoutine(i)
		go d.packetToMsgRoutine(i)
	}
}

func (d *Device) Stop() {
	close(d.signals.stop)
	d.wg.Wait()
	d.queueMu.Lock()
	close(d.msgToPacketQueue)
	close(d.packetToMsgQueue)
	close(d.DecryptedMsgQueue)
	d.queueMu.Unlock()
}

func (d *Device) PublicKeyBase64() string {
	return d.staticEcdhCurve.PublicKeyBase64()
}

func (d *Device) PublicKeyExBase64() string {
	return d.staticEcdhGmsm.PublicKeyBase64()
}

func (d *Device) NextCounterIndex() uint64 {
	return atomic.AddUint64(&d.counterIndex, 1)
}

// Asynchronous multi-channel processing.
func (d *Device) msgToPacketRoutine(id int) {
	defer d.wg.Done()
	defer log.Info("msgToPacketRoutine %d: quit", id)

	log.Info("msgToPacketRoutine %d: start", id)

	for {
		select {
		case <-d.signals.stop:
			return

		case md, ok := <-d.msgToPacketQueue:
			if !ok {
				return
			}
			if md == nil {
				log.Warning("msgToPacketRoutine %d: msgToPacketRoutine gets nil data", id)
				continue
			}

			// message encryption workflow: raw message -> encryption -> raw packet -> connection.SendQueue
			func() {
				msgType := HeaderTypeToString(md.HeaderType)
				// Never log the message itself: it holds one-time codes, access
				// tokens and user data. The same goes for the received one below,
				// which can also be up to MaxDecompressedBodySize of anyone's text.
				log.Debug("msgToPacketRoutine %d: encrypting [%s] raw message, %d bytes", id, msgType, len(md.Message))
				log.Evaluate("msgToPacketRoutine %d: encrypting [%s] raw message, %d bytes", id, msgType, len(md.Message))

				var mad *MsgAssemblerData
				var err error
				var outboundPacket *Packet

				// error handling
				defer func() {
					if err != nil {
						mad.Error = err
						mad.Destroy()

						// inform preset channel with error
						if mad.ResponseMsgCh != nil {
							mad.ResponseMsgCh <- &PacketParserData{
								Error: err,
							}
						}
						if mad.encryptedPktCh != nil {
							mad.encryptedPktCh <- mad
						}
					}
				}()

				// process keepalive separately
				if md.HeaderType == NHP_KPL {
					mad, _ = d.createKeepalivePacket(md)
					// send out keepalive packet
					mad.connData.ForwardOutboundPacket(mad.BasePacket)
					return
				}

				mad, err = d.createMsgAssemblerData(md)
				// no errors will happen
				if err != nil {
					return
				}

				err = mad.setPeerPublicKey(nil)
				if err != nil {
					log.Error("msgToPacketRoutine %d: [%s] message randomization failed: %v", id, msgType, err)
					log.Evaluate("msgToPacketRoutine %d: [%s] message randomization failed: %v", id, msgType, err)
					return
				}

				err = mad.encryptBody()
				if err != nil {
					log.Error("msgToPacketRoutine %d: [%s] message encryption failed: %v", id, msgType, err)
					log.Evaluate("msgToPacketRoutine %d: [%s] message encryption failed: %v", id, msgType, err)
					return
				}
				log.Debug("msgToPacketRoutine %d: complete encrypting [%s]", id, msgType)
				log.Evaluate("msgToPacketRoutine %d: complete encrypting [%s]", id, msgType)

				// deliver encrypted packet to specific channel, but be sure to release the packet buffer after use
				if mad.encryptedPktCh != nil {
					mad.encryptedPktCh <- mad
					return
				}

				// create local transaction if needed
				log.Debug("msgToPacketRoutine IsTransactionRequest:deviceType:%d HeaderType:%d", d.deviceType, mad.HeaderType)
				outboundPacket = mad.BasePacket
				if d.IsTransactionRequest(mad.HeaderType) {
					// The transaction retains mad.BasePacket for response crypto. Give
					// the asynchronous physical sender an independent pool packet so
					// transaction completion cannot recycle bytes still being sent.
					outboundPacket, err = d.clonePacketForSend(mad.BasePacket)
					if err != nil {
						log.Error("msgToPacketRoutine %d: [%s] sender packet clone failed: %v", id, msgType, err)
						log.Evaluate("msgToPacketRoutine %d: [%s] sender packet clone failed: %v", id, msgType, err)
						return
					}

					// save initiator transaction
					t := newLocalTransaction(mad.header.Counter(), mad.connData, mad, d.LocalTransactionTimeout())
					d.AddLocalTransaction(t)
					log.Debug("AddLocalTransaction:deviceType=%d,HeaderType=%d", d.deviceType, mad.HeaderType)
				}

				// send out fully encrypted packet
				mad.connData.ForwardOutboundPacket(outboundPacket)
			}()
		}
	}
}

// Synchronous linear processing.
func (d *Device) MsgToPacket(md *MsgData) (mad *MsgAssemblerData, err error) {
	defer func() {
		if x := recover(); x != nil {
			mad = nil
			err = fmt.Errorf("!!!recovered from panic: %v\n%s", x, string(debug.Stack()))
			ErrRuntimePanic.SetExtraError(err)
			err = ErrRuntimePanic
		}
	}()

	var buf [PacketBufferSize]byte
	md.ExternalPacket = &Packet{
		Buf:        &buf,
		Content:    buf[:],
		HeaderType: md.HeaderType,
	}
	//md.Compress = len(md.Message) > 64 // no gain for compression if size is small
	// use new transaction id if not specified
	if md.TransactionId == 0 {
		md.TransactionId = d.NextCounterIndex()
	}

	// process keepalive separately
	if md.HeaderType == NHP_KPL {
		mad, _ = d.createKeepalivePacket(md)
		return mad, nil
	}

	mad, err = d.createMsgAssemblerData(md)
	defer mad.Destroy()
	if err != nil {
		return nil, err
	}
	err = mad.setPeerPublicKey(nil)
	if err != nil {
		return nil, err
	}
	err = mad.encryptBody()
	if err != nil {
		return nil, err
	}

	return mad, nil
}

// Asynchronous multi-channel processing.
func (d *Device) packetToMsgRoutine(id int) {
	defer d.wg.Done()
	defer log.Info("packetToMsgRoutine %d: quit", id)

	log.Info("packetToMsgRoutine %d: start", id)

	for {
		select {
		case <-d.signals.stop:
			return

		case pd, ok := <-d.packetToMsgQueue:
			if !ok {
				return
			}
			if pd == nil {
				log.Warning("packetToMsgRoutine %d: packetToMsgQueue gets nil data", id)
				continue
			}

			// packet decryption workflow: connection.RecvQueue -> raw packet -> decryption -> raw message
			func() {
				msgType := HeaderTypeToString(pd.BasePacket.HeaderType)
				log.Debug("packetToMsgRoutine %d: decrypting [%s] raw packet", id, msgType)
				log.Evaluate("packetToMsgRoutine %d: decrypting [%s] raw packet", id, msgType)

				var ppd *PacketParserData
				var err error

				// error handling
				defer func() {
					if err != nil {
						ppd.Error = err
						ppd.Destroy()

						// inform preset channel with error
						if ppd.feedbackMsgCh != nil {
							ppd.feedbackMsgCh <- ppd
						}
						if ppd.decryptedMsgCh != nil {
							ppd.decryptedMsgCh <- ppd
						}
					}
				}()

				ppd, err = d.createPacketParserData(pd)
				if err != nil {
					log.Debug("packetToMsgRoutine %d: [%s] packet precheck failed: %v", id, msgType, err)
					log.Evaluate("packetToMsgRoutine %d: [%s] packet precheck failed: %v", id, msgType, err)
					d.notifyPacketDropped("parse")
					return
				}

				err = ppd.validatePeer()
				if err != nil {
					log.Debug("packetToMsgRoutine %d: [%s] packet validation failed: %v", id, msgType, err)
					log.Evaluate("packetToMsgRoutine %d: [%s] packet validation failed: %v", id, msgType, err)
					d.notifyPacketDropped("validate")
					return
				}

				if d.recvReplayDedupeFn != nil {
					err = d.recvReplayDedupeFn(ppd)
					if err != nil {
						log.Debug("packetToMsgRoutine %d: [%s] packet replay rejected: %v", id, msgType, err)
						log.Evaluate("packetToMsgRoutine %d: [%s] packet replay rejected: %v", id, msgType, err)
						d.notifyPacketDropped("replay")
						return
					}
				}

				err = ppd.decryptBody()
				if err != nil {
					log.Error("packetToMsgRoutine: %d: [%s] packet decryption failed: %v", id, msgType, err)
					log.Evaluate("packetToMsgRoutine: %d: [%s] packet decryption failed: %v", id, msgType, err)
					d.notifyPacketDropped("decrypt")
					return
				}

				log.Debug("packetToMsgRoutine: %d: complete decrypting [%s] message, %d bytes", id, msgType, len(ppd.BodyMessage))
				log.Evaluate("packetToMsgRoutine: %d: complete decrypting [%s] message, %d bytes", id, msgType, len(ppd.BodyMessage))
				log.Debug("packetToMsgRoutine: complete decrypting feedbackMsgCh:%d,headerType:%s", d.deviceType, HeaderTypeToString(ppd.HeaderType))
				// deliver decrypted message to specific channel
				if ppd.decryptedMsgCh != nil {
					log.Debug("packetToMsgRoutine: complete decrypting decryptedMsgCh is not nil")
					ppd.Destroy()
					ppd.decryptedMsgCh <- ppd
					return
				}

				if ppd.feedbackMsgCh != nil {
					log.Debug("packetToMsgRoutine: complete decrypting feedbackMsgCh  is not nil")
					ppd.Destroy()
					ppd.feedbackMsgCh <- ppd
					return
				}
				log.Debug("packetToMsgRoutine: complete decrypting start IsTransactionRequest:deviceType:%d,headerType:%s", d.deviceType, HeaderTypeToString(ppd.HeaderType))
				// start and save responder transaction
				if d.IsTransactionRequest(ppd.HeaderType) {
					t := newRemoteTransaction(ppd.SenderTrxId, ppd.ConnData, ppd, d.RemoteTransactionTimeout())
					ppd.ConnData.AddRemoteTransaction(t)
					log.Debug("IsTransactionRequest:true")
				}

				// release packet buffer, but still keep the decrypted message
				ppd.Destroy()
				// deliver decrypted message to generic channel
				select {
				case d.DecryptedMsgQueue <- ppd:

				default:
					// ppd not delivered, set error to destroy the ppd
					log.Critical("packetToMsgRoutine: %d: decryptedMessageCh is full, discarding message", id)
					d.notifyPacketDropped("queue_full")
				}
			}()
		}
	}
}

// Synchronous linear processing.
func (d *Device) PacketToMsg(pd *PacketData) (ppd *PacketParserData, err error) {
	defer func() {
		if x := recover(); x != nil {
			ppd = nil
			err = fmt.Errorf("!!!recovered from panic: %v\n%s", x, string(debug.Stack()))
			ErrRuntimePanic.SetExtraError(err)
			err = ErrRuntimePanic
		}
	}()

	var packetType int
	packetType, _, err = d.RecvPrecheck(pd.BasePacket)
	if err != nil {
		return nil, err
	}
	// skip processing keepalive packet
	if packetType == NHP_KPL {
		return &PacketParserData{HeaderType: NHP_KPL}, nil
	}

	pd.InitTime = time.Now().UnixNano()
	ppd, err = d.createPacketParserData(pd)
	defer ppd.Destroy()
	if err != nil {
		return nil, err
	}
	err = ppd.validatePeer()
	if err != nil {
		return nil, err
	}
	if d.recvReplayDedupeFn != nil {
		if err = d.recvReplayDedupeFn(ppd); err != nil {
			d.notifyPacketDropped("replay")
			return nil, err
		}
	}
	err = ppd.decryptBody()
	if err != nil {
		return nil, err
	}

	return ppd, nil
}

func (d *Device) SendMsgToPacket(md *MsgData) {
	// Stop() closes msgToPacketQueue after only the device's own routines
	// (d.wg) have exited. Callers of this method run in goroutines tracked by
	// other wait groups — e.g. the agent's sendMessageRoutine (a.wg) — so one
	// can still arrive here after the queue is closed during shutdown. The
	// read lock makes the send and the close mutually exclusive so the race
	// detector stays quiet; the recover stays as a backstop for a queue closed
	// without going through Stop() (e.g. tests that close the channel directly).
	defer func() {
		if r := recover(); r != nil {
			log.Warning("SendMsgToPacket: dropped message after device stop: %v", r)
		}
	}()
	d.queueMu.RLock()
	defer d.queueMu.RUnlock()
	select {
	case d.msgToPacketQueue <- md:
		// process encryption and send encrypted packet via connection
	default:
		// discard
		log.Critical("msgToPacketQueue is full, discarding message")
	}
}

func (d *Device) RecvPacketToMsg(pd *PacketData) {
	// Same shutdown close race as SendMsgToPacket: packetToMsgQueue is closed in
	// Stop() while packet receivers (tracked by conn/other wait groups, not
	// d.wg) may still be running. The read lock orders the send against the
	// close; recover remains a backstop for queues closed outside Stop().
	defer func() {
		if r := recover(); r != nil {
			log.Warning("RecvPacketToMsg: dropped message after device stop: %v", r)
		}
	}()
	d.queueMu.RLock()
	defer d.queueMu.RUnlock()
	select {
	case d.packetToMsgQueue <- pd:
		// process decryption and deliver plain text message to DecryptedMessageCh
	default:
		// discard
		log.Critical("packetToMsgQueue is full, discarding packet")
	}
}

func (d *Device) AddPeer(peer Peer) {
	d.peerMapMutex.Lock()
	defer d.peerMapMutex.Unlock()

	key := peer.PublicKeyBase64()
	// The pool holds one peer per public key, and validatePeer binds a
	// typed peer to its role. A key listed in two peer tables (say
	// agent.toml and db.toml) therefore keeps only the role added last,
	// and the other role's messages fail with ErrPeerRoleMismatch. Say so
	// at load time instead of leaving it to depend on load order.
	if old, ok := d.peerMap[key]; ok && old.DeviceType() != peer.DeviceType() &&
		old.DeviceType() != NHP_NO_DEVICE && peer.DeviceType() != NHP_NO_DEVICE {
		log.Warning("peer %s is registered as %s and now as %s; a key holds one role, so messages for %s from it will be refused (use a separate key per role)",
			key, DeviceTypeToString(old.DeviceType()), DeviceTypeToString(peer.DeviceType()), DeviceTypeToString(old.DeviceType()))
	}
	d.peerMap[key] = peer
}

func (d *Device) RemovePeer(pubKey string) {
	d.peerMapMutex.Lock()
	defer d.peerMapMutex.Unlock()

	delete(d.peerMap, pubKey)
}

func (d *Device) ResetPeers() {
	d.peerMapMutex.Lock()
	defer d.peerMapMutex.Unlock()

	d.peerMap = make(map[string]Peer)
}

func (d *Device) LookupPeer(pkBase64 string) Peer {
	d.peerMapMutex.Lock()
	defer d.peerMapMutex.Unlock()

	peer, found := d.peerMap[pkBase64]
	if found {
		return peer
	}
	return nil
}

// ListPeerKeys returns all registered peer public keys (base64) for debugging.
func (d *Device) ListPeerKeys() []string {
	d.peerMapMutex.Lock()
	defer d.peerMapMutex.Unlock()

	keys := make([]string, 0, len(d.peerMap))
	for k := range d.peerMap {
		keys = append(keys, k)
	}
	return keys
}

// DeviceTypeToString returns a human-readable name for a device type.
func DeviceTypeToString(dt int) string {
	switch dt {
	case NHP_AGENT:
		return "NHP_AGENT"
	case NHP_SERVER:
		return "NHP_SERVER"
	case NHP_AC:
		return "NHP_AC"
	case NHP_RELAY:
		return "NHP_RELAY"
	case NHP_DB:
		return "NHP_DB"
	case DHP_AGENT:
		return "DHP_AGENT"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", dt)
	}
}

func (d *Device) IsOverload() bool {
	//return true // debug
	return d.Overload.Load()
}

func (d *Device) SetOverload(overloaded bool) {
	d.Overload.Store(overloaded)
}

func (d *Device) GetEcdhByCipherScheme(cipherScheme int) Ecdh {
	switch cipherScheme {
	case common.CIPHER_SCHEME_GMSM:
		return d.staticEcdhGmsm
	case common.CIPHER_SCHEME_CURVE:
		fallthrough
	default:
		return d.staticEcdhCurve
	}
}
