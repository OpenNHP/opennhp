package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OpenNHP/opennhp/nhp/audit"
	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
	wasmEngine "github.com/OpenNHP/opennhp/nhp/core/wasm/engine"
	"github.com/OpenNHP/opennhp/nhp/log"
)

var (
	errReadConfigFailed = errors.New("ztdo config read failed")
	// errZdtoNotFound is the one read failure that means "no such object".
	// It wraps errReadConfigFailed so callers that only check that still
	// see a read failure.
	errZdtoNotFound      = fmt.Errorf("%w: not found", errReadConfigFailed)
	errSaveConfigFailed  = errors.New("ztdo config save failed")
	errNotDBPeer         = errors.New("sender is not an nhp-db listed in db.toml")
	errUnauthorized      = errors.New("unauthorized")
	errAttestationFailed = errors.New("attestation verification failed")
	errNotObjectOwner    = errors.New("data object is owned by another nhp-db")
	errDbIdChange        = errors.New("data object dbId cannot be changed")
	errEmptyPolicy       = errors.New("data object must carry a smart policy")

	// lastRelayForwardBlockLog rate-limits the per-packet Critical
	// emitted by HandleRelayForward when the (relay, real-client)
	// pair is on the relay-forward block list. The first time that
	// path fires it is genuinely Critical — an on-path attacker is
	// replaying captures from a real client already on the block list
	// — but a sustained flood from the same client would otherwise
	// emit one Critical line per refused packet, dominating the log
	// volume an operator relies on to spot other failures. The
	// dropped-packet counter (packetsDropped{"relay_forward_blocked"})
	// is preserved so the actual rate is still observable via
	// metrics; the throttle applies only to the log line.
	lastRelayForwardBlockLog atomic.Int64
)

// relayConnKeyPrefix is what every relay-forwarded connection's mapKey
// begins with (see HandleRelayForward). Used by helpers below to
// distinguish relay-forwarded entries from direct UDP entries.
const relayConnKeyPrefix = "relay|"

// relayConnKeySep separates the relay-addr segment from the
// real-client-addr segment inside a relay-forwarded mapKey. We
// deliberately avoid ':' here because net.UDPAddr.String() formats
// IPv6 as "[2001:db8::1]:80" — colons appear *inside* the address
// itself, so a ':'-separated key cannot be reliably parsed from the
// right with strings.LastIndexByte. '|' never appears in any IP-or-
// host:port serialization Go produces, so a single split is enough.
const relayConnKeySep = "|"

// relayAddrFromConnKey extracts the relay's address (the
// "<relayHost>:<relayPort>" segment) from a relay-forwarded mapKey of
// the form "relay|<relayAddr>|<realClientAddr>". Returns "" if the key
// is not a relay-forwarded one or doesn't carry both segments.
//
// The map key is in-memory only (never persisted, never wire-
// serialized), so the '|' separator is a free invariant — see
// relayConnKeySep for why we picked it over ':'.
func relayAddrFromConnKey(mapKey string) string {
	if !strings.HasPrefix(mapKey, relayConnKeyPrefix) {
		return ""
	}
	rest := mapKey[len(relayConnKeyPrefix):]
	// rest = "<relayAddr>|<realClientAddr>"; each segment is itself
	// "host:port" but contains no '|', so one split recovers both.
	idx := strings.IndexByte(rest, relayConnKeySep[0])
	if idx <= 0 {
		// idx==0 means "relay||..." (empty relay segment); idx<0
		// means the real-client segment is missing entirely.
		return ""
	}
	if idx == len(rest)-1 {
		// "relay|<addr>|" — real-client segment empty.
		return ""
	}
	return rest[:idx]
}

// isValidRelayConnKey reports whether mapKey is a fully-formed
// relay-forward key of the form "relay|<relayAddr>|<realClientAddr>"
// — both segments non-empty. The shape is what HandleRelayForward
// constructs and what relayAddrFromConnKey parses, so a stricter
// check at the block-map producer (AddRelayForwardBlock) keeps
// arbitrary caller strings from sneaking into the map and either
// silently shadowing a legitimate entry or pinning an entry that
// can never be re-derived by HandleRelayForward's matching lookup.
func isValidRelayConnKey(mapKey string) bool {
	if !strings.HasPrefix(mapKey, relayConnKeyPrefix) {
		return false
	}
	rest := mapKey[len(relayConnKeyPrefix):]
	// Need exactly one separator between two non-empty segments.
	idx := strings.IndexByte(rest, relayConnKeySep[0])
	if idx <= 0 || idx == len(rest)-1 {
		return false
	}
	// No second separator — a key like "relay|a|b|c" would parse
	// the relay segment as "a" and the client segment as "b|c"
	// via IndexByte's first match, but that's a key shape nothing
	// in the system constructs; refuse it.
	if strings.IndexByte(rest[idx+1:], relayConnKeySep[0]) >= 0 {
		return false
	}
	return true
}

// incRelayConnCount and decRelayConnCount maintain a per-relay counter
// of forwarded-client connections so HandleRelayForward can enforce
// MaxConnectionsPerRelay in O(1) instead of scanning the whole
// connection map under the global mutex.
func (s *UdpServer) incRelayConnCount(relayAddr string) {
	s.relayConnCountMutex.Lock()
	s.relayConnCount[relayAddr]++
	s.relayConnCountMutex.Unlock()
}

func (s *UdpServer) decRelayConnCount(relayAddr string) {
	s.relayConnCountMutex.Lock()
	s.relayConnCount[relayAddr]--
	if s.relayConnCount[relayAddr] <= 0 {
		delete(s.relayConnCount, relayAddr)
	}
	s.relayConnCountMutex.Unlock()
}

func (s *UdpServer) getRelayConnCount(relayAddr string) int {
	s.relayConnCountMutex.Lock()
	defer s.relayConnCountMutex.Unlock()
	return s.relayConnCount[relayAddr]
}

// teardownPerRelayCounter encapsulates the connection-teardown
// decision "should I decrement the per-relay slot counter?". It's
// extracted so the invariant — at most one dec per inc, and zero dec
// when HRF has transferred the slot to a replacement conn — is
// testable without spinning up a full UdpServer.
//
// Two independent signals gate the dec:
//
//   - stillPresent: the caller still owned the map entry when the
//     teardown defer ran. If false, HandleRelayForward's stale-replace
//     path has already removed the entry and (atomically, under the
//     same map mutex) marked this conn as replaced — the slot has
//     transitioned to the replacement.
//
//   - !conn.replaced.Load(): belt-and-suspenders. Even on a future
//     refactor that removes the entry without going through HRF's
//     stale-replace path, replaced=false means no one has claimed the
//     slot, so the original dec is the right cleanup.
//
// Both must hold for the dec to fire. The pair is what eliminates the
// previous race where CR-defer and HRF could both dec the same slot
// (or, after a naïve fix, both skip the dec): the slot transfer is
// signaled explicitly, not inferred from "who deleted the map entry
// first".
func (s *UdpServer) teardownPerRelayCounter(conn *UdpConn, mapKey string, stillPresent bool) {
	if !stillPresent {
		return
	}
	if conn.replaced.Load() {
		return
	}
	relayAddr := relayAddrFromConnKey(mapKey)
	if relayAddr == "" {
		return
	}
	s.decRelayConnCount(relayAddr)
}

// isRoutablePublicIP returns true only if ip is a plausible public client
// address. Relay peers are trusted to forward traffic, but a malicious or
// compromised relay must not be able to spam the connection map with
// fabricated SourceAddr values, so non-routable ranges are rejected.
func isRoutablePublicIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() ||
		ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsPrivate() {
		return false
	}
	// Reject CGNAT (100.64.0.0/10) — not exposed by net.IP helpers.
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return false
	}
	return true
}

// validateRelaySourceAddr decides whether the (ip, port) pair extracted from
// a RelayForwardMsg.SourceAddr should be accepted. Returns "" on accept, or
// a short reason string on reject (used both in the log line and the
// error returned to the relay).
//
// Port sanity is enforced unconditionally; out-of-range ports are never
// legitimate. The IP-routability check is the part that conflicts with the
// docker-compose demo (Docker Desktop's vpnkit gateway is RFC1918), so it
// is gated behind allowPrivate. Keep that flag OFF in production: it is
// the only thing stopping a compromised relay from injecting any private-
// range SourceAddr it likes into the server's connection map and the
// downstream AC ipset whitelist.
func validateRelaySourceAddr(ip net.IP, port int, allowPrivate bool) string {
	if ip == nil || port <= 0 || port > 65535 {
		return "malformed"
	}
	if !allowPrivate && !isRoutablePublicIP(ip) {
		return "non-routable"
	}
	return ""
}

// HandleOTPRequest
// Server will not respond to agent's otp request
func (s *UdpServer) HandleOTPRequest(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()

	otpMsg := &common.AgentOTPMsg{}
	err = json.Unmarshal(ppd.BodyMessage, otpMsg)
	if err != nil {
		log.Error("server-agent(#%d@%s)[HandleOTPRequest] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		// Not audited: NHP_OTP skips peer validation (new agents), so a
		// garbage-packet flood would append here at packet rate with no
		// UserId to attribute it to and no retention bound. The parse
		// failure is still logged; the ledger records real OTP attempts
		// only (below).
		return err
	}

	handler := s.FindPluginHandler(otpMsg.AuthServiceId)
	if handler == nil {
		// Same reasoning — a wrong/spoofed aspId is a cheap way to spam
		// entries. The RequestOTP attempt below (which reaches a real ASP)
		// is the first point worth recording.
		return common.ErrAuthHandlerNotFound
	}

	otpReq := &common.NhpOTPRequest{
		Msg:       otpMsg,
		PublicKey: otpMsg.PublicKey,
		SrcAddr: &common.NetAddress{
			Ip:   ppd.ConnData.RemoteAddr.IP.String(),
			Port: ppd.ConnData.RemoteAddr.Port,
		},
	}

	err = handler.RequestOTP(otpReq, s.NewNhpServerHelper(ppd))
	if err != nil {
		log.Error("server-agent(%s#%d@%s)[HandleOTPRequest] error: %v", otpMsg.UserId, transactionId, addrStr, err)
		if s.auditLedger != nil {
			s.auditEvent("otp_request", audit.SeverityWarn, map[string]string{
				"user":   otpMsg.UserId,
				"src":    addrStr,
				"aspId":  otpMsg.AuthServiceId,
				"result": "failed",
				"reason": err.Error(),
			})
		}
		return err
	}

	log.Info("server-agent(%s#%d@%s)[HandleOTPRequest] succeeded", otpMsg.UserId, transactionId, addrStr)
	if s.auditLedger != nil {
		s.auditEvent("otp_request", audit.SeverityInfo, map[string]string{
			"user":   otpMsg.UserId,
			"src":    addrStr,
			"aspId":  otpMsg.AuthServiceId,
			"result": "issued",
		})
	}
	return nil
}

// HandleRegisterRequest
// Server will respond with success or error with NHP_RAK message
func (s *UdpServer) HandleRegisterRequest(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	regMsg := &common.AgentRegisterMsg{}
	rakMsg := &common.ServerRegisterAckMsg{}
	// NHP_REG skips peer validation (new agents), so a garbage-packet flood
	// could otherwise append a ledger entry per packet — with attacker-shaped
	// text in `reason`. Don't audit a pre-validation reject; record only from
	// the point RegisterAgent was actually reached (same policy as OTP).
	preValidationReject := false

	func() {
		err = json.Unmarshal(ppd.BodyMessage, regMsg)
		if err != nil {
			log.Error("server-agent(#%d@%s)[HandleRegisterRequest] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
			rakMsg.ErrCode = common.ErrJsonParseFailed.ErrorCode()
			rakMsg.ErrMsg = err.Error()
			preValidationReject = true
			return
		}

		handler := s.FindPluginHandler(regMsg.AuthServiceId)
		if handler == nil {
			err = common.ErrAuthHandlerNotFound
			rakMsg.ErrCode = common.ErrAuthHandlerNotFound.ErrorCode()
			rakMsg.ErrMsg = err.Error()
			preValidationReject = true
			return
		}

		regReq := &common.NhpRegisterRequest{
			Msg:          regMsg,
			Ack:          rakMsg,
			PublicKey:    regMsg.PublicKey,
			CipherScheme: ppd.CipherScheme,
			SrcAddr: &common.NetAddress{
				Ip:   ppd.ConnData.RemoteAddr.IP.String(),
				Port: ppd.ConnData.RemoteAddr.Port,
			},
		}
		// The Noise handshake already carries the agent's static public key
		// — a key the sender has proven possession of. Bind the registered
		// key to it: if the message body names a key, it must match the
		// handshake key; if the body omits it, register the handshake key.
		// This prevents registering a public key whose private key the
		// sender does not hold.
		if ppd.RemotePubKey != nil {
			handshakeKey := base64.StdEncoding.EncodeToString(ppd.RemotePubKey)
			if regReq.PublicKey == "" {
				regReq.PublicKey = handshakeKey
			} else if regReq.PublicKey != handshakeKey {
				err = common.ErrRegisterKeyHandshakeMismatch
				log.Error("server-agent(%s#%d@%s)[HandleRegisterRequest] body public key does not match handshake key", regMsg.UserId, transactionId, addrStr)
				rakMsg.ErrCode = common.ErrRegisterKeyHandshakeMismatch.ErrorCode()
				rakMsg.ErrMsg = err.Error()
				return
			}
		}

		rakMsg, err = handler.RegisterAgent(regReq, s.NewNhpServerHelper(ppd))
		if err != nil {
			log.Error("server-agent(%s#%d@%s)[HandleRegisterRequest] error: %v", regMsg.UserId, transactionId, addrStr, err)
			return
		}

		log.Info("server-agent(%s#%d@%s)[HandleRegisterRequest] succeeded", regMsg.UserId, transactionId, addrStr)
	}()

	// Record the registration outcome in the audit ledger.
	if s.auditLedger != nil && !preValidationReject {
		// Registered means a non-nil ack, a nil error, AND the explicit
		// success code: the RegisterAgent plugin point may return a failure
		// ErrCode with a nil error (a soft denial), a recovered plugin panic
		// returns a nil ack with a nil error too, and a plugin that sets no
		// code at all did not affirmatively report success — none of those
		// may read as "registered". The raw code is kept in errCode
		// regardless. See decisionGranted.
		rakCode := ""
		if rakMsg != nil {
			rakCode = rakMsg.ErrCode
		}
		severity, result := audit.SeverityWarn, "denied"
		if decisionGranted(err, rakMsg == nil, rakCode) {
			severity, result = audit.SeverityNotice, "registered"
		}
		fields := map[string]string{
			"user":    regMsg.UserId,
			"device":  regMsg.DeviceId,
			"src":     addrStr,
			"aspId":   regMsg.AuthServiceId,
			"peerKey": shortKey(base64.StdEncoding.EncodeToString(ppd.RemotePubKey)),
			"result":  result,
		}
		if rakCode != "" {
			fields["errCode"] = rakCode
		}
		if err != nil {
			fields["reason"] = err.Error()
		}
		s.auditEvent("agent_register", severity, fields)
	}

	// send NHP_RAK message
	rakBytes, _ := json.Marshal(rakMsg)
	rakMd := &core.MsgData{
		HeaderType:     core.NHP_RAK,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        rakBytes,
	}

	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-agent(%s#%d@%s)[HandleRegisterRequest] transaction is not available", regMsg.UserId, transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(rakMd); sendErr != nil {
		log.Error("server-agent(%s#%d@%s)[HandleRegisterRequest] transaction closed before forward: %v", regMsg.UserId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return err
}

// HandleListRequest
// Server will respond with success or error with NHP_LRT message
func (s *UdpServer) HandleListRequest(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	lstMsg := &common.AgentListMsg{}
	lrtMsg := &common.ServerListResultMsg{}

	func() {
		err = json.Unmarshal(ppd.BodyMessage, lstMsg)
		if err != nil {
			log.Error("server-agent(#%d@%s)[HandleListRequest] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
			lrtMsg.ErrCode = common.ErrJsonParseFailed.ErrorCode()
			lrtMsg.ErrMsg = err.Error()
			return
		}

		handler := s.FindPluginHandler(lstMsg.AuthServiceId)
		if handler == nil {
			err = common.ErrAuthHandlerNotFound
			lrtMsg.ErrCode = common.ErrAuthHandlerNotFound.ErrorCode()
			lrtMsg.ErrMsg = err.Error()
			return
		}

		agentPubkey := base64.StdEncoding.EncodeToString(ppd.RemotePubKey)
		listReq := &common.NhpListRequest{
			Msg:       lstMsg,
			Ack:       lrtMsg,
			PublicKey: agentPubkey,
			SrcAddr: &common.NetAddress{
				Ip:   ppd.ConnData.RemoteAddr.IP.String(),
				Port: ppd.ConnData.RemoteAddr.Port,
			},
		}

		lrtMsg, err = handler.ListService(listReq, s.NewNhpServerHelper(ppd))
		if err != nil {
			log.Error("server-agent(%s#%d@%s)[HandleListRequest] error: %v", lstMsg.UserId, transactionId, addrStr, err)
			return
		}

		log.Info("server-agent(%s#%d@%s)[HandleListRequest] succeeded", lstMsg.UserId, transactionId, addrStr)
	}()

	lrtBytes, _ := json.Marshal(lrtMsg)
	ackMd := &core.MsgData{
		HeaderType:     core.NHP_LRT,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        lrtBytes,
	}

	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-agent(%s#%d@%s)[HandleListRequest] transaction is not available", lstMsg.UserId, transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(ackMd); sendErr != nil {
		log.Error("server-agent(%s#%d@%s)[HandleListRequest] transaction closed before forward: %v", lstMsg.UserId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return err
}

func (s *UdpServer) HandleACOnline(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	aolMsg := &common.ACOnlineMsg{}

	err = json.Unmarshal(ppd.BodyMessage, aolMsg)
	if err != nil {
		log.Error("server-ac(#%d@%s)[HandleACOnline] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		return err
	}

	acId := aolMsg.ACId
	acPubkeyBase64 := base64.StdEncoding.EncodeToString(ppd.RemotePubKey)
	s.acPeerMapMutex.Lock()
	acPeer := s.acPeerMap[acPubkeyBase64] // ac peer's recvAddr has already been updated by nhp packet parser
	s.acPeerMapMutex.Unlock()
	if acPeer != nil {
		s.markRateExempt(ppd.ConnData)
	}

	if acPeer == nil {
		return fmt.Errorf("sender is not a configured AC peer")
	}

	acConn := &ACConn{
		ConnData:       ppd.ConnData,
		ACPeer:         acPeer,
		ACCipherScheme: ppd.CipherScheme,
		ACId:           acId,
		ServiceId:      aolMsg.AuthServiceId,
		Apps:           aolMsg.ResourceIds,
	}
	if !s.promoteControlConnection(ppd.ConnData, controlConnectionAC) {
		log.Warning("server-ac(@%s@%s)[HandleACOnline] authenticated connection is no longer current", acId, addrStr)
		return fmt.Errorf("authenticated AC connection is no longer current")
	}

	s.acConnectionMapMutex.Lock()
	s.acConnectionMap[acId] = acConn
	s.acConnectionMapMutex.Unlock()

	aakMsg := &common.ServerACAckMsg{
		ErrCode: common.ErrSuccess.ErrorCode(),
		ACAddr:  ppd.ConnData.RemoteAddr.String(),
	}
	aakBytes, _ := json.Marshal(aakMsg)

	aakMd := &core.MsgData{
		HeaderType:     core.NHP_AAK,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        aakBytes,
	}

	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-ac(@%s#%d@%s)[HandleACOnline] transaction is not available", acId, transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(aakMd); sendErr != nil {
		log.Error("server-ac(%s#%d@%s)[HandleACOnline] transaction closed before forward: %v", acId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return nil
}

func (s *UdpServer) HandleDBOnline(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	dolMsg := &common.DBOnlineMsg{}

	err = json.Unmarshal(ppd.BodyMessage, dolMsg)
	if err != nil {
		log.Error("server-db(#%d@%s)[HandleDBOnline] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		return err
	}

	dbId := dolMsg.DBId
	trimmedDBId := strings.TrimSpace(dbId)
	if trimmedDBId == "" {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v", dbId, addrStr, errEmptyDBId)
		return errEmptyDBId
	}
	if trimmedDBId != dbId {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v", dbId, addrStr, errDBIdWhitespace)
		return errDBIdWhitespace
	}
	dbPubkeyBase64 := base64.StdEncoding.EncodeToString(ppd.RemotePubKey)
	s.dbPeerMapMutex.Lock()
	dbPeer := s.dbPeerMap[dbPubkeyBase64] // ac peer's recvAddr has already been updated by nhp packet parser
	s.dbPeerMapMutex.Unlock()

	if dbPeer == nil {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v (pubkey=%s)", dbId, addrStr, errNotDBPeer, dbPubkeyBase64)
		return errNotDBPeer
	}
	// Every refusal comes before the connection is rate-exempted or
	// promoted: a refused nhp-db keeps the ordinary agent timeout, per-IP
	// bucket and rate limit while it retries.
	//
	// No DBA on refusal: nhp-db does not read the DBA error code, so any DBA
	// would mark it online. It times out and retries instead.
	if dbPeer.IsExpired() {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v (pubkey=%s)", dbId, addrStr, errNotDBPeer, dbPubkeyBase64)
		return errNotDBPeer
	}
	if heldErr := s.checkDBIdAvailable(dbId, dbPubkeyBase64); heldErr != nil {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v (pubkey=%s)", dbId, addrStr, heldErr, dbPubkeyBase64)
		return heldErr
	}

	dbConn := &DBConn{
		ConnData:       ppd.ConnData,
		DBPeer:         dbPeer,
		DBCipherScheme: ppd.CipherScheme,
		DBId:           dbId,
	}
	// Keep checkDBIdAvailable immediately before this: the gap between
	// them is the window in which bindDBConn below can still refuse a
	// connection that has already been promoted.
	if !s.promoteControlConnection(ppd.ConnData, controlConnectionDB) {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] authenticated connection is no longer current", dbId, addrStr)
		return fmt.Errorf("authenticated DB connection is no longer current")
	}

	// bindDBConn decides. It can still refuse here if another nhp-db bound
	// the dbId since checkDBIdAvailable; that connection then stays
	// promoted, without a route, until it times out.
	if bindErr := s.bindDBConn(dbConn); bindErr != nil {
		log.Warning("server-db(@%s@%s)[HandleDBOnline] rejected: %v (pubkey=%s)", dbId, addrStr, bindErr, dbPubkeyBase64)
		return bindErr
	}
	s.markRateExempt(ppd.ConnData)

	aakMsg := &common.ServerDBAckMsg{
		ErrCode: common.ErrSuccess.ErrorCode(),
		DBAddr:  ppd.ConnData.RemoteAddr.String(),
	}
	aakBytes, _ := json.Marshal(aakMsg)

	aakMd := &core.MsgData{
		HeaderType:     core.NHP_DBA,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        aakBytes,
	}

	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-db(@%s#%d@%s)[HandleDBOnline] transaction is not available", dbId, transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(aakMd); sendErr != nil {
		log.Error("server-db(%s#%d@%s)[HandleDBOnline] transaction closed before forward: %v", dbId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return nil
}

func (s *UdpServer) HandleDHPDARMessage(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	darMsg := &common.DARMsg{}

	err = json.Unmarshal(ppd.BodyMessage, darMsg)
	if err != nil {
		log.Error("server-agent(#%d@%s)[HandleDHPDARMessage] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		return err
	}

	doId := darMsg.DoId
	config, err := ReadZdtoConfig(doId)
	dsaMsg := &common.DSAMsg{}
	if err != nil {
		dsaMsg.DoId = doId
		dsaMsg.ErrCode = 1
		dsaMsg.ErrMsg = zdtoReadErrorForAgent(err)
	} else {
		dsaMsg.DoId = doId
		dsaMsg.SpoId = config.Spo.PolicyId
		dsaMsg.Spo = &config.Spo
		dsaMsg.TTL = int((30 * time.Minute).Milliseconds())
		s.UpdateTeePublicKeyAndConsumerEphemeralPublicKey(darMsg.TeePublicKey, darMsg.ConsumerEphemeralPublicKey, ppd.RemotePubKey)
	}

	aakBytes, _ := json.Marshal(dsaMsg)
	log.Debug("dagMsg:%s", (string)(aakBytes))
	aakMd := &core.MsgData{
		HeaderType:     core.NHP_DSA,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        aakBytes,
	}
	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-agent(DoId=%q,trx=#%d@%s)[HandleDHPDARMessage] transaction is not available", common.TruncateDoIDForLog(doId), transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(aakMd); sendErr != nil {
		log.Error("server-agent(%s#%d@%s)[HandleDHPDARMessage] transaction closed before forward: %v", doId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return nil
}

func (s *UdpServer) HandleDHPDAVMessage(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	davMsg := &common.DAVMsg{}

	err = json.Unmarshal(ppd.BodyMessage, davMsg)
	if err != nil {
		log.Error("server-agent(#%d@%s)[HandleDHPDAVMessage] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		return err
	}

	doId := davMsg.DoId
	config, err := ReadZdtoConfig(doId)

	dagMsg := &common.DAGMsg{}
	if err != nil {
		// ReadZdtoConfig failed → config is the zero value, so its
		// Spo.Policy is empty. Running onAttestationVerify on it would
		// vacuously pass (the function returns nil when Policy == ""),
		// effectively bypassing attestation on a misconfigured /
		// missing object. Short-circuit instead: report the
		// config-read failure to the agent and skip attestation
		// entirely. Attestation must never be evaluated against a
		// policy we couldn't load.
		log.Error("server-agent(#%d@%s)[HandleDHPDAVMessage] ReadZdtoConfig(%q) failed: %v", transactionId, addrStr, common.TruncateDoIDForLog(doId), err)
		dagMsg.DoId = doId
		dagMsg.ErrCode = 1
		dagMsg.ErrMsg = zdtoReadErrorForAgent(err)
	} else if config.Spo.Policy == "" {
		// An object stored before registration required a policy. Answer
		// the agent instead of letting its transaction time out, and tell
		// the operator which object needs its policy re-registered.
		log.Error("server-agent(#%d@%s)[HandleDHPDAVMessage] DoId=%q has no smart policy; attestation refused, re-register the object with a policy",
			transactionId, addrStr, common.TruncateDoIDForLog(doId))
		dagMsg.DoId = doId
		dagMsg.ErrCode = 1
		dagMsg.ErrMsg = errAttestationFailed.Error()
	} else if attErr := s.onAttestationVerify(&config.Spo, davMsg.Evidence); attErr != nil {
		log.Error("server-agent(#%d@%s)[HandleDHPDAVMessage] failed to verify attestation: %s", transactionId, addrStr, attErr.Error())
		return attErr
	} else {
		dagMsg.DoId = doId

		teePublicKey, consumerEphemeralPublicKey := s.GetTeePublicKeyBase64AndConsumerEphemeralPublicKeyBase64(ppd.RemotePubKey)

		dwrMsg := &common.DWRMsg{
			DoId:                       doId,
			TeePublicKey:               teePublicKey,
			ConsumerEphemeralPublicKey: consumerEphemeralPublicKey,
		}

		dbConn, routeErr := s.dbConnForObject(config.DbId, config.OwnerPublicKey)
		if routeErr != nil {
			if errors.Is(routeErr, errDbIdHolderNotOwner) {
				log.Critical("possible dbId squat: online nhp-db does not own dbId:%s (DoId=%q): %v", config.DbId, common.TruncateDoIDForLog(doId), routeErr)
			} else {
				log.Critical("dbConn not found for dbId:%s (DoId=%q): %v", config.DbId, common.TruncateDoIDForLog(doId), routeErr)
			}
			err = common.ErrDBOffline
			dagMsg.ErrCode = 1
			dagMsg.ErrMsg = err.Error()
		} else {
			dwaMsg, wrapErr := s.ProcessDataPrivateKeyWrapping(dwrMsg, dbConn)
			if wrapErr != nil || dwaMsg.ErrCode != 0 {
				dagMsg.ErrCode = dwaMsg.ErrCode
				dagMsg.ErrMsg = dwaMsg.ErrMsg
			}

			dagMsg.Kao = dwaMsg.Kao
			dagMsg.Spo = &config.Spo
			dagMsg.DataSourceType = config.DataSourceType
			dagMsg.AccessUrl = config.AccessUrl
			dagMsg.AccessByNHP = config.AccessByNHP
			dagMsg.DoType = config.DoType
		}
	}

	aakBytes, _ := json.Marshal(dagMsg)
	log.Debug("dagMsg:%s", (string)(aakBytes))
	aakMd := &core.MsgData{
		HeaderType:     core.NHP_DAG,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        aakBytes,
	}
	// forward to a specific transaction
	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-agent(DoId=%q,trx=#%d@%s)[HandleDHPDAVMessage] transaction is not available", common.TruncateDoIDForLog(doId), transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}

	if sendErr := transaction.SendMessage(aakMd); sendErr != nil {
		log.Error("server-agent(%s#%d@%s)[HandleDHPDAVMessage] transaction closed before forward: %v", doId, transactionId, addrStr, sendErr)
		return sendErr
	}

	return nil
}

// HandleDHPDRGMessage
func (s *UdpServer) HandleDHPDRGMessage(ppd *core.PacketParserData) (err error) {
	defer s.wg.Done()
	s.wg.Add(1)

	transactionId := ppd.SenderTrxId
	addrStr := ppd.ConnData.RemoteAddr.String()
	aolMsg := &common.DRGMsg{}

	err = json.Unmarshal(ppd.BodyMessage, aolMsg)
	if err != nil {
		log.Error("server-Device(#%d@%s)[HandleDHPDRGMessage] failed to parse %s message: %v", transactionId, addrStr, core.HeaderTypeToString(ppd.HeaderType), err)
		return err
	}

	doId := aolMsg.DoId

	// Only an nhp-db listed in db.toml may register or update data objects,
	// and only for the objects it owns (SaveZdtoConfig). validatePeer
	// already binds NHP_DRG to the NHP_DB role; this check does not depend
	// on that.
	if owner, authErr := s.authorizeDRGSender(ppd.RemotePubKey); authErr != nil {
		log.Warning("server-db(DoId=%q,trx=#%d@%s)[HandleDHPDRGMessage] rejected: %v (pubkey=%s)",
			common.TruncateDoIDForLog(doId), transactionId, addrStr, authErr, base64.StdEncoding.EncodeToString(ppd.RemotePubKey))
		// The sender gets a generic answer; the reason is in the log.
		err = errUnauthorized
	} else {
		// dbIdHolder is read before SaveZdtoConfig takes zdtoConfigMu, on
		// purpose: a holder that goes offline in between was a legitimate
		// holder a moment earlier, and nesting dbConnectionMapMutex inside
		// zdtoConfigMu (which covers file I/O) would cost more than that
		// window is worth.
		err = SaveZdtoConfig(aolMsg, owner, s.dbIdHolder(aolMsg.DbId))
	}

	errCode := 0 //success
	errMsg := ""

	if err != nil {
		errCode = 1
		errMsg = drgErrorForSender(err)
	}

	aakMsg := &common.DAKMsg{
		DoId:    doId,
		ErrCode: errCode,
		ErrMsg:  errMsg,
	}
	aakBytes, _ := json.Marshal(aakMsg)

	aakMd := &core.MsgData{
		HeaderType:     core.NHP_DAK,
		TransactionId:  transactionId,
		Compress:       true,
		PrevParserData: ppd,
		Message:        aakBytes,
	}

	// forward to a specific transaction

	transaction := ppd.ConnData.FindRemoteTransaction(transactionId)
	if transaction == nil {
		log.Error("server-db(DoId=%q,trx=#%d@%s)[HandleDHPDRGMessage] transaction is not available", common.TruncateDoIDForLog(doId), transactionId, addrStr)
		err = common.ErrTransactionIdNotFound
		return err
	}
	if sendErr := transaction.SendMessage(aakMd); sendErr != nil {
		log.Error("server-db(%s#%d@%s)[HandleDHPDRGMessage] transaction closed before forward: %v", doId, transactionId, addrStr, sendErr)
		return sendErr
	}
	return nil
}

// authorizeDRGSender returns the owner identity (public key, base64) of an
// NHP_DRG sender, which must be an nhp-db listed, and not expired, in
// db.toml.
func (s *UdpServer) authorizeDRGSender(pubKey []byte) (string, error) {
	pk := base64.StdEncoding.EncodeToString(pubKey)
	s.dbPeerMapMutex.Lock()
	dbPeer := s.dbPeerMap[pk]
	s.dbPeerMapMutex.Unlock()
	if len(pubKey) == 0 || dbPeer == nil || dbPeer.IsExpired() {
		return "", errNotDBPeer
	}
	return pk, nil
}

func (s *UdpServer) onAttestationVerify(spo *common.SmartPolicy, attestation string) error {
	// Fail closed: an object without a policy has nothing to verify the
	// attestation against. Registration refuses empty policies, so this
	// only catches objects stored before that check existed.
	if spo.Policy == "" {
		return errEmptyPolicy
	}

	wasmBytes, err := spo.GetPolicy()
	if err != nil {
		return err
	}

	engine := wasmEngine.NewEngine()
	defer engine.Close()
	if err = engine.LoadWasm(wasmBytes); err != nil {
		return err
	}

	if engine.OnAttestationVerify(attestation) {
		return nil
	} else {
		return fmt.Errorf("attestation verification failed")
	}
}

// zdtoConfigMu makes SaveZdtoConfig's read-check-write atomic, so two
// nhp-dbs registering the same new DoId cannot both pass the owner check.
var zdtoConfigMu sync.Mutex

// SaveZdtoConfig stores a data object registered by the nhp-db whose
// authenticated public key is owner. A new object records owner; an
// existing one may only be updated by its owner and keeps its dbId. An
// object stored before owners were recorded is claimed by the first
// update whose dbId matches the stored one, and only by the nhp-db that is
// online with that dbId (dbIdHolder, the public key bindDBConn bound to it;
// "" if none). A stored object that cannot be
// read (corrupt, unreadable) is never treated as new: that would let any
// nhp-db take it over.
//
// The owner is the nhp-db's NHP public key, so an nhp-db that rotates its
// key can no longer update the objects it registered; recover by clearing
// or replacing "ownerPublicKey" in etc/ztdo/data-<doId>.json.
func SaveZdtoConfig(drgMsg *common.DRGMsg, owner, dbIdHolder string) error {
	objectId := drgMsg.DoId
	if err := common.ValidateDoID(objectId); err != nil {
		log.Warning("server[SaveZdtoConfig] rejected DoId=%q: %v", common.TruncateDoIDForLog(objectId), err)
		return err
	}
	if owner == "" {
		return errNotDBPeer
	}
	trimmedDBId := strings.TrimSpace(drgMsg.DbId)
	if trimmedDBId == "" {
		log.Warning("server[SaveZdtoConfig] rejected DoId=%q: %v", common.TruncateDoIDForLog(objectId), errEmptyDBId)
		return errEmptyDBId
	}
	if trimmedDBId != drgMsg.DbId {
		log.Warning("server[SaveZdtoConfig] rejected DoId=%q: %v", common.TruncateDoIDForLog(objectId), errDBIdWhitespace)
		return errDBIdWhitespace
	}
	if drgMsg.Spo.Policy == "" {
		log.Warning("server[SaveZdtoConfig] rejected DoId=%q: %v", common.TruncateDoIDForLog(objectId), errEmptyPolicy)
		return errEmptyPolicy
	}
	configFileName := "data-" + objectId + ".json"

	etcDir := filepath.Join(ExeDirPath, "etc", "ztdo")
	configPath := filepath.Join(etcDir, configFileName)

	zdtoConfigMu.Lock()
	defer zdtoConfigMu.Unlock()

	existingDrgMsg, readErr := ReadZdtoConfig(objectId)
	switch {
	case readErr == nil:
		if existingDrgMsg.OwnerPublicKey != "" && existingDrgMsg.OwnerPublicKey != owner {
			log.Warning("server[SaveZdtoConfig] rejected DoId=%q update by %s: %v", common.TruncateDoIDForLog(objectId), owner, errNotObjectOwner)
			return errNotObjectOwner
		}
		if existingDrgMsg.DbId != drgMsg.DbId {
			log.Warning("server[SaveZdtoConfig] rejected DoId=%q update by %s: %v", common.TruncateDoIDForLog(objectId), owner, errDbIdChange)
			return errDbIdChange
		}
		if existingDrgMsg.OwnerPublicKey == "" {
			// The dbId in a DRG is only what the sender says. Holding it
			// online is the binding: an nhp-db that is not online with
			// this dbId cannot claim the object.
			//
			// The sender only gets "unauthorized"; the log tells the
			// operator which case this is. A one-shot "nhp-db encrypt"
			// never comes online, so re-registering a legacy object from
			// it needs the nhp-db daemon with this dbId, and the same
			// key, online at the time.
			if dbIdHolder == "" {
				log.Warning("server[SaveZdtoConfig] rejected DoId=%q (dbId %q) claim by %s: no nhp-db is online with this dbId; "+
					"bring the nhp-db daemon for dbId %q online with this key and retry: %v",
					common.TruncateDoIDForLog(objectId), drgMsg.DbId, owner, drgMsg.DbId, errNotObjectOwner)
				return errNotObjectOwner
			}
			if dbIdHolder != owner {
				log.Warning("server[SaveZdtoConfig] rejected DoId=%q (dbId %q) claim by %s: dbId is held online by another nhp-db %s: %v",
					common.TruncateDoIDForLog(objectId), drgMsg.DbId, owner, dbIdHolder, errNotObjectOwner)
				return errNotObjectOwner
			}
			// Record who claimed a legacy object: an operator can audit
			// the claim and correct it.
			log.Warning("server[SaveZdtoConfig] DoId=%q (dbId %q) had no recorded owner; claimed by nhp-db %s",
				common.TruncateDoIDForLog(objectId), drgMsg.DbId, owner)
		}

		// alway keep original date source type
		drgMsg.DataSourceType = existingDrgMsg.DataSourceType

		if drgMsg.AccessUrl == "" { // provider update access url
			drgMsg.AccessUrl = existingDrgMsg.AccessUrl
		}
	case errors.Is(readErr, errZdtoNotFound):
		// a new object
	default:
		// Fail closed: an object that exists but cannot be read keeps its
		// owner until an operator repairs it.
		log.Error("server[SaveZdtoConfig] rejected DoId=%q update by %s: stored object unreadable: %v", common.TruncateDoIDForLog(objectId), owner, readErr)
		return errSaveConfigFailed
	}

	// The owner is the authenticated sender, never what the message says.
	drgMsg.OwnerPublicKey = owner

	// Make sure the etc directory exists
	if err := os.MkdirAll(etcDir, 0755); err != nil {
		log.Error("server[SaveZdtoConfig] DoId=%q mkdir: %v", common.TruncateDoIDForLog(objectId), err)
		return errSaveConfigFailed
	}

	// Write a complete replacement before publishing it, so readers never see
	// a missing or partially encoded config during an update.
	file, err := os.CreateTemp(etcDir, ".data-*.json")
	if err != nil {
		log.Error("server[SaveZdtoConfig] DoId=%q create: %v", common.TruncateDoIDForLog(objectId), err)
		return errSaveConfigFailed
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(drgMsg); err != nil {
		log.Error("server[SaveZdtoConfig] DoId=%q encode: %v", common.TruncateDoIDForLog(objectId), err)
		return errSaveConfigFailed
	}
	if err := file.Close(); err != nil {
		log.Error("server[SaveZdtoConfig] DoId=%q close: %v", common.TruncateDoIDForLog(objectId), err)
		return errSaveConfigFailed
	}
	if err := os.Rename(file.Name(), configPath); err != nil {
		log.Error("server[SaveZdtoConfig] DoId=%q rename: %v", common.TruncateDoIDForLog(objectId), err)
		return errSaveConfigFailed
	}

	return nil
}

// drgErrorForSender is the error text sent back in a DAK. Refusals that
// depend on another nhp-db's object (it exists and has another owner, or
// another dbId) get the same generic answer as an unauthorized sender, so
// one nhp-db cannot probe which DoIds exist or who owns them; the reason
// is in the server log. Errors about the sender's own request pass through.
func drgErrorForSender(err error) string {
	if errors.Is(err, errNotObjectOwner) || errors.Is(err, errDbIdChange) {
		return errUnauthorized.Error()
	}
	return err.Error()
}

// zdtoReadErrorForAgent is the error text sent to an agent for a failed
// ReadZdtoConfig. Every read failure gets the same message, so an agent
// cannot tell a missing object from an unreadable one (and clients that
// match the message keep working); other errors, such as an invalid DoId,
// pass through.
func zdtoReadErrorForAgent(err error) string {
	if errors.Is(err, errReadConfigFailed) {
		return errReadConfigFailed.Error()
	}
	return err.Error()
}

// read data-<doId>.json to DRGMsg Object
func ReadZdtoConfig(doId string) (common.DRGMsg, error) {
	if err := common.ValidateDoID(doId); err != nil {
		log.Warning("server[ReadZdtoConfig] rejected DoId=%q: %v", common.TruncateDoIDForLog(doId), err)
		return common.DRGMsg{}, err
	}

	etcDir := filepath.Join(ExeDirPath, "etc", "ztdo")
	configFilePath := filepath.Join(etcDir, "data-"+doId+".json")
	file, err := os.Open(configFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			log.Debug("server[ReadZdtoConfig] DoId=%q not found: %v", common.TruncateDoIDForLog(doId), err)
			return common.DRGMsg{}, errZdtoNotFound
		}
		log.Error("server[ReadZdtoConfig] DoId=%q open: %v", common.TruncateDoIDForLog(doId), err)
		return common.DRGMsg{}, errReadConfigFailed
	}
	defer func() { _ = file.Close() }()

	fileContentByte, err := io.ReadAll(file)
	if err != nil {
		log.Error("server[ReadZdtoConfig] DoId=%q read: %v", common.TruncateDoIDForLog(doId), err)
		return common.DRGMsg{}, errReadConfigFailed
	}

	var config common.DRGMsg

	if err := json.Unmarshal(fileContentByte, &config); err != nil {
		log.Error("server[ReadZdtoConfig] DoId=%q unmarshal: %v", common.TruncateDoIDForLog(doId), err)
		return common.DRGMsg{}, errReadConfigFailed
	}
	return config, nil
}

// HandleRelayForward processes a decrypted NHP_RLY message from the standard
// Noise pipeline.  The relay's identity has already been validated by
// validatePeer as part of the standard decryption flow.
//
// The message body is a JSON-encoded RelayForwardMsg containing:
//   - SourceAddr:  the real client's IP/port
//   - InnerPacket: base64-encoded inner NHP packet (encrypted by agent)
//
// The inner packet is injected into the standard pipeline as if the agent
// had connected directly.
func (s *UdpServer) HandleRelayForward(ppd *core.PacketParserData) error {
	var rlyMsg common.RelayForwardMsg
	if err := json.Unmarshal(ppd.BodyMessage, &rlyMsg); err != nil {
		log.Error("server-relay[HandleRelayForward] failed to parse RelayForwardMsg: %v", err)
		return err
	}

	if rlyMsg.SourceAddr == nil {
		log.Error("server-relay[HandleRelayForward] missing source address")
		return fmt.Errorf("missing source address")
	}

	innerBytes, err := base64.StdEncoding.DecodeString(rlyMsg.InnerPacket)
	if err != nil {
		log.Error("server-relay[HandleRelayForward] failed to decode inner packet: %v", err)
		return err
	}

	realIP := net.ParseIP(rlyMsg.SourceAddr.Ip)
	if reason := validateRelaySourceAddr(realIP, rlyMsg.SourceAddr.Port, s.allowPrivateRelaySource.Load()); reason != "" {
		log.Warning("server-relay[HandleRelayForward] rejecting %s from relay %s: %s:%d",
			reason, ppd.ConnData.RemoteAddr.String(), rlyMsg.SourceAddr.Ip, rlyMsg.SourceAddr.Port)
		return fmt.Errorf("%s relay source address", reason)
	}
	realAddr := &net.UDPAddr{IP: realIP, Port: rlyMsg.SourceAddr.Port}
	s.relayPeerMapMutex.Lock()
	relayPeer := s.relayPeerMap[base64.StdEncoding.EncodeToString(ppd.RemotePubKey)]
	s.relayPeerMapMutex.Unlock()
	if relayPeer != nil {
		s.markRateExempt(ppd.ConnData)
	}

	relayAddrStr := ppd.ConnData.RemoteAddr.String()
	// Per-(relay, real-client) block check. connectionRoutine's
	// relay-aware BlockSignal branch (the one that drops the
	// relay's UDP address from AddBlockAddr's target to honor
	// GHSA-674q-j8fh-972c) records the penalty here on the
	// composite mapKey so subsequent forwards from the same real
	// client hit this gate and are dropped silently — same
	// penalty the direct-UDP path has, scoped to "this real
	// client behind this relay". Without this hook a misbehaving
	// real client would land on a fresh per-client conn every
	// time it sent, giving it ~one accepted replay/flood per
	// three. Raked before conn lookup and the rknLimiter gate so
	// a blocked client costs the server nothing beyond the map
	// lookup.
	connKeyEarly := relayConnKeyPrefix + relayAddrStr + relayConnKeySep + realAddr.String()
	if s.IsRelayForwardBlocked(connKeyEarly) {
		// Use the precheck drop stage so an operator looking at
		// the per-stage "packets_dropped_total" series sees the
		// drop where it actually happens (relay-forward gate,
		// not the per-conn inner path it never reaches).
		s.metrics.recordDroppedPacket("relay_forward_blocked")
		// Rate-limit the Critical to once per minute. The dropped-
		// packet counter above still records every refused packet,
		// so the rate is observable via metrics; the throttle
		// stops a controlled flood (a client CAN fire one NHP_RLY
		// per round-trip until the relay's anti-replay blocks it,
		// but cannot sustain >120/min at the relay→server link)
		// from dominating log volume and masking other failures.
		now := time.Now().UnixNano()
		last := lastRelayForwardBlockLog.Load()
		if now-last >= int64(time.Minute) && lastRelayForwardBlockLog.CompareAndSwap(last, now) {
			log.Critical("server-relay[HandleRelayForward] dropping forward from real client %s (relay %s): per-client block active",
				realAddr, relayAddrStr)
		}
		return fmt.Errorf("relay forward blocked for %s", realAddr)
	}

	// Relay assertions must not drain a direct client's source budget.
	rateKey := "rly|" + relayAddrStr + "|" + keyForIP(realIP)
	if !s.allowPacketFromIP(rateKey, time.Now().UnixNano()) {
		s.logPacketRateLimitDrop(rateKey)
		s.metrics.recordDroppedPacket("rate_limited")
		return fmt.Errorf("packet rate limit exceeded")
	}

	// Logged after the rate gate so a rate-limited client cannot drive
	// one Info line per packet.
	log.Info("server-relay[HandleRelayForward] from relay %s, real client %s, inner %d bytes",
		relayAddrStr, realAddr, len(innerBytes))

	// Allocate a pool packet for the inner bytes.
	innerPkt := s.device.AllocatePoolPacket()
	if len(innerBytes) > len(innerPkt.Buf) {
		s.device.ReleasePoolPacket(innerPkt)
		log.Warning("server-relay[HandleRelayForward] inner packet too large (%d bytes)", len(innerBytes))
		return fmt.Errorf("inner packet too large")
	}
	copy(innerPkt.Buf[:], innerBytes)
	innerPkt.Content = innerPkt.Buf[:len(innerBytes)]

	// Run standard RecvPrecheck on the inner packet.
	innerType, _, err := s.device.RecvPrecheck(innerPkt)
	if err != nil {
		s.device.ReleasePoolPacket(innerPkt)
		log.Warning("server-relay[HandleRelayForward] inner RecvPrecheck failed: %v", err)
		return err
	}
	innerPkt.HeaderType = innerType
	log.Info("server-relay[HandleRelayForward] inner [%s] from real client %s via relay %s",
		core.HeaderTypeToString(innerType), realAddr, relayAddrStr)

	// Rate limit relay-forwarded RKNs before cookie verification. Key the
	// limiter on the client IP reported by the authenticated relay rather than the
	// relay's: a relay legitimately fans out many clients, so keying on
	// the relay address would let one busy relay's honest traffic throttle
	// itself while doing nothing to isolate a single abusive client. The
	// inner RKN reaches the same cookie-verify ECDH (via
	// ForwardInboundPacket -> connectionRoutine -> RecvPacketToMsg), so it
	// needs the same pre-ECDH throttle. Dropped-only, no block-listing.
	if innerType == core.NHP_RKN {
		if !s.rknLimiter.allow(realAddr, time.Now().UnixNano()) {
			s.device.ReleasePoolPacket(innerPkt)
			log.Warning("server-relay[HandleRelayForward] inner RKN from real client %s (via relay %s) dropped: per-IP rate limit exceeded",
				realAddr, relayAddrStr)
			return fmt.Errorf("rkn rate limit exceeded")
		}
	}

	// Build or reuse a connection keyed on "relay|<relayAddr>|<realClientAddr>".
	// This avoids collisions with the relay's own NHP_RLY connection (which is
	// already keyed on relayAddrStr) and isolates per-client anti-replay state.
	// RemoteAddr must be the relay's UDP address so that response packets
	// (ACK/COK) are sent back to the relay — the relay then forwards them
	// to the browser over HTTP.  The real client address is used only for
	// auth/logging purposes.
	//
	// The '|' separator is required, not cosmetic: an IPv6 address renders
	// as "[2001:db8::1]:80", so a ':'-delimited key could not be reliably
	// split from the right. See relayConnKeySep for the full reasoning.
	relayAddr := ppd.ConnData.RemoteAddr
	connKey := connKeyEarly
	recvTime := time.Now().UnixNano()

	// Three steps run under a single map-mutex critical section so that
	// connectionRoutine's teardown defer can't interleave between stale
	// detection and slot transfer:
	//
	//   1. Detect a live or stale conn at connKey.
	//   2. If stale, mark it replaced and delete it (slot transfers).
	//   3. If absent, check the per-relay + global caps and insert a
	//      fresh conn with an inc'd counter. If relay connection exceeds
	//      the per-relay cap, evict a most stale conn and transfer its slot
	//      to current new connection, or connection will be dropped when 
	//      eviction fails.
	//
	// Previously each of these was its own short critical section, which
	// let CR-defer slip in between stale-detect and counter-dec, causing
	// the relay slot to be double-dec'd (and silently re-clamped to zero
	// inside decRelayConnCount). Holding the map mutex for the whole
	// transition keeps the (conn-table, per-relay-counter) pair
	// consistent — the per-relay counter is now incremented exactly when
	// a new map entry is created, and decremented exactly when the
	// routine that owns the entry tears it down.
	transferred := false
	s.remoteConnectionMapMutex.Lock()
	conn, found := s.remoteConnectionMap[connKey]
	if found && conn.ConnData.IsClosed() {
		// Previous relay-forwarded conn for this client timed out.
		// Mark replaced (under the same mutex that deletes the entry
		// and inserts the replacement) so CR-defer sees an explicit
		// "slot has been transferred, don't dec" signal regardless of
		// when it finally acquires the map mutex.
		conn.replaced.Store(true)
		s.untrackRelaySlot(conn)
		delete(s.remoteConnectionMap, connKey)
		found = false
		transferred = true
	}

	if found {
		s.touchRelaySlot(conn)
		s.remoteConnectionMapMutex.Unlock()
		atomic.StoreInt64(&conn.ConnData.LastLocalRecvTime, recvTime)
	} else {
		// Apply the global overload guard while still holding the map
		// mutex — the map size we just observed is authoritative.
		total := len(s.remoteConnectionMap)
		if total >= MaxConcurrentConnection {
			s.remoteConnectionMapMutex.Unlock()
			// If we got here via the stale-replace path we already
			// deleted the OLD entry and marked it replaced, so the
			// OLD conn's teardown will skip its dec (stillPresent=false
			// AND replaced=true). Refusing to take over the slot here
			// without compensating would leak it permanently — the
			// per-relay counter would stay elevated with no live owner,
			// eventually capping the relay below MaxConnectionsPerRelay.
			// Mirror the per-relay branch's fix-up: reclaim the dec
			// ourselves. (decRelayConnCount takes relayConnCountMutex on
			// its own; do it after releasing the map mutex to preserve
			// the map→counter lock order used elsewhere.)
			if transferred {
				s.decRelayConnCount(relayAddrStr)
			}
			s.device.ReleasePoolPacket(innerPkt)
			log.Critical("server-relay[HandleRelayForward] reached MaxConcurrentConnection (%d), dropping forward from relay %s",
				MaxConcurrentConnection, relayAddrStr)
			return fmt.Errorf("server connection table full")
		}
		if total > OverloadConnectionThreshold {
			s.device.SetOverload(true)
		}

		// At the cap, take over the slot of an existing connection.
		if !transferred && s.getRelayConnCount(relayAddrStr) >= MaxConnectionsPerRelay {
			transferred = s.evictRelaySlot(relayAddrStr, keyForIP(realIP))
		}

		// Per-relay cap: if we're transferring a slot from a stale
		// conn the counter already accounts for it, so just check the
		// cap; otherwise this is a fresh slot and we must inc.
		s.relayConnCountMutex.Lock()
		curr := s.relayConnCount[relayAddrStr]
		// The cap compares against curr (slot transfer) or curr+1
		// (genuinely new slot). Use the post-action value either way
		// so the check is uniform.
		post := curr
		if !transferred {
			post = curr + 1
		}
		if post > MaxConnectionsPerRelay {
			// When transferred is true the slot WAS owned by the OLD
			// conn whose map entry we just removed above; OLD's
			// teardown will run with stillPresent=false (entry gone)
			// and skip its dec. If we also refuse to take over, the
			// slot leaks — counter stays at curr forever despite no
			// live owner. Reverting replaced=false would help only if
			// OLD's teardown could still see the entry, but it can't
			// (we deleted it). So take the dec ourselves here, while
			// still holding relayConnCountMutex, instead of trying to
			// hand ownership back. Leave replaced=true so OLD's
			// teardown's belt-and-suspenders check also refuses to
			// dec, keeping the invariant "at most one dec per inc".
			//
			// In practice the OLD <= MaxConnectionsPerRelay invariant
			// means this branch is unreachable for the current
			// constant cap; it becomes reachable if
			// MaxConnectionsPerRelay is ever hot-reloaded to a lower
			// value mid-flight. The fix-up is cheap so do it
			// unconditionally.
			if transferred && curr > 0 {
				s.relayConnCount[relayAddrStr]--
				if s.relayConnCount[relayAddrStr] == 0 {
					delete(s.relayConnCount, relayAddrStr)
				}
			}
			s.relayConnCountMutex.Unlock()
			s.remoteConnectionMapMutex.Unlock()
			s.device.ReleasePoolPacket(innerPkt)
			log.Critical("server-relay[HandleRelayForward] relay %s exceeded MaxConnectionsPerRelay (%d), dropping forward",
				relayAddrStr, MaxConnectionsPerRelay)
			return fmt.Errorf("relay forward cap exceeded")
		}
		if !transferred {
			s.relayConnCount[relayAddrStr]++
		}
		s.relayConnCountMutex.Unlock()

		conn = &UdpConn{mapKey: connKey, timeoutUpdate: make(chan struct{}, 1), evicted: make(chan struct{})}
		conn.timeoutMs.Store(DefaultAgentConnectionTimeoutMs)
		conn.ConnData = &core.ConnectionData{
			InitTime:           recvTime,
			LastLocalRecvTime:  recvTime,
			Device:             s.device,
			LocalAddr:          s.listenAddr,
			RemoteAddr:         relayAddr,
			RealRemoteAddr:     realAddr,
			RequireKnockCookie: true,
			// CookieStore omitted: see udpserver.go for rationale.
			RemoteTransactionMap: make(map[uint64]*core.RemoteTransaction),
			TimeoutMs:            DefaultAgentConnectionTimeoutMs,
			SendQueue:            make(chan *core.Packet, PacketQueueSizePerConnection),
			RecvQueue:            make(chan *core.Packet, PacketQueueSizePerConnection),
			BlockSignal:          make(chan struct{}),
			SetTimeoutSignal:     make(chan struct{}),
			StopSignal:           make(chan struct{}),
		}
		s.remoteConnectionMap[connKey] = conn
		s.trackRelaySlot(conn)
		s.remoteConnectionMapMutex.Unlock()

		s.wg.Add(1)
		go s.connectionRoutine(conn)
		log.Info("server-relay[HandleRelayForward] new relay connection %s (real client %s, key=%s, slotTransferred=%v)",
			relayAddrStr, realAddr, connKey, transferred)
	}

	conn.ConnData.ForwardInboundPacket(innerPkt)
	return nil
}
