package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/validate"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/grpc/codes"
)

// The six writers of a `title` column in this package -- OpenAgent,
// OpenTerminal, RenameAgent, RenameTerminal, EnsureChildAgent and
// UpsertBackgroundTask -- clean the title they are given and never refuse it.
// The table below drives all six, because one rule that six writers share is
// the property these tests exist to hold: a case added here has to pass for
// every writer, and a writer that skips validate.CleanName fails on the first
// case.
//
// The first three take the title from a CLIENT; the last two take it from the
// MODEL (a Claude Task description, a Codex collab prompt line, an ACP spawn
// label, a Pi subagent title). The source changes nothing about the rule --
// neither one has a user who can read an error and correct it.
//
// The plan auto-rename applies the same rule at its own source; see
// TestExtractPlanTitleCapsBytes in the agent package.
var titleCleaningCases = []struct {
	name  string
	title string
	want  string
}{
	{
		// 50 CJK characters is 50 characters and 150 bytes. A rune-based cap
		// accepts it and the byte-based one does not, so this is the case that
		// tells the two rules apart -- and the case the RPC used to REFUSE.
		name:  "over-long CJK title is cut to the byte limit",
		title: strings.Repeat("一", 50),
		want:  strings.Repeat("一", 42),
	},
	{
		name:  "over-long ASCII title is cut to the byte limit",
		title: strings.Repeat("a", 200),
		want:  strings.Repeat("a", 128),
	},
	{
		name:  "a control character is stripped",
		title: "Hello\x00World",
		want:  "HelloWorld",
	},
	{
		// The characters the rule used to strip. A title is a LABEL that no
		// sink reads as syntax, so the ban only removed what the user typed.
		name:  "a quote, a backslash, a dollar and a percent survive",
		title: "100% of $HOME \"quoted\" c:\\path",
		want:  "100% of $HOME \"quoted\" c:\\path",
	},
	{
		name:  "surrounding whitespace is trimmed",
		title: "   Deploy the hub   ",
		want:  "Deploy the hub",
	},
	{
		// A newline FOLDS to one space. Stripping it ran the last word of one
		// line into the first word of the next.
		name:  "a run of whitespace folds to one space",
		title: "  Fix   parser \t\n Add\u00a0tests  ",
		want:  "Fix parser Add tests",
	},
	{
		// An invisible character carries no meaning in a label, and it can
		// only hide text or pad the title past a limit the visible characters
		// fit.
		name:  "an invisible format character is stripped",
		title: "\u202eDeploy\u200b the\u00ad hub\ufeff",
		want:  "Deploy the hub",
	},
}

// emptyingTitle cleans to nothing: every character is a control character, an
// invisible format character, or whitespace. It is the input each handler
// answers with its own fallback.
//
// It holds no `$` or `%` any more. Those are ordinary text now, so a title made
// of them survives, and this constant would have stopped reaching the fallback
// branch it exists to cover -- silently, because every assertion on it still
// passed.
//
// TestEmptyingTitleStillEmpties below is what makes that silence loud. Nine
// assertion sites read this constant, and each of them tests the ORDINARY path
// once the rule keeps one of these characters.
const emptyingTitle = "  \x00\u200b\ufeff\u00ad  "

// TestEmptyingTitleStillEmpties guards the constant above, and not the code.
//
// Every other test in this file feeds emptyingTitle to a handler and asserts
// the FALLBACK answer. None of them asserts that the rule empties it, so a
// relaxation that keeps one of its characters turns all nine into tests of the
// ordinary path while each assertion still passes, and the fallback branch
// loses its only coverage with nothing to report it. That is exactly how the
// `$$$` version of this constant decayed.
func TestEmptyingTitleStillEmpties(t *testing.T) {
	t.Parallel()

	require.Empty(t, validate.CleanName(emptyingTitle),
		"every test that reads emptyingTitle covers the fallback branch only while the rule empties it")
}

// lastResponse decodes the newest response the writer captured into msg. The
// title tests need the reply body, not only the absence of an error: a handler
// that stores the right title and reports a different one is exactly the defect
// the `title` response field exists to prevent.
func lastResponse(t *testing.T, w *testResponseWriter, msg proto.Message) {
	t.Helper()

	w.mu.Lock()
	defer w.mu.Unlock()
	require.NotEmpty(t, w.responses, "the handler sent no response")
	require.NoError(t, proto.Unmarshal(w.responses[len(w.responses)-1].GetPayload(), msg))
}

// openAgentWithTitle dispatches OpenAgent and returns the title of the row it
// created.
func openAgentWithTitle(t *testing.T, title string) string {
	t.Helper()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
		},
		Title: title,
	}, w)

	require.Empty(t, w.errors, "a title must never fail the RPC")
	require.Len(t, w.responses, 1)

	ids, err := svc.Queries.ListAllAgentIDs(context.Background())
	require.NoError(t, err)
	require.Len(t, ids, 1, "the spawn must create exactly one agent row")
	row, err := svc.Queries.GetAgentByID(context.Background(), ids[0])
	require.NoError(t, err)
	return row.Title
}

func TestOpenAgent_CleansTitleInsteadOfRefusingIt(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, openAgentWithTitle(t, tc.title))
		})
	}
}

// A title that cleaning empties leaves OpenAgent with no title at all, so it
// falls back to the same random "Agent <Name>" it picks when the client sends
// no title. Writing "" instead would leave the tab with a blank label.
func TestOpenAgent_PicksANameWhenCleaningEmptiesTheTitle(t *testing.T) {
	t.Parallel()

	title := openAgentWithTitle(t, emptyingTitle)
	assert.NotEmpty(t, title, "an emptied title must not reach the column")
	assert.True(t, strings.HasPrefix(title, "Agent "),
		"the fallback is pickAgentTitle(), which prefixes the pooled name with %q, got %q", "Agent ", title)
}

// openTerminalWithTitle dispatches OpenTerminal and returns the title the
// worker STORED and the title it REPORTED, in that order.
//
// Both, not one: OpenTerminalResponse.title is what the frontend renders the
// new tab with, and the row is what every later read returns. A handler that
// cleans on the way to the column but echoes the raw request would show one
// title until the next refresh replaced it -- the exact defect the response
// field exists to prevent, and it is invisible to a test that reads one side.
func openTerminalWithTitle(t *testing.T, title string) (stored, reported string) {
	t.Helper()

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	workingDir := t.TempDir()
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		Shell:      testutil.TestShell(),
		WorkingDir: workingDir,
		// Wide, for the reason openTerminalViaRPC states: a wrapped line
		// makes ConPTY's cooked-mode editor misread the input.
		Cols:  200,
		Rows:  24,
		Title: title,
	}, w)

	require.Empty(t, w.errors, "a title must never fail the RPC")
	var resp leapmuxv1.OpenTerminalResponse
	lastResponse(t, w, &resp)
	terminalID := resp.GetTerminalId()
	require.NotEmpty(t, terminalID)
	waitForTerminalSpawn(t, svc, terminalID, "spawn")
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)

	row, err := svc.Queries.GetTerminal(context.Background(), terminalID)
	require.NoError(t, err)
	return row.Title, resp.GetTitle()
}

func TestOpenTerminal_CleansTitleInsteadOfRefusingIt(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stored, reported := openTerminalWithTitle(t, tc.title)
			assert.Equal(t, tc.want, stored)
			assert.Equal(t, tc.want, reported, "the response must echo the STORED title, not the request's")
		})
	}
}

// The terminal mirror of TestOpenAgent_PicksANameWhenCleaningEmptiesTheTitle.
// Until OpenTerminalRequest carried a title, this path could not be reached:
// the handler picked a name unconditionally.
func TestOpenTerminal_PicksANameWhenCleaningEmptiesTheTitle(t *testing.T) {
	t.Parallel()

	stored, reported := openTerminalWithTitle(t, emptyingTitle)
	assert.NotEmpty(t, stored, "an emptied title must not reach the column")
	assert.True(t, strings.HasPrefix(stored, "Terminal "),
		"the fallback is pickTerminalTitle(), which prefixes the pooled name with %q, got %q", "Terminal ", stored)
	assert.Equal(t, stored, reported, "the response must report the name the worker picked")
}

// A client that sends NO title at all is the CLI and the quick-open buttons.
// It shares the fallback with the emptied-title case above, and it is the one
// that has to keep working: the frontend reads `title` from this response to
// label the tab, so an empty answer renders a nameless tab.
func TestOpenTerminal_PicksANameWhenTheClientSendsNoTitle(t *testing.T) {
	t.Parallel()

	stored, reported := openTerminalWithTitle(t, "")
	assert.True(t, strings.HasPrefix(stored, "Terminal "), "got %q", stored)
	assert.Equal(t, stored, reported)
}

type tabRenameEvent struct {
	tabID   string
	tabType leapmuxv1.TabType
	title   string
}

func (e *tabRenameEvent) GetTabId() string              { return e.tabID }
func (e *tabRenameEvent) GetTabType() leapmuxv1.TabType { return e.tabType }
func (e *tabRenameEvent) GetTitle() string              { return e.title }

// subscribeTabRenames registers a subscriber on the worker-private bus and
// returns the channel that every live AgentStateLevel / TerminalStateLevel
// title update lands on after bootstrap completes.
func subscribeTabRenames(t *testing.T, svc *Service) <-chan *tabRenameEvent {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})

	renames := make(chan *tabRenameEvent, 8)
	bootstrapped := make(chan struct{})
	var ready atomic.Bool
	go func() {
		defer close(done)
		_ = svc.PrivateEvents.SnapshotAndSubscribe(ctx, userid.MustNew("user-1"),
			PrivateSubscribeOptions{Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS:    true,
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS: true,
			}},
			nil,
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					if ready.CompareAndSwap(false, true) {
						close(bootstrapped)
					}
					return nil
				}
				if !ready.Load() {
					return nil
				}
				if agentSt := evt.GetStateUpdate().GetAgentState(); agentSt != nil {
					renames <- &tabRenameEvent{
						tabID:   agentSt.GetAgentId(),
						tabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
						title:   agentSt.GetTitle(),
					}
				} else if termSt := evt.GetStateUpdate().GetTerminalState(); termSt != nil {
					renames <- &tabRenameEvent{
						tabID:   termSt.GetTerminalId(),
						tabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL,
						title:   termSt.GetTitle(),
					}
				}
				return nil
			})
	}()
	select {
	case <-bootstrapped:
	case <-time.After(10 * time.Second):
		t.Fatal("the private-events subscriber never registered")
	}
	return renames
}

// nextRename returns the next live rename state event, failing the test if none
// arrives.
func nextRename(t *testing.T, renames <-chan *tabRenameEvent) *tabRenameEvent {
	t.Helper()

	select {
	case renamed := <-renames:
		return renamed
	case <-time.After(10 * time.Second):
		t.Fatal("no rename state event arrived")
		return nil
	}
}

func TestRenameAgent_CleansTitleInsteadOfRefusingIt(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc, d, w := setupTestService(t)
			seedAgent(t, svc, "agent-1")
			renames := subscribeTabRenames(t, svc)

			dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
				AgentId: "agent-1",
				Title:   tc.title,
			}, w)

			require.Empty(t, w.errors, "a title must never fail the RPC")
			require.Len(t, w.responses, 1)

			row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, row.Title, "the column holds the cleaned title")

			// The reply reports the STORED title. A control-CLI caller or a
			// script does not apply the cleaning rule locally, so echoing the
			// request's title back would tell it the tab carries a name the
			// worker never wrote.
			var resp leapmuxv1.RenameAgentResponse
			lastResponse(t, w, &resp)
			assert.Equal(t, tc.want, resp.GetTitle(), "the reply reports the cleaned title")

			// The broadcast has to carry what the column holds. It used to
			// carry the request's raw title, which left every OTHER client of
			// the owner showing a title the worker never stored.
			renamed := nextRename(t, renames)
			assert.Equal(t, tc.want, renamed.GetTitle(), "the broadcast carries the cleaned title")
			assert.Equal(t, "agent-1", renamed.GetTabId())
			assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, renamed.GetTabType())
		})
	}
}

// A rename whose title cleaning empties keeps the title the agent already
// holds. The alternative -- writing "" -- leaves the tab with no label, and
// refusing is what the whole change removes, so the handler answers OK and
// changes nothing.
func TestRenameAgent_KeepsTheCurrentTitleWhenCleaningEmptiesIt(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	_, err := svc.Queries.RenameAgent(context.Background(), db.RenameAgentParams{
		Title: "Agent Olivia",
		ID:    "agent-1",
	})
	require.NoError(t, err)
	renames := subscribeTabRenames(t, svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
		AgentId: "agent-1",
		Title:   emptyingTitle,
	}, w)

	require.Empty(t, w.errors, "an emptied title is a no-op, not a failure")
	require.Len(t, w.responses, 1)

	row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "Agent Olivia", row.Title, "the stored title must survive an emptied rename")

	// This is the case the reply's title field exists for: the handler stored
	// nothing, so a client that echoes its own request believes the tab is now
	// called by emptyingTitle. The reply reports the title that is IN FORCE.
	var resp leapmuxv1.RenameAgentResponse
	lastResponse(t, w, &resp)
	assert.Equal(t, "Agent Olivia", resp.GetTitle(),
		"the reply reports the title still in force, not the empty string it refused")

	// Prove the absence of a broadcast by ordering rather than by waiting:
	// this second rename publishes after the first would have, and the bus
	// delivers in order, so seeing "Agent Second" FIRST proves the emptied
	// rename published nothing. A sleep would pass just by not waiting long
	// enough -- the same result a broken handler would produce.
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
		AgentId: "agent-1",
		Title:   "Agent Second",
	}, w)
	require.Empty(t, w.errors)
	assert.Equal(t, "Agent Second", nextRename(t, renames).GetTitle(),
		"the first event on the bus must be the SECOND rename's")
}

// getAgentTitleHeader is the sqlc header of the single-column title read that
// RenameAgent makes on its empty-title path. Every generated statement carries
// its own header, so matching on it selects one query and survives a reword of
// the SQL beneath it.
const getAgentTitleHeader = "-- name: GetAgentTitle :one"

// renameAgentWithTitleReadFault drives RenameAgent against an agent whose id
// gate passes and whose title read then fails, and returns the errors the
// handler sent.
//
// substitute replaces the title read. The two failures the handler separates
// -- a vanished row and a store fault -- are otherwise unreachable: the gate
// ahead of the handler reads the SAME table through GetAgentID, so damaging
// the schema refuses the request before the arm under test runs.
func renameAgentWithTitleReadFault(t *testing.T, substitute string) []testError {
	t.Helper()

	var faulted atomic.Int64
	svc, d, w := setupTestService(t, withQueryRewrite(func(query string) string {
		if strings.Contains(query, getAgentTitleHeader) {
			faulted.Add(1)
			return substitute
		}
		return query
	}))
	seedAgent(t, svc, "agent-1")

	dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
		AgentId: "agent-1",
		Title:   emptyingTitle,
	}, w)

	require.Equal(t, int64(1), faulted.Load(),
		"the handler must read the title exactly once through GetAgentTitle")
	require.Empty(t, w.responses, "a failed title read must send no response")

	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]testError(nil), w.errors...)
}

// A title read that finds no row means another caller deleted the agent
// between the id gate and this read. The handler reports NotFound, which is
// what the caller can act on -- retrying tells it the tab is gone.
func TestRenameAgent_ReportsAVanishedRowAsNotFound(t *testing.T) {
	t.Parallel()

	// The substitute selects the same column from the same table and matches
	// nothing, so the scan returns sql.ErrNoRows exactly as a deleted row
	// would. The bound parameter stays, because sqlc passes the id either way.
	errs := renameAgentWithTitleReadFault(t, "SELECT title FROM agents WHERE id = ? AND 0")

	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.NotFound), errs[0].code,
		"a missing row is the caller's problem, not the worker's")
	assert.Equal(t, "agent not found", errs[0].message)
}

// Any other title-read failure is a store fault. The handler reports Internal
// and never answers with an empty title, which would tell the client the tab
// lost its name.
func TestRenameAgent_ReportsATitleReadFaultAsInternal(t *testing.T) {
	t.Parallel()

	errs := renameAgentWithTitleReadFault(t, "SELECT no_such_column FROM agents WHERE id = ?")

	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.Internal), errs[0].code,
		"a store fault is the worker's problem, not the caller's")
	assert.Equal(t, "failed to read agent title", errs[0].message)
}

// The reply on the emptied-title path reports the title the MANAGER holds
// while the terminal is live, not the one the row holds.
//
// The two diverge in production, and the row is the stale side:
// runTerminalStartup writes the post-spawn title to the manager only, with no
// row write, so a terminal renamed by its startup sequence carries the new
// title in memory and the old one on disk. ListTerminals applies the same
// precedence, so a client that polls either RPC has to read one answer.
//
// A live PTY is the only way to reach this branch: the manager creates the
// meta entry at StartTerminal, and UpdateTitle refuses an id it does not hold.
func TestRenameTerminal_AnEmptiedTitleReportsTheLiveTitleNotTheStoredOne(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	workingDir := startTestTerminal(t, svc, ctx, "term-1")

	// The row keeps the title the terminal started with; the manager moves on.
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         "term-1",
		WorkingDir: workingDir,
		Title:      "Terminal Stored",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))
	require.True(t, svc.Terminals.UpdateTitle("term-1", "Terminal Live"),
		"the manager must hold a meta entry for a live terminal")

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
		TerminalId: "term-1",
		Title:      emptyingTitle,
	}, w)

	require.Empty(t, w.errors, "an emptied title is a no-op, not a failure")
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.RenameTerminalResponse
	lastResponse(t, w, &resp)
	assert.Equal(t, "Terminal Live", resp.GetTitle(),
		"the manager wins while the terminal is live")

	// Neither side moved: the handler stored nothing.
	row, err := svc.Queries.GetTerminal(ctx, "term-1")
	require.NoError(t, err)
	assert.Equal(t, "Terminal Stored", row.Title, "the row must survive an emptied rename")
	meta, ok := svc.Terminals.GetMeta("term-1")
	require.True(t, ok)
	assert.Equal(t, "Terminal Live", meta.Title, "the manager must survive an emptied rename")
}

// seedTerminalWithTitle creates a terminal row that already holds a title, so
// a test can tell "kept the current title" from "wrote an empty one".
func seedTerminalWithTitle(t *testing.T, svc *Service, terminalID, title string) {
	t.Helper()
	require.NoError(t, svc.Queries.UpsertTerminal(context.Background(), db.UpsertTerminalParams{
		ID:         terminalID,
		WorkingDir: t.TempDir(),
		Title:      title,
		Screen:     []byte{},
	}))
}

func TestRenameTerminal_CleansTitleInsteadOfRefusingIt(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc, d, w := setupTestService(t)
			seedTerminalWithTitle(t, svc, "term-1", "Terminal Liam")
			renames := subscribeTabRenames(t, svc)

			dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
				TerminalId: "term-1",
				Title:      tc.title,
			}, w)

			require.Empty(t, w.errors, "a title must never fail the RPC")
			require.Len(t, w.responses, 1)

			row, err := svc.Queries.GetTerminal(context.Background(), "term-1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, row.Title, "the column holds the cleaned title")

			var resp leapmuxv1.RenameTerminalResponse
			lastResponse(t, w, &resp)
			assert.Equal(t, tc.want, resp.GetTitle(), "the reply reports the cleaned title")

			renamed := nextRename(t, renames)
			assert.Equal(t, tc.want, renamed.GetTitle(), "the broadcast carries the cleaned title")
			assert.Equal(t, "term-1", renamed.GetTabId())
			assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, renamed.GetTabType())
		})
	}
}

// The terminal mirror of the agent case: an emptied title leaves the row (and
// the in-memory manager) holding the title they already have.
func TestRenameTerminal_KeepsTheCurrentTitleWhenCleaningEmptiesIt(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	seedTerminalWithTitle(t, svc, "term-1", "Terminal Liam")
	renames := subscribeTabRenames(t, svc)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
		TerminalId: "term-1",
		Title:      emptyingTitle,
	}, w)

	require.Empty(t, w.errors, "an emptied title is a no-op, not a failure")
	require.Len(t, w.responses, 1)

	row, err := svc.Queries.GetTerminal(context.Background(), "term-1")
	require.NoError(t, err)
	assert.Equal(t, "Terminal Liam", row.Title, "the stored title must survive an emptied rename")

	var resp leapmuxv1.RenameTerminalResponse
	lastResponse(t, w, &resp)
	assert.Equal(t, "Terminal Liam", resp.GetTitle(),
		"the reply reports the title still in force, not the empty string it refused")

	// Same ordering proof as the agent case: the second update's broadcast
	// arriving first shows the emptied one published nothing.
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
		TerminalId: "term-1",
		Title:      "Terminal Second",
	}, w)
	require.Empty(t, w.errors)
	assert.Equal(t, "Terminal Second", nextRename(t, renames).GetTitle(),
		"the first event on the bus must be the SECOND update's")
}

// --- the registry: the model-supplied title ---

// newRegistryRoot provisions a service holding one root agent, which owns the
// background-task registry every test below writes to. It returns the writer
// bound to that service's channel; a caller that asserts on a broadcast
// registers a watch on it FIRST (see spawnChildWithTitle).
func newRegistryRoot(t *testing.T) (*Service, *testResponseWriter) {
	t.Helper()

	svc, _, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	return svc, w
}

// registryRootSink returns a root sink for the agent newRegistryRoot created.
func registryRootSink(t testing.TB, svc *Service) agent.ProviderServices {
	return newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
}

// spawnChildWithTitle drives EnsureChildAgent the way every provider does and
// returns the service, the writer that captured the registry broadcast, and the
// new child agent id.
//
// The watch registers BEFORE the spawn, because EnsureChildAgent publishes the
// registry snapshot inside the call: a watch that registers afterwards sees
// nothing, and the broadcast assertion would pass vacuously.
func spawnChildWithTitle(t *testing.T, title string) (*Service, *testResponseWriter, string) {
	t.Helper()

	svc, w := newRegistryRoot(t)
	registerAgentWatch(svc, w.channelID, "root-1", w)

	childID, err := registryRootSink(t, svc).EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: title})
	require.NoError(t, err)
	require.NotEmpty(t, childID)
	return svc, w, childID
}

// upsertTaskWithTitle drives UpsertBackgroundTask the way every provider does
// and returns the service plus the writer that captured the registry
// broadcast. Same watch-before-write ordering as spawnChildWithTitle.
func upsertTaskWithTitle(t *testing.T, task bgtask.Upsert) (*Service, *testResponseWriter) {
	t.Helper()

	svc, w := newRegistryRoot(t)
	registerAgentWatch(svc, w.channelID, "root-1", w)

	require.NoError(t, registryRootSink(t, svc).UpsertBackgroundTask(task))
	return svc, w
}

// registryRow reads the one registry row the spawn created under root-1.
func registryRow(t *testing.T, svc *Service) db.AgentBackgroundTask {
	t.Helper()

	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(context.Background(),
		db.ListAgentBackgroundTasksNewestFirstParams{OwnerAgentID: "root-1", Limit: 100})
	require.NoError(t, err)
	require.Len(t, rows, 1, "the spawn must create exactly one registry row")
	return rows[0]
}

// broadcastTask returns the row the newest background_tasks_changed event
// carries for rowKey. The whole item, not only its title: the title rule also
// decides title_is_command, and the broadcast is what every watching client
// renders from.
func broadcastTask(t *testing.T, w *testResponseWriter, rowKey string) *leapmuxv1.BackgroundTaskItem {
	t.Helper()

	var found *leapmuxv1.BackgroundTaskItem
	for _, e := range decodeAgentEvents(w) {
		changed := e.GetBackgroundTasksChanged()
		if changed == nil {
			continue
		}
		for _, task := range changed.GetTasks() {
			if task.GetId() == rowKey {
				found = task
			}
		}
	}
	require.NotNil(t, found, "no background-task broadcast carried row %q", rowKey)
	return found
}

// A subagent title comes from the MODEL, so nothing upstream limits its length
// or its characters. EnsureChildAgent cleans it once, and that one call has to
// cover all three places the title lands: the child's `agents` row, the
// registry row, and the broadcast that tells every watching client.
//
// Before the fix each of the three held the model's raw string.
func TestEnsureChildAgent_CleansTheModelSuppliedTitle(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc, w, childID := spawnChildWithTitle(t, tc.title)

			child, err := svc.Queries.GetAgentByID(context.Background(), childID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, child.Title, "the child agent row holds the cleaned title")
			assert.Equal(t, tc.want, registryRow(t, svc).Title, "the registry row holds the cleaned title")
			assert.Equal(t, tc.want, broadcastTask(t, w, "task-1").GetTitle(), "the broadcast carries the cleaned title")
		})
	}
}

// A model title that cleaning empties leaves the child's `agents` row with no
// title at all, and that row IS the tab label once the user opens the subagent
// transcript. The row takes the same pooled "Agent <Name>" OpenAgent takes
// when its own title empties (and stays auto-generated so a later non-empty
// EnsureChildAgent title can replace it unless the user renames the tab).
//
// The REGISTRY row is deliberately left blank instead. A blank title in a
// bgtask.Upsert means "keep the title this row already holds"
// (bgtask.Item.PreservingBlanksFrom), which is how a provider refreshes a row's
// status without restating its title. Writing the pooled name there would
// overwrite a real subagent title with a placeholder.
func TestEnsureChildAgent_AssignsTheTitleWhenCleaningEmptiesTheTitle(t *testing.T) {
	t.Parallel()

	svc, _, childID := spawnChildWithTitle(t, emptyingTitle)

	child, err := svc.Queries.GetAgentByID(context.Background(), childID)
	require.NoError(t, err)
	assert.NotEmpty(t, child.Title, "a blank title must never reach the child agent row")
	assert.True(t, strings.HasPrefix(child.Title, "Agent "),
		"the fallback is pickAgentTitle(), which prefixes the pooled name with %q, got %q", "Agent ", child.Title)

	assert.Empty(t, registryRow(t, svc).Title,
		"the registry row keeps the blank, because blank means 'keep the current title' there")
}

// The blank-means-keep contract, proved on the exact sequence Claude runs: a
// task_started upserts the registry row with the model's title, and the spawn
// that follows links a child transcript to it. The link upsert reaches
// linkRegistryRow because the row exists with no child id yet, so its title
// DOES reach the column.
//
// When that second title cleans to empty, the row must keep the title the
// upsert gave it. Before the fix EnsureChildAgent passed the raw emptyingTitle
// through and overwrote "Ship the parser" with it. Substituting the agent
// row's pooled fallback on the registry path would overwrite it just as badly,
// with "Agent <Name>".
func TestEnsureChildAgent_AnEmptiedTitleKeepsTheRegistryRowTitle(t *testing.T) {
	t.Parallel()

	svc, _ := newRegistryRoot(t)
	sink := registryRootSink(t, svc)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent,
		Title: "Ship the parser", Status: bgtask.StatusRunning,
	}))
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: emptyingTitle})
	require.NoError(t, err)

	row := registryRow(t, svc)
	assert.Equal(t, childID, row.ChildAgentID, "the link upsert must have run, or the assertion below is vacuous")
	assert.Equal(t, "Ship the parser", row.Title,
		"an emptied title must not overwrite a registry row that already has one")

	// The agent row has no earlier title to keep, so it takes the fallback.
	child, err := svc.Queries.GetAgentByID(context.Background(), childID)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(child.Title, "Agent "),
		"the agent row takes the pooled fallback, got %q", child.Title)
}

func TestEnsureChildAgent_AutoTitleUpdatesHonorTitleAutoGenerated(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	seedAgent(t, svc, "root-1")
	sink, err := svc.Output.NewRootSink("root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, err)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	// 1. Initial spawn with empty title gets pooled fallback with title_auto_generated = 1.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-auto-1", ProviderChildKey: "task-auto-1", Title: "",
	})
	require.NoError(t, err)
	child, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(child.Title, "Agent "))
	assert.Equal(t, int64(1), child.TitleAutoGenerated)

	// 2. Later EnsureChildAgent with a provider title updates agents.title and publishes AgentStateLevel.
	before := len(rec.snapshot())
	gotID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-auto-1", ProviderChildKey: "task-auto-1", Title: "  Analyze\nauth\tflow  ",
	})
	require.NoError(t, err)
	assert.Equal(t, childID, gotID)

	child, err = svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.Equal(t, "Analyze auth flow", child.Title)
	assert.Equal(t, int64(1), child.TitleAutoGenerated)

	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot()[before:] {
			if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == childID && st.GetTitle() == "Analyze auth flow" {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "subagent auto-title update must publish AgentStateLevel")

	// 3. Subsequent EnsureChildAgent with blank or emptied title keeps the stored title.
	for _, blank := range []string{"", emptyingTitle} {
		_, err = sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  "span-auto-1", ProviderChildKey: "task-auto-1", Title: blank,
		})
		require.NoError(t, err)
		child, err = svc.Queries.GetAgentByID(ctx, childID)
		require.NoError(t, err)
		assert.Equal(t, "Analyze auth flow", child.Title)
	}

	// 4. Manual RenameAgent clears title_auto_generated = 0; later provider titles never overwrite it.
	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
		AgentId: childID,
		Title:   "My custom subagent",
	}, w)
	require.Empty(t, w.errors)

	_, err = sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-auto-1", ProviderChildKey: "task-auto-1", Title: "Provider overwrite attempt",
	})
	require.NoError(t, err)

	child, err = svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.Equal(t, "My custom subagent", child.Title, "manual user rename must never be overwritten by later subagent auto-titles")
	assert.Equal(t, int64(0), child.TitleAutoGenerated)
}

// --- UpsertBackgroundTask: the registry's own title write ---

// Every provider writes a registry title through UpsertBackgroundTask, and the
// title comes from the MODEL, so nothing upstream limits its length or its
// characters. The one clean at applyBackgroundTaskUpsertLocked has to cover
// both places the title lands: the registry row and the broadcast that tells
// every watching client.
//
// Before the fix each of the two held the model's raw string, and only a row
// that later spawned a child transcript was ever corrected -- by
// EnsureChildAgent's link upsert, one frame late. A shell row and a workflow
// row never spawn a child, so nothing corrected them at all.
func TestUpsertBackgroundTask_CleansTheModelSuppliedTitle(t *testing.T) {
	t.Parallel()

	for _, tc := range titleCleaningCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc, w := upsertTaskWithTitle(t, bgtask.Upsert{
				RowKey: "task-1", Kind: bgtask.KindSubagent,
				Title: tc.title, Status: bgtask.StatusRunning,
			})

			assert.Equal(t, tc.want, registryRow(t, svc).Title, "the registry row holds the cleaned title")
			assert.Equal(t, tc.want, broadcastTask(t, w, "task-1").GetTitle(), "the broadcast carries the cleaned title")
		})
	}
}

// A shell row whose title IS the command keeps every character of it. The row
// reports title_is_command, so the client sets it in the monospace face, and
// what it shows is what ran.
//
// This case is why the rule relaxed. One rule for every title column used to
// mean that a command lost its quoting: `npm test --grep "$FOO"` reached the
// registry as `npm test --grep FOO`, and the label identified a command that
// nobody ran. The rule still holds for every title column -- it just no longer strips
// a character that no sink reads as syntax.
func TestUpsertBackgroundTask_KeepsAShellCommandTitleWhole(t *testing.T) {
	t.Parallel()

	const command = `npm test --grep "$FOO" 100% c:\tmp`
	svc, w := upsertTaskWithTitle(t, bgtask.Upsert{
		RowKey: "term-1", Kind: bgtask.KindShell,
		Title:          command,
		TitleIsCommand: true,
		Status:         bgtask.StatusRunning,
	})

	row := registryRow(t, svc)
	assert.Equal(t, command, row.Title, "the command reaches the row unchanged")
	assert.EqualValues(t, 1, row.TitleIsCommand, "the flag survives")

	broadcast := broadcastTask(t, w, "term-1")
	assert.Equal(t, command, broadcast.GetTitle(), "the broadcast carries the same command")
	assert.True(t, broadcast.GetTitleIsCommand(), "the broadcast keeps the flag")
}

// A supplied title that cleaning empties says the same thing a blank one says:
// this call carries no usable title. So it takes the same answer -- the row
// keeps the title it already holds. Writing "" instead would blank a real
// title, and writing a placeholder would replace it with a name the model
// never wrote.
func TestUpsertBackgroundTask_AnEmptiedTitleKeepsTheStoredTitle(t *testing.T) {
	t.Parallel()

	svc, _ := newRegistryRoot(t)
	sink := registryRootSink(t, svc)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent,
		Title: "Ship the parser", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent,
		Title: emptyingTitle, Status: bgtask.StatusRunning,
	}))

	assert.Equal(t, "Ship the parser", registryRow(t, svc).Title,
		"an emptied title must not overwrite a registry row that already has one")
}

// The other half of the emptied-title rule: a row that does not exist yet has
// no title to keep, so it is born untitled. The client falls back to the
// description and then to the row key, which is what it already does for a
// provider that had no title to give.
//
// title_is_command goes with it. The flag describes the title, so a row with no
// title must not claim its blank is a command -- that renders an empty
// monospace line.
func TestUpsertBackgroundTask_AnEmptiedTitleLeavesANewRowUntitled(t *testing.T) {
	t.Parallel()

	svc, w := upsertTaskWithTitle(t, bgtask.Upsert{
		RowKey: "term-1", Kind: bgtask.KindShell,
		Title: emptyingTitle, TitleIsCommand: true, Status: bgtask.StatusRunning,
	})

	row := registryRow(t, svc)
	assert.Empty(t, row.Title, "a new row has no title to keep, so the emptied one leaves it blank")
	assert.EqualValues(t, 0, row.TitleIsCommand, "the command flag cannot outlive the title it describes")

	broadcast := broadcastTask(t, w, "term-1")
	assert.Empty(t, broadcast.GetTitle(), "the broadcast carries the blank the row holds")
	assert.False(t, broadcast.GetTitleIsCommand(), "the broadcast drops the flag with the title")
}

// The preserve-blanks contract, unchanged by the cleaning: a provider that
// refreshes a row's status without restating its title sends Title "" and the
// row keeps the one it holds. Claude's task_notification is exactly this call,
// and Codex's collabChildTitle answers "" for a thread it has not titled yet.
func TestUpsertBackgroundTask_ABlankTitleKeepsTheStoredTitle(t *testing.T) {
	t.Parallel()

	svc, _ := newRegistryRoot(t)
	sink := registryRootSink(t, svc)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent,
		Title: "Ship the parser", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent,
		Description: "/tmp/out.txt", Status: bgtask.StatusSucceeded,
	}))

	row := registryRow(t, svc)
	assert.Equal(t, "Ship the parser", row.Title, "a blank title still means 'keep the stored one'")
	assert.Equal(t, "/tmp/out.txt", row.Description, "the rest of the partial upsert still lands")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), row.Status)
}

// Claude's real sequence for a Task spawn: task_started upserts the registry
// row with the model's raw title, then the spawn links a child transcript to
// it. Both writes now apply the same rule, so the boundary the link upsert used
// to hold is gone -- the FIRST write already stores the cleaned title, and the
// link upsert passes an already-cleaned title through byte-identical.
//
// The replay at the end pins the cleaning to the correct side of the no-op
// guard. The guard compares the merged candidate against the stored row, so
// cleaning has to run BEFORE it. Cleaning after it would make the raw title
// differ from the stored clean one on every replay, and each replay would
// rewrite the row and broadcast again for the life of the agent.
func TestUpsertBackgroundTask_PassesAnAlreadyCleanedTitleThrough(t *testing.T) {
	t.Parallel()

	svc, _ := newRegistryRoot(t)
	sink := registryRootSink(t, svc)

	raw := strings.Repeat("一", 50)
	cleaned := strings.Repeat("一", 42)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: raw, Status: bgtask.StatusRunning,
	}))
	require.Equal(t, cleaned, registryRow(t, svc).Title, "the bare upsert stores the cleaned title")

	// EnsureChildAgent cleans before it reaches the same path, so the link
	// upsert hands over `cleaned` and must not change the row's title.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: raw})
	require.NoError(t, err)

	row := registryRow(t, svc)
	assert.Equal(t, childID, row.ChildAgentID, "the link upsert must have run, or the assertion below is vacuous")
	assert.Equal(t, cleaned, row.Title, "an already-cleaned title passes through byte-identical")
	writtenAt := row.UpdatedAt

	// A replayed RAW title is a no-op against the stored cleaned one. The
	// replay carries what Claude's task_started carries -- no child id, which
	// the blank-means-keep rule fills from the stored row.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: raw, Status: bgtask.StatusRunning,
	}))
	replayed := registryRow(t, svc)
	assert.Equal(t, cleaned, replayed.Title)
	assert.Equal(t, writtenAt, replayed.UpdatedAt,
		"a replayed raw title cleans to the stored one, so the no-op guard must skip the rewrite")
}
