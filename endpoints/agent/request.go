package agent

import (
	"encoding/json"
	"net"
	"time"

	"github.com/OpenNHP/opennhp/nhp/common"
	"github.com/OpenNHP/opennhp/nhp/core"
	"github.com/OpenNHP/opennhp/nhp/log"
)

// note: code in request.go is for nhp-agent to send request to nhp-server.

// requestIdentity is the user identity an OTP or register message is built
// from. It is a value, so a caller can send one request under an identity other
// than the agent's own without writing that identity into the agent.
type requestIdentity struct {
	userId   string
	deviceId string
	orgId    string
	userData map[string]any
}

// currentRequestIdentity copies the agent's knock identity under
// knockUserMutex. UserData is the agent's own map, not a copy: SetKnockUser
// replaces that map and never writes into it.
func (a *UdpAgent) currentRequestIdentity() requestIdentity {
	a.knockUserMutex.RLock()
	defer a.knockUserMutex.RUnlock()
	id := requestIdentity{deviceId: a.deviceId}
	if a.knockUser != nil {
		id.userId = a.knockUser.UserId
		id.orgId = a.knockUser.OrganizationId
		id.userData = a.knockUser.UserData
	}
	return id
}

// responseWaitMargin is how long past the device's transaction timeout
// awaitResponse keeps waiting. The transaction's own timer starts only once
// the device has encrypted the request, a little after the caller queued it,
// so the margin lets the transaction's answer win whenever there is one.
const responseWaitMargin = time.Second

// awaitResponse waits for the reply to a request queued on sendMsgCh. See
// awaitResponseWithin.
func (a *UdpAgent) awaitResponse(md *core.MsgData) (*core.PacketParserData, error) {
	timeout := time.Duration(a.device.LocalTransactionTimeout())*time.Millisecond + responseWaitMargin
	return a.awaitResponseWithin(md, timeout)
}

// awaitResponseWithin waits for the reply on md.ResponseMsgCh, for at most
// timeout and no longer than the agent runs.
//
// The device answers that channel when its transaction completes, fails or
// times out, but a request can be lost before it has a transaction: the send
// routine drops it when the server address cannot be dialed, a full
// msgToPacketQueue drops it, and so does a Stop that wins the race with the
// enqueue. A caller that only receives then waits forever, and for the SDK
// exports that is an app thread that never comes back. The timer and the stop
// signal bound the wait for every such path.
//
// Because the caller may now leave first, md.ResponseMsgCh must be buffered
// and must not be closed by the caller: a late answer has to find room instead
// of blocking a device routine, or panicking on a closed channel.
func (a *UdpAgent) awaitResponseWithin(md *core.MsgData, timeout time.Duration) (*core.PacketParserData, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case ppd := <-md.ResponseMsgCh:
		return ppd, nil
	case <-a.signals.stop:
		return replyOr(md, common.ErrPacketToMessageRoutineStopped)
	case <-timer.C:
		return replyOr(md, common.ErrTransactionFailedByTimeout)
	}
}

// replyOr returns the reply if one is already waiting on md.ResponseMsgCh, and
// err otherwise. When a reply and the stop signal (or the timer) are ready
// together, select picks one of them at random; a reply that has arrived must
// not be thrown away, because the server has already acted on the request.
func replyOr(md *core.MsgData, err error) (*core.PacketParserData, error) {
	select {
	case ppd := <-md.ResponseMsgCh:
		return ppd, nil
	default:
		return nil, err
	}
}

func (a *UdpAgent) RequestOtp(target *KnockTarget) error {
	return a.requestOtpAs(a.currentRequestIdentity(), target)
}

// requestOtpAs sends NHP-OTP under id. The SDK registration path passes the
// registration identity here instead of installing it on the agent, so the
// agent's knock identity is never touched and concurrent calls cannot leave
// one call's identity behind.
func (a *UdpAgent) requestOtpAs(id requestIdentity, target *KnockTarget) error {
	otpMsg := &common.AgentOTPMsg{
		UserId:         id.userId,
		DeviceId:       id.deviceId,
		OrganizationId: id.orgId,
		AuthServiceId:  target.AuthServiceId,
		PublicKey:      a.PublicKeyBase64ByCipherScheme(),
		UserData:       id.userData,
	}
	otpBytes, _ := json.Marshal(otpMsg) //nolint:gosec // G117: Passcode is unset here (this builds the OTP *request*, not a response) and the message is sent over the encrypted NHP channel, not logged

	serverPeer := target.GetServerPeerForScheme(a.config.DefaultCipherScheme)
	if serverPeer == nil {
		log.Critical("agent(%s)[RequestOtp] server is not assigned", otpMsg.UserId)
		return common.ErrKnockServerNotFound
	}
	inst := target.PickInstance()
	if inst == nil {
		log.Critical("agent(%s)[RequestOtp] no instance available", otpMsg.UserId)
		return common.ErrKnockServerNotFound
	}
	sendAddr, addrErr := inst.SendAddrErr()
	if addrErr != nil {
		log.Critical("agent(%s)[RequestOtp] cannot reach server (instance %s): %v", otpMsg.UserId, inst.HostPort(), addrErr)
		return common.ErrKnockServerNotFound
	}

	otpMd := &core.MsgData{
		RemoteAddr:    sendAddr.(*net.UDPAddr),
		HeaderType:    core.NHP_OTP,
		CipherScheme:  a.config.DefaultCipherScheme,
		TransactionId: a.device.NextCounterIndex(),
		Compress:      true,
		Message:       otpBytes,
		PeerPk:        serverPeer.PublicKey(),
	}

	if !a.IsRunning() {
		log.Error("agent(%s#%d)[RequestOtp] MsgData channel closed or being closed, skip sending", otpMsg.UserId, otpMd.TransactionId)
		return common.ErrPacketToMessageRoutineStopped
	}

	// IsRunning() above is only a cheap fast-path reject; it cannot make
	// the bare send safe, because Stop() can win the race between the
	// check and the send and close(sendMsgCh) underneath us (these request
	// methods do not register with a.wg, so wg.Wait() in Stop() does not
	// wait for them — unlike Knock). signals.stop is closed BEFORE
	// sendMsgCh in Stop(), so selecting on it means we either send while
	// the channel is still open or bail out cleanly — never send on a
	// closed channel. device will create or find existing connection and
	// sends the MsgAssembler via that connection.
	select {
	case a.sendMsgCh <- otpMd:
	case <-a.signals.stop:
		log.Error("agent(%s#%d)[RequestOtp] message routine stopped, skip sending", otpMsg.UserId, otpMd.TransactionId)
		return common.ErrPacketToMessageRoutineStopped
	}

	log.Info("agent(%s#%d)[RequestOtp] sending otp request", otpMsg.UserId, otpMd.TransactionId)
	return nil
}

func (a *UdpAgent) RegisterPublicKey(otp string, target *KnockTarget) (rakMsg *common.ServerRegisterAckMsg, err error) {
	return a.registerPublicKeyAs(a.currentRequestIdentity(), otp, target)
}

// registerPublicKeyAs sends NHP-REG under id and waits for the reply. See
// requestOtpAs for why the identity is an argument.
func (a *UdpAgent) registerPublicKeyAs(id requestIdentity, otp string, target *KnockTarget) (rakMsg *common.ServerRegisterAckMsg, err error) {
	regMsg := &common.AgentRegisterMsg{
		UserId:         id.userId,
		DeviceId:       id.deviceId,
		OrganizationId: id.orgId,
		AuthServiceId:  target.AuthServiceId,
		OTP:            otp,
		PublicKey:      a.PublicKeyBase64ByCipherScheme(),
		UserData:       id.userData,
	}
	regBytes, _ := json.Marshal(regMsg)

	serverPeer := target.GetServerPeerForScheme(a.config.DefaultCipherScheme)
	if serverPeer == nil {
		log.Critical("agent(%s)[RegisterPublicKey] server is not assigned", regMsg.UserId)
		return nil, common.ErrKnockServerNotFound
	}
	inst := target.PickInstance()
	if inst == nil {
		log.Critical("agent(%s)[RegisterPublicKey] no instance available", regMsg.UserId)
		return nil, common.ErrKnockServerNotFound
	}
	sendAddr, addrErr := inst.SendAddrErr()
	if addrErr != nil {
		log.Critical("agent(%s)[RegisterPublicKey] cannot reach server (instance %s): %v", regMsg.UserId, inst.HostPort(), addrErr)
		return nil, common.ErrKnockServerNotFound
	}
	addrStr := sendAddr.String()

	regMd := &core.MsgData{
		RemoteAddr:    sendAddr.(*net.UDPAddr),
		HeaderType:    core.NHP_REG,
		CipherScheme:  a.config.DefaultCipherScheme,
		TransactionId: a.device.NextCounterIndex(),
		Compress:      true,
		Message:       regBytes,
		PeerPk:        serverPeer.PublicKey(),
		// Buffered, and never closed here: see awaitResponseWithin.
		ResponseMsgCh: make(chan *core.PacketParserData, 1),
	}

	if !a.IsRunning() {
		log.Error("agent(%s#%d)[RegisterPublicKey] MsgData channel closed or being closed, skip sending", regMsg.UserId, regMd.TransactionId)
		return nil, common.ErrPacketToMessageRoutineStopped
	}

	// See RequestOtp: select on signals.stop so a concurrent Stop() that
	// closes sendMsgCh after the IsRunning() check can't panic the send.
	select {
	case a.sendMsgCh <- regMd:
	case <-a.signals.stop:
		log.Error("agent(%s#%d)[RegisterPublicKey] message routine stopped, skip sending", regMsg.UserId, regMd.TransactionId)
		return nil, common.ErrPacketToMessageRoutineStopped
	}

	// block until the transaction completes, the agent stops, or the wait
	// times out
	serverPpd, waitErr := a.awaitResponse(regMd)
	if waitErr != nil {
		log.Error("agent(%s#%d)[RegisterPublicKey] no response from server %s: %v", regMsg.UserId, regMd.TransactionId, addrStr, waitErr)
		return nil, waitErr
	}

	if serverPpd.Error != nil {
		log.Error("agent(%s#%d)[RegisterPublicKey] failed to receive response from server %s: %v", regMsg.UserId, regMd.TransactionId, addrStr, serverPpd.Error)
		err = serverPpd.Error
		return nil, err
	}

	if serverPpd.HeaderType != core.NHP_RAK {
		log.Error("agent(%s#%d)[RegisterPublicKey] response has wrong type: %s", regMsg.UserId, regMd.TransactionId, core.HeaderTypeToString(serverPpd.HeaderType))
		err = common.ErrTransactionRepliedWithWrongType
		return nil, err
	}

	rakMsg = &common.ServerRegisterAckMsg{}
	err = json.Unmarshal(serverPpd.BodyMessage, rakMsg)
	if err != nil {
		log.Error("agent(%s#%d)[RegisterPublicKey] failed to parse %s message: %v", regMsg.UserId, regMd.TransactionId, core.HeaderTypeToString(serverPpd.HeaderType), err)
		return nil, err
	}

	if rakMsg.ErrCode != common.ErrSuccess.ErrorCode() {
		log.Error("agent(%s#%d)[RegisterPublicKey] response error: %s", regMsg.UserId, regMd.TransactionId, rakMsg.ErrMsg)
		err = common.ErrorFromResponse(rakMsg.ErrCode, rakMsg.ErrMsg)
		return rakMsg, err
	}

	log.Info("agent(%s#%d)[RegisterPublicKey] succeed", regMsg.UserId, regMd.TransactionId)
	return rakMsg, nil
}

func (a *UdpAgent) ListResource(target *KnockTarget) (lrtMsg *common.ServerListResultMsg, err error) {
	a.knockUserMutex.RLock()
	lstMsg := &common.AgentListMsg{
		UserId:         a.knockUser.UserId,
		DeviceId:       a.deviceId,
		OrganizationId: a.knockUser.OrganizationId,
		AuthServiceId:  target.AuthServiceId,
		UserData:       a.knockUser.UserData,
	}
	a.knockUserMutex.RUnlock()
	lstBytes, _ := json.Marshal(lstMsg)

	serverPeer := target.GetServerPeer()
	if serverPeer == nil {
		log.Critical("agent(%s)[ListResource] server is not assigned", lstMsg.UserId)
		return nil, common.ErrKnockServerNotFound
	}
	inst := target.PickInstance()
	if inst == nil {
		log.Critical("agent(%s)[ListResource] no instance available", lstMsg.UserId)
		return nil, common.ErrKnockServerNotFound
	}
	sendAddr, addrErr := inst.SendAddrErr()
	if addrErr != nil {
		log.Critical("agent(%s)[ListResource] cannot reach server (instance %s): %v", lstMsg.UserId, inst.HostPort(), addrErr)
		return nil, common.ErrKnockServerNotFound
	}
	addrStr := sendAddr.String()

	lstMd := &core.MsgData{
		RemoteAddr:    sendAddr.(*net.UDPAddr),
		HeaderType:    core.NHP_LST,
		CipherScheme:  a.config.DefaultCipherScheme,
		TransactionId: a.device.NextCounterIndex(),
		Compress:      true,
		Message:       lstBytes,
		PeerPk:        serverPeer.PublicKey(),
		ResponseMsgCh: make(chan *core.PacketParserData),
	}

	if !a.IsRunning() {
		log.Error("agent(%s#%d)[ListResource] MsgData channel closed or being closed, skip sending", lstMsg.UserId, lstMd.TransactionId)
		return nil, common.ErrPacketToMessageRoutineStopped
	}

	// See RequestOtp: select on signals.stop so a concurrent Stop() that
	// closes sendMsgCh after the IsRunning() check can't panic the send.
	select {
	case a.sendMsgCh <- lstMd:
	case <-a.signals.stop:
		log.Error("agent(%s#%d)[ListResource] message routine stopped, skip sending", lstMsg.UserId, lstMd.TransactionId)
		return nil, common.ErrPacketToMessageRoutineStopped
	}

	// block until transaction completes
	serverPpd := <-lstMd.ResponseMsgCh
	close(lstMd.ResponseMsgCh)

	if serverPpd.Error != nil {
		log.Error("agent(%s#%d)[ListResource] failed to receive response from server %s: %v", lstMsg.UserId, lstMd.TransactionId, addrStr, serverPpd.Error)
		err = serverPpd.Error
		return nil, err
	}

	if serverPpd.HeaderType != core.NHP_LRT {
		log.Error("agent(%s#%d)[ListResource] response has wrong type: %s", lstMsg.UserId, lstMd.TransactionId, core.HeaderTypeToString(serverPpd.HeaderType))
		err = common.ErrTransactionRepliedWithWrongType
		return nil, err
	}

	lrtMsg = &common.ServerListResultMsg{}
	err = json.Unmarshal(serverPpd.BodyMessage, lrtMsg)
	if err != nil {
		log.Error("agent(%s#%d)[ListResource] failed to parse %s message: %v", lstMsg.UserId, lstMd.TransactionId, core.HeaderTypeToString(serverPpd.HeaderType), err)
		return nil, err
	}

	if lrtMsg.ErrCode != common.ErrSuccess.ErrorCode() {
		log.Error("agent(%s#%d)[ListResource] list response error: %s", lstMsg.UserId, lstMd.TransactionId, lrtMsg.ErrMsg)
		err = common.ErrorFromResponse(lrtMsg.ErrCode, lrtMsg.ErrMsg)
		return lrtMsg, err
	}

	log.Info("agent(%s#%d)[ListResource] succeed", lstMsg.UserId, lstMd.TransactionId)
	return lrtMsg, nil
}
