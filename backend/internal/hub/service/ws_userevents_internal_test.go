package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
)

func TestParseUserEventsRequest(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, query string) (userEventsRequest, error) {
		t.Helper()
		return parseUserEventsRequest(httptest.NewRequest("GET", "/ws/userevents?"+query, nil))
	}

	t.Run("a bare connect narrows nothing and defaults to state and workers", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "")
		require.NoError(t, err)
		assert.True(t, req.wantState)
		assert.True(t, req.wantWorkers)
		assert.False(t, req.explicitTopics)
		assert.False(t, req.wantLayoutJournal)
		assert.Empty(t, req.workspaceIDs)
		assert.Nil(t, req.requested)
		assert.Empty(t, req.clientID)
	})

	t.Run("a narrowed connect carries workspace_ids in both shapes", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "workspace_ids=ws1,%20ws2%20,,ws3")
		require.NoError(t, err)
		assert.Equal(t, []string{"ws1", "ws2", "ws3"}, req.workspaceIDs)
		assert.Equal(t, map[string]bool{"ws1": true, "ws2": true, "ws3": true}, req.requested)
	})

	t.Run("valid client_id is parsed", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "client_id=tab-instance-42")
		require.NoError(t, err)
		assert.Equal(t, "tab-instance-42", req.clientID)
	})

	t.Run("invalid client_id values are refused", func(t *testing.T) {
		t.Parallel()
		for _, q := range []string{
			"client_id=bad:colon",
			"client_id=bad%00nul",
			"client_id=%FF%FE",
			"client_id=" + strings.Repeat("a", channelwire.MaxUserEventsClientIDBytes+1),
		} {
			_, err := parse(t, q)
			assert.Error(t, err, "expected error for %q", q)
		}
	})

	t.Run("topics=workers sets lightweight worker mode", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "topics=workers")
		require.NoError(t, err)
		assert.False(t, req.wantState)
		assert.True(t, req.wantWorkers)
		assert.False(t, req.wantLayoutJournal)
	})

	t.Run("layout_workspace_id without layout_journal topic is refused", func(t *testing.T) {
		t.Parallel()
		_, err := parse(t, "topics=workers&layout_workspace_id=ws1")
		require.Error(t, err)
	})
}
