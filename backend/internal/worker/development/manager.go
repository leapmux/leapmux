// Package development owns Worker-side execution, transfers and integration checks.
package development

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const lease = time.Minute
const MaxChunk = 64 << 10

var ErrRefused = errors.New("operation refused")

type identity struct {
	user, tab, relay, launch string
	origin                   channel.CallerOrigin
	direct                   *channel.ChannelLifetime
}

func principal(c channel.Caller) identity {
	i := identity{user: c.UserID.String(), origin: c.Origin, tab: c.SourceTabID, relay: c.RelayWorkerID, launch: c.ControlLaunchID}
	if c.IsDirectAccount() {
		i.direct = c.ChannelLifetime
	}
	return i
}

type session struct {
	id         string
	owner      identity
	value      any
	cleanup    func()
	generation uint64
	timer      *quartz.Timer
	stop       func() bool
}

type Manager struct {
	root, home string
	clock      quartz.Clock
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	active     map[string]*session
	jobs       sync.WaitGroup
	records    sync.Mutex
	running    map[string]context.CancelFunc
	sweep      *quartz.Timer
}

func New(dataDir, home string, clock quartz.Clock) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{running: map[string]context.CancelFunc{}, root: dataDir, home: home, clock: clock, ctx: ctx, cancel: cancel, active: map[string]*session{}}
	m.scheduleSweep()
	return m
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	entries := m.active
	m.active = nil
	m.mu.Unlock()
	for _, s := range entries {
		s.close()
	}
	m.records.Lock()
	if m.sweep != nil {
		m.sweep.Stop()
	}
	m.records.Unlock()
	m.jobs.Wait()
}

func (s *session) close() {
	s.timer.Stop()
	if s.stop != nil {
		s.stop()
	}
	s.cleanup()
}

func (m *Manager) admit(c channel.Caller, v any, cleanup func()) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.active) >= 64 || m.ctx.Err() != nil || c.UserID.String() == "" {
		return nil, ErrRefused
	}
	s := &session{id: rand.Text(), owner: principal(c), value: v, cleanup: cleanup}
	if s.owner.direct != nil {
		if s.owner.direct.Err() != nil {
			return nil, context.Canceled
		}
		s.stop = context.AfterFunc(s.owner.direct.Context(), func() { m.retire(s, 0) })
	}
	m.active[s.id] = s
	m.renew(s)
	return s, nil
}

func (m *Manager) renew(s *session) {
	if s.timer != nil {
		s.timer.Stop()
	}
	s.generation++
	gen := s.generation
	s.timer = m.clock.AfterFunc(lease, func() { m.retire(s, gen) })
}

func (m *Manager) retire(s *session, generation uint64) {
	m.mu.Lock()
	if m.active[s.id] != s || generation != 0 && s.generation != generation {
		m.mu.Unlock()
		return
	}
	delete(m.active, s.id)
	m.mu.Unlock()
	s.close()
}

func lookup[T any](m *Manager, c channel.Caller, id string) (*session, *T, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.active[id]
	if s == nil || s.owner != principal(c) || s.owner.direct != nil && s.owner.direct.Err() != nil {
		return nil, nil, fs.ErrNotExist
	}
	v, ok := s.value.(*T)
	if !ok {
		return nil, nil, fs.ErrNotExist
	}
	m.renew(s)
	return s, v, nil
}

func chunkLimit(budget int64) int32 {
	if budget < 1024 {
		return 0
	}
	return int32(min(MaxChunk, budget/2))
}
