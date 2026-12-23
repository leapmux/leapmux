package commandcode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// sessionCostLine is one reply as Command Code 1.100.1 stores it. An empty cost
// stands for a model without a price, for which Command Code writes no field.
func sessionCostLine(role, cost string) string {
	if cost != "" {
		cost = `,"costUsd":` + cost
	}
	return `{"type":"message","id":"e","parentId":null,"message":{"role":"` + role + `","content":[]},"usage":{"inputTokens":12000,"outputTokens":40,"cacheReadTokens":0,"cacheWriteTokens":0` + cost + `},"model":"acme/fast"}` + "\n"
}

func appendSessionFile(t *testing.T, path string, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	_, err = file.WriteString(content)
	require.NoError(t, err)
}

func TestSessionCostSumsTheRepliesOfTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	var cost sessionCost
	require.ErrorIs(t, cost.read(path), os.ErrNotExist)

	appendSessionFile(t, path, `{"type":"session","id":"s"}`+"\n"+sessionCostLine("user", "9")+sessionCostLine("assistant", "")+"not json \"costUsd\"\n"+sessionCostLine("assistant", "-1"))
	require.NoError(t, cost.read(path))
	assert.False(t, cost.stated, "no reply states a valid cost")

	appendSessionFile(t, path, sessionCostLine("assistant", "0.0366")+sessionCostLine("assistant", "0.01"))
	require.NoError(t, cost.read(path))
	assert.True(t, cost.stated)
	assert.InDelta(t, 0.0466, cost.usd, 1e-9)

	// Another read adds nothing, and an incomplete line waits for its end.
	line := sessionCostLine("assistant", "0.02")
	appendSessionFile(t, path, line[:40])
	require.NoError(t, cost.read(path))
	assert.InDelta(t, 0.0466, cost.usd, 1e-9)
	appendSessionFile(t, path, line[40:])
	require.NoError(t, cost.read(path))
	assert.InDelta(t, 0.0666, cost.usd, 1e-9)

	// A shorter file is another file, so the sum starts again.
	require.NoError(t, os.WriteFile(path, []byte(sessionCostLine("assistant", "0")), 0o600))
	require.NoError(t, cost.read(path))
	assert.True(t, cost.stated, "a price of zero belongs to a free model")
	assert.Zero(t, cost.usd)
}

func TestTheTurnEndPublishesTheSessionCost(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	clock := testutil.NewQuartzMock(t)
	a.clock, a.homeDir = clock, t.TempDir()
	path := filepath.Join(a.homeDir, ".commandcode", "projects", "some-project", "native-session.jsonl")
	appendSessionFile(t, filepath.Join(a.homeDir, ".commandcode", "projects", "other", "other-session.jsonl"), sessionCostLine("assistant", "7"))
	costs := func() []any { return sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd) }
	endTurn := func(turn string) {
		feedMethod(t, a, methodTurnStarted, map[string]any{"turnId": turn})
		feedMethod(t, a, contracts.CommandCodeMethodTurnCompleted, map[string]any{"turnId": turn, "stopReason": "end_turn", "finalText": "", "turnCount": 1})
	}

	// The first turn has no file yet. Command Code writes the reply after it reports the end of the turn.
	endTurn("t1")
	assert.Empty(t, costs())
	appendSessionFile(t, path, sessionCostLine("assistant", "0.0366"))
	clock.Advance(sessionCostDelay).MustWait(t.Context())
	testutil.RequireEventually(t, func() bool { return len(costs()) == 1 }, "the cost of the first turn did not appear")
	assert.Equal(t, []any{0.0366}, costs())

	// Two turns that end within the delay need one read. An unchanged sum is not published again.
	endTurn("t2")
	endTurn("t3")
	clock.Advance(sessionCostDelay).MustWait(t.Context())
	testutil.RequireEventually(t, a.costWork.Idle, "the read did not end")
	assert.Len(t, costs(), 1)

	appendSessionFile(t, path, strings.Repeat(sessionCostLine("assistant", "0.01"), 2))
	endTurn("t4")
	clock.Advance(sessionCostDelay).MustWait(t.Context())
	testutil.RequireEventually(t, func() bool { return len(costs()) == 2 }, "the cost of the last turn did not appear")
	assert.InDelta(t, 0.0566, costs()[1], 1e-9)
}

func TestAStoppedAgentReadsNoSessionCost(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	clock := testutil.NewQuartzMock(t)
	a.clock, a.homeDir = clock, t.TempDir()
	appendSessionFile(t, filepath.Join(a.homeDir, ".commandcode", "projects", "p", "native-session.jsonl"), sessionCostLine("assistant", "0.5"))
	a.readSessionCostLater()
	a.Stop()
	_, waiting := clock.Peek()
	assert.False(t, waiting, "the timer must stop with the agent")
	a.readSessionCostLater()
	_, waiting = clock.Peek()
	assert.False(t, waiting, "a stopped agent starts no timer")
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyTotalCostUsd))
}
