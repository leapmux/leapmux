package service

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/util/userid"
)

const (
	maxLayoutBytes   = 32 << 20
	maxLayoutEntries = 256
	layoutIdleTime   = 10 * time.Minute
)

type layoutScope struct {
	user   userid.UserID
	grants authscope.ScopeSet
	admin  bool
	filter string
}

func (s layoutScope) matches(other layoutScope) bool {
	return s.user.MatchesUser(other.user) && s.grants == other.grants && s.admin == other.admin && s.filter == other.filter
}

func (req userEventsRequest) scope(user *auth.UserInfo) layoutScope {
	// The parser splits IDs at commas and deduplicates them in requested.
	return layoutScope{user.ID, user.Scopes, user.IsAdmin, strings.Join(slices.Sorted(maps.Keys(req.requested)), ",")}
}

type layoutCheckpoint struct {
	scope    layoutScope
	baseline *layoutBaseline
	used     time.Time
}

// Entries are ordered by last use. Dropping a cache entry never changes
// the baseline of a connected reader.
type layoutCheckpoints struct {
	mu      sync.Mutex
	clock   quartz.Clock
	entries []layoutCheckpoint
	bytes   int
}

func (c *layoutCheckpoints) trim(now time.Time) {
	for len(c.entries) > 0 && (now.Sub(c.entries[0].used) >= layoutIdleTime || len(c.entries) > maxLayoutEntries || c.bytes > maxLayoutBytes) {
		c.bytes -= c.entries[0].baseline.size
		c.entries[0] = layoutCheckpoint{}
		c.entries = c.entries[1:]
	}
}

func (c *layoutCheckpoints) remember(scope layoutScope, next *layoutBaseline) {
	if next == nil || next.size > maxLayoutBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	c.entries = append(c.entries, layoutCheckpoint{scope, next, now})
	c.bytes += next.size
	c.trim(now)
}

func (c *layoutCheckpoints) lookup(scope layoutScope, id string, rev uint64) *layoutBaseline {
	if id == "full" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	c.trim(now)
	for i, entry := range c.entries {
		b := entry.baseline
		if b.id == id && entry.scope.matches(scope) && scope.user.Matches(b.snapshot.UserId) && b.snapshot.Rev <= rev {
			entry.used = now
			c.entries = append(slices.Delete(c.entries, i, i+1), entry)
			return b
		}
	}
	return nil
}
