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

type messagingChannelKey struct {
	owner, channelID string
}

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
	leases     map[messagingChannelKey]MessagingLease
}

// EnableMessagingListeners starts the registry's listener authority. A
// predecessor's lease can survive its Hub process, so hold grants for one
// lease interval after the new Hub starts.
func (m *Manager) EnableMessagingListeners(clock quartz.Clock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messaging = &messagingRegistry{
		clock: clock, notBefore: clock.Now().Add(MessagingLeaseDuration),
		membership: make(map[string]uint64), leases: make(map[messagingChannelKey]MessagingLease),
	}
	for owner := range m.connsByOwner {
		m.publishMessagingMembershipLocked(owner)
	}
}

func (m *Manager) publishMessagingMembershipLocked(owner string) {
	r := m.messaging
	if r == nil || owner == "" {
		return
	}
	var online []string
	for workerID, conn := range m.conns {
		if conn.owner == owner && !m.deregistering[workerID] {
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
		conn := m.conns[workerID]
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
		connectionID != strconv.FormatUint(conn.ConnID(), 10) || generation == 0 || generation != r.membership[owner] || revision == 0 {
		return MessagingLease{}, ErrMessagingLeaseUnavailable
	}
	for key, lease := range r.leases {
		if !now.Before(lease.expiresAt) {
			delete(r.leases, key)
		}
	}
	key := messagingChannelKey{owner, channelID}
	lease, active := r.leases[key]
	if active {
		if lease.WorkerID != workerID || lease.ConnectionID != connectionID || lease.LeaseID != leaseID ||
			lease.Revision != revision || lease.Generation != generation {
			return MessagingLease{}, ErrMessagingLeaseUnavailable
		}
	} else {
		if leaseID != "" {
			return MessagingLease{}, ErrMessagingLeaseUnavailable
		}
		lease = MessagingLease{
			WorkerID: workerID, ConnectionID: connectionID, LeaseID: id.Generate(), Revision: revision, Generation: generation,
		}
	}
	lease.expiresAt = now.Add(MessagingLeaseDuration)
	r.leases[key] = lease
	return lease, nil
}

func (m *Manager) ReleaseMessagingLease(owner, workerID, channelID, connectionID, leaseID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.messaging; r != nil {
		key := messagingChannelKey{owner, channelID}
		if lease, ok := r.leases[key]; ok && lease.WorkerID == workerID && lease.ConnectionID == connectionID && lease.LeaseID == leaseID {
			delete(r.leases, key)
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
	lease, ok := r.leases[messagingChannelKey{owner, channelID}]
	conn := m.conns[lease.WorkerID]
	if !ok || !r.clock.Now().Before(lease.expiresAt) || conn == nil || m.deregistering[lease.WorkerID] ||
		conn.owner != owner || lease.ConnectionID != strconv.FormatUint(conn.ConnID(), 10) || lease.Generation != r.membership[owner] {
		return MessagingLease{}, false
	}
	return lease, true
}
