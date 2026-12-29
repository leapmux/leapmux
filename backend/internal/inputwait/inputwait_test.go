package inputwait_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/inputwait"
)

func TestQueuedForDispatch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	item := func(state leapmuxv1.AgentInputState, scheduledAt string) *leapmuxv1.QueuedAgentInput {
		return &leapmuxv1.QueuedAgentInput{Id: "in-1", State: state, ScheduledAt: scheduledAt}
	}
	for name, tc := range map[string]struct {
		snapshot *leapmuxv1.AgentInputQueueSnapshot
		want     bool
	}{
		"no queue":                 {nil, false},
		"an empty queue":           {&leapmuxv1.AgentInputQueueSnapshot{}, false},
		"a queued message":         {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "")}}, true},
		"a dispatching message":    {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, "")}}, true},
		"a steer awaiting echo":    {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, "")}}, true},
		"a failed message":         {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, "")}}, false},
		"an uncertain delivery":    {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, "")}}, false},
		"a message for later":      {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "2026-11-19T13:00:00Z")}}, false},
		"a message that is due":    {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "2026-11-19T12:00:00Z")}}, true},
		"a time that cannot parse": {&leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "noon")}}, true},
		"a paused queue": {&leapmuxv1.AgentInputQueueSnapshot{
			PauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL,
			Items:       []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "")},
		}, true},
		"an ended run": {&leapmuxv1.AgentInputQueueSnapshot{
			PauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED,
			Items:       []*leapmuxv1.QueuedAgentInput{item(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, "")},
		}, false},
	} {
		assert.Equal(t, tc.want, inputwait.QueuedForDispatch(tc.snapshot, now), name)
	}
}

// The command line and the Worker share this package, so neither of them may come in through it.
func TestPackage_ImportsNeitherTheCommandLineNorTheWorker(t *testing.T) {
	t.Parallel()
	const module = "github.com/leapmux/leapmux/"
	roots, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps}, module+"internal/inputwait")
	require.NoError(t, err)
	require.Len(t, roots, 1)
	require.Empty(t, roots[0].Errors)
	reached := false
	packages.Visit(roots, nil, func(p *packages.Package) {
		reached = reached || p.PkgPath == module+"generated/proto/leapmux/v1"
		for _, forbidden := range []string{"internal/cli", "internal/worker", "internal/hub"} {
			assert.False(t, strings.HasPrefix(p.PkgPath, module+forbidden), "inputwait links %s", p.PkgPath)
		}
	})
	assert.True(t, reached, "the walk must reach the packages below")
}
