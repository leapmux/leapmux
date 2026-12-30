// Package development owns Worker-side execution, transfers and integration checks.
package development

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/trackedproc"
)

const lease = time.Minute
const MaxChunk = channelwire.MaxDevelopmentChunk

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
	retiring   bool
	closed     chan struct{}
	generation uint64
	timer      *quartz.Timer
	stop       func() bool
}

type Manager struct {
	root, home     string
	clock          quartz.Clock
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	sessions       map[string]*session
	jobs           sync.WaitGroup
	records        sync.Mutex
	running        map[string]context.CancelFunc
	imports        map[string]*packImport
	pendingResults map[string]*pb.VerifyIntegrationResponse
	ready          map[string]bool
	staging        map[string]bool
	sweep          *quartz.Timer
	// startCommand is trackedproc.Start in production. A test replaces it to
	// act immediately before or after the spawn.
	startCommand func(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer) (*trackedproc.Command, error)
	// beforeOwnerCancel, wrapStdin, and finalFrameTimeout are per-Manager test
	// hooks that avoid mutating package-level state or cmd.Cancel after Start.
	beforeOwnerCancel func(cmd *exec.Cmd)
	wrapStdin         func(io.WriteCloser) io.WriteCloser
	finalFrameTimeout time.Duration
}

func New(dataDir, home string, clock quartz.Clock) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		root: dataDir, home: home, clock: clock, ctx: ctx, cancel: cancel,
		sessions: map[string]*session{}, running: map[string]context.CancelFunc{},
		imports: make(map[string]*packImport), pendingResults: make(map[string]*pb.VerifyIntegrationResponse), ready: map[string]bool{}, staging: map[string]bool{},
		startCommand: trackedproc.Start,
	}
	m.scheduleSweep()
	return m
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	entries := slices.Collect(maps.Values(m.sessions))
	m.mu.Unlock()
	for _, s := range entries {
		m.retire(s, 0)
	}
	for _, s := range entries {
		<-s.closed
	}
	m.records.Lock()
	if m.sweep != nil {
		m.sweep.Stop()
	}
	m.records.Unlock()
	m.jobs.Wait()
}

func (s *session) close() {
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.stop != nil {
		s.stop()
	}
	s.cleanup()
}

func (m *Manager) admit(c channel.Caller, v any, cleanup func()) (*session, error) {
	return m.admitSession(c, v, cleanup, true)
}

// admitSession admits a session, with an inactivity lease when idle is true. A
// session being prepared is under the opening request's deadline, so its lease
// starts later, when the caller can make a second request. A streaming process
// never gets a lease, because the end of its stream ends the session.
func (m *Manager) admitSession(c channel.Caller, v any, cleanup func(), idle bool) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sessions) >= 64 || m.ctx.Err() != nil || c.UserID.String() == "" {
		return nil, ErrRefused
	}
	s := &session{id: rand.Text(), owner: principal(c), value: v, cleanup: cleanup, closed: make(chan struct{})}
	if s.owner.direct != nil {
		if s.owner.direct.Err() != nil {
			return nil, context.Canceled
		}
		s.stop = context.AfterFunc(s.owner.direct.Context(), func() { m.retire(s, 0) })
	}
	m.sessions[s.id] = s
	if idle {
		m.renew(s)
	}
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
	if m.sessions[s.id] != s || s.retiring || generation != 0 && s.generation != generation {
		m.mu.Unlock()
		return
	}
	s.retiring = true
	m.mu.Unlock()

	s.close()

	m.mu.Lock()
	delete(m.sessions, s.id)
	close(s.closed)
	m.mu.Unlock()
}

func lookup[T any](m *Manager, c channel.Caller, id string) (*session, *T, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil || s.retiring || m.ctx.Err() != nil || s.owner != principal(c) || s.owner.direct != nil && s.owner.direct.Err() != nil {
		return nil, nil, fs.ErrNotExist
	}
	v, ok := s.value.(*T)
	if !ok {
		return nil, nil, fs.ErrNotExist
	}
	m.renew(s)
	return s, v, nil
}

func chunkLimit(budget, maxChunk int64) int32 {
	if budget < 1024 {
		return 0
	}
	return int32(min(maxChunk, budget/2))
}
