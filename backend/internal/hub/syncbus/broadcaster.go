// Package syncbus defines the fan-out abstraction between committed Hub SQL
// mutations and `/ws/userevents` subscribers. All Notification fields are plain
// serializable values so a multi-Hub deployment can swap in a distributed
// transport (PostgreSQL LISTEN/NOTIFY, NATS, or Valkey) without changing
// services or SQL transactions.
package syncbus

import (
	"context"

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
	AccountDomainKeyring
)

// PresenceNotification carries the latest user-wide active-client presence state.
type PresenceNotification struct {
	ActiveClientID     string
	Seq                uint64
	UpdatedAtUnixMilli int64
}

func presenceNewer(next, cur PresenceNotification) bool {
	if next.Seq > 0 || cur.Seq > 0 {
		return next.Seq >= cur.Seq
	}
	return next.UpdatedAtUnixMilli >= cur.UpdatedAtUnixMilli
}

// Notification is a strictly serializable post-commit wakeup signal delivered
// to `/ws/userevents` subscribers.
type Notification struct {
	Rev            uint64
	Domains        DomainMask
	AccountDomains AccountDomainMask
	Presence       *PresenceNotification
}

// Clone returns a deep copy safe to hand across goroutine boundaries.
func (n Notification) Clone() Notification {
	out := n
	if n.Presence != nil {
		p := *n.Presence
		out.Presence = &p
	}
	return out
}

// Merge folds other into n in place, keeping the maximum rev, unioned domains,
// and latest user-wide presence update.
func (n *Notification) Merge(other Notification) {
	if other.Rev > n.Rev {
		n.Rev = other.Rev
	}
	n.Domains |= other.Domains
	n.AccountDomains |= other.AccountDomains

	if other.Presence != nil {
		if n.Presence == nil || presenceNewer(*other.Presence, *n.Presence) {
			p := *other.Presence
			n.Presence = &p
		}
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
