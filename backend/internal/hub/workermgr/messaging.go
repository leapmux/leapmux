package workermgr

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/coder/quartz"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
)

const MessagingLeaseDuration = 20 * time.Second

var ErrMessagingLeaseUnavailable = errors.New("the messaging listener lease is unavailable")

type MessagingLease struct {
	WorkerID     string
	ConnectionID string
	LeaseID      string
	Revision     uint64
	Generation   uint64
	expiresAt    time.Time
}

type messagingRegistry struct {
	clock      quartz.Clock
	notBefore  time.Time
	generation uint64
	membership map[string]uint64
	leases     map[string]map[string]MessagingLease // owner -> channelID -> lease
}

func (m *Manager) removeOwnerConnLocked(owner, workerID string) {
	if owner == "" {
		return
	}
	bucket := m.ownerConns[owner]
	delete(bucket, workerID)
	if len(bucket) == 0 {
		delete(m.ownerConns, owner)
	}
}

// EnableMessagingListeners starts the registry's listener authority. A
// predecessor's lease can survive its Hub process, so hold grants for one
// lease interval after the new Hub starts.
func (m *Manager) EnableMessagingListeners(clock quartz.Clock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messaging = &messagingRegistry{
		clock: clock, notBefore: clock.Now().Add(MessagingLeaseDuration),
		membership: make(map[string]uint64), leases: make(map[string]map[string]MessagingLease),
	}
	for owner := range m.ownerConns {
		m.publishMessagingMembershipLocked(owner)
	}
}

func (m *Manager) publishMessagingMembershipLocked(owner string) {
	r := m.messaging
	if r == nil || owner == "" {
		return
	}
	ownerBucket := m.ownerConns[owner]
	var online []string
	for workerID := range ownerBucket {
		if !m.deregistering[workerID] {
			online = append(online, workerID)
		}
	}
	if len(online) == 0 {
		delete(r.membership, owner)
		return
	}
	slices.Sort(online)
	r.generation++
	r.membership[owner] = r.generation
	for _, workerID := range online {
		conn := ownerBucket[workerID]
		_ = conn.SendControl(&v1.ConnectResponse{Payload: &v1.ConnectResponse_MessagingListenerAssignment{
			MessagingListenerAssignment: &v1.MessagingListenerAssignment{
				ActiveWorkerId: online[0], OnlineWorkerIds: online, Generation: r.generation,
				ConnectionId: strconv.FormatUint(conn.ConnID(), 10),
			},
		}})
	}
}

func (m *Manager) RenewMessagingLease(owner, workerID, channelID, connectionID, leaseID string, revision, generation uint64) (MessagingLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.messaging
	if r == nil || m.fenced {
		return MessagingLease{}, ErrMessagingLeaseUnavailable
	}
	now := r.clock.Now()
	conn := m.conns[workerID]
	if now.Before(r.notBefore) || conn == nil || conn.owner != owner || m.deregistering[workerID] ||
		connectionID != strconv.FormatUint(conn.ConnID(), 10) || generation == 0 || revision == 0 {
		return MessagingLease{}, ErrMessagingLeaseUnavailable
	}
	ownerLeases := r.leases[owner]
	lease, active := ownerLeases[channelID]
	if active && !now.Before(lease.expiresAt) {
		delete(ownerLeases, channelID)
		active = false
	}
	if active {
		if lease.WorkerID != workerID || lease.ConnectionID != connectionID || lease.LeaseID != leaseID ||
			lease.Revision != revision || (generation != lease.Generation && generation != r.membership[owner]) {
			return MessagingLease{}, ErrMessagingLeaseUnavailable
		}
		if generation == r.membership[owner] {
			lease.Generation = generation
		}
	} else {
		if leaseID != "" || generation != r.membership[owner] {
			return MessagingLease{}, ErrMessagingLeaseUnavailable
		}
		lease = MessagingLease{
			WorkerID: workerID, ConnectionID: connectionID, LeaseID: id.Generate(), Revision: revision, Generation: generation,
		}
	}
	lease.expiresAt = now.Add(MessagingLeaseDuration)
	if ownerLeases == nil {
		ownerLeases = make(map[string]MessagingLease)
		r.leases[owner] = ownerLeases
	}
	ownerLeases[channelID] = lease
	return lease, nil
}

func (m *Manager) ReleaseMessagingLease(owner, workerID, channelID, connectionID, leaseID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.messaging; r != nil {
		ownerLeases := r.leases[owner]
		if lease, ok := ownerLeases[channelID]; ok && lease.WorkerID == workerID && lease.ConnectionID == connectionID && lease.LeaseID == leaseID {
			delete(ownerLeases, channelID)
			if len(ownerLeases) == 0 {
				delete(r.leases, owner)
			}
		}
	}
}

func (m *Manager) MessagingLease(owner, channelID string) (MessagingLease, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.messaging
	if r == nil || m.fenced {
		return MessagingLease{}, false
	}
	lease, ok := r.leases[owner][channelID]
	if !ok {
		return MessagingLease{}, false
	}
	conn := m.conns[lease.WorkerID]
	if !r.clock.Now().Before(lease.expiresAt) || conn == nil || m.deregistering[lease.WorkerID] ||
		conn.owner != owner || lease.ConnectionID != strconv.FormatUint(conn.ConnID(), 10) {
		return MessagingLease{}, false
	}
	return lease, true
}

// HasActiveMessagingLease reports whether workerID currently holds at least one
// live, non-expired messaging listener lease for owner on its active connection.
func (m *Manager) HasActiveMessagingLease(owner, workerID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.messaging
	if r == nil || m.fenced {
		return false
	}
	conn := m.conns[workerID]
	if conn == nil || conn.owner != owner || m.deregistering[workerID] {
		return false
	}
	connID := strconv.FormatUint(conn.ConnID(), 10)
	now := r.clock.Now()
	for _, lease := range r.leases[owner] {
		if lease.WorkerID == workerID && lease.ConnectionID == connID && now.Before(lease.expiresAt) {
			return true
		}
	}
	return false
}
