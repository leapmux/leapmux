package browser

import (
	"testing"

	"github.com/stretchr/testify/require"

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
