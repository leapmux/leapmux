package agentintegration_test

import (
	"context"
	"errors"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forkerStub is a running agent that holds one native session.
type forkerStub struct {
	stubProvider
	holds  string
	forked string
	err    error
	asked  []string
}

func (f *forkerStub) ForkHeldSession(_ context.Context, sessionID string) (string, bool, error) {
	f.asked = append(f.asked, sessionID)
	if sessionID != f.holds {
		return "", false, nil
	}
	return f.forked, true, f.err
}

// startAndAskForAFork starts an agent whose start asks the Manager for a fork of
// sessionID, as a provider does when the source process holds the session.
func startAndAskForAFork(t *testing.T, m *agent.Manager, sessionID string) (forkedID string, held bool, err error) {
	t.Helper()
	stop := errors.New("the probe start ends here")
	_, startErr := m.StartAgentWith(t.Context(), agent.Options{AgentID: "new-tab", WorkingDir: t.TempDir()}, agenttest.Nop(),
		func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
			require.NotNil(t, opts.ForkHeldSession)
			forkedID, held, err = opts.ForkHeldSession(ctx, sessionID)
			return nil, stop
		})
	require.ErrorIs(t, startErr, stop)
	return forkedID, held, err
}

func TestManagerForksASessionInTheProcessThatHoldsIt(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	other := &forkerStub{holds: "other"}
	holder := &forkerStub{holds: "source", forked: "fork"}
	m.PutAgentForTest("other-tab", other)
	m.PutAgentForTest("source-tab", holder)
	m.PutAgentForTest("no-forker", &stubProvider{})

	forkedID, held, err := startAndAskForAFork(t, m, "source")
	require.NoError(t, err)
	assert.True(t, held)
	assert.Equal(t, "fork", forkedID)
	assert.Equal(t, []string{"source"}, holder.asked)
}

func TestManagerReportsTheForkFailureOfTheHolder(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("source-tab", &forkerStub{holds: "source", err: assert.AnError})

	_, held, err := startAndAskForAFork(t, m, "source")
	assert.True(t, held, "the holder answered, so the new process must not open the session itself")
	require.ErrorIs(t, err, assert.AnError)
}

func TestManagerReportsASessionThatNoRunningAgentHolds(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("other-tab", &forkerStub{holds: "other", forked: "fork"})

	forkedID, held, err := startAndAskForAFork(t, m, "source")
	require.NoError(t, err)
	assert.False(t, held)
	assert.Empty(t, forkedID)
}
