// Package syncbus defines the fan-out abstraction between committed Hub SQL
// mutations and `/ws/userevents` subscribers. All Notification fields are plain
// serializable values so a multi-Hub deployment can swap in a distributed
// transport (PostgreSQL LISTEN/NOTIFY, NATS, or Valkey) without changing
// services or SQL transactions.
package syncbus

import (
	"context"
	"maps"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// DomainMask identifies which Hub SQL state domains changed.
type DomainMask uint32

const (
	DomainWorkspaces DomainMask = 1 << iota
	DomainSections
	DomainLayout
	DomainUserSettings
	DomainWorkers
	DomainLayoutJournal
)

// AccountDomainMask identifies which refetch-only account state domains changed.
type AccountDomainMask uint32

const (
	AccountDomainProfile AccountDomainMask = 1 << iota
	AccountDomainCredentials
	AccountDomainApps
	AccountDomainAdminSettings
)

// PresenceNotification carries the latest workspace active-client presence state.
type PresenceNotification struct {
	WorkspaceID        string
	ActiveClientID     string
	UpdatedAtUnixMilli int64
}

// Notification is a strictly serializable post-commit wakeup signal delivered
// to `/ws/userevents` subscribers.
type Notification struct {
	Rev             uint64
	Domains         DomainMask
	AccountDomains  AccountDomainMask
	PresenceUpdates map[string]PresenceNotification
	OriginClientID  string
	OriginClientSeq uint64
	// OriginAcks records the maximum observed client_seq per lane-scoped
	// origin client_id when multiple notifications coalesce into one frame.
	OriginAcks map[string]uint64
}

// Clone returns a deep copy safe to hand across goroutine boundaries.
func (n Notification) Clone() Notification {
	out := n
	if len(n.PresenceUpdates) > 0 {
		out.PresenceUpdates = make(map[string]PresenceNotification, len(n.PresenceUpdates))
		maps.Copy(out.PresenceUpdates, n.PresenceUpdates)
	}
	if len(n.OriginAcks) > 0 {
		out.OriginAcks = make(map[string]uint64, len(n.OriginAcks))
		maps.Copy(out.OriginAcks, n.OriginAcks)
	} else if n.OriginClientID != "" && n.OriginClientSeq > 0 {
		out.OriginAcks = map[string]uint64{n.OriginClientID: n.OriginClientSeq}
	}
	return out
}

// Merge folds other into n in place, keeping the maximum rev, unioned domains,
// latest presence per workspace, and maximum client_seq per origin client_id.
func (n *Notification) Merge(other Notification) {
	if other.Rev > n.Rev {
		n.Rev = other.Rev
	}
	n.Domains |= other.Domains
	n.AccountDomains |= other.AccountDomains

	if len(other.PresenceUpdates) > 0 {
		if n.PresenceUpdates == nil {
			n.PresenceUpdates = make(map[string]PresenceNotification, len(other.PresenceUpdates))
		}
		for wsID, upd := range other.PresenceUpdates {
			existing, ok := n.PresenceUpdates[wsID]
			if !ok || upd.UpdatedAtUnixMilli >= existing.UpdatedAtUnixMilli {
				n.PresenceUpdates[wsID] = upd
			}
		}
	}

	recordOrigin := func(clientID string, seq uint64) {
		if clientID == "" || seq == 0 {
			return
		}
		if n.OriginAcks == nil {
			n.OriginAcks = make(map[string]uint64, 1)
		}
		if seq > n.OriginAcks[clientID] {
			n.OriginAcks[clientID] = seq
		}
	}

	if n.OriginClientID != "" && n.OriginClientSeq > 0 {
		recordOrigin(n.OriginClientID, n.OriginClientSeq)
	}
	if other.OriginClientID != "" && other.OriginClientSeq > 0 {
		recordOrigin(other.OriginClientID, other.OriginClientSeq)
		if n.OriginClientID == "" || n.OriginClientID == other.OriginClientID {
			n.OriginClientID = other.OriginClientID
			if other.OriginClientSeq > n.OriginClientSeq {
				n.OriginClientSeq = other.OriginClientSeq
			}
		}
	}
	for cid, seq := range other.OriginAcks {
		recordOrigin(cid, seq)
	}
}

// SyncBroadcaster fans out post-commit Hub state notifications to connected
// `/ws/userevents` subscribers.
type SyncBroadcaster interface {
	Subscribe(ctx context.Context, userID userid.UserID, isAdmin bool) (<-chan Notification, func())
	Publish(userID userid.UserID, note Notification)
	PublishPresence(userID userid.UserID, update PresenceNotification)
	PublishAdmins(note Notification)
	PublishAll(note Notification)
	Close()
}
