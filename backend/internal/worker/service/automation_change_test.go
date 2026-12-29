package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func instructs(text string) func(*leapmuxv1.AutomationSpec) {
	return func(spec *leapmuxv1.AutomationSpec) { spec.Instruction = text }
}

// newAuthorFixture is a Worker with the agent "author", and with the Automation "ci" of the user.
func newAuthorFixture(t *testing.T, opts ...setupOption) (*callsFixture, channel.Caller) {
	t.Helper()
	f := newCallsFixture(t, scratchSpec(), opts...)
	seedAgentOpenedBy(t, f.svc, "author")
	f.exec(t, `UPDATE agents SET title = 'Fix CI' WHERE id = 'author'`)
	f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("disk", 5*time.Minute), timeEvent("", "daily 09:00")))
	return f, agentTabCaller("author")
}

// changes saves a changed version of an Automation.
func (f *callsFixture) changes(t *testing.T, caller channel.Caller, id string, change func(*leapmuxv1.AutomationSpec)) *leapmuxv1.Automation {
	t.Helper()
	next, revision := f.specOf(t, id), uint64(f.row(t, id).Revision)
	change(next)
	level := f.saved(t, caller, id, revision, next)
	require.Equal(t, revision+1, level.GetRevision())
	return level
}

// does pauses, resumes, or deletes an Automation.
func (f *callsFixture) does(t *testing.T, caller channel.Caller, id string, kind leapmuxv1.AutomationChangeKind) {
	t.Helper()
	response, refused := f.changesState(t, caller, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: kind})
	require.Nil(t, refused)
	require.Equal(t, uint32(1), response.GetChanged())
}

func (f *callsFixture) dismissesNews(t *testing.T, id string) {
	t.Helper()
	require.Nil(t, f.changesNotice(t, dismisses(id, "news", uint64(f.row(t, id).Revision))))
}

// deletesRole deletes the role "reviewer" as the memory does. Its content stays for some time.
func (f *eventsFixture) deletesRole(t *testing.T, changeID string) {
	t.Helper()
	writeObjects(t, f.svc.AccountStore, changeID, &leapmuxv1.StoredObject{ObjectId: seal.MemoryObjectPrefix + "reviewer", ChangedBy: changedByUser(), Deleted: true})
}

// agentCallerCase is an agent that calls, with everything that the Automation must know about it.
type agentCallerCase struct {
	caller channel.Caller
	actor  *leapmuxv1.AgentActor
	// agents has each agent behind the call, and ancestors the Automations that a new one belongs to.
	agents    stored.IDs
	ancestors stored.Ancestors
}

// agentCallers gives the four places from which an agent can call: a tab of this machine, a tab of another machine, a run,
// and a run of another machine.
func (f *callsFixture) agentCallers(t *testing.T) map[string]agentCallerCase {
	t.Helper()
	const codex = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	const claude = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	seedAgentOpenedBy(t, f.svc, "opener")
	seedAgentOpenedBy(t, f.svc, "in-a-tab", "opener")
	f.create(t, "watcher", "user-1", testHub, scratchSpec())
	f.exec(t, `UPDATE automations SET agents = ?, ancestors = ? WHERE id = 'watcher'`, stored.IDs{"behind-the-watcher"}, stored.Ancestors{{ID: "first", Name: "First"}})
	f.runOf(t, "watcher", "of-a-run")
	seedAgentOpenedBy(t, f.svc, "helper", "of-a-run")
	f.exec(t, `UPDATE agents SET title = 'Tab ' || id, workspace_id = 'w'`)
	far := channel.CallingAgent{ID: "far", Provider: codex, Title: "Far", WorkspaceID: "far-w"}
	relayedRun := relayedCaller("far", far)
	relayedRun.Run = &leapmuxv1.CallingRun{
		Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "far-watcher", Name: "Far watcher"}}, CausedBy: []string{"far-watcher"}, AgentIds: []string{"behind-the-far-one"},
	}
	return map[string]agentCallerCase{
		"in a tab": {
			tabCaller("in-a-tab", claudeAgent("in-a-tab"), claudeAgent("opener")),
			&leapmuxv1.AgentActor{AgentId: "in-a-tab", Provider: claude, Title: "Tab in-a-tab", WorkspaceId: "w"}, stored.IDs{"in-a-tab", "opener"}, nil,
		},
		"from another machine": {
			relayedCaller("far", far), &leapmuxv1.AgentActor{AgentId: "far", Provider: codex, Title: "Far", WorkspaceId: "far-w"}, stored.IDs{"far"}, nil,
		},
		"out of a run": {
			tabCaller("helper", claudeAgent("helper"), claudeAgent("of-a-run")),
			&leapmuxv1.AgentActor{AgentId: "helper", Provider: claude, Title: "Tab helper", WorkspaceId: "w"},
			stored.IDs{"helper", "of-a-run", "behind-the-watcher"}, stored.Ancestors{{ID: "first", Name: "First"}, {ID: "watcher", Name: "Watch"}},
		},
		"out of a run of another machine": {
			relayedRun, &leapmuxv1.AgentActor{AgentId: "far", Provider: codex, Title: "Far", WorkspaceId: "far-w"},
			stored.IDs{"far", "behind-the-far-one"}, stored.Ancestors{{ID: "far-watcher", Name: "Far watcher"}},
		},
	}
}

// The table of Section 3.26: what an agent may do, row by row. It does not matter who made the Automation.
func TestAutomationCalls_WhatAnAgentMayDo(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"in a tab", "from another machine", "out of a run", "out of a run of another machine"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t, scratchSpec())
			by := f.agentCallers(t)[name]
			call := func(procedure string, request proto.Message) []testError {
				t.Helper()
				return callAs(t, f.d, by.caller, procedure, request)
			}
			requireNews := func(id string, news leapmuxv1.AutomationNews, versions uint32) *leapmuxv1.Automation {
				t.Helper()
				level := f.gets(t, id).GetAutomation()
				assert.Equal(t, news, level.GetNews())
				assert.True(t, proto.Equal(by.actor, level.GetNewsBy()), "%v", level.GetNewsBy())
				assert.Equal(t, versions, level.GetEarlierVersions())
				return level
			}

			// Create, with a check and with Bypass.
			bypass := newSpec(checkEvent("disk", 5*time.Minute))
			bypass.Launch.PermissionPreset = bypassPreset
			f.saved(t, by.caller, "of-the-agent", 0, bypass)
			level := requireNews("of-the-agent", newsCreated, 0)
			assert.Equal(t, bypassPreset, level.GetPermissionPreset())
			assert.Zero(t, level.GetPauseReason(), "it is active at once")
			assert.NotNil(t, level.GetEvents()[0].GetNextDueAt())
			assert.True(t, proto.Equal(by.actor, level.GetCreatedBy()), "%v", level.GetCreatedBy())
			assert.Equal(t, by.agents, f.row(t, "of-the-agent").Agents)
			assert.Equal(t, append(stored.Ancestors{}, by.ancestors...), f.row(t, "of-the-agent").Ancestors)
			f.saved(t, userCaller(), "of-the-user", 0, newSpec(checkEvent("disk", 5*time.Minute)))

			for _, id := range []string{"of-the-user", "of-the-agent"} {
				// Change and rename.
				f.changes(t, by.caller, id, instructs("Another text."))
				requireNews(id, newsChanged, 1)
				assert.Equal(t, by.agents, f.row(t, id).Agents)
				assert.Equal(t, "Another name", f.changes(t, by.caller, id, func(s *leapmuxv1.AutomationSpec) { s.Name = "Another name" }).GetName())
				requireNews(id, newsChanged, 2)
				assert.Equal(t, "Another text.", f.specOf(t, id).GetInstruction())

				// Pause and resume.
				f.does(t, by.caller, id, pauseIt)
				assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT, requireNews(id, newsChanged, 3).GetPauseReason())
				f.does(t, by.caller, id, resumeIt)
				assert.Zero(t, requireNews(id, newsChanged, 4).GetPauseReason())

				// Restore the first version.
				response, refused := f.restores(t, by.caller, id, 0)
				require.Nil(t, refused)
				require.Empty(t, response.GetFaults())
				requireNews(id, newsChanged, 5)
				assert.Equal(t, "Watch CI", f.specOf(t, id).GetName())
				assert.Equal(t, "Find the cause.", f.specOf(t, id).GetInstruction())

				// A run, with and without a text, and its stop.
				for _, text := range []string{"", "Look at payments-api."} {
					requestID := "by-hand-of-" + id + map[bool]string{true: "-text"}[text != ""]
					require.Empty(t, call(leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, &leapmuxv1.RunAutomationRequest{AutomationId: id, RequestId: requestID, Text: text}))
					f.quiet(t)
					require.Empty(t, call(leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, &leapmuxv1.StopAutomationRunRequest{RunId: requestID}))
					f.quiet(t)
					assert.True(t, f.byID(t, requestID).EndedAt.Valid)
				}
				for what, tc := range map[string]struct {
					procedure string
					request   proto.Message
				}{
					"get":                {leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, &leapmuxv1.GetAutomationRequest{AutomationId: id}},
					"runs":               {leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, &leapmuxv1.ListAutomationRunsRequest{AutomationId: id}},
					"list":               {leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, &leapmuxv1.ListAutomationsRequest{}},
					"test":               {leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, &leapmuxv1.TestAutomationCommandRequest{Command: &leapmuxv1.TestAutomationCommandRequest_OnlyIf{OnlyIf: &leapmuxv1.AutomationCondition{Command: "x"}}}},
					"resume --event":     {leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, &leapmuxv1.RetryAutomationEventRequest{AutomationId: id, EventId: f.specOf(t, id).GetEvents()[0].GetEventId()}},
					"resume --condition": {leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, &leapmuxv1.RetryAutomationEventRequest{AutomationId: id}},
				} {
					assert.Empty(t, call(tc.procedure, tc.request), what)
				}

				// What only the user can do.
				revision, until := uint64(f.row(t, id).Revision), timestamppb.New(f.clock.Now().Add(time.Hour))
				const scratch = "an agent cannot delete a scratch folder; ask the user to delete it"
				for what, tc := range map[string]struct {
					procedure string
					request   proto.Message
					text      string
				}{
					"dismiss":              {leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, dismisses(id, "news", revision), msgAutomationNotice},
					"dismiss --condition":  {leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, dismisses(id, "condition", revision), msgAutomationNotice},
					"dismiss --run":        {leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, dismisses(id, "runs/by-hand-of-"+id, 0), msgAutomationNotice},
					"snooze":               {leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, snoozesUntil(id, "news", revision, until), msgAutomationNotice},
					"worker set":           {leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure, &leapmuxv1.SetAutomationSettingsRequest{Settings: &leapmuxv1.AutomationSettings{KeepRuns: 1}}, msgAutomationSettings},
					"delete with scratch":  {leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: deleteIt, DeleteScratch: true}, scratch},
					"delete of the family": {leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: deleteIt, DeleteScratch: true, Family: true}, scratch},
				} {
					refused := call(tc.procedure, tc.request)
					if assert.Len(t, refused, 1, what) {
						assert.Equal(t, codePermissionDenied, refused[0].code, what)
						assert.Equal(t, tc.text, refused[0].message, what)
					}
				}
				requireNews(id, newsChanged, 5)
				assert.Empty(t, f.snoozes(t))

				// Delete. The entry stays.
				f.does(t, by.caller, id, deleteIt)
				assert.Equal(t, uint32(2), requireNews(id, newsDeleted, 6).GetRuns())
				assert.Equal(t, workspaceDeleted, f.row(t, id).WorkspaceState)
			}
		})
	}
}
