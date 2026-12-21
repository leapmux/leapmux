package browser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestLifecycleSessions(t *testing.T) {
	t.Parallel()
	first := &Session{tabID: "tab", key: SessionKey{UserID: userid.MustNew("owner")}}
	m := &Manager{sessions: map[string]*Session{"tab": first}}
	got, err := m.LifecycleSessions()
	require.NoError(t, err)
	require.Same(t, first, got[0])
	m.sessions["tab"] = &Session{tabID: "tab", key: SessionKey{UserID: userid.MustNew("other")}}
	now, err := m.LifecycleSessions()
	require.NoError(t, err)
	require.NotSame(t, got[0], now[0])
	require.False(t, got[0].UserID().MatchesUser(now[0].UserID()))
	m.creating = map[string]*pendingSession{"new": {}}
	_, err = m.LifecycleSessions()
	require.Error(t, err)
}

func TestLifecycleSnapshotAcrossSuspendAndReopen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	ctx := testutil.DeadlineContext(t)
	s, err := f.m.Session(ctx, SessionKey{UserID: userid.MustNew("user-1"), TabID: "restored", Restored: true})
	require.NoError(t, err)

	registered := f.session("unopened", "")
	unopened, err := registered.LifecycleSnapshot()
	require.NoError(t, err)
	require.False(t, unopened.Live)
	require.NotNil(t, unopened.Identity)

	saved, err := s.LifecycleSnapshot()
	require.NoError(t, err)
	require.False(t, saved.Live)
	require.NotSame(t, unopened.Identity, saved.Identity)

	started, unblock := blockContexts(f)
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(ctx) }()
	testutil.Receive(t, started, "the browser context to start opening")
	_, err = s.LifecycleSnapshot()
	assert.Error(t, err, "an opening context cannot supply shutdown evidence")
	unblock()
	require.NoError(t, testutil.Receive(t, opened, "the browser context to open"))
	first, err := s.LifecycleSnapshot()
	require.NoError(t, err)
	require.True(t, first.Live)

	release := s.detachForSuspension(nil, "")
	require.NotNil(t, release)
	_, err = s.LifecycleSnapshot()
	release()
	assert.Error(t, err, "a browser context being released cannot supply shutdown evidence")
	suspended, err := s.LifecycleSnapshot()
	require.NoError(t, err)
	require.False(t, suspended.Live)
	require.NotEqual(t, first.Generation, suspended.Generation)

	f.open(s)
	reopened, err := s.LifecycleSnapshot()
	require.NoError(t, err)
	require.True(t, reopened.Live)
	require.Same(t, saved.Identity, reopened.Identity)
	require.NotEqual(t, first.Generation, reopened.Generation)
	current, ok := f.m.Registered(s.TabID())
	require.True(t, ok)
	require.Same(t, s, current)
}
