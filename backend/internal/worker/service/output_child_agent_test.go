package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// setupRootSink creates a root main-agent row and binds a sink to it. The
// per-test CreateAgent + NewRootSink preamble is identical across the child-agent
// tests; this helper keeps each test focused on the behavior under test. The
// sink is NOT registered with the agent manager (these tests drive the sink
// directly), unlike setupAgentWithWatcher.
func setupRootSink(t *testing.T, rootID string, options ...setupOption) (*Service, agent.ProviderServices) {
	t.Helper()
	svc, _, _ := setupTestService(t, options...)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:            rootID,
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	return svc, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
}

type unavailableChildTranscriptHead struct {
	db.DBTX
	childID     string
	unavailable atomic.Bool
	beforeRead  func(context.Context)
}

func (store *unavailableChildTranscriptHead) QueryRowContext(ctx context.Context, query string, arguments ...any) *sql.Row {
	if strings.HasPrefix(query, "-- name: GetMaxSeqByAgentID :one") && len(arguments) == 1 && arguments[0] == store.childID {
		if store.beforeRead != nil {
			store.beforeRead(ctx)
		}
		if store.unavailable.Load() {
			return store.DBTX.QueryRowContext(ctx, "SELECT missing_initial_child_prompt_head")
		}
	}
	return store.DBTX.QueryRowContext(ctx, query, arguments...)
}

func TestPersistChildPrompt_HeadReadFailureRetainsTheAssignmentBeforeChildOutput(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "prompt-head-root", withClock(clock))
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", AgentSessionID: "native-child-session", Title: "Original assignment"})
	require.NoError(t, err)
	store := &unavailableChildTranscriptHead{DBTX: svc.DB, childID: childID}
	store.unavailable.Store(true)
	svc.Output.queries = db.New(store)
	err = sink.PersistChildPrompt(childID, "The original assignment.")
	assert.Error(t, err)
	assert.True(t, agent.OutputRetained(err), "the service must own the assignment before it reads the transcript head")
	err = sink.PersistChildMessage(childID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"content":"The distinct child answer."}`), agent.SpanInfo{})
	assert.True(t, agent.OutputRetained(err))
	assert.Empty(t, transcriptMessages(t, svc, childID), "the child answer cannot pass the refused opening prompt")
	store.unavailable.Store(false)
	queue := agent.OutputQueueFor(sink.ChildSink(childID))
	require.NotNil(t, queue)
	require.NoError(t, queue.Flush())
	rows := transcriptMessages(t, svc, childID)
	require.Len(t, rows, 2)
	assert.Equal(t, "The original assignment.", rows[0]["content"])
	assert.Equal(t, float64(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), rows[0]["__source"])
	assert.Equal(t, "The distinct child answer.", rows[1]["content"])
	assert.Equal(t, float64(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT), rows[1]["__source"])
	assert.False(t, queue.HasPending())
}

func TestPersistChildPrompt_RetriesWithoutAnotherProviderFrameAndOrdersEveryChildShorthand(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, sink := setupRootSink(t, "prompt-retry-root", withClock(clock))
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", Title: "Assignment"})
	require.NoError(t, err)
	store := &unavailableChildTranscriptHead{DBTX: svc.DB, childID: childID}
	store.unavailable.Store(true)
	svc.Output.queries = db.New(store)
	trap := clock.Trap().NewTimer(agent.OutputRetryTimerTag)
	t.Cleanup(trap.Close)
	assert.True(t, agent.OutputRetained(sink.PersistChildPrompt(childID, "The original assignment.")))
	assert.True(t, agent.OutputRetained(sink.PersistChildMessage(childID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"content":"The answer."}`), agent.SpanInfo{})))
	assert.True(t, agent.OutputRetained(sink.PersistChildUserMessage(childID, "The later user input.")))
	assert.True(t, agent.OutputRetained(sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"content":"The turn end."}`)}, agent.SpanInfo{})))
	assert.Empty(t, transcriptMessages(t, svc, childID))
	ctx := testutil.DeadlineContext(t)
	delay := testutil.WaitForTimer(t, ctx, trap)
	assert.Equal(t, time.Second, delay)
	store.unavailable.Store(false)
	clock.Advance(delay).MustWait(ctx)
	testutil.RequireEventually(t, func() bool {
		rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
		return err == nil && len(rows) == 4
	})
	rows := transcriptMessages(t, svc, childID)
	require.Len(t, rows, 4)
	assert.Equal(t, "The original assignment.", rows[0]["content"])
	assert.Equal(t, "The answer.", rows[1]["content"])
	assert.Equal(t, "The later user input.", rows[2]["content"])
	assert.Equal(t, "The turn end.", rows[3]["content"])
	// The queue drops an entry only after its write commits, so the last row can be visible before the queue is empty.
	testutil.RequireEventually(t, func() bool { return !agent.OutputQueueFor(sink.ChildSink(childID)).HasPending() })
}

func TestPersistChildPrompt_ConcurrentRepeatsKeepOneOriginalReservation(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "prompt-concurrent-root")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", Title: "Assignment"})
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	releaseRead := sync.OnceFunc(func() { close(release) })
	var once sync.Once
	store := &unavailableChildTranscriptHead{DBTX: svc.DB, childID: childID, beforeRead: func(ctx context.Context) {
		once.Do(func() {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}}
	svc.Output.queries = db.New(store)
	var group sync.WaitGroup
	t.Cleanup(func() { releaseRead(); group.Wait() })
	first, repeated := make(chan error, 1), make(chan error, 1)
	group.Go(func() { first <- sink.PersistChildPrompt(childID, "The original assignment.") })
	ctx := testutil.DeadlineContext(t)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the opening prompt did not reach its reserved head read")
	}
	group.Go(func() { repeated <- sink.PersistChildPrompt(childID, "A different concurrent assignment.") })
	select {
	case err := <-repeated:
		assert.True(t, agent.OutputRetained(err))
	case <-ctx.Done():
		t.Fatal("the repeated prompt waited for storage instead of joining its reservation")
	}
	assert.True(t, agent.OutputRetained(sink.PersistChildMessage(childID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"content":"The child answer."}`), agent.SpanInfo{})))
	assert.Empty(t, transcriptMessages(t, svc, childID))
	releaseRead()
	select {
	case err := <-first:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the reserved opening prompt did not finish")
	}
	rows := transcriptMessages(t, svc, childID)
	require.Len(t, rows, 2)
	assert.Equal(t, "The original assignment.", rows[0]["content"])
	assert.Equal(t, "The child answer.", rows[1]["content"])
}

func TestPersistChildPrompt_OriginalSessionSurvivesSinkReplacement(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, original := setupRootSink(t, "prompt-replacement-root", withClock(clock))
	childID, err := original.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", AgentSessionID: "original-child-session", Title: "Assignment"})
	require.NoError(t, err)
	store := &unavailableChildTranscriptHead{DBTX: svc.DB, childID: childID}
	store.unavailable.Store(true)
	svc.Output.queries = db.New(store)
	assert.True(t, agent.OutputRetained(original.PersistChildPrompt(childID, "The original assignment.")))
	replacement := newTestRootOutputSink(t, svc.Output, "prompt-replacement-root", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	replacement.ChildSink(childID).UpdateSessionID("replacement-child-session")
	assert.True(t, agent.OutputRetained(replacement.PersistChildMessage(childID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"content":"The replacement answer."}`), agent.SpanInfo{})))
	store.unavailable.Store(false)
	queue := agent.OutputQueueFor(replacement.ChildSink(childID))
	require.NoError(t, queue.Flush())
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "original-child-session", rows[0].AgentSessionID)
	assert.Equal(t, "replacement-child-session", rows[1].AgentSessionID)
	require.NoError(t, replacement.PersistChildPrompt(childID, "A later different assignment."))
	assert.Len(t, transcriptMessages(t, svc, childID), 2)
}

func TestPersistChildPrompt_DeletedHistoryIsEmptyWithoutResettingItsSequence(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "prompt-deleted-root")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", Title: "Assignment"})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildPrompt(childID, "The first assignment."))
	old, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, old, 1)
	_, err = svc.Queries.DeleteMessageByAgentAndID(t.Context(), db.DeleteMessageByAgentAndIDParams{AgentID: childID, ID: old[0].ID})
	require.NoError(t, err)
	head, err := svc.Queries.GetMaxSeqByAgentID(t.Context(), childID)
	require.NoError(t, err)
	assert.Zero(t, head)
	require.NoError(t, sink.PersistChildPrompt(childID, "The new opening assignment."))
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Greater(t, rows[0].Seq, old[0].Seq)
	assert.Equal(t, "The new opening assignment.", transcriptMessages(t, svc, childID)[0]["content"])
}

// newRootAgent adds a SECOND root to an existing service, so a test can ask one
// root's sink about the other's children. The worker keeps every root in one
// agents table, which is what makes an unscoped read answer across them.
func newRootAgent(t *testing.T, svc *Service, rootID string) agent.ProviderServices {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:            rootID,
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	return newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
}

func TestEnsureChildAgent_CreatesOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	// First call creates the child agent row.
	id1, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)
	assert.NotEmpty(t, id1)

	// Second call is idempotent: same child key resolves to the same agent id.
	id2, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)
	assert.Equal(t, id1, id2, "EnsureChildAgent is idempotent")

	// The child row exists with the right parent linkage.
	child, err := svc.Queries.GetAgentByID(ctx, id1)
	require.NoError(t, err)
	require.True(t, child.ParentAgentID.Valid)
	assert.Equal(t, "root-1", child.ParentAgentID.String)
	assert.Equal(t, "span-1", child.SpawnSpanID)
	assert.Equal(t, "build feature", child.Title)
}

func TestEnsureChildAgent_RegistryRowLinksChild(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)

	// The registry row under the root owner links to the child.
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "root-1", Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "task-1", rows[0].RowKey)
	assert.Equal(t, childID, rows[0].ChildAgentID, "registry row links to the child agent id")
}

func TestPersistSubagentReportResolvesTheChildAndDeduplicatesDurably(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-report")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-1", ProviderChildKey: "row-1", Title: "Reviewer"})
	require.NoError(t, err)
	write := agent.ChildSubagentReportWrite{
		RowKey: "row-1",
		Write: agent.SubagentReportWrite{
			ReportID: "report-1",
			Report:   agent.SubagentReport{Text: "Report"},
		},
	}
	stored, err := sink.PersistChildSubagentReport(write)
	require.NoError(t, err)
	assert.True(t, stored)

	secondSink := newTestRootOutputSink(t, svc.Output, "root-report", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	stored, err = secondSink.PersistChildSubagentReport(write)
	require.NoError(t, err)
	assert.False(t, stored, "a new sink still reads the database uniqueness rule")

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Regexp(t, `^subagent-report:[0-9a-f]{64}$`, rows[0].IdempotencyKey)
}

func TestPersistSubagentReportUsesTheReportIdentity(t *testing.T) {
	t.Parallel()

	t.Run("one identity keeps its first content", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-same-report")
		first := agent.SubagentReportWrite{
			ReportID: "report-1",
			Report:   agent.SubagentReport{Text: "First report"},
		}
		stored, err := sink.PersistSubagentReport(first)
		require.NoError(t, err)
		assert.True(t, stored)
		first.Report.Text = "Changed replay"
		stored, err = sink.PersistSubagentReport(first)
		require.NoError(t, err)
		assert.False(t, stored)

		messages := transcriptMessages(t, svc, "root-same-report")
		require.Len(t, messages, 1)
		wrapped, ok := messages[0]["messages"].([]any)
		require.True(t, ok)
		require.Len(t, wrapped, 1)
		payload, ok := wrapped[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "First report", payload[contracts.NotificationFieldText])
	})

	t.Run("distinct identities keep identical content", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		svc, sink := setupRootSink(t, "root-distinct-reports")
		for _, reportID := range []string{"report-1", "report-2"} {
			stored, err := sink.PersistSubagentReport(agent.SubagentReportWrite{
				ReportID: reportID,
				Report:   agent.SubagentReport{Text: "Same report"},
			})
			require.NoError(t, err)
			assert.True(t, stored)
		}

		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "root-distinct-reports"})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		assert.Regexp(t, `^subagent-report:[0-9a-f]{64}$`, rows[0].IdempotencyKey)
		assert.Regexp(t, `^subagent-report:[0-9a-f]{64}$`, rows[1].IdempotencyKey)
		assert.NotEqual(t, rows[0].IdempotencyKey, rows[1].IdempotencyKey)
	})
}

func TestNotificationReportIdentityConcurrentDifferentContentKeepsOneFirstWinner(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "concurrent-first-report")
	sink.UpdateSessionID("native-session")
	type result struct {
		stored bool
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	var group sync.WaitGroup
	for _, text := range []string{"First candidate", "Second candidate"} {
		group.Go(func() {
			<-start
			stored, err := sink.PersistSubagentReport(agent.SubagentReportWrite{ReportID: "same-report", Report: agent.SubagentReport{Text: text}})
			results <- result{stored: stored, err: err}
		})
	}
	close(start)
	group.Wait()
	close(results)
	var winners int
	for result := range results {
		assert.NoError(t, result.err)
		if result.stored {
			winners++
		}
	}
	assert.Equal(t, 1, winners)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "concurrent-first-report"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "native-session", rows[0].AgentSessionID)
	wrapped := decodeNotifWrapper(t, rows[0].Content, rows[0].ContentCompression)
	require.Len(t, wrapped.Messages, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(wrapped.Messages[0], &payload))
	assert.Contains(t, []string{"First candidate", "Second candidate"}, payload[contracts.NotificationFieldText])
	stored, err := sink.PersistSubagentReport(agent.SubagentReportWrite{ReportID: "same-report", Report: agent.SubagentReport{Text: "Changed replay"}})
	assert.NoError(t, err)
	assert.False(t, stored)
	after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "concurrent-first-report"})
	require.NoError(t, err)
	assert.Equal(t, rows, after)
}

func TestPersistSubagentReportDeduplicatesConcurrentWriters(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-concurrent-report")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-1", ProviderChildKey: "row-1", Title: "Reviewer"})
	require.NoError(t, err)
	write := agent.ChildSubagentReportWrite{
		RowKey: "row-1",
		Write: agent.SubagentReportWrite{
			ReportID: "report-1",
			Report:   agent.SubagentReport{Text: "Report"},
		},
	}

	var wg sync.WaitGroup
	var stored atomic.Int64
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wrote, writeErr := sink.PersistChildSubagentReport(write)
			if writeErr != nil {
				errs <- writeErr
				return
			}
			if wrote {
				stored.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for writeErr := range errs {
		require.NoError(t, writeErr)
	}
	assert.Equal(t, int64(1), stored.Load())
	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

func TestPersistSubagentReportScopesIdentityToTheProviderSession(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-session-report")
	write := agent.SubagentReportWrite{
		ReportID: "report-1",
		Report:   agent.SubagentReport{Text: "Report"},
	}
	sink.UpdateSessionID("session-1")
	stored, err := sink.PersistSubagentReport(write)
	require.NoError(t, err)
	assert.True(t, stored)
	sink.UpdateSessionID("session-2")
	stored, err = sink.PersistSubagentReport(write)
	require.NoError(t, err)
	assert.True(t, stored, "a provider can reuse an item id in a new session")

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "root-session-report"})
	require.NoError(t, err)
	assert.Len(t, rows, 2)
}

// TestCleanupChildAgent_ReclaimsPerChildState verifies a final child close
// reclaims the per-child service state (span tracker, cached child sink) so a
// long-running root that cycles many subagents does not accumulate a stale
// entry per closed child. The child AGENT row and transcript survive.
func TestCleanupChildAgent_ReclaimsPerChildState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)
	// Touch the child sink + a span so the per-child caches are populated.
	childSink := sink.ChildSink(childID)
	childSink.OpenSpan("item-1", "span-1")
	_, _, spanLoaded := svc.Output.trackers.get(childID)
	require.True(t, spanLoaded, "child span tracker populated")

	// A child owns an activity entry exactly like a root, because a subagent tab
	// shows its own spinner and its own Interrupt button.
	svc.Output.setTurnActive(childID, "root-1", true)
	_, activityLoaded := svc.Output.activity.Load(childID)
	require.True(t, activityLoaded, "child activity entry populated")

	// A closing update drives CleanupChildAgent via the provider's sink.
	sink.CleanupChildAgent(childID)

	_, _, spanLoaded = svc.Output.trackers.get(childID)
	assert.False(t, spanLoaded, "child span tracker reclaimed on final close")
	// CleanupAgent only ever runs for a ROOT, so without this the entry of every
	// subagent a worker ever spawned survives for the life of the process.
	_, activityLoaded = svc.Output.activity.Load(childID)
	assert.False(t, activityLoaded, "child activity entry reclaimed on final close")
	// The child AGENT row and its transcript survive (only in-memory caches are reclaimed).
	child, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err, "child agent row survives the in-memory cleanup")
	require.True(t, child.ParentAgentID.Valid, "child linkage survives")

	// Idempotent: a second cleanup is a no-op.
	sink.CleanupChildAgent(childID)
}

func TestEnsureChildAgent_SpawnSpanFallbackAfterRegistryLoss(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")

	// First spawn: creates the child.
	id1, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "first"})
	require.NoError(t, err)

	// Simulate a worker restart between the agent-row insert and the registry
	// upsert: a fresh OutputHandler with no cache. The child row is in the DB
	// but the in-memory registry cache is gone.
	svc.Output = NewOutputHandler(svc.DB, svc.Queries, svc.Watchers, svc.Agents, nil, svc.Clock)
	sink2 := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	// The spawn-span fallback reattaches the same child row.
	id2, err := sink2.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "first"})
	require.NoError(t, err)
	assert.Equal(t, id1, id2, "spawn-span fallback reattaches the existing child")
}

// ChildSpawnSpan is how a provider re-derives the spawn span of a subagent it
// restarted, so it must answer from the child ROW rather than from the display
// list: the row outlives the cap, and it outlives the worker process.
func TestChildSpawnSpan_AnswersFromTheChildRow(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)

	span, err := sink.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, "span-1", span)

	// Past the DISPLAY cap, which is the property the method exists for: the
	// registry shows a bounded list while a child transcript is permanent, so the
	// hundredth subagent of a session has to answer exactly like the first. An
	// implementation that read cache.Rows passes every assertion above and fails
	// this one.
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	span, err = sink.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, "span-1", span, "the row outlives the display cap")

	// A fresh handler models a worker restart: no cache exists, and the row still
	// answers, because the span lives in the agents table and not in memory.
	svc.Output = NewOutputHandler(svc.DB, svc.Queries, svc.Watchers, svc.Agents, nil, svc.Clock)
	sink2 := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	span, err = sink2.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, "span-1", span, "the spawn span survives the process that recorded it")
}

// The read is scoped to the caller's own children. A worker holds every root's
// agents in ONE table, so an unscoped read answers with a span from a transcript
// the caller does not own -- and the caller then files a run under it.
func TestChildSpawnSpan_DoesNotAnswerForAnotherRootsChild(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "build feature"})
	require.NoError(t, err)

	other := newRootAgent(t, svc, "root-2")
	span, err := other.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Empty(t, span, "another root's child is a miss, not a span")
}

// An id no child row carries is a MISS, not an error: the caller separates "no
// such child" from "the registry could not be read", and only the second one
// makes it refuse to act.
func TestChildSpawnSpan_UnknownIDMisses(t *testing.T) {
	t.Parallel()

	_, sink := setupRootSink(t, "root-1")

	span, err := sink.ChildSpawnSpan("no-such-child")
	require.NoError(t, err)
	assert.Empty(t, span)

	span, err = sink.ChildSpawnSpan("")
	require.NoError(t, err)
	assert.Empty(t, span, "an empty id asks nothing of the database")
}

// A ROOT agent carries no spawn span, and reading one back must not invent a
// value: the column is empty for it, and empty is the honest answer.
func TestChildSpawnSpan_ARootAgentHasNone(t *testing.T) {
	t.Parallel()

	_, sink := setupRootSink(t, "root-1")

	span, err := sink.ChildSpawnSpan("root-1")
	require.NoError(t, err)
	assert.Empty(t, span)
}

func TestChildSink_PersistsIntoChildSeqSpace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)

	// Persist into the child transcript via ChildSink.
	childSink := sink.ChildSink(childID)
	require.NotNil(t, childSink)
	require.NoError(t, childSink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant"}`)}, agent.SpanInfo{
			SpanID: "child-span-1", SpanType: "text",
		}))

	// The message lands under the child agent id, with its own seq space.
	msgs, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: childID, Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, int64(1), msgs[0].Seq, "child has its own seq space starting at 1")

	// The root transcript is untouched.
	rootMsgs, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "root-1", Limit: 100,
	})
	require.NoError(t, err)
	assert.Empty(t, rootMsgs, "child message does not leak into the root transcript")
}

func TestChildSink_SpanTrackerIndependentOfParent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)

	// Open a span on the root and the child with the SAME id. Each transcript
	// has its own tracker, so closing the child span must not close the root's.
	// We assert independence by persisting a closing message on the child and a
	// non-closing message on the root under the same span id, then checking both
	// transcripts persist independently.
	sink.OpenSpan("shared-span", "")
	childSink := sink.ChildSink(childID)
	childSink.OpenSpan("shared-span", "")
	childSink.CloseSpan("shared-span")

	// The root span is still open: persisting a closing message on the root
	// under the same id succeeds (its tracker still tracks it).
	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"result"}`)}, agent.SpanInfo{
			SpanID: "shared-span", SpanType: "tool_result", Closing: true,
		}))

	rootMsgs, err := svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{
		AgentID: "root-1", Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, rootMsgs, 1, "root transcript persists its own message despite the child close")
}

func TestNestedChild_RegistersUnderRoot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")

	// First-level child.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)
	childSink := sink.ChildSink(childID)

	// Grandchild: spawned from the child's transcript. Its registry row lives
	// under the ROOT owner, but parent_agent_id is the child.
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-2", ProviderChildKey: "task-2", Title: "grandchild"})
	require.NoError(t, err)
	assert.NotEmpty(t, grandchildID)
	assert.NotEqual(t, childID, grandchildID)

	// The grandchild's immediate parent is the child.
	grandchild, err := svc.Queries.GetAgentByID(ctx, grandchildID)
	require.NoError(t, err)
	require.True(t, grandchild.ParentAgentID.Valid)
	assert.Equal(t, childID, grandchild.ParentAgentID.String, "grandchild's immediate parent is the child")

	// The registry row for the grandchild lives under the ROOT owner.
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "root-1", Limit: 100,
	})
	require.NoError(t, err)
	// Two rows: the child and the grandchild, both under root-1.
	keys := make(map[string]db.AgentBackgroundTask, len(rows))
	for _, r := range rows {
		keys[r.RowKey] = r
	}
	assert.Contains(t, keys, "task-1")
	assert.Contains(t, keys, "task-2", "grandchild registry row lives under the root owner")
	assert.Equal(t, grandchildID, keys["task-2"].ChildAgentID)
}

// TestChildSink_TrackerRegisteredAsChildKind verifies the typed registry
// records root vs child distinctly: NewRootSink seeds a root-kind tracker,
// ChildSink seeds a child-kind tracker. This is the invariant cleanup and the
// orphan sweep rely on to reason about each population.
func TestChildSink_TrackerRegisteredAsChildKind(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")

	// require (not assert) so a seeding regression fails here, not by skipping
	// the kind check below.
	_, rootKind, ok := svc.Output.trackers.get("root-1")
	require.True(t, ok, "root tracker seeded by NewRootSink")
	assert.Equal(t, spanTrackerRoot, rootKind, "NewRootSink registers the root kind")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)
	_ = sink.ChildSink(childID) // drive child-tracker creation

	_, childKind, ok := svc.Output.trackers.get(childID)
	require.True(t, ok, "child tracker seeded by ChildSink")
	assert.Equal(t, spanTrackerChild, childKind, "ChildSink registers the child kind")

	// The child id must NOT collide with a root registration. A subsequent
	// rootTracker for the SAME child id is a programming error.
	assert.Panics(t, func() { svc.Output.rootTracker(childID) },
		"registering an existing child id as root is a kind conflict")
}

// TestCleanupChildAgent_OrphanedTrackerPointerIsBenign codifies the documented
// "benign orphan" invariant: after CleanupChildAgent deletes a child's registry
// entry, a provider goroutine still holding the retained child sink may call
// OpenSpan on it without panicking. The call mutates a GC-retained tracker
// that the registry no longer owns, so the orphan is unreachable from
// TrackedAgentIDs — exactly the intended behavior. This is benign by design
// (see spanTrackerRegistry's doc comment); a drain would serialize provider
// read-loops for no correctness gain.
func TestCleanupChildAgent_OrphanedTrackerPointerIsBenign(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	rootSink := requireRootOutputSink(t, svc.Output, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)
	retainedChildSink := requireChildOutputSink(t, rootSink, childID)
	retainedChildSink.OpenSpan("item-1", "span-1")

	// Final close reaps the registry entry and prunes the cached child sink
	// from the direct parent in O(1).
	rootSink.CleanupChildAgent(childID)
	_, _, ok := svc.Output.trackers.get(childID)
	require.False(t, ok, "registry entry deleted")

	// A late provider call on the retained sink must not panic. Its write lands
	// on the orphaned tracker, which the registry no longer reaches.
	assert.NotPanics(t, func() { retainedChildSink.OpenSpan("item-2", "span-1") })

	// The orphan is invisible to the orphan sweep candidate set.
	for _, id := range svc.Output.TrackedAgentIDs() {
		assert.NotEqual(t, childID, id, "orphaned child tracker is unreachable from the registry")
	}

	// Snapshot resolution now returns a fresh empty tracker for the child id,
	// NOT the orphan. The orphan's late writes never reach a snapshot — the
	// load-bearing half of "benign". A regression that reattached the orphan
	// here would leak its span state back into the timeline.
	fallback := svc.Output.trackerForSnapshot(childID)
	_, lines, _ := fallback.Snapshot("", "", false)
	assert.Equal(t, "[]", lines, "the orphan's span state is unobservable via snapshot")
	assert.NotSame(t, retainedChildSink.currentSpanTracker(), fallback,
		"snapshot resolves to a fresh empty tracker, not the orphaned child tracker")
}

// TestCleanupChildAgent_PrunesChildSinkFromDirectParent verifies that a
// final child close prunes the cached child sink from the DIRECT PARENT in
// O(1) (the parent sink is the receiver), without scanning every root sink.
// Closes one of two children and asserts the sibling stays cached. A regression
// that reverted to the O(roots) rootSinks scan would still pass today (one
// root), so the assertion also pins that the surviving child sink is the SAME
// pointer the parent cached — i.e. the prune touched only the closed child.
func TestCleanupChildAgent_PrunesChildSinkFromDirectParent(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	rootSink := requireRootOutputSink(t, svc.Output, "root-1")

	closedID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "closed-child"})
	require.NoError(t, err)
	survivingID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-2", ProviderChildKey: "task-2", Title: "surviving-child"})
	require.NoError(t, err)

	// Drive ChildSink for both so both are cached on the root sink.
	closedSink := requireChildOutputSink(t, rootSink, closedID)
	survivingSink := requireChildOutputSink(t, rootSink, survivingID)

	// Final close of one child prunes ONLY that child's cached sink.
	sink.CleanupChildAgent(closedID)

	rootSink.childMu.Lock()
	_, closedPresent := rootSink.childSinks[closedID]
	surviving, survivingPresent := rootSink.childSinks[survivingID]
	rootSink.childMu.Unlock()
	assert.False(t, closedPresent, "closed child's cached sink pruned from the parent")
	require.True(t, survivingPresent, "surviving sibling stays cached")
	assert.Same(t, survivingSink, surviving, "surviving sink is the same pointer the parent cached")
	closedSink.progress.mu.Lock()
	progressClosed := closedSink.progress.closed
	closedSink.progress.mu.Unlock()
	assert.True(t, progressClosed, "closed child's progress timer is stopped")

	// The closed child's per-agent state is reclaimed; the sibling's survives.
	_, _, closedTracked := svc.Output.trackers.get(closedID)
	_, _, survivingTracked := svc.Output.trackers.get(survivingID)
	assert.False(t, closedTracked, "closed child's tracker reclaimed")
	assert.True(t, survivingTracked, "surviving sibling's tracker untouched")

	// The orphaned closed sink is still usable (benign orphan) but unreachable.
	assert.NotPanics(t, func() { closedSink.OpenSpan("late", "span-1") })
}

// TestCleanupChildAgent_PrunesGrandchildFromIntermediateParent verifies the
// direct-parent prune works at nesting depth 2: a grandchild's cached sink
// lives on its INTERMEDIATE child parent (not the root), so closing the
// grandchild must prune from the intermediate parent and leave the root's
// childSinks untouched. The old O(roots) scan only inspected root sinks, so it
// silently missed grandchildren cached on intermediate children; the direct
// parent prune is depth-agnostic and correct at any depth.
func TestCleanupChildAgent_PrunesGrandchildFromIntermediateParent(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	rootSink := requireRootOutputSink(t, svc.Output, "root-1")

	// child -> grandchild (depth 2). The grandchild's cached sink lives on the
	// child's childSinks, not the root's.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)
	childSink := requireChildOutputSink(t, rootSink, childID)

	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-2", ProviderChildKey: "task-2", Title: "grandchild"})
	require.NoError(t, err)
	grandchildSink := requireChildOutputSink(t, childSink, grandchildID)
	_ = grandchildSink

	// Close the grandchild via the intermediate parent (childSink).
	childSink.CleanupChildAgent(grandchildID)

	// The grandchild is pruned from the INTERMEDIATE parent (childSink), which is
	// where ChildSink cached it. The root's childSinks still holds the child.
	childSink.childMu.Lock()
	_, grandchildOnChild := childSink.childSinks[grandchildID]
	childSink.childMu.Unlock()
	assert.False(t, grandchildOnChild, "grandchild pruned from its intermediate parent")

	rootSink.childMu.Lock()
	_, childOnRoot := rootSink.childSinks[childID]
	rootSink.childMu.Unlock()
	assert.True(t, childOnRoot, "the child (intermediate parent) stays cached on the root")

	// The grandchild's per-agent state is reclaimed; the child's survives.
	_, _, grandchildTracked := svc.Output.trackers.get(grandchildID)
	_, _, childTracked := svc.Output.trackers.get(childID)
	assert.False(t, grandchildTracked, "grandchild tracker reclaimed")
	assert.True(t, childTracked, "intermediate parent tracker untouched")
}

// TestTrackerForSnapshot_ReadOnlyNoSeed verifies trackerForSnapshot resolves
// an existing tracker WITHOUT seeding one for an unknown agent. This is the
// contract the persistAndBroadcast nil-fallback relies on: creating an entry
// here would mask a missing-sink bug, so an unknown agent gets a fallback empty
// tracker (rendering "[]") and the registry stays untouched.
func TestTrackerForSnapshot_ReadOnlyNoSeed(t *testing.T) {
	t.Parallel()

	svc, _ := setupRootSink(t, "root-1")

	// Known agent: returns the registered tracker (same pointer as the registry).
	registered, _, ok := svc.Output.trackers.get("root-1")
	require.True(t, ok)
	assert.Same(t, registered, svc.Output.trackerForSnapshot("root-1"),
		"known agent resolves to its registered tracker")

	// Unknown agent: returns a non-nil tracker (so Snapshot is safe) but does
	// NOT add an entry to the registry.
	before := svc.Output.trackers.len()
	unknown := svc.Output.trackerForSnapshot("never-registered")
	assert.NotNil(t, unknown, "unknown agent gets a fallback tracker, not nil")
	_, lines, _ := unknown.Snapshot("", "", false)
	assert.Equal(t, "[]", lines, "fallback tracker renders empty span lines")
	assert.Equal(t, before, svc.Output.trackers.len(), "no entry seeded for the unknown agent")
}

// TestCleanupChildAgent_ReChildSinkGetsFreshTracker pins the ordering fix:
// CleanupChildAgent runs cleanupChildMaps (deletes the registry entry) BEFORE
// it deletes the cached child sink under childMu. A ChildSink that re-caches
// the child AFTER cleanup therefore calls childTracker, which creates a FRESH
// registry entry. The re-cached sink binds to a live tracker that the orphan
// sweep reaches — not an orphan. A regression that reversed the order (delete
// the cache, then delete the registry) would let a racing ChildSink re-cache a
// sink whose tracker cleanupChildMaps then orphans.
func TestCleanupChildAgent_ReChildSinkGetsFreshTracker(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	rootSink := requireRootOutputSink(t, svc.Output, "root-1")

	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "child"})
	require.NoError(t, err)
	first := requireChildOutputSink(t, rootSink, childID)
	firstTracker := first.currentSpanTracker()

	// Final close: registry entry deleted, cached sink pruned.
	rootSink.CleanupChildAgent(childID)
	_, _, ok := svc.Output.trackers.get(childID)
	require.False(t, ok, "registry entry deleted by cleanup")

	// Re-resolve the child sink. The registry entry is gone, so childTracker
	// creates a fresh one.
	second := requireChildOutputSink(t, rootSink, childID)

	// The re-cached sink's tracker is a distinct allocation that the registry
	// owns and the orphan sweep reaches.
	assert.NotSame(t, firstTracker, second.currentSpanTracker(),
		"re-cached sink binds to a fresh tracker, not the orphaned one")
	regTracker, _, regOK := svc.Output.trackers.get(childID)
	require.True(t, regOK, "fresh registry entry exists for the re-cached child")
	assert.Same(t, second.currentSpanTracker(), regTracker,
		"the re-cached sink's tracker is the one the registry owns")
}

func TestObsoleteParentCleanupKeepsTheReplacementChildAndHeldSettle(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "root-old-parent")
	oldRoot := requireRootOutputSink(t, svc.Output, "root-old-parent")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "child-spawn", ProviderChildKey: "native-child", Title: "Child"})
	require.NoError(t, err)
	oldChild := requireChildOutputSink(t, oldRoot, childID)
	oldChild.UpdateSessionID("original-child-session")
	newTestRootOutputSink(t, svc.Output, oldRoot.agentID, oldRoot.agentProvider)
	currentRoot := requireRootOutputSink(t, svc.Output, oldRoot.agentID)
	currentChild := requireChildOutputSink(t, currentRoot, childID)
	currentChild.UpdateSessionID("replacement-child-session")
	currentChild.ReportProgress(agent.NativeTokenProgress("current-model", 23))
	activity := svc.Output.activityFor(childID, oldRoot.agentID)
	windows := holdSettles(t, svc.Output)
	activity.mu.Lock()
	require.True(t, svc.Output.holdSettleLocked(activity, childID, oldRoot.agentID))
	beforeTimer, beforeGeneration := activity.settleTimer, activity.settleGen
	activity.mu.Unlock()
	beforeProgress := currentChild.progress.snapshotInfo()
	beforeFact := currentChild.currentMessageSessionFact()
	oldRoot.CleanupChildAgent(childID)
	assert.Same(t, currentChild, svc.Output.sinkForAgent(childID))
	tracker, _, exists := svc.Output.trackers.get(childID)
	require.True(t, exists, "obsolete cleanup retains the replacement tracker")
	assert.Same(t, currentChild.currentSpanTracker(), tracker)
	value, exists := svc.Output.activity.Load(childID)
	require.True(t, exists, "obsolete cleanup retains the replacement activity")
	assert.Same(t, activity, value)
	activity.mu.Lock()
	assert.True(t, activity.settlePending)
	assert.Same(t, beforeTimer, activity.settleTimer)
	assert.Equal(t, beforeGeneration, activity.settleGen)
	activity.mu.Unlock()
	assert.Len(t, windows.openWindows(), 1)
	assert.Same(t, beforeFact, currentChild.currentMessageSessionFact())
	assert.Equal(t, beforeProgress, currentChild.progress.snapshotInfo())
}

func TestRetiredChildCapturedOperationsKeepOriginalSessionAndGeometry(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "root-historical-child")
	oldRoot := requireRootOutputSink(t, svc.Output, "root-historical-child")
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-old", ProviderChildKey: "old-child", Title: "Child"})
	require.NoError(t, err)
	oldChild := requireChildOutputSink(t, oldRoot, childID)
	oldChild.UpdateSessionID("original-child-session")
	oldChild.OpenSpan("outer-item", "outer-span")
	span := agent.SpanInfo{SpanID: "original-span", ParentSpanID: "outer-span"}
	message := agent.CaptureTranscript(oldChild, agent.MessageContent{Original: []byte(`{"type":"assistant","text":"original"}`)}, span)
	notification := agent.CaptureTranscript(oldChild, agent.MessageContent{Original: []byte(`{"type":"system","subtype":"notice"}`)}, agent.SpanInfo{})
	divider := agent.CaptureTranscript(oldChild, agent.MessageContent{Original: []byte(`{"type":"result","num_tool_uses":4}`)}, agent.SpanInfo{})
	newTestRootOutputSink(t, svc.Output, oldRoot.agentID, oldRoot.agentProvider)
	currentChild := requireChildOutputSink(t, requireRootOutputSink(t, svc.Output, oldRoot.agentID), childID)
	currentChild.UpdateSessionID("replacement-child-session")
	currentChild.ReportProgress(agent.NativeTokenProgress("replacement-model", 31))
	beforeProgress := currentChild.progress.snapshotInfo()
	require.NoError(t, message.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
	_, err = notification.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	require.NoError(t, divider.PersistTurnEnd())
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		assert.Equal(t, "original-child-session", row.AgentSessionID)
		assert.True(t, row.TranscriptOnly)
	}
	assert.Equal(t, "original-span", rows[0].SpanID)
	assert.Greater(t, rows[0].Depth, int64(0))
	assert.Equal(t, beforeProgress, currentChild.progress.snapshotInfo())
	assertHistoricalChildReplay(t, svc, childID, 3)
}

func TestRetiredChildCapturedUncachedSinkKeepsReplacementMapsExact(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "root-uncached-history")
	oldRoot := requireRootOutputSink(t, svc.Output, "root-uncached-history")
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "uncached-spawn", ProviderChildKey: "uncached-child", Title: "Child"})
	require.NoError(t, err)
	newTestRootOutputSink(t, svc.Output, oldRoot.agentID, oldRoot.agentProvider)
	currentRoot := requireRootOutputSink(t, svc.Output, oldRoot.agentID)
	currentChild := requireChildOutputSink(t, currentRoot, childID)
	currentChild.UpdateSessionID("replacement-only-session")
	currentChild.ReportProgress(agent.NativeTokenProgress("replacement-model", 37))
	activity := svc.Output.activityFor(childID, oldRoot.agentID)
	activity.mu.Lock()
	beforeScope := svc.Output.scopeLocked(activity, oldRoot.agentID)
	activity.mu.Unlock()
	beforeIndex, exists := svc.Output.treeChildren.Load(oldRoot.agentID)
	require.True(t, exists)
	beforeTrackerCount := svc.Output.trackers.len()
	beforeFact := currentChild.currentMessageSessionFact()
	beforeProgress := currentChild.progress.snapshotInfo()
	historical := oldRoot.ChildSink(childID)
	probe := historical.CaptureMessage(agent.MessageContent{Original: []byte(`{"type":"assistant","text":"old unknown"}`)}, agent.SpanInfo{})
	owner := probe.Publication.Owner().(*transcriptOwner)
	assert.Empty(t, probe.AgentSessionID)
	assert.NotSame(t, currentChild.currentSpanTracker(), owner.sink.currentSpanTracker())
	assert.NotSame(t, activity, owner.activity)
	assert.False(t, owner.IsCurrent())
	for i, operation := range []string{"message", "notification", "divider"} {
		content := agent.MessageContent{Original: []byte(`{"type":"system","text":"original bytes"}`), IdempotencyKey: fmt.Sprintf("historical:%d", i)}
		record := agent.CaptureTranscript(historical, content, agent.SpanInfo{})
		switch operation {
		case "message":
			require.NoError(t, record.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
		case "notification":
			_, err = record.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
			require.NoError(t, err)
		case "divider":
			require.NoError(t, record.PersistTurnEnd())
		}
	}
	assert.Same(t, currentChild, svc.Output.sinkForAgent(childID))
	assert.Equal(t, beforeTrackerCount, svc.Output.trackers.len())
	tracker, _, exists := svc.Output.trackers.get(childID)
	require.True(t, exists)
	assert.Same(t, currentChild.currentSpanTracker(), tracker)
	value, exists := svc.Output.activity.Load(childID)
	require.True(t, exists)
	assert.Same(t, activity, value)
	index, exists := svc.Output.treeChildren.Load(oldRoot.agentID)
	require.True(t, exists)
	assert.Same(t, beforeIndex, index)
	indexed, exists := index.(*sync.Map).Load(childID)
	require.True(t, exists)
	assert.Same(t, activity, indexed)
	activity.mu.Lock()
	assert.Same(t, beforeScope, activity.scope)
	activity.mu.Unlock()
	assert.Same(t, beforeFact, currentChild.currentMessageSessionFact())
	assert.Equal(t, beforeProgress, currentChild.progress.snapshotInfo())
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		assert.Empty(t, row.AgentSessionID)
		assert.True(t, row.TranscriptOnly)
	}
	assertHistoricalChildReplay(t, svc, childID, 3)
}

func assertHistoricalChildReplay(t *testing.T, svc *Service, childID string, count int) {
	t.Helper()
	stored, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	storedIDs := make(map[string]struct{}, len(stored))
	for _, message := range stored {
		storedIDs[message.ID] = struct{}{}
	}
	row, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	writer := &testResponseWriter{channelID: "historical-child-replay"}
	svc.replayAgentCatchUp(newReplaySink(writer, 0, nil, nil), &leapmuxv1.WatchAgentEntry{AgentId: childID}, row)
	var messages int
	for _, stream := range writer.streamsSnapshot() {
		event := decodeWatchAgentEvent(t, stream)
		if message := event.GetAgentMessage(); message != nil {
			if _, exists := storedIDs[message.GetId()]; !exists {
				continue
			}
			messages++
			assert.NotNil(t, event.GetReplay())
			assert.Equal(t, childID, event.GetReplay().GetAgentId())
			assert.True(t, message.GetTranscriptOnly())
		}
	}
	assert.Equal(t, count, messages)
}

// transcriptMessages reads a child transcript in seq order, decoding each row's
// content so a test can assert on the envelope the frontend receives.
func transcriptMessages(t *testing.T, svc *Service, childID string) []map[string]any {
	t.Helper()
	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(),
		db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		raw, err := msgcodec.Decompress(r.Content, r.ContentCompression)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		m["__source"] = float64(r.Source)
		out = append(out, m)
	}
	return out
}

// The subagent tab must open on the instruction the subagent was given. The
// prompt is persisted as a plain USER message so it renders as markdown, in
// full, with no provider-specific shape for the frontend to learn.
func TestPersistChildPrompt_IsTheFirstMessage(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.PersistChildPrompt(childID, "Review the diff."))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1)
	assert.Equal(t, "Review the diff.", msgs[0]["content"])
	assert.Equal(t, float64(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), msgs[0]["__source"])
}

func TestPersistChildPrompt_SkipsABlankPrompt(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.PersistChildPrompt(childID, ""))
	require.NoError(t, sink.PersistChildPrompt(childID, "   \n  "))
	assert.Empty(t, transcriptMessages(t, svc, childID))
}

// Idempotency is by emptiness, not a flag: a replayed spawn (or a re-attach
// after a worker restart, which loses any in-memory marker but not the
// transcript) must not stack a second copy of the prompt.
func TestPersistChildPrompt_DoesNotAppendOnceTheChildHasSpoken(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.PersistChildPrompt(childID, "Review the diff."))
	require.NoError(t, sink.PersistChildMessage(childID,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"type":"text","text":"ok"}`), agent.SpanInfo{}))

	// A replay of the same spawn, and a late prompt that would otherwise land
	// BELOW the work it asked for.
	require.NoError(t, sink.PersistChildPrompt(childID, "Review the diff."))
	require.NoError(t, sink.PersistChildPrompt(childID, "A different prompt."))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 2)
	assert.Equal(t, "Review the diff.", msgs[0]["content"])
}

// Registry completion records the outcome without adding a transcript message.
func TestCloseBackgroundTask_LeavesTheNativeTranscriptUnchanged(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusSucceeded)
}

// Each final status remains available through the registry.
func TestCloseBackgroundTask_CarriesTheFinalStatus(t *testing.T) {
	t.Parallel()

	for _, status := range []bgtask.Status{
		bgtask.StatusFailed, bgtask.StatusStopped, bgtask.StatusInterrupted,
	} {
		t.Run(bgtask.StatusWire(status), func(t *testing.T) {
			t.Parallel()
			svc, sink := setupRootSink(t, "root-1")
			childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
			require.NoError(t, err)
			require.NoError(t, sink.CloseBackgroundTask("task-1", status))

			msgs := transcriptMessages(t, svc, childID)
			require.Empty(t, msgs)
			assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, status)
		})
	}
}

// Every provider completion order updates status without changing the transcript.
func TestSubagentCompletion_FollowsWhicheverMutationEndsTheRow(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		end  func(t *testing.T, sink agent.ProviderServices)
	}{
		{
			// Claude's handleClaudeTaskNotification order.
			name: "status update then close",
			end: func(t *testing.T, sink agent.ProviderServices) {
				require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusStopped, ""))
				require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusStopped))
			},
		},
		{
			// Codex's collabAgentsStatesToRegistry order.
			name: "final upsert then close",
			end: func(t *testing.T, sink agent.ProviderServices) {
				require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
					RowKey: "task-1", Kind: bgtask.KindSubagent, Status: bgtask.StatusStopped,
				}))
				require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusStopped))
			},
		},
		{
			// Pi's piApplySubagentEnd: no close at all.
			name: "final upsert with no close",
			end: func(t *testing.T, sink agent.ProviderServices) {
				require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
					RowKey: "task-1", Kind: bgtask.KindSubagent, Status: bgtask.StatusStopped,
				}))
			},
		},
		{
			// The ACP close-only path.
			name: "close only",
			end: func(t *testing.T, sink agent.ProviderServices) {
				require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusStopped))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, sink := setupRootSink(t, "root-1")
			childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
			require.NoError(t, err)

			tc.end(t, sink)

			msgs := transcriptMessages(t, svc, childID)
			require.Empty(t, msgs)
			assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusStopped)
		})
	}
}

// Native results retain their details in either registry completion order.
func TestSubagentCompletion_PreservesTheNativeResultInEitherArrivalOrder(t *testing.T) {
	t.Parallel()

	result := []byte(`{"type":"result","duration_ms":12}`)

	t.Run("registry closes first, then the forwarded result", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-1")
		childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
		require.NoError(t, err)

		require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
		require.NoError(t, sink.ChildSink(childID).PersistTurnEnd(agent.MessageContent{Original: result}, agent.SpanInfo{}))

		msgs := transcriptMessages(t, svc, childID)
		require.Len(t, msgs, 1)
		assert.Equal(t, "result", msgs[0]["type"])
		assert.Equal(t, float64(12), msgs[0]["duration_ms"])
	})

	t.Run("forwarded result first, then the registry close", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-1")
		childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
		require.NoError(t, err)

		require.NoError(t, sink.ChildSink(childID).PersistTurnEnd(agent.MessageContent{Original: result}, agent.SpanInfo{}))
		require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

		msgs := transcriptMessages(t, svc, childID)
		require.Len(t, msgs, 1)
		assert.Equal(t, "result", msgs[0]["type"])
	})
}

// Concurrent native completion and registry completion retain the native result.
func TestSubagentCompletion_ConcurrentWritersRetainTheNativeResult(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	result := []byte(`{"type":"result","duration_ms":12}`)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		assert.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	}()
	go func() {
		defer wg.Done()
		assert.NoError(t, sink.ChildSink(childID).PersistTurnEnd(agent.MessageContent{Original: result}, agent.SpanInfo{}))
	}()
	wg.Wait()

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1)
	assert.Equal(t, "result", msgs[0]["type"])
	assert.Equal(t, float64(12), msgs[0]["duration_ms"])
}

// Repeated status updates leave the transcript unchanged.
func TestSubagentCompletion_RepeatedFinalStatusLeavesTheTranscriptUnchanged(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusSucceeded, "wrote the summary"))
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusSucceeded, ""))

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusSucceeded)
}

// Each unkeyed native root completion remains a distinct transcript record.
func TestPersistTurnEnd_RootTurnEndIsNeverSuppressed(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	result := []byte(`{"type":"result","duration_ms":12}`)
	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: result}, agent.SpanInfo{}))
	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: result}, agent.SpanInfo{}))

	assert.Len(t, transcriptMessages(t, svc, "root-1"), 2, "every root turn end persists")
}

// Repeated closes preserve the first registry outcome and append no message.
func TestCloseBackgroundTask_RepeatedClosePreservesTheFirstOutcome(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusFailed))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	assert.Empty(t, transcriptMessages(t, svc, childID))
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusSucceeded)
}

// A shell row has no transcript to close; the divider must not be written into
// the root's own transcript by mistake.
func TestCloseBackgroundTask_ShellRowWritesNoDivider(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-1", Kind: bgtask.KindShell, Title: "npm test", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("shell-1", bgtask.StatusSucceeded))

	assert.Empty(t, transcriptMessages(t, svc, "root-1"))
}

// A process crash records an interrupted status without adding transcript output.
func TestMarkBackgroundTasksExited_RecordsTheOutcomeWithoutChangingTheTranscript(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	// stopped=false is the crash path, which labels the row 'interrupted'.
	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusInterrupted)
}

// Process exit also records the outcome of retained rows outside the display cap.
func TestMarkBackgroundTasksExited_ClosesASubagentPastTheDisplayCap(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)

	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.Len(t, displayed, bgtask.MaxTasks+1, "all active subagent rows stay displayed past MaxTasks")
	require.True(t, hasRegistryRowFor(displayed, childID), "active row stays displayed")

	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	stored, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusInterrupted), stored.Status)
	assert.True(t, stored.EndedAt.Valid)
	displayedAfter, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	assert.Len(t, displayedAfter, bgtask.MaxTasks, "process exit trims finished rows back to MaxTasks")
}

// An explicit process stop retains its distinct registry outcome.
func TestMarkBackgroundTasksExited_LabelsAnExplicitStopAsStopped(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	svc.Output.MarkAgentBackgroundTasksExited("root-1", true)

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusStopped)
}

// Process exit preserves an already completed child outcome.
func TestMarkBackgroundTasksExited_SkipsAnAlreadyClosedSubagent(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs)
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusSucceeded)
}

// Registry completion preserves an earlier native completion result.
func TestCloseBackgroundTask_PreservesAnEarlierNativeResult(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	// The forwarded subagent result, persisted as the child's turn end.
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":5100,"is_error":false}`)}, agent.SpanInfo{}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1, "the provider's own turn-end divider is the only one")
	assert.Equal(t, "result", msgs[0]["type"])
}

// Stopping a child preserves its last native output without inventing a completion.
func TestCloseBackgroundTask_PreservesTheLastNativeMessageWhenStoppedMidFlight(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	// Work, but no closing envelope.
	require.NoError(t, sink.PersistChildMessage(childID,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, []byte(`{"type":"text","text":"working"}`), agent.SpanInfo{}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusStopped))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1)
	assert.Equal(t, "working", msgs[0]["text"])
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusStopped)
}

// A stored native result reads back with the child's provider after registry
// completion. No message row stores a provider: the read takes it from the
// child agent, which copies it from its parent. The test reads the message
// through ListAgentMessages, as a client does, so it checks the provider on
// the message that the client receives.
func TestCloseBackgroundTask_PreservesTheNativeMessagesProvider(t *testing.T) {
	t.Parallel()

	// setupRootSink discards the dispatcher, and this test needs it.
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":0}`)}, agent.SpanInfo{}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId: childID, Anchor: leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST, Limit: 10,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var listed leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listed))
	require.Len(t, listed.GetMessages(), 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, listed.GetMessages()[0].GetAgentProvider(),
		"the native result renders with the child's provider, which the child copies from its parent")
}

// Process exit records every child outcome without adding transcript messages.
func TestMarkBackgroundTasksExited_RecordsEveryChildOutcome(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childA, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-a", ProviderChildKey: "task-a", Title: "A"})
	require.NoError(t, err)
	childB, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-b", ProviderChildKey: "task-b", Title: "B"})
	require.NoError(t, err)

	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)

	for _, childID := range []string{childA, childB} {
		msgs := transcriptMessages(t, svc, childID)
		require.Empty(t, msgs, "child %s", childID)
		stored, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(t.Context(), childID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusInterrupted), stored.Status)
		assert.True(t, stored.EndedAt.Valid)
	}
}

// The sweep must not write a divider into a transcript that already closes
// itself, for the same reason CloseBackgroundTask does not.
func TestMarkBackgroundTasksExited_SkipsATranscriptThatAlreadyEnded(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":5100}`)}, agent.SpanInfo{}))

	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1)
	assert.Equal(t, "result", msgs[0]["type"])
}

// A revived child reuses its stored transcript and receives a running registry status.

// registrySnapshotRow reads one row back through the snapshot clients receive,
// which is the cache. Distinct from registryRow in title_cleaning_test.go, which
// reads the DB directly -- the revive writes BOTH, so the two together are what
// catch a cache that drifted from the durable row.
func registrySnapshotRow(t *testing.T, svc *Service, rootID, rowKey string) bgtask.Item {
	t.Helper()
	items, err := svc.Output.LoadBackgroundTasks(context.Background(), rootID)
	require.NoError(t, err)
	for _, it := range items {
		if it.RowKey == rowKey {
			return it
		}
	}
	t.Fatalf("no registry row %q", rowKey)
	return bgtask.Item{}
}

func TestReviveBackgroundTask_ReturnsAFinishedRowToRunning(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	// A finished Claude subagent carries its output file in Description, written
	// by the same task_notification that ended it.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:      "task-1",
		Kind:        bgtask.KindSubagent,
		Description: "/tmp/task-1.output",
		Status:      bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusSucceeded, "wrote the report"))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.True(t, registrySnapshotRow(t, svc, "root-1", "task-1").Status.IsFinished())

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	row := registrySnapshotRow(t, svc, "root-1", "task-1")
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.True(t, row.EndedAt.IsZero(), "a running row carries no end time")
	assert.Empty(t, row.ActiveForm,
		"active_form described the finished run; the new one reported nothing yet")
	assert.Empty(t, row.Description,
		"description held the finished run's output file; the new run identified none")

	// The durable row too, not only the cache. The revive writes both, and a
	// cache that says running over a DB row that still says completed would
	// survive until the next worker restart and then silently un-revive.
	stored := registryRow(t, svc)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning), stored.Status)
	assert.False(t, stored.EndedAt.Valid, "ended_at is cleared to NULL, not left stamped")
	assert.Empty(t, stored.Description)
}

// Idempotent in both directions, so a duplicate revive and a revive for a task
// this root never ran are both harmless.
func TestReviveBackgroundTask_IsANoOpForAnActiveOrAbsentRow(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	// Still running: nothing to reopen, and the row must not be disturbed.
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "reading files"))
	require.NoError(t, sink.ReviveBackgroundTask("task-1"))
	row := registrySnapshotRow(t, svc, "root-1", "task-1")
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Equal(t, "reading files", row.ActiveForm, "an active row keeps its live activity text")

	// Absent: no row, no error.
	assert.NoError(t, sink.ReviveBackgroundTask("task-nope"))
}

// A revived child retains both native completion messages without a close claim.
func TestReviveBackgroundTask_PreservesNativeResultsAcrossRuns(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":12}`)}, agent.SpanInfo{}))

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":34}`)}, agent.SpanInfo{}))
	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 2)
	assert.Equal(t, float64(12), msgs[0]["duration_ms"])
	assert.Equal(t, float64(34), msgs[1]["duration_ms"])
}

// Each native run retains its completion details after revival.
func TestSubagentCompletion_PreservesEachNativeRunAfterARevive(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":12}`)}, agent.SpanInfo{}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.NoError(t, sink.ReviveBackgroundTask("task-1"))
	require.NoError(t, sink.PersistChildTurnEnd(childID, agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":34,"is_error":true}`)}, agent.SpanInfo{}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusFailed))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 2)
	assert.Equal(t, "result", msgs[0]["type"])
	assert.Equal(t, float64(12), msgs[0]["duration_ms"])
	assert.Equal(t, "result", msgs[1]["type"])
	assert.Equal(t, true, msgs[1]["is_error"])
	assert.Equal(t, float64(34), msgs[1]["duration_ms"])
	assertChildTaskOutcome(t, svc, "root-1", "task-1", childID, bgtask.StatusFailed)
}

// Registry completion does not prevent later native transcript messages.
func TestChildTranscript_AppendsAfterRegistryCompletion(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	require.NoError(t, sink.PersistChildMessage(childID,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		[]byte(`{"content":"keep going"}`), agent.SpanInfo{}))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 1)
	assert.Equal(t, "keep going", msgs[0]["content"])
}

func TestLookupBackgroundTask_ResolvesTheChildAndStatus(t *testing.T) {
	t.Parallel()

	_, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	gotChild, status, ok, _ := sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, childID, gotChild)
	assert.Equal(t, bgtask.StatusRunning, status)

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	_, status, ok, _ = sink.LookupBackgroundTask("task-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status)
}

// fillSubagentDisplayCap pushes `extra` fresh subagent rows through the root's
// registry, so every row that was there before leaves the capped display list.
// Each row carries a child transcript, which is the case the cap must not
// destroy.
func fillSubagentDisplayCap(t *testing.T, sink agent.ProviderServices, extra int) {
	t.Helper()
	for i := range extra {
		_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  fmt.Sprintf("filler-span-%d", i), ProviderChildKey: fmt.Sprintf("filler-%d", i), Title: "filler"})
		require.NoError(t, err)
	}
}

// The display cap is not a storage bound. Past MaxTasks subagents, a revive of
// an older one still has to find its transcript: a miss here made Claude open a
// SECOND transcript keyed by the SendMessage id and leave the real one
// unreachable.
func TestLookupBackgroundTask_ResolvesARowThatLeftTheDisplayCache(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)

	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.Len(t, displayed, bgtask.MaxTasks)
	for _, item := range displayed {
		require.NotEqual(t, "task-1", item.RowKey, "the row leaves the display list")
	}

	gotChild, status, ok, err := sink.LookupBackgroundTask("task-1")
	require.NoError(t, err)
	require.True(t, ok, "the retained row resolves through the point lookup")
	assert.Equal(t, childID, gotChild)
	assert.Equal(t, bgtask.StatusSucceeded, status)
}

// resolveChildRegistryRow's query is the reverse route, and it is what
// send-to-subagent and interrupt use. Losing the row past the cap answered
// ErrNoRows, which the caller reports as "subagent registry not yet loaded;
// retry" -- forever, for a subagent whose transcript is right there.
func TestGetAgentBackgroundTaskByChildAgentID_ResolvesPastTheDisplayCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)

	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, childID)
	require.NoError(t, err, "the child stays messageable and interruptible")
	assert.Equal(t, "root-1", row.OwnerAgentID)
	assert.Equal(t, "task-1", row.RowKey)
}

// A row key that identifies nothing misses, which is what every recipient outside
// this session's subagents does -- a display name, another session, an address.
func TestLookupBackgroundTask_ReportsAMissForAnUnknownKey(t *testing.T) {
	t.Parallel()

	_, sink := setupRootSink(t, "root-1")
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	for _, key := range []string{"", "task-nope", "bridge:another-machine"} {
		childID, _, ok, _ := sink.LookupBackgroundTask(key)
		assert.False(t, ok, "key %q identifies no row", key)
		assert.Empty(t, childID)
	}
}

// A shell task can resume without owning a child transcript.
func TestReviveBackgroundTask_RowWithNoTranscript(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-1",
		Kind:   bgtask.KindShell,
		Title:  "npm test",
		Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("shell-1", bgtask.StatusSucceeded))

	require.NoError(t, sink.ReviveBackgroundTask("shell-1"))
	assert.Equal(t, bgtask.StatusRunning, registrySnapshotRow(t, svc, "root-1", "shell-1").Status)
}

// A revive adopts the stored running state when its cache holds a final status.
func TestReviveBackgroundTask_TrustsTheDatabaseOverAStaleCache(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.True(t, registrySnapshotRow(t, svc, "root-1", "task-1").Status.IsFinished())

	// Put the DB back to running behind the cache's back, so the two disagree
	// exactly as a concurrent revive would leave them.
	updateBackgroundTaskFixture(t, svc.Queries, db.UpdateAgentBackgroundTaskStatusParams{
		Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
		UpdatedAt:    sqltime.NewSQLiteTime(nowMillis()),
		OwnerAgentID: "root-1",
		RowKey:       "task-1",
	})

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	assert.Equal(t, bgtask.StatusRunning, registrySnapshotRow(t, svc, "root-1", "task-1").Status)
	assert.Empty(t, transcriptMessages(t, svc, childID))
}

func TestPersistChildPrompt_StoresTheUserMessageLandmark(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-prompt-landmark")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-prompt", ProviderChildKey: "task-prompt", Title: "PROMPT",
	})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildPrompt(childID, "Find every caller."))

	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(),
		db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, *rows[0].LandmarkKind)
}

func TestPersistChildUserMessage_AppendsWithTheUserMessageLandmark(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.PersistChildPrompt(childID, "Find every caller."))

	require.NoError(t, sink.PersistChildUserMessage(childID, "Also check the tests."))

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 2, "the delivered message APPENDS; it does not replace the opening prompt")
	assert.Equal(t, "Also check the tests.", msgs[1]["content"])
	assert.Equal(t, float64(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), msgs[1]["__source"])

	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(),
		db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, workerdb.StorageEnumValue(rows[1].LandmarkKind),
		"a mid-transcript user message carries the user-message landmark")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, workerdb.StorageEnumValue(rows[0].LandmarkKind),
		"the opening prompt starts the first episode as a user-message landmark")
}

// The two no-ops the doc promises. A blank text and an empty child id both write
// nothing, so a send the CLI refused, or one for a subagent with no transcript,
// cannot leave an empty bubble in the transcript.
func TestPersistChildUserMessage_IsANoOpForBlankInput(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)

	require.NoError(t, sink.PersistChildUserMessage(childID, "   \n\t "))
	require.NoError(t, sink.PersistChildUserMessage("", "a real message"))

	assert.Empty(t, transcriptMessages(t, svc, childID), "neither call writes a message")
}

func TestEnsureChildAgentStoresItsInitialNativeSessionBeforeItsPrompt(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "initial-session-root")
	const nativeSession = "97d857a0-9cd7-4bbf-987b-a6ab094a074b"
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "initial-session-spawn", ProviderChildKey: "initial-session-child", AgentSessionID: nativeSession})
	require.NoError(t, err)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, nativeSession, child.AgentSessionID, "the insert must set the session before any child sink opens")
	require.NoError(t, parent.PersistChildPrompt(childID, "Read the native source."))
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, nativeSession, rows[0].AgentSessionID)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
}

func TestEnsureChildAgentPreservesAnExistingNativeSession(t *testing.T) {
	t.Parallel()
	const oldSession = "97d857a0-9cd7-4bbf-987b-a6ab094a074b"
	const otherSession = "97d857a0-9cd7-4bbf-987b-a6ab094a074c"
	for _, scenario := range []struct {
		name       string
		stored     string
		requested  string
		wantRefuse bool
	}{
		{name: "exact existing session", stored: oldSession, requested: oldSession},
		{name: "empty request keeps existing session", stored: oldSession},
		{name: "different existing session refuses", stored: oldSession, requested: otherSession, wantRefuse: true},
		{name: "existing empty session refuses adoption", requested: otherSession, wantRefuse: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			svc, parent := setupRootSink(t, "existing-session-root")
			base := agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "existing-spawn", ProviderChildKey: "existing-child"}
			childID, err := parent.EnsureChildAgent(base)
			require.NoError(t, err)
			if scenario.stored != "" {
				require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: childID, AgentSessionID: scenario.stored}))
			}
			childSink := parent.ChildSink(childID)
			require.NoError(t, childSink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"content":"Older native child message."}`)}, agent.SpanInfo{}))
			before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
			require.NoError(t, err)
			require.Len(t, before, 1)
			spec := base
			spec.AgentSessionID = scenario.requested
			resolved, err := parent.EnsureChildAgent(spec)
			if scenario.wantRefuse {
				assert.Error(t, err)
				assert.ErrorIs(t, err, agent.ErrChildIdentityRefused)
				assert.Empty(t, resolved)
			} else {
				require.NoError(t, err)
				assert.Equal(t, childID, resolved)
			}
			stored, err := svc.Queries.GetAgentByID(t.Context(), childID)
			require.NoError(t, err)
			assert.Equal(t, scenario.stored, stored.AgentSessionID)
			after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
			require.NoError(t, err)
			assert.Equal(t, before, after, "child resolution must not rewrite older native messages")
		})
	}
}

func TestEnsureChildAgentConcurrentInitialSessionsKeepOneIdentity(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "concurrent-initial-session-root")
	start := make(chan struct{})
	type childResult struct {
		id, session string
		err         error
	}
	results := make(chan childResult, 2)
	for _, session := range []string{"native-a", "native-b"} {
		go func() {
			<-start
			id, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "shared-spawn", ProviderChildKey: "shared-child", AgentSessionID: session})
			results <- childResult{id: id, session: session, err: err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	assert.ErrorContains(t, second.err, "native session")
	assert.ErrorIs(t, second.err, agent.ErrChildIdentityRefused)
	assert.Empty(t, second.id)
	child, err := svc.Queries.GetAgentByID(t.Context(), first.id)
	require.NoError(t, err)
	assert.Equal(t, first.session, child.AgentSessionID)
	children, err := svc.Queries.ListAgentDescendantsForResume(t.Context(), sqlString("concurrent-initial-session-root"))
	require.NoError(t, err)
	assert.Len(t, children, 1)
}

func TestEnsureChildAgentReportsTypedDirectParentRefusal(t *testing.T) {
	t.Parallel()
	svc, root := setupRootSink(t, "typed-parent-root")
	parentID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "parent-spawn", ProviderChildKey: "parent-child"})
	require.NoError(t, err)
	parent := root.ChildSink(parentID)
	spec := agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "nested-spawn", ProviderChildKey: "nested-native", AgentSessionID: "nested-session"}
	childID, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	before, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	resolved, err := root.EnsureChildAgent(spec)
	assert.ErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Empty(t, resolved)
	after, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	exact, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	assert.Equal(t, childID, exact)
}

func TestEnsureChildAgentReportsTypedNativeKeyRefusal(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "typed-key-root")
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "shared-spawn", ProviderChildKey: "native-first"})
	require.NoError(t, err)
	// The registry still identifies native-first. A conflicting native key on
	// that exact child must be refused without changing either identity.
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET provider_child_key = ? WHERE id = ?", "conflicting-native-key", childID)
	require.NoError(t, err)
	before, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	resolved, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "shared-spawn", ProviderChildKey: "native-first"})
	assert.ErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Empty(t, resolved)
	after, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestEnsureChildAgentKeepsReadFailureDistinctFromIdentityRefusal(t *testing.T) {
	t.Parallel()
	svc, _ := setupRootSink(t, "read-failure-root")
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "absent-parent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	missingParent := newTestRootOutputSink(t, svc.Output, "absent-parent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, deleteErr := svc.DB.ExecContext(t.Context(), "DELETE FROM agents WHERE id = ?", "absent-parent")
	require.NoError(t, deleteErr)
	id, err := missingParent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "missing-parent-spawn", ProviderChildKey: "missing-parent-child"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Empty(t, id)
}

func TestEnsureChildAgentSpanOnlyCreationStaysUnlinked(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "span-only-root")
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "native-spawn-only", Title: "Native child"})
	require.NoError(t, err)
	require.NotEmpty(t, childID)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Empty(t, child.ProviderChildKey)
	assert.Equal(t, "native-spawn-only", child.SpawnSpanID)
	require.True(t, child.ParentAgentID.Valid)
	assert.Equal(t, "span-only-root", child.ParentAgentID.String)
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(t.Context(), db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "span-only-root", Limit: 100,
	})
	require.NoError(t, err)
	assert.Empty(t, rows, "a missing native key must not create a registry identity")
}

func TestEnsureChildAgentSpanOnlyChildrenKeepSeparateSpans(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "separate-span-root")
	first, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "first-native-span"})
	require.NoError(t, err)
	second, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "second-native-span"})
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	replayed, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "first-native-span"})
	require.NoError(t, err)
	assert.Equal(t, first, replayed)
	children, err := svc.Queries.ListAgentDescendantsForResume(t.Context(), sqlString("separate-span-root"))
	require.NoError(t, err)
	require.Len(t, children, 2)
	for _, child := range children {
		stored, err := svc.Queries.GetAgentByID(t.Context(), child.ID)
		require.NoError(t, err)
		assert.Empty(t, stored.ProviderChildKey)
	}
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(t.Context(), db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "separate-span-root", Limit: 100,
	})
	require.NoError(t, err)
	assert.Empty(t, rows, "separate native spans must not share an invented empty-key row")
}

func TestEnsureChildAgentAdoptsTheRealKeyAfterSpanOnlyCreation(t *testing.T) {
	t.Parallel()
	svc, parent := setupRootSink(t, "native-adoption-root")
	spec := agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "native-adoption-span", Title: "Native task"}
	childID, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	require.NoError(t, parent.PersistChildPrompt(childID, "Inspect the native task."))
	before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	require.Len(t, before, 1)
	spec.ProviderChildKey = "ses-real-native-child"
	adopted, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	assert.Equal(t, childID, adopted)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, spec.ProviderChildKey, child.ProviderChildKey)
	assert.Equal(t, spec.SpawnSpanID, child.SpawnSpanID)
	after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	assert.Equal(t, before, after)
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(t.Context(), db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "native-adoption-root", Limit: 100,
	})
	require.NoError(t, err)
	if assert.Len(t, rows, 1) {
		assert.Equal(t, spec.ProviderChildKey, rows[0].RowKey)
		assert.Equal(t, childID, rows[0].ChildAgentID)
	}
	continued := spec
	continued.SpawnSpanID = "second-native-invocation"
	reused, err := parent.EnsureChildAgent(continued)
	require.NoError(t, err)
	assert.Equal(t, childID, reused)
	continuedChild, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, spec.SpawnSpanID, continuedChild.SpawnSpanID)
	assert.Equal(t, spec.ProviderChildKey, continuedChild.ProviderChildKey)
	continuedMessages, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: childID})
	require.NoError(t, err)
	assert.Equal(t, before, continuedMessages)
	sibling := spec
	sibling.ProviderChildKey = "ses-different-native-child"
	siblingID, err := parent.EnsureChildAgent(sibling)
	require.NoError(t, err)
	assert.NotEqual(t, childID, siblingID)
	replayed, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	assert.Equal(t, childID, replayed)
	otherParentID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "other-parent-span", ProviderChildKey: "other-parent-key"})
	require.NoError(t, err)
	otherParent := parent.ChildSink(otherParentID)
	beforeRefusal, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	rejected, err := otherParent.EnsureChildAgent(spec)
	assert.ErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Empty(t, rejected)
	final, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, beforeRefusal, final)
}

func TestReviveBackgroundTask_DurableReviveCountScopesReportsAcrossRestart(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "Worker",
	})
	require.NoError(t, err)

	// Run 1 persists report under bare ReportID and closes.
	stored, err := sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
		RowKey: "task-1",
		Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Run 1 report"}},
	})
	require.NoError(t, err)
	assert.True(t, stored)
	stored, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 1 report"},
	})
	require.NoError(t, err)
	assert.True(t, stored)
	stored, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 1 duplicate"},
	})
	require.NoError(t, err)
	assert.False(t, stored)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	// Run 2 revives and persists under durable revive_count=1 (#2).
	require.NoError(t, sink.ReviveBackgroundTask("task-1"))
	stored, err = sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
		RowKey: "task-1",
		Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Run 2 report"}},
	})
	require.NoError(t, err)
	assert.True(t, stored)
	// Duplicate write during Run 2 stays deduplicated.
	stored, err = sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
		RowKey: "task-1",
		Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Run 2 duplicate"}},
	})
	require.NoError(t, err)
	assert.False(t, stored)
	stored, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 2 report"},
	})
	require.NoError(t, err)
	assert.True(t, stored)
	stored, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 2 duplicate"},
	})
	require.NoError(t, err)
	assert.False(t, stored)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	// Simulate Worker restart by resetting in-memory caches and creating a new sink on the same DB.
	svc.Output.bgtasks = sync.Map{}
	svc.Output.bgTaskMeta = sync.Map{}
	restartedSink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	// Run 3 revives after restart; durable revive_count increments to 2 (#3) and does not collide with Run 1 or Run 2.
	require.NoError(t, restartedSink.ReviveBackgroundTask("task-1"))
	stored, err = restartedSink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
		RowKey: "task-1",
		Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Run 3 report"}},
	})
	require.NoError(t, err)
	assert.True(t, stored)

	// Parent-scoped mirror report with RowKey also avoids post-restart collision.
	stored, err = restartedSink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 3 report"},
	})
	require.NoError(t, err)
	assert.True(t, stored)
	stored, err = restartedSink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", RowKey: "task-1", Report: agent.SubagentReport{Text: "Parent Run 3 duplicate"},
	})
	require.NoError(t, err)
	assert.False(t, stored)

	msgs := transcriptMessages(t, svc, childID)
	require.Len(t, msgs, 3)
	for i, want := range []string{"Run 1 report", "Run 2 report", "Run 3 report"} {
		wrapped, ok := msgs[i]["messages"].([]any)
		require.True(t, ok)
		require.Len(t, wrapped, 1)
		payload, ok := wrapped[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, want, payload[contracts.NotificationFieldText])
	}

	parentMsgs := transcriptMessages(t, svc, "root-1")
	require.Len(t, parentMsgs, 3)
	for i, want := range []string{"Parent Run 1 report", "Parent Run 2 report", "Parent Run 3 report"} {
		wrapped, ok := parentMsgs[i]["messages"].([]any)
		require.True(t, ok)
		require.Len(t, wrapped, 1)
		payload, ok := wrapped[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, want, payload[contracts.NotificationFieldText])
	}
}

func TestUpsertBackgroundTask_BlankParentDefaultsPostMergeAndPreservesGrandchildParent(t *testing.T) {
	t.Parallel()

	svc, rootSink := setupRootSink(t, "root-1")
	childID, err := rootSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-child", ProviderChildKey: "child-1", Title: "Child",
	})
	require.NoError(t, err)
	childSink := rootSink.ChildSink(childID)
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-gc", ProviderChildKey: "gc-1", Title: "Grandchild",
	})
	require.NoError(t, err)
	require.Equal(t, childID, registrySnapshotRow(t, svc, "root-1", "gc-1").ParentAgentID)

	// Updating the grandchild via the root sink with a blank ParentAgentID must
	// keep childID instead of overwriting it with root-1.
	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:       "gc-1",
		Kind:         bgtask.KindSubagent,
		ChildAgentID: grandchildID,
		Title:        "Grandchild updated",
		Status:       bgtask.StatusRunning,
	}))
	assert.Equal(t, childID, registrySnapshotRow(t, svc, "root-1", "gc-1").ParentAgentID)

	// A brand-new row from rootSink with blank ParentAgentID still defaults to root-1.
	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-root",
		Kind:   bgtask.KindShell,
		Title:  "make test",
		Status: bgtask.StatusRunning,
	}))
	assert.Equal(t, "root-1", registrySnapshotRow(t, svc, "root-1", "shell-root").ParentAgentID)
}

type failingBgTaskLookupDBTX struct {
	db.DBTX
}

func (f failingBgTaskLookupDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetAgentBackgroundTaskByRowKey :one") {
		return f.DBTX.QueryRowContext(ctx, "SELECT missing_bgtask_lookup_column")
	}
	return f.DBTX.QueryRowContext(ctx, query, args...)
}

func TestPersistSubagentReport_AbsentRowKeyAndLookupFailure(t *testing.T) {
	t.Parallel()

	t.Run("non-empty RowKey absent from registry persists with unscoped ReportID", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-absent-rowkey")

		stored, err := sink.PersistSubagentReport(agent.SubagentReportWrite{
			ReportID: "rep-unscoped",
			RowKey:   "missing-row-key",
			Report:   agent.SubagentReport{Text: "Unscoped report"},
		})
		require.NoError(t, err)
		assert.True(t, stored)

		// Repeating with empty RowKey and the same ReportID deduplicates,
		// confirming the first write used the unscoped ReportID.
		stored, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
			ReportID: "rep-unscoped",
			Report:   agent.SubagentReport{Text: "Duplicate unscoped report"},
		})
		require.NoError(t, err)
		assert.False(t, stored)

		msgs := transcriptMessages(t, svc, "root-absent-rowkey")
		require.Len(t, msgs, 1)
		wrapped, ok := msgs[0]["messages"].([]any)
		require.True(t, ok)
		require.Len(t, wrapped, 1)
		payload, ok := wrapped[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "Unscoped report", payload[contracts.NotificationFieldText])
	})

	t.Run("failing lookupBackgroundTask DB read returns error without writing a message", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-lookup-fail")

		// Warm the empty cache so lookupBackgroundTask reaches the DB point lookup.
		_, err := svc.Output.LoadBackgroundTasks(t.Context(), "root-lookup-fail")
		require.NoError(t, err)
		svc.Output.queries = db.New(failingBgTaskLookupDBTX{DBTX: svc.DB})

		stored, err := sink.PersistSubagentReport(agent.SubagentReportWrite{
			ReportID: "rep-fail",
			RowKey:   "missing-row-key",
			Report:   agent.SubagentReport{Text: "Should not persist"},
		})
		require.Error(t, err)
		assert.False(t, stored)
		assert.Empty(t, transcriptMessages(t, svc, "root-lookup-fail"))
	})
}

func TestPersistChildSubagentReport_RejectsUnavailableChildRows(t *testing.T) {
	t.Parallel()

	t.Run("empty RowKey", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-empty-rowkey")
		stored, err := sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
			RowKey: "",
			Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "No row key"}},
		})
		require.Error(t, err)
		assert.False(t, stored)
		assert.Empty(t, transcriptMessages(t, svc, "root-empty-rowkey"))
	})

	t.Run("missing RowKey", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-missing-rowkey")
		stored, err := sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
			RowKey: "no-such-row",
			Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Missing row"}},
		})
		require.Error(t, err)
		assert.False(t, stored)
		assert.Empty(t, transcriptMessages(t, svc, "root-missing-rowkey"))
	})

	t.Run("row with empty ChildAgentID", func(t *testing.T) {
		t.Parallel()
		svc, sink := setupRootSink(t, "root-unlinked-rowkey")
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "shell-only",
			Kind:   bgtask.KindShell,
			Title:  "Unlinked shell",
			Status: bgtask.StatusRunning,
		}))
		stored, err := sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
			RowKey: "shell-only",
			Write:  agent.SubagentReportWrite{ReportID: "rep-1", Report: agent.SubagentReport{Text: "Unlinked row"}},
		})
		require.Error(t, err)
		assert.False(t, stored)
		assert.Empty(t, transcriptMessages(t, svc, "root-unlinked-rowkey"))
	})
}
