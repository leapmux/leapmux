package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const (
	// Each text has one of these when it says what the shared memory is, or that it is off.
	saysHowToSave = "# How to save a fact"
	saysOff       = "The shared memory is off now."
	saysGone      = "No longer holds:"
)

// deliveryFixture is a memoryFixture whose "agent-1" has a program that records what it gets.
type deliveryFixture struct {
	*memoryFixture
	programs *memoryPrograms
	// native: the program has a place for the start text in its system prompt.
	native bool
}

// memoryPrograms starts the programs of a deliveryFixture and records what LeapMux gives them.
type memoryPrograms struct {
	mu       sync.Mutex
	starts   []agent.Options
	inputs   []agent.Input
	steers   []agent.SteerRequest
	clears   []string
	sessions int
	sinks    map[string]agent.ProviderServices
	// startErr, sendErr, and clearErr fail the next call.
	startErr, sendErr, clearErr error
	// dropDuringSteer hands a steer back before SteerInput returns.
	dropDuringSteer bool
	// atEcho: the transcript row of a steer comes with the echo of the program.
	atEcho bool
	// receipt is the answer to each input.
	receipt agent.NativeInputReceipt
}

func (p *memoryPrograms) start(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	p.mu.Lock()
	p.starts = append(p.starts, opts)
	err := p.startErr
	p.startErr = nil
	sessionID := opts.Session.ResumeID()
	if sessionID == "" {
		sessionID = p.newSessionLocked()
	}
	p.sinks[opts.AgentID] = sink
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sink.UpdateSessionID(sessionID)
	return &memoryProgram{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), programs: p, sink: sink}, nil
}

func (p *memoryPrograms) newSessionLocked() string {
	p.sessions++
	return fmt.Sprintf("session-%d", p.sessions)
}

func (p *memoryPrograms) lastStart(t *testing.T) agent.Options {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NotEmpty(t, p.starts)
	return p.starts[len(p.starts)-1]
}

func (p *memoryPrograms) sentInputs() []agent.Input {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.inputs)
}

func (p *memoryPrograms) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

func (p *memoryPrograms) sink(agentID string) agent.ProviderServices {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sinks[agentID]
}

type memoryProgram struct {
	*agenttest.RunningAgent
	programs *memoryPrograms
	sink     agent.ProviderServices
}

var _ agent.SessionInputSteerer = (*memoryProgram)(nil)

func (a *memoryProgram) SendInput(input agent.Input) (agent.NativeInputReceipt, error) {
	a.programs.mu.Lock()
	defer a.programs.mu.Unlock()
	if err := a.programs.sendErr; err != nil {
		a.programs.sendErr = nil
		return agent.NativeInputReceipt{}, err
	}
	a.programs.inputs = append(a.programs.inputs, input)
	return a.programs.receipt, nil
}

func (a *memoryProgram) SendInputForSession(_ string, input agent.Input) (agent.NativeInputReceipt, error) {
	return a.SendInput(input)
}

func (a *memoryProgram) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	a.programs.mu.Lock()
	a.programs.steers = append(a.programs.steers, request)
	drop := a.programs.dropDuringSteer
	a.programs.mu.Unlock()
	if drop {
		return agent.NativeInputReceipt{}, a.sink.RequeueDroppedInput(request)
	}
	return agent.NativeInputReceipt{}, nil
}

func (a *memoryProgram) SteerInputForSession(_ string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return a.SteerInput(request)
}

func (*memoryProgram) SupportsSteering() bool     { return true }
func (*memoryProgram) SteerSurvivesTurnEnd() bool { return true }

func (a *memoryProgram) SteerRowAtEcho() bool {
	a.programs.mu.Lock()
	defer a.programs.mu.Unlock()
	return a.programs.atEcho
}

func (a *memoryProgram) ClearContext(startText string) (string, error) {
	a.programs.mu.Lock()
	a.programs.clears = append(a.programs.clears, startText)
	err := a.programs.clearErr
	a.programs.clearErr = nil
	if err != nil {
		a.programs.mu.Unlock()
		return "", err
	}
	sessionID := a.programs.newSessionLocked()
	a.programs.mu.Unlock()
	a.sink.UpdateSessionID(sessionID)
	return sessionID, nil
}

func newDeliveryFixture(t *testing.T, support agent.MemorySupport) *deliveryFixture {
	t.Helper()
	regs := providers.Registrations()
	for i := range regs {
		if regs[i].Provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
			regs[i].Memory = support
			regs[i].Fork.ActiveSource, regs[i].Fork.StoredSource = true, true
		}
	}
	registry, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	f := &deliveryFixture{
		memoryFixture: newMemoryFixture(t, withRegistry(registry)),
		programs:      &memoryPrograms{sinks: map[string]agent.ProviderServices{}},
		native:        support.StartText == agent.MemoryStartNative,
	}
	f.svc.startAgentFn = startWith(f.svc.Agents, f.programs.start)
	t.Cleanup(func() { drainAllInFlight(f.svc) })
	return f
}

// forEachProgram runs a test for a program with a place for the start text, and for one without.
func forEachProgram(t *testing.T, test func(*testing.T, *deliveryFixture)) {
	t.Parallel()
	for name, start := range map[string]agent.MemoryStart{"with a place of its own": agent.MemoryStartNative, "with the first input": agent.MemoryStartWithInput} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, newDeliveryFixture(t, agent.MemorySupport{StartText: start}))
		})
	}
}

// sendTo sends an input, waits until the program has it, and ends its turn.
func (f *deliveryFixture) sendTo(agentID, text string) agent.Input {
	f.t.Helper()
	before := len(f.programs.sentInputs())
	require.Empty(f.t, enqueueAndSettle(f.t, f.svc, agentID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, text))
	inputs := f.programs.sentInputs()
	require.Len(f.t, inputs, before+1)
	_, err := f.svc.InputQueue.TurnEnded(f.t.Context(), agentID)
	require.NoError(f.t, err)
	input := inputs[before]
	require.Equal(f.t, text, input.Text, "the text of the user stays as it is")
	return input
}

func (f *deliveryFixture) send(text string) agent.Input {
	f.t.Helper()
	return f.sendTo("agent-1", text)
}

// sendFirst sends the first input of a session, and returns the start text wherever the program gets
// it. The other place must stay empty.
func (f *deliveryFixture) sendFirst(text string) string {
	f.t.Helper()
	input := f.send(text)
	return f.startTextOf(f.programs.lastStart(f.t).MemoryStartText, input)
}

func (f *deliveryFixture) startTextOf(native string, first agent.Input) string {
	f.t.Helper()
	if f.native {
		assert.Empty(f.t, first.Memory, "the system prompt has the text, so no block repeats it")
		return native
	}
	assert.Empty(f.t, native, "the program has no place for the text")
	return first.Memory
}

func (f *deliveryFixture) stopProcess() {
	f.t.Helper()
	f.svc.Agents.StopAndWaitAgent("agent-1")
}

func (f *deliveryFixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.svc.DB.ExecContext(f.t.Context(), query, args...)
	require.NoError(f.t, err)
}

func (f *deliveryFixture) add(id, text string) {
	f.t.Helper()
	require.Equal(f.t, memorySaved, f.apply(direct(), addEntry(id, onUser(), text))[0].GetOutcome())
}

func (f *deliveryFixture) replaceText(id, text string) {
	f.t.Helper()
	f.apply(direct(), setText(id, f.get(id).GetChangeId(), text))
}

func (f *deliveryFixture) setEnabled(enabled bool) {
	f.t.Helper()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(enabled), ChangeId: f.nextChange()}, &leapmuxv1.SetMemorySettingsResponse{})
}

func (f *deliveryFixture) saveRole(id, name, instructions string) {
	f.t.Helper()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
		&leapmuxv1.SaveMemoryRoleRequest{RoleId: id, Role: &leapmuxv1.MemoryRole{Name: name, Instructions: instructions}, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{})
}

func (f *deliveryFixture) setRole(id string) {
	f.t.Helper()
	f.exec("UPDATE agents SET role_id = ? WHERE id = 'agent-1'", id)
}

// clearInProcess lets an approved plan clear the context of the running process, and returns the
// first input of the new session.
func (f *deliveryFixture) clearInProcess() agent.Input {
	f.t.Helper()
	before := len(f.programs.sentInputs())
	require.Empty(f.t, f.executePlan())
	inputs := f.programs.sentInputs()
	require.Len(f.t, inputs, before+1)
	_, err := f.svc.InputQueue.TurnEnded(f.t.Context(), "agent-1")
	require.NoError(f.t, err)
	return inputs[before]
}

// executePlan returns the error of the input, or an empty text.
func (f *deliveryFixture) executePlan() string {
	f.t.Helper()
	row := requireAgentRow(f.t, f.svc, "agent-1")
	id := newTestAgentInputID()
	require.NoError(f.t, dbtest.StoreControlResponse(f.t.Context(), f.svc.DB, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "request-" + id, ClaimToken: "claim-" + id, State: storedStateCompleted, AgentSessionID: row.AgentSessionID, InputID: id,
	}))
	_, err := f.svc.InputQueue.Enqueue(f.t.Context(), inputqueue.NewItem{
		ID: id, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION, Text: "Execute the approved plan.", PrepareContext: true,
	})
	require.NoError(f.t, err)
	var failure string
	require.Eventually(f.t, func() bool {
		snapshot, err := f.svc.InputQueue.Snapshot(f.t.Context(), "agent-1")
		if err != nil || len(snapshot.Items) == 0 {
			return err == nil
		}
		failure = snapshot.Items[0].Error
		return snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED ||
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
	}, inputQueueWait, time.Millisecond)
	if failure != "" {
		_, err = f.svc.InputQueue.Delete(f.t.Context(), "agent-1", id)
		require.NoError(f.t, err)
		_, err = f.svc.InputQueue.SetPaused(f.t.Context(), "agent-1", false)
		require.NoError(f.t, err)
	}
	return failure
}

// compact lets the program report the end of a compaction.
func (f *deliveryFixture) compact() {
	f.t.Helper()
	_, err := f.programs.sink("agent-1").PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(codexCompaction)})
	require.NoError(f.t, err)
}

const codexCompaction = `{"method":"item/completed","params":{"item":{"type":"contextCompaction","id":"compact-1"}}}`

// ---------------------------------------------------------------------------
// What a session knows
// ---------------------------------------------------------------------------

func TestMemoryDelivery_TheGeneralPartComesOnce(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		assert.Contains(t, f.sendFirst("one"), saysHowToSave, "also an empty memory says how to save a fact")
		assert.Empty(t, f.send("two").Memory)
		f.enable(memoryBypass)
		assert.Empty(t, f.send("three").Memory, "the mode changes nothing for an agent")

		f.add("e1", "The port is 4327.")
		assert.Contains(t, f.send("four").Memory, "The port is 4327.")
		assert.Empty(t, f.send("five").Memory)
	})
}

func TestMemoryDelivery_ARoleWhileTheMemoryIsOff(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.saveRole("oncall", "On call", "Watch the alarms.")
		f.setRole("oncall")
		first := f.sendFirst("one")
		assert.Contains(t, first, "Watch the alarms.")
		assert.NotContains(t, first, saysHowToSave)
		assert.Empty(t, f.send("two").Memory)

		f.enable(memorySmart)
		whole := f.send("three").Memory
		assert.Contains(t, whole, saysHowToSave, "the session never read what the shared memory is")
		assert.Contains(t, whole, "Watch the alarms.")
		assert.Empty(t, f.send("four").Memory)
	})
}

func TestMemoryDelivery_NoMemoryAndNoRole(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		assert.Empty(t, f.sendFirst("one"))
		f.add("e1", "The port is 4327.")
		assert.Empty(t, f.send("two").Memory, "the memory is off")
	})
}

func TestMemoryDelivery_AWorkerThatWaitsForItsFirstCopy(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.waitForCopy()
		assert.Empty(t, f.sendFirst("one"))
		f.calls.TamperSync = nil
		f.svc.AccountStore.Refresh(t.Context())
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		whole := f.send("two").Memory
		assert.Contains(t, whole, saysHowToSave)
		assert.Contains(t, whole, "The port is 4327.")
	})
}

func TestMemoryDelivery_WhatWaitsForTheHubStaysOut(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.offline.Store(true)
		require.True(t, f.apply(direct(), addEntry("e1", onUser(), "The port is 4327."))[0].GetEntry().GetWaiting())
		assert.NotContains(t, f.sendFirst("one"), "4327")
		assert.Empty(t, f.send("two").Memory)
		f.offline.Store(false)
		f.svc.AccountStore.Refresh(t.Context())
		assert.Contains(t, f.send("three").Memory, "4327")
	})
}

// Two machines can make two versions with one revision, so the block compares the change IDs.
func TestMemoryDelivery_AnotherChangeWithTheSameRevision(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		f.exec("UPDATE agent_memory_objects SET start_change_id = iif(start_change_id IS NULL, NULL, 'other'), block_change_id = iif(block_change_id IS NULL, NULL, 'other') WHERE object_id = 'memory/e1'")
		assert.Contains(t, f.send("two").Memory, "4327")
	})
}

// The passage of an entry in AGENTS.md belongs only to the user, so no agent reads the same text again.
func TestMemoryDelivery_AReportedPassage(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.apply(direct(), addEntry("e1", onRepository(testRepositoryKey), testEntry))
		assert.Contains(t, f.sendFirst("one"), testEntry)
		f.apply(direct(), &leapmuxv1.MemoryEntryChange{EntryId: "e1", Change: &leapmuxv1.MemoryEntryChange_SetPassage{SetPassage: &leapmuxv1.MemoryPassageReport{
			Passage: &leapmuxv1.MemoryFilePassage{RepositoryKey: testRepositoryKey, Path: "AGENTS.md", Passage: testPassage, Branch: "docs"},
		}}})
		assert.Empty(t, f.send("two").Memory)
		listed := f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "agent-1"}).GetEntries()
		require.Len(t, listed, 1)
		assert.Equal(t, listed[0].GetChangeId(), listed[0].GetHeldChangeId(), "the agent has the present text")
		f.apply(direct(), appendText("e1", "Run them twice."))
		assert.Contains(t, f.send("three").Memory, "Run them twice.")
		assert.Empty(t, f.send("four").Memory)
	})
}

// ask lets agent-1 suggest an entry that every agent would read, and returns the question.
func (f *deliveryFixture) ask(id string) string {
	f.t.Helper()
	result := f.apply(agentTabCaller("agent-1"), addEntry(id, onUser(), "Use tabs."))[0]
	require.NotEmpty(f.t, result.GetRequestId())
	return result.GetRequestId()
}

// deny answers a question with the note "Spaces, please.".
func (f *deliveryFixture) deny(requestID string) {
	f.t.Helper()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, &leapmuxv1.DecideMemoryRequestRequest{RequestId: requestID, Note: "Spaces, please.", ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
}

func TestMemoryDelivery_ADecidedQuestion(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1"})
		f.enable(memorySmart)
		f.sendFirst("one")
		f.sendTo("agent-2", "one")

		first := f.ask("q1")
		assert.Empty(t, f.send("two").Memory, "the question waits")
		f.deny(first)
		assert.NotContains(t, f.sendTo("agent-2", "two").Memory, "Spaces, please.", "another session did not ask")
		assert.Contains(t, f.send("three").Memory, "Spaces, please.")
		assert.Empty(t, f.send("four").Memory)
		f.compact()
		assert.NotContains(t, f.send("five").Memory, "Spaces, please.", "the session acted on the decision before the compaction")

		// The compaction does not forget a question that waits.
		second := f.ask("q2")
		f.compact()
		f.send("six")
		f.deny(second)
		assert.Contains(t, f.send("seven").Memory, "Spaces, please.")

		// The answer comes with the text that the compaction removed.
		between := f.ask("q4")
		f.compact()
		f.deny(between)
		both := f.send("after both").Memory
		assert.Contains(t, both, "Spaces, please.")
		assert.Equal(t, !f.native, strings.Contains(both, saysHowToSave))
		assert.Empty(t, f.send("after the answer").Memory)

		// A new session did not ask.
		third := f.ask("q3")
		require.Empty(t, enqueueAndSettle(t, f.svc, "agent-1", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear"))
		f.deny(third)
		assert.NotContains(t, f.send("eight").Memory, "Spaces, please.")
	})
}

// The Hub gives no answer while the agent asks. The question goes out again by itself, so the agent also
// reads the decision, as its error text says.
func TestMemoryDelivery_ADecidedQuestionAfterALostAnswer(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		// Only the goroutine of the store uses lost.
		lost := false
		f.calls.Before = func(name string, _ proto.Message) error {
			if name == accountstoretest.Commit && !lost {
				lost = true
				return errors.New("the connection is gone")
			}
			return nil
		}
		failed := f.callAs(t, agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
			&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: []*leapmuxv1.MemoryEntryChange{addEntry("q1", onUser(), "Use tabs.")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
		require.Equal(t, testError{code: int32(codes.Unavailable), message: "LeapMux does not know yet whether this is saved. It tries again by itself."}, failed)

		f.svc.AccountStore.Refresh(t.Context())
		waiting := f.requests(false)
		require.Len(t, waiting, 1)
		assert.Empty(t, f.send("two").Memory, "the question waits")
		f.deny(waiting[0].GetRequestId())
		assert.Contains(t, f.send("three").Memory, "Spaces, please.")
		assert.Empty(t, f.send("four").Memory, "the decision comes once")
	})
}

// The user allows a change only for the workspace of the agent. This agent learns where its change
// holds, another agent of the workspace gets both entries with the rule, and the other workspace
// reads nothing new.
func TestMemoryDelivery_AChangeOnlyForThisWorkspace(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1"})
		f.agent("agent-3", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws2"})
		f.enable(memorySmart)
		f.apply(direct(), addEntry("tabs", onUser(), "Use tabs."))
		f.sendFirst("one")
		f.sendTo("agent-2", "one")
		f.sendTo("agent-3", "one")
		result := f.apply(agentTabCaller("agent-1"), appendText("tabs", "Except in YAML."))[0]
		require.NotEmpty(t, result.GetRequestId())
		decided := &leapmuxv1.DecideMemoryRequestResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
			&leapmuxv1.DecideMemoryRequestRequest{RequestId: result.GetRequestId(), Allow: true, Level: onWorkspace("ws1"), ChangeId: f.nextChange()}, decided)
		short := decided.GetSavedEntry().GetEntryId()[:8]

		const rule = "the more specific one counts: first the workspace"
		asker := f.send("two").Memory
		assert.Contains(t, asker, "allowed only for this workspace. The new entry ["+short+"] holds your change.")
		assert.Contains(t, asker, "The entry [tabs] stays as it was, and it still holds elsewhere.")
		assert.Contains(t, asker, "- ["+short+"] workspace, confirmed: ")
		assert.Contains(t, asker, rule)
		neighbor := f.sendTo("agent-2", "two").Memory
		assert.Contains(t, neighbor, "- ["+short+"] workspace, confirmed: ")
		assert.Contains(t, neighbor, rule)
		assert.NotContains(t, neighbor, "Your question")
		assert.NotContains(t, neighbor, "No longer holds")
		assert.Empty(t, f.sendTo("agent-3", "two").Memory, "the other workspace keeps what it has")

		// The undo says exactly which entry is gone, because the other one has the same title.
		f.apply(direct(), undoEntry(decided.GetSavedEntry().GetEntryId(), decided.GetSavedEntry().GetChangeId()))
		asker = f.send("three").Memory
		assert.Contains(t, asker, "No longer holds:\n- ["+short+"] ")
		assert.NotContains(t, asker, "[tabs]")
	})
}

func TestMemoryDelivery_ASecondDeliveryHasTheNewerText(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.add("e1", "The port is 4327.")
		f.programs.set(func() { f.programs.sendErr = errors.New("the program refuses the input") })
		ctx := t.Context()
		_, err := f.svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{ID: "in", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "two"})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			snapshot, err := f.svc.InputQueue.Snapshot(ctx, "agent-1")
			return err == nil && len(snapshot.Items) == 1 && snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
		}, inputQueueWait, time.Millisecond)

		f.replaceText("e1", "The port is 9999.")
		_, err = f.svc.InputQueue.Retry(ctx, "agent-1", "in", false)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(f.programs.sentInputs()) == 2 }, inputQueueWait, time.Millisecond)
		retried := f.programs.sentInputs()[1]
		assert.Contains(t, retried.Memory, "9999")
		assert.NotContains(t, retried.Memory, "4327")
		require.Eventually(t, func() bool {
			snapshot, err := f.svc.InputQueue.Snapshot(ctx, "agent-1")
			return err == nil && len(snapshot.Items) == 0
		}, inputQueueWait, time.Millisecond)
		_, err = f.svc.InputQueue.TurnEnded(ctx, "agent-1")
		require.NoError(t, err)
		assert.Empty(t, f.send("three").Memory)
	})
}

func TestMemoryDelivery_ACommandGetsNoBlock(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.add("e1", "The port is 4327.")
		assert.Empty(t, f.send("/model opus").Memory, "a text before a command would hide it from the program")
		assert.Contains(t, f.send("/etc/hosts is wrong").Memory, "4327", "a path is no command, and the change waited for this input")
	})
}

func TestTakesMemory(t *testing.T) {
	t.Parallel()
	takes := map[leapmuxv1.AgentInputKind]bool{
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE:            true,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE:           true,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION:          true,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK:        true,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT:  true,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR: true,
	}
	for number, name := range leapmuxv1.AgentInputKind_name {
		kind := leapmuxv1.AgentInputKind(number)
		assert.Equal(t, takes[kind], takesMemory(kind, "Fix the test."), name)
		assert.False(t, takesMemory(kind, "/compact"), name)
	}
}

// ---------------------------------------------------------------------------
// The life of a session
// ---------------------------------------------------------------------------

func TestStartText_StaysEqualAfterARestart(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		before := f.programs.lastStart(t)
		f.stopProcess()
		f.restartStore(t)
		f.replaceText("e1", "The port is 9999.")

		change := f.send("two").Memory
		after := f.programs.lastStart(t)
		require.Equal(t, agent.ResumeSession(before.AgentID).Kind, after.Session.Kind)
		assert.Equal(t, before.MemoryStartText, after.MemoryStartText, "the program keeps the conversation, so its system prompt stays")
		assert.Contains(t, change, "9999")
		assert.NotContains(t, change, saysHowToSave, "the session knows the general part")
		assert.Empty(t, f.send("three").Memory)
	})
}

func TestMemoryDelivery_AFork(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		f.add("e2", "The queue is slow.")
		f.send("two")
		source := f.programs.lastStart(t)

		fork := decodeOpenAgentResponse(t, openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			WorkingDir: f.repo, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "agent-1"}},
		})).GetAgent().GetId()
		assert.Empty(t, f.sendTo(fork, "three").Memory, "the fork has the conversation of its source")
		start := f.programs.lastStart(t)
		require.Equal(t, fork, start.AgentID)
		require.Equal(t, agent.SessionInitFork, start.Session.Kind)
		assert.Equal(t, source.MemoryStartText, start.MemoryStartText)

		f.replaceText("e2", "The queue is fast.")
		assert.Contains(t, f.sendTo(fork, "four").Memory, "fast")
		assert.Contains(t, f.send("four").Memory, "fast", "each session has its own record")
		f.svc.Agents.StopAndWaitAgent(fork)
		assert.Empty(t, f.sendTo(fork, "five").Memory)
		assert.Equal(t, source.MemoryStartText, f.programs.lastStart(t).MemoryStartText)
	})
}

func TestMemoryDelivery_AClearWithANewProcess(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("old", "The port is 4327.")
		f.add("stays", "The queue is slow.")
		f.sendFirst("one")
		f.apply(direct(), deleteEntry("old"))
		f.replaceText("stays", "The queue is fast.")
		require.Empty(t, enqueueAndSettle(t, f.svc, "agent-1", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear"))

		text := f.sendFirst("two")
		assert.Contains(t, text, saysHowToSave)
		assert.Contains(t, text, "fast")
		assert.NotContains(t, text, "4327")
		assert.NotContains(t, text, saysGone, "the new session never read the deleted entry")
		assert.Empty(t, f.send("three").Memory)
	})
}

func TestMemoryDelivery_AClearInTheProcess(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("old", "The port is 4327.")
		f.add("stays", "The queue is slow.")
		f.sendFirst("one")
		f.apply(direct(), deleteEntry("old"))
		f.replaceText("stays", "The queue is fast.")

		first := f.clearInProcess()
		require.Len(t, f.programs.clears, 1)
		text := f.startTextOf(f.programs.clears[0], first)
		assert.Contains(t, text, saysHowToSave)
		assert.Contains(t, text, "fast")
		assert.NotContains(t, text, "4327")
		assert.NotContains(t, text, saysGone)
		assert.Empty(t, f.send("two").Memory)

		// The process resumes the new session with the text of this session.
		f.stopProcess()
		assert.Empty(t, f.send("three").Memory)
		assert.Equal(t, f.programs.clears[0], f.programs.lastStart(t).MemoryStartText)
	})
}

func TestMemoryDelivery_AClearThatFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err error
		// happened: the process is in the new session, and it reports the ID later.
		happened bool
		// repeats: nobody knows the session that the process is in, so everything comes again.
		repeats bool
	}{
		"the program refuses it":                        {err: agent.ErrContextClearCancelled},
		"nobody knows whether it came":                  {err: fmt.Errorf("%w: no answer", agent.ErrDeliveryUncertain), repeats: true},
		"the program fails to say its new session":      {err: errors.New("read the new session: no answer"), repeats: true},
		"the program is in a new session, and it fails": {err: errors.New("read the new session: no answer"), repeats: true, happened: true},
	} {
		t.Run(name, func(t *testing.T) {
			forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
				f.enable(memorySmart)
				f.add("e1", "The port is 4327.")
				f.sendFirst("one")
				old := f.programs.lastStart(t).MemoryStartText
				f.add("e2", "The queue is slow.")
				f.programs.set(func() { f.programs.clearErr = tc.err })
				require.NotEmpty(t, f.executePlan())

				text := f.send("two").Memory
				assert.Contains(t, text, "slow")
				if tc.repeats {
					assert.Contains(t, text, saysHowToSave)
					assert.Contains(t, text, "4327")
					f.compact()
					assert.Contains(t, f.send("after the compaction").Memory, "4327", "the compaction removed the block")
				} else {
					assert.NotContains(t, text, "4327", "the old session still knows it")
				}
				if tc.happened {
					f.programs.sink("agent-1").UpdateSessionID("the-new-session")
					assert.Empty(t, f.send("after the ID").Memory)
					return
				}
				f.stopProcess()
				f.send("three")
				assert.Equal(t, old, f.programs.lastStart(t).MemoryStartText, "the old session keeps its text")
			})
		})
	}
}

// The process stays in its session after a refusal, so the record of this session holds.
func TestClearContextWithMemory_ARefusal(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		known := func() []db.AgentMemoryObject {
			rows, err := f.svc.Queries.ListPresentMemoryObjects(t.Context(), "agent-1")
			require.NoError(t, err)
			return rows
		}
		before := known()
		require.NotEmpty(t, before)
		for _, refusal := range []error{agent.ErrContextClearUnsupported, agent.ErrContextClearCancelled, &agent.AgentBusyError{Err: agent.ErrAgentBusy}} {
			f.programs.set(func() { f.programs.clearErr = refusal })
			provider, release := f.svc.Agents.LockProvider("agent-1")
			_, err := f.svc.clearContextWithMemory(provider, "agent-1")
			release()
			require.ErrorIs(t, err, refusal)
			assert.Equal(t, before, known(), refusal)
		}
	})
}

func TestMemoryDelivery_AProgramChangesItsSessionID(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		f.add("e2", "The queue is slow.")
		f.send("two")
		before := f.programs.lastStart(t)
		f.programs.sink("agent-1").UpdateSessionID("renamed")
		// Nobody can say whether the conversation is the same. An extension of Pi can start an empty one.
		again := f.send("three").Memory
		assert.Contains(t, again, "slow")
		if f.native {
			assert.NotContains(t, again, "4327", "the process keeps its system prompt")
		} else {
			assert.Contains(t, again, saysHowToSave)
			assert.Contains(t, again, "4327")
		}
		f.stopProcess()
		assert.Empty(t, f.send("four").Memory)
		after := f.programs.lastStart(t)
		require.Equal(t, "renamed", after.Session.ResumeID())
		assert.Equal(t, before.MemoryStartText, after.MemoryStartText)
	})
}

func TestMemoryDelivery_AFailedStart(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.programs.set(func() { f.programs.startErr = errors.New("no such program") })
		require.NotEmpty(t, enqueueAndSettle(t, f.svc, "agent-1", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "one"))
		f.replaceText("e1", "The port is 9999.")
		require.Empty(t, enqueueAndSettle(t, f.svc, "agent-1", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear"))
		text := f.sendFirst("two")
		assert.Contains(t, text, "9999")
		assert.NotContains(t, text, "4327")
		assert.Empty(t, f.send("three").Memory)
	})
}

func TestMemoryDelivery_ACompaction(t *testing.T) {
	t.Parallel()
	for name, compact := range map[string]func(*deliveryFixture){
		"with a notification": (*deliveryFixture).compact,
		"after an error in the same thread": func(f *deliveryFixture) {
			f.programs.sink("agent-1").PersistLeapMuxNotification(map[string]any{"type": "agent_error", "error": "boom"})
			f.compact()
		},
		"while the agent had no process": func(f *deliveryFixture) {
			f.programs.sink("agent-1").NoteEarlierCompaction()
		},
		"with a message of the program": func(f *deliveryFixture) {
			err := f.programs.sink("agent-1").PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
				Original: []byte(`{"text":"Compacted."}`), LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION,
			}, agent.SpanInfo{})
			require.NoError(f.t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
				f.enable(memorySmart)
				f.add("start", "The port is 4327.")
				f.sendFirst("one")
				f.add("later", "The queue is slow.")
				f.send("two")
				compact(f)

				again := f.send("three").Memory
				assert.Contains(t, again, "slow", "the compaction removed the block from the conversation")
				if f.native {
					assert.NotContains(t, again, "4327", "the system prompt stays")
				} else {
					assert.Contains(t, again, saysHowToSave)
					assert.Contains(t, again, "4327")
				}
				assert.Empty(t, f.send("four").Memory)
			})
		})
	}
}

// Codex keeps the start text and the last block, also after a compaction. So each block has the
// complete difference to the start text.
func TestMemoryDelivery_AProgramThatKeepsTheLastBlock(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) *deliveryFixture {
		f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative, KeepsBlocks: true})
		f.enable(memorySmart)
		f.add("start", "The port is 4327.")
		f.add("other", "The disk is full.")
		f.sendFirst("one")
		return f
	}
	t.Run("changes", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.add("later", "The queue is slow.")
		first := f.send("two").Memory
		assert.Contains(t, first, "slow")
		f.compact()
		assert.Empty(t, f.send("three").Memory, "the program kept the block")
		f.programs.sink("agent-1").NoteMemoryBlocksLost()
		assert.Contains(t, f.send("after a loss").Memory, "slow")

		f.replaceText("start", "The port is 9999.")
		second := f.send("four").Memory
		assert.Contains(t, second, "9999")
		assert.Contains(t, second, "New:\n- [later] user, confirmed: Title of later\n  The queue is slow.")
		assert.NotContains(t, second, "disk", "the start text has it")

		f.apply(direct(), deleteEntry("later"), deleteEntry("other"))
		third := f.send("five").Memory
		assert.Contains(t, third, "9999")
		assert.Contains(t, third, saysGone+"\n- [later] Title of later\n- [other] Title of other\n", "only the block before had the first one")
		f.add("new", "x")
		assert.Contains(t, f.send("six").Memory, saysGone+"\n- [later] Title of later\n- [other] Title of other\n", "the new block replaces the one before")
	})
	t.Run("the switch", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.saveRole("oncall", "On call", "Watch the alarms.")
		f.setEnabled(false)
		assert.Contains(t, f.send("two").Memory, saysOff)
		f.setRole("oncall")
		changed := f.send("three").Memory
		assert.Contains(t, changed, "alarms")
		assert.Contains(t, changed, saysOff, "the block with this statement goes")
		f.setEnabled(true)
		assert.Contains(t, f.send("four").Memory, "on again")
		assert.Empty(t, f.send("five").Memory)
	})
	t.Run("an entry comes back", func(t *testing.T) {
		t.Parallel()
		f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative, KeepsBlocks: true})
		f.enable(memorySmart)
		f.apply(direct(), addEntry("ws1", onWorkspace("ws1"), "This is the payment team."))
		require.Contains(t, f.sendFirst("one"), "payment team")
		move := func(id string) {
			t.Helper()
			_, err := f.svc.Queries.SetAgentWorkspace(t.Context(), db.SetAgentWorkspaceParams{ID: "agent-1", WorkspaceID: id})
			require.NoError(t, err)
		}
		move("ws2")
		assert.Contains(t, f.send("two").Memory, "Title of ws1")
		move("ws1")
		assert.Contains(t, f.send("three").Memory, "payment team", "the start text has it, but the last block denied it")
		assert.Empty(t, f.send("four").Memory)
	})
	t.Run("the start had no general part", func(t *testing.T) {
		t.Parallel()
		f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative, KeepsBlocks: true})
		f.saveRole("oncall", "On call", "Watch the alarms.")
		f.setRole("oncall")
		f.sendFirst("one")
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		assert.Contains(t, f.send("two").Memory, saysHowToSave)
		f.apply(direct(), deleteEntry("e1"))
		again := f.send("three").Memory
		assert.Contains(t, again, saysHowToSave, "the block with the general part goes")
		assert.Contains(t, again, saysGone+"\n- [e1] Title of e1\n")
		assert.Empty(t, f.send("four").Memory)

		question := f.ask("q1")
		assert.Empty(t, f.send("five").Memory, "the question waits")
		f.deny(question)
		answer := f.send("six").Memory
		assert.Contains(t, answer, saysHowToSave)
		assert.Contains(t, answer, "Spaces, please.")
		assert.Empty(t, f.send("seven").Memory, "the answer comes once, and the start text does not come again")
	})
}

func TestMemoryDelivery_OtherLevels(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.saveRole("oncall", "On call", "Watch the alarms.")
		f.saveRole("tester", "Tester", "Write the test first.")
		f.apply(direct(), addEntry("ws1", onWorkspace("ws1"), "This is the payment team."), addEntry("ws2", onWorkspace("ws2"), "This is the search team."))
		f.setRole("oncall")
		first := f.sendFirst("one")
		assert.Contains(t, first, "payment team")
		assert.Contains(t, first, "alarms")

		_, err := f.svc.Queries.SetAgentWorkspace(t.Context(), db.SetAgentWorkspaceParams{ID: "agent-1", WorkspaceID: "ws2"})
		require.NoError(t, err)
		moved := f.send("two").Memory
		assert.Contains(t, moved, "search team")
		assert.Contains(t, moved, saysGone)
		assert.Contains(t, moved, "Title of ws1")
		assert.NotContains(t, moved, "payment team")
		assert.Empty(t, f.send("three").Memory)

		f.setRole("tester")
		other := f.send("four").Memory
		assert.Contains(t, other, "Write the test first.")
		assert.Contains(t, other, `Instructions for the role "On call"`)
		assert.Empty(t, f.send("five").Memory)
	})
}

func TestMemoryDelivery_TheSwitchWhileTheAgentRuns(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		f.setEnabled(false)
		assert.Contains(t, f.send("two").Memory, saysOff)
		assert.Empty(t, f.send("three").Memory)
		f.replaceText("e1", "The port is 9999.")
		f.setEnabled(true)
		again := f.send("four").Memory
		assert.Contains(t, again, "on again")
		assert.Contains(t, again, "9999")
		assert.Empty(t, f.send("five").Memory)
	})
}

func TestMemoryDelivery_ARoleGoesWhileTheMemoryIsOff(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.saveRole("oncall", "On call", "Watch the alarms.")
		f.setRole("oncall")
		require.Contains(t, f.sendFirst("one"), "Watch the alarms.")
		f.setRole("")
		assert.Contains(t, f.send("two").Memory, saysGone+"\n- Instructions for the role \"On call\"\n")
		assert.Empty(t, f.send("three").Memory)
	})
}

// Git can fail for a moment, such as while the user edits .git/config. The entries still hold then.
func TestMemoryDelivery_GitFails(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.apply(direct(), addEntry("r1", onRepository(testRepositoryKey), "Use the fake clock."))
		require.Contains(t, f.sendFirst("one"), "fake clock")
		config := filepath.Join(f.repo, ".git", "config")
		good, err := os.ReadFile(config)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(config, append([]byte("[core\n"), good...), 0o600))
		f.add("e1", "The port is 4327.")
		during := f.send("two").Memory
		assert.Contains(t, during, "4327", "the other levels go on")
		assert.NotContains(t, during, saysGone)
		require.NoError(t, os.WriteFile(config, good, 0o600))
		assert.Empty(t, f.send("three").Memory)
	})
}

// The Hub confirmed that the memory is off, and this machine did not read the change back yet. The
// levels and the view must come from the same state.
func TestMemoryDelivery_AConfirmedSwitchThatDidNotComeBack(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.apply(direct(), addEntry("r1", onRepository(testRepositoryKey), "Use the fake clock."))
		require.Contains(t, f.sendFirst("one"), "fake clock")
		var committed atomic.Bool
		f.calls.Before = func(name string, _ proto.Message) error {
			if name == accountstoretest.Commit {
				committed.Store(true)
			}
			if name == accountstoretest.Sync && committed.Load() {
				return errors.New("the connection is gone")
			}
			return nil
		}
		f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: f.nextChange()}, &leapmuxv1.SetMemorySettingsResponse{})
		assert.Empty(t, f.send("two").Memory, "the entries of the repository still hold")
	})
}

// The remote of the clone changed, and the Hub does not answer the question about it.
func TestMemoryDelivery_AHubThatHangsHoldsNoInputUp(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.apply(direct(), addEntry("r1", onRepository(testRepositoryKey), "Use the fake clock."))
		f.sendFirst("one")
		run(t, f.repo, "git", "remote", "set-url", "origin", "https://git.example.com/acme/other.git")
		release := make(chan struct{})
		f.calls.Before = func(name string, _ proto.Message) error {
			if name == accountstoretest.Commit {
				<-release
			}
			return nil
		}
		// The Hub answers only after both inputs, so an input that waited for it would never arrive.
		assert.Contains(t, f.send("two").Memory, saysGone, "the user did not decide yet")
		assert.Empty(t, f.send("three").Memory)
		close(release)
		<-f.svc.Cleanup.DoneChan()
		assert.Len(t, f.requests(false), 1, "the question comes once")
	})
}

// ---------------------------------------------------------------------------
// A steer
// ---------------------------------------------------------------------------

// steer sends an input into the active turn and returns what the program got.
func (f *deliveryFixture) steer(id, text string) agent.SteerRequest {
	f.t.Helper()
	ctx := f.t.Context()
	_, err := f.svc.InputQueue.TurnStarted(ctx, "agent-1", true)
	require.NoError(f.t, err)
	_, err = f.svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{ID: id, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: text})
	require.NoError(f.t, err)
	_, err = f.svc.InputQueue.Steer(ctx, "agent-1", id)
	require.NoError(f.t, err)
	f.programs.mu.Lock()
	defer f.programs.mu.Unlock()
	request := f.programs.steers[len(f.programs.steers)-1]
	require.Equal(f.t, id, request.InputID)
	require.Equal(f.t, text, request.Content)
	return request
}

func TestMemoryDelivery_AChangeBetweenASteerAndItsEcho(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.programs.set(func() { f.programs.atEcho = true })
		f.add("e1", "The port is 4327.")
		assert.Contains(t, f.steer("s1", "two").Memory, "4327")
		f.replaceText("e1", "The port is 9999.")
		f.programs.sink("agent-1").ReportSteersEchoed(1)
		_, err := f.svc.InputQueue.TurnEnded(t.Context(), "agent-1")
		require.NoError(t, err)
		assert.Contains(t, f.send("three").Memory, "9999", "the session read the version of the steer")
		assert.Empty(t, f.send("four").Memory)
	})
}

func TestMemoryDelivery_ADroppedSteer(t *testing.T) {
	t.Parallel()
	for _, order := range dropOrders {
		t.Run(order.name, func(t *testing.T) {
			forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
				f.enable(memorySmart)
				f.add("gone", "The disk is full.")
				f.sendFirst("one")
				f.apply(direct(), deleteEntry("gone"))
				f.add("e1", "The port is 4327.")

				f.programs.set(func() { f.programs.dropDuringSteer = order.inside })
				dropped := f.steer("s1", "two")
				f.programs.set(func() { f.programs.dropDuringSteer = false })
				assert.Contains(t, dropped.Memory, "4327")
				assert.Contains(t, dropped.Memory, "Title of gone")
				if !order.inside {
					require.NoError(t, f.programs.sink("agent-1").RequeueDroppedInput(dropped))
				}
				require.Len(t, queuedItems(t, f.svc), 1)

				// The end of the turn sends the copy, which has a block of its own.
				_, err := f.svc.InputQueue.TurnEnded(t.Context(), "agent-1")
				require.NoError(t, err)
				require.Eventually(t, func() bool { return len(f.programs.sentInputs()) == 2 }, inputQueueWait, time.Millisecond)
				copied := f.programs.sentInputs()[1]
				assert.Equal(t, "two", copied.Text)
				assert.Contains(t, copied.Memory, "4327")
				assert.Contains(t, copied.Memory, "Title of gone", "nobody told the session that the entry is gone")
				require.Eventually(t, func() bool { return len(queuedItems(t, f.svc)) == 0 }, inputQueueWait, time.Millisecond)
				_, err = f.svc.InputQueue.TurnEnded(t.Context(), "agent-1")
				require.NoError(t, err)
				assert.Empty(t, f.send("three").Memory)
			})
		})
	}
}

// A steer said that the memory is off, and the program dropped it.
func TestMemoryDelivery_ADroppedSteerThatSaidOff(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.sendFirst("one")
		f.setEnabled(false)
		dropped := f.steer("s1", "two")
		require.Contains(t, dropped.Memory, saysOff)
		require.NoError(t, f.programs.sink("agent-1").RequeueDroppedInput(dropped))
		assert.Contains(t, f.steer("s2", "three").Memory, saysOff)
		assert.Empty(t, f.steer("s3", "four").Memory)
	})
}

// A full queue takes no copy of a dropped steer, and the session still did not read its block.
func TestMemoryDelivery_ADropWhileTheQueueIsFull(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.add("e1", "The port is 4327.")
		dropped := f.steer("s1", "two")
		require.Contains(t, dropped.Memory, "4327")
		for i := range inputqueue.MaxItems {
			_, err := f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: fmt.Sprintf("fill-%d", i), AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "x"})
			require.NoError(t, err)
		}
		require.ErrorIs(t, f.programs.sink("agent-1").RequeueDroppedInput(dropped), inputqueue.ErrQueueFull)
		_, err := f.svc.InputQueue.Steer(t.Context(), "agent-1", "fill-0")
		require.NoError(t, err)
		f.programs.mu.Lock()
		defer f.programs.mu.Unlock()
		assert.Contains(t, f.programs.steers[1].Memory, "4327")
	})
}

// The second steer brings a newer version, so the drop of the first one changes nothing for it.
func TestMemoryDelivery_TwoSteersOfWhichTheFirstIsDropped(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.add("both", "The port is 4327.")
		f.add("first", "The queue is slow.")
		first := f.steer("s1", "two")
		f.replaceText("both", "The port is 9999.")
		second := f.steer("s2", "three")
		assert.Contains(t, second.Memory, "9999")
		assert.NotContains(t, second.Memory, "slow")
		require.NoError(t, f.programs.sink("agent-1").RequeueDroppedInput(first))
		again := f.steer(droppedInputID("agent-1", "s1")+"-next", "four")
		assert.Contains(t, again.Memory, "slow", "only the dropped steer had it")
		assert.NotContains(t, again.Memory, "9999", "the second steer has it")
	})
}

// ---------------------------------------------------------------------------
// What the user sees of it
// ---------------------------------------------------------------------------

func TestListMemory_WhatTheSessionKnows(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.add("e2", "The queue is slow.")
		list := func() map[string]*leapmuxv1.MemoryEntryView {
			views := map[string]*leapmuxv1.MemoryEntryView{}
			for _, view := range f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "agent-1"}).GetEntries() {
				views[view.GetEntryId()] = view
			}
			return views
		}
		assert.Empty(t, list()["e1"].GetHeldChangeId(), "no session read it")
		assert.Zero(t, list()["e1"].GetRunningReaders())

		f.sendFirst("one")
		held := f.get("e1").GetChangeId()
		assert.Equal(t, held, list()["e1"].GetHeldChangeId())
		assert.EqualValues(t, 1, list()["e1"].GetRunningReaders())

		f.replaceText("e1", "The port is 9999.")
		assert.Equal(t, held, list()["e1"].GetHeldChangeId(), "the session has the version before")
		assert.NotEqual(t, held, list()["e1"].GetChangeId())

		f.apply(direct(), deleteEntry("e2"))
		lost := list()["e2"]
		require.NotNil(t, lost, "the session still has the deleted entry")
		assert.True(t, lost.GetLost())
		assert.Equal(t, "Title of e2", lost.GetEntry().GetTitle())
		deleted := f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "agent-1", IncludeDeleted: true}).GetEntries()
		require.Len(t, deleted, 2)
		assert.ElementsMatch(t, []bool{true, false}, []bool{deleted[0].GetLost(), deleted[1].GetLost()}, "the list with the deleted entries says the same")
		assert.Empty(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "agent-1", Levels: []*leapmuxv1.MemoryLevel{onWorkspace("ws1")}}).GetEntries(), "the entry stands on another level than the list asks for")
		f.send("two")
		assert.NotContains(t, list(), "e2")

		f.stopProcess()
		assert.Zero(t, list()["e1"].GetRunningReaders(), "no process runs")
	})
}

// A failure of this machine must not hold up a start or an input. The next input brings the memory.
func TestMemoryDelivery_AFailureHoldsNothingUp(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		broken := func(statement string) (repair func()) {
			f.exec("CREATE TRIGGER broken BEFORE " + statement + " BEGIN SELECT RAISE(ABORT, 'the disk is full'); END")
			return func() { f.exec("DROP TRIGGER broken") }
		}
		repair := broken("INSERT ON agent_memory_sessions WHEN NEW.agent_session_id = ''")
		first := f.send("one").Memory
		repair()
		if f.native {
			assert.Empty(t, f.programs.lastStart(t).MemoryStartText, "nothing recorded the text")
		}
		if first == "" {
			first = f.send("again").Memory
		}
		require.Contains(t, first, saysHowToSave)

		f.add("e1", "The port is 4327.")
		repair = broken("UPDATE OF memory_block ON agent_input_queue_items WHEN NEW.memory_block IS NOT NULL")
		assert.Empty(t, f.send("two").Memory)
		repair()
		assert.Contains(t, f.send("three").Memory, "4327")

		f.replaceText("e1", "The port is 9999.")
		f.exec("ALTER TABLE agent_memory_objects RENAME TO moved")
		assert.Empty(t, f.send("four").Memory)
		f.exec("ALTER TABLE moved RENAME TO agent_memory_objects")
		assert.Contains(t, f.send("five").Memory, "9999")
	})
}

// After 30 days, no version of a deleted entry is left. The ID stands in the text that the session read.
func TestMemoryDelivery_AnEntryThatNobodyRemembers(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.exec("INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, block_state, block_change_id) SELECT 'agent-1', agent_session_id, 'memory/8f2k3m1qzzzz', 1, 'c1' FROM agent_memory_present WHERE agent_id = 'agent-1'")
		assert.Contains(t, f.send("two").Memory, saysGone+"\n- [8f2k3m1q]\n")
		assert.Empty(t, f.send("three").Memory)
	})
}

// The program opened a session with the start text and then refused the permission preset. The
// second launch resumes this session, so it gets the same text.
func TestMemoryDelivery_ARefusedPermissionPreset(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("e1", "The port is 4327.")
		f.programs.set(func() {
			f.programs.startErr = &agent.PermissionPresetSessionError{ResumeHandle: "refused", Err: agent.ErrPermissionPresetUnavailable}
		})
		id := decodeOpenAgentResponse(t, openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			WorkingDir: f.repo, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, PreferredPermissionPreset: agent.PermissionPresetSmart,
		})).GetAgent().GetId()
		f.svc.AgentStartup.WaitForInFlight()
		first := f.sendTo(id, "one")
		starts := f.programs.starts
		require.Len(t, starts, 2)
		require.Equal(t, "refused", starts[1].Session.ResumeID())
		assert.Equal(t, starts[0].MemoryStartText, starts[1].MemoryStartText)
		assert.Contains(t, f.startTextOf(starts[1].MemoryStartText, first), "4327")
		assert.Empty(t, f.sendTo(id, "two").Memory)
	})
}

// The program can remove a turn from its conversation, and nobody knows then which blocks are left.
func TestMemoryDelivery_TheProgramLostBlocks(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.add("start", "The port is 4327.")
		f.sendFirst("one")
		f.add("later", "The queue is slow.")
		assert.Contains(t, f.send("two").Memory, "slow")
		assert.Empty(t, f.send("three").Memory)

		f.programs.sink("agent-1").NoteMemoryBlocksLost()
		again := f.send("four").Memory
		assert.Contains(t, again, "slow")
		assert.Equal(t, !f.native, strings.Contains(again, "4327"), "the system prompt stays")
		assert.Empty(t, f.send("five").Memory)
	})
}

// A retry had to repeat the bytes of an earlier delivery, so the present block did not arrive.
func TestMemoryDelivery_AProgramThatDidNotGetTheBlock(t *testing.T) {
	forEachProgram(t, func(t *testing.T, f *deliveryFixture) {
		f.enable(memorySmart)
		f.sendFirst("one")
		f.add("later", "The queue is slow.")
		f.programs.set(func() { f.programs.receipt = agent.NativeInputReceipt{WithoutMemory: true} })
		assert.Contains(t, f.send("two").Memory, "slow")
		f.programs.set(func() { f.programs.receipt = agent.NativeInputReceipt{} })
		assert.Contains(t, f.send("three").Memory, "slow")
		assert.Empty(t, f.send("four").Memory)
	})
}
