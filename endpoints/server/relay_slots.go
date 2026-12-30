package server

import (
	"container/list"
	"sync/atomic"

	"github.com/OpenNHP/opennhp/nhp/log"
)

// A relay reports each client by IP and port, and behind a reverse proxy the
// port changes with nearly every HTTP request. One client can therefore take
// any number of the relay's MaxConnectionsPerRelay slots, and each stays taken
// until its idle timeout. Refusing new clients at the cap would let one client
// lock out all others behind the relay, so a full relay gives up a slot of the
// client that holds the most instead.
//
// IMPORTANT: Everything in this file requires remoteConnectionMapMutex.

// relaySlots lists the evictable connections of one relay by client, as
// grouped by keyForIP. Each list is ordered from most to least recently used
// and is never empty.
type relaySlots map[string]*list.List

// trackRelaySlot makes a relay-forwarded connection evictable.
func (s *UdpServer) trackRelaySlot(conn *UdpConn) {
	relay := conn.ConnData.RemoteAddr.String()
	client := keyForAddr(conn.ConnData.RealRemoteAddr)
	if s.relaySlotsByAddr == nil {
		s.relaySlotsByAddr = make(map[string]relaySlots)
	}
	slots := s.relaySlotsByAddr[relay]
	if slots == nil {
		slots = make(relaySlots)
		s.relaySlotsByAddr[relay] = slots
	}
	if slots[client] == nil {
		slots[client] = list.New()
	}
	conn.relaySlot = slots[client].PushFront(conn)
}

// touchRelaySlot marks the connection as its client's most recently used.
func (s *UdpServer) touchRelaySlot(conn *UdpConn) {
	if conn.relaySlot == nil {
		return
	}
	client := keyForAddr(conn.ConnData.RealRemoteAddr)
	s.relaySlotsByAddr[conn.ConnData.RemoteAddr.String()][client].MoveToFront(conn.relaySlot)
}

// untrackRelaySlot makes the connection no longer evictable. It does nothing
// for a connection that is not tracked, and does not change relayConnCount.
func (s *UdpServer) untrackRelaySlot(conn *UdpConn) {
	if conn.relaySlot == nil {
		return
	}
	relay := conn.ConnData.RemoteAddr.String()
	client := keyForAddr(conn.ConnData.RealRemoteAddr)
	slots := s.relaySlotsByAddr[relay]
	slots[client].Remove(conn.relaySlot)
	conn.relaySlot = nil
	if slots[client].Len() == 0 {
		delete(slots, client)
	}
	if len(slots) == 0 {
		delete(s.relaySlotsByAddr, relay)
	}
}

// evictRelaySlot closes one connection of the relay to make room for a new one
// from client, and reports whether it did. The caller takes over the evicted
// connection's place in relayConnCount.
//
// It takes the least recently used connection of the client holding the most.
// On a tie the newcomer pays with its own; otherwise the longest unused goes.
func (s *UdpServer) evictRelaySlot(relay, client string) bool {
	slots := s.relaySlotsByAddr[relay]
	var victim *UdpConn
	highestCount := 0
	if own := slots[client]; own != nil {
		victim, highestCount = own.Back().Value.(*UdpConn), own.Len()
	}
	ownHighestCount := highestCount
	for _, conns := range slots {
		n := conns.Len()
		if n < highestCount || n == ownHighestCount {
			continue
		}
		oldestConn := conns.Back().Value.(*UdpConn)
		if n > highestCount || lastConnRecv(oldestConn) < lastConnRecv(victim) {
			victim, highestCount = oldestConn, n
		}
	}
	// no candidate to evict
	if victim == nil {
		return false
	}

	s.untrackRelaySlot(victim)
	victim.replaced.Store(true)
	delete(s.remoteConnectionMap, victim.mapKey)
	close(victim.evicted)
	if count := s.relayEvictions.Add(1); count == 1 || count%1000 == 0 {
		log.Warning("relay %s is at its limit of %d connections; closed one of the %d held by client %s (total evictions: %d)",
			relay, MaxConnectionsPerRelay, highestCount, keyForAddr(victim.ConnData.RealRemoteAddr), count)
	}
	return true
}

func lastConnRecv(conn *UdpConn) int64 {
	return atomic.LoadInt64(&conn.ConnData.LastLocalRecvTime)
}
