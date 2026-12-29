package service

import (
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	privateCheckpointBytes = 32 << 20
	privateCheckpointCount = 256
	privateCheckpointIdle  = 10 * time.Minute
)

type privateLevel struct {
	update *leapmuxv1.WorkerStateUpdate
	dirty  bool
}

type privateCheckpoint struct {
	id     string
	owner  userid.UserID
	client string
	origin channel.CallerOrigin
	grants authscope.ScopeSet
	levels map[privateStateKey]privateLevel
	size   int
	used   time.Time
	active bool
}

func (opts PrivateSubscribeOptions) canResume(owner userid.UserID) bool {
	return opts.BatchSnapshot && opts.ClientID != "" && opts.caller.UserID.MatchesUser(owner) &&
		opts.caller.IsLiveDirectAccount() && len(opts.Domains) == 0 && len(opts.AgentIDs) == 0 && len(opts.TerminalIDs) == 0
}

// Only snapshot levels with a complete replacement or an explicit removal
// belong here. Commands, controls and transient levels replay independently.
func retainedPrivateLevel(u *leapmuxv1.WorkerStateUpdate) bool {
	switch u.GetUpdate().(type) {
	case *leapmuxv1.WorkerStateUpdate_AgentState, *leapmuxv1.WorkerStateUpdate_AgentRemoved,
		*leapmuxv1.WorkerStateUpdate_TerminalState, *leapmuxv1.WorkerStateUpdate_TerminalRemoved,
		*leapmuxv1.WorkerStateUpdate_TabPayloadRegistered, *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked,
		*leapmuxv1.WorkerStateUpdate_TabAttention, *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return true
	default:
		return false
	}
}

func (c *privateCheckpoint) put(key privateStateKey, u *leapmuxv1.WorkerStateUpdate, dirty bool) {
	old, exists := c.levels[key]
	if !exists {
		// A dirty key without a removal still occupies space.
		c.size += len(key.entityKey)
	}
	c.size += proto.Size(u) - proto.Size(old.update)
	c.levels[key] = privateLevel{update: u, dirty: dirty}
}

// The comparison uses complete authorized values, before sender.add removes
// the shared presets. Never infer a removal when the pass lost a payload.
func (s *privateEventSubscriber) snapshotChanges(opts PrivateSubscribeOptions, snap PrivateSnapshotResult, base *privateCheckpoint) ([]*leapmuxv1.WorkerStateUpdate, *privateCheckpoint, string) {
	var next *privateCheckpoint
	// Best-effort task counts can populate the display, but cannot prove
	// that a retained level still matches the Worker.
	if opts.canResume(s.owner) && !snap.payloadsIncomplete && !snap.activityIncomplete {
		next = &privateCheckpoint{
			id: id.Generate(), owner: s.owner, client: opts.ClientID,
			origin: opts.caller.Origin, grants: opts.caller.Scopes,
			levels: make(map[privateStateKey]privateLevel), active: true,
		}
	}
	full := make([]*leapmuxv1.WorkerStateUpdate, 0, len(snap.Updates))
	var changes []*leapmuxv1.WorkerStateUpdate
	for _, u := range snap.Updates {
		if !s.authorized(u) {
			continue
		}
		full = append(full, u)
		if next != nil && retainedPrivateLevel(u) {
			key, _ := classifyWorkerStateUpdate(u)
			next.put(key, u, false)
			if next.size > privateCheckpointBytes {
				next = nil
				continue
			}
			if base != nil {
				old := base.levels[key]
				if !old.dirty && proto.Equal(u, old.update) {
					continue
				}
			}
		}
		if base != nil {
			changes = append(changes, u)
		}
	}
	if next == nil || base == nil {
		return full, next, ""
	}
	for key, level := range base.levels {
		if _, ok := next.levels[key]; ok {
			continue
		}
		removed := level.update
		if !level.dirty {
			removed = privateRemoval(level.update)
		}
		if !s.authorized(removed) {
			return full, next, ""
		}
		changes = append(changes, removed)
	}
	return changes, next, base.id
}

// A token belongs exclusively to its stream until the final delivery has
// returned. A matching reconnect takes ownership under the same lock.
type privateCheckpoints struct {
	mu      sync.Mutex
	clock   quartz.Clock
	entries map[string]*privateCheckpoint
	bytes   int
}

func (c *privateCheckpoints) trim(now time.Time) {
	for key, entry := range c.entries {
		if now.Sub(entry.used) >= privateCheckpointIdle {
			c.bytes -= entry.size
			delete(c.entries, key)
		}
	}
	for c.bytes > privateCheckpointBytes || len(c.entries) > privateCheckpointCount {
		var oldest *privateCheckpoint
		for _, entry := range c.entries {
			if oldest == nil || entry.used.Before(oldest.used) {
				oldest = entry
			}
		}
		c.bytes -= oldest.size
		delete(c.entries, oldest.id)
	}
}

func (c *privateCheckpoints) claim(owner userid.UserID, boot string, opts PrivateSubscribeOptions) *privateCheckpoint {
	if !opts.canResume(owner) || opts.WorkerBootID != boot || opts.CheckpointID == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trim(c.clock.Now())
	entry := c.entries[opts.CheckpointID]
	if entry == nil || entry.active || !entry.owner.MatchesUser(owner) || entry.client != opts.ClientID || entry.grants != opts.caller.Scopes || entry.origin != opts.caller.Origin {
		return nil
	}
	delete(c.entries, entry.id)
	c.bytes -= entry.size
	return entry
}

func (c *privateCheckpoints) admit(entry *privateCheckpoint) string {
	if entry == nil || entry.size > privateCheckpointBytes {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return ""
	}
	entry.used = c.clock.Now()
	c.entries[entry.id] = entry
	c.bytes += entry.size
	c.trim(entry.used)
	if c.entries[entry.id] == nil {
		return ""
	}
	return entry.id
}

func (c *privateCheckpoints) retire(token string, success bool) {
	if token == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	c.trim(now)
	if entry := c.entries[token]; entry != nil {
		if !success {
			delete(c.entries, token)
			c.bytes -= entry.size
			return
		}
		entry.active = false
		entry.used = now
	}
}

// The client may or may not receive a live update. A dirty key forces a
// resend even when the authoritative level reverts to its earlier value.
func (c *privateCheckpoints) markDirty(token string, u *leapmuxv1.WorkerStateUpdate) {
	if token == "" || !retainedPrivateLevel(u) {
		return
	}
	key, ok := classifyWorkerStateUpdate(u)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[token]
	if entry == nil {
		return
	}
	now := c.clock.Now()
	c.bytes -= entry.size
	if !ok || key.entityKey == "" || now.Sub(entry.used) >= privateCheckpointIdle {
		delete(c.entries, token)
		return
	}
	// A dirty key is always resent. If it disappears we need only the
	// removal, or nil to require a full snapshot for an unsupported clear.
	// The key alone identifies agent removals, attention and status clears.
	// Terminal removals and payload revocations also carry type or shell data.
	if !entry.levels[key].dirty || u.GetTerminalState() != nil || u.GetTerminalRemoved() != nil ||
		u.GetTabPayloadRegistered() != nil || u.GetTabPayloadRevoked() != nil {
		entry.put(key, privateRemoval(u), true)
	}
	entry.used = now
	c.bytes += entry.size
	// Admission and lookup already purge expired entries. A live write
	// never adds a token, so only the byte limit can require eviction.
	if c.bytes > privateCheckpointBytes {
		c.trim(now)
	}
}

func (c *privateCheckpoints) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.bytes = 0
}
