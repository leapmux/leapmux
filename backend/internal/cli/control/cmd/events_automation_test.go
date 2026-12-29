package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

func automationLevel(id, workspaceID string) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_Automation{Automation: &leapmuxv1.Automation{
		AutomationId: id, WorkspaceId: workspaceID, Name: "Disk", Events: []*leapmuxv1.AutomationEventState{{EventId: "event-1", Title: diskCheckTitle, Failure: "df: no such file"}},
	}}}
}

func automationNoticeCommand(notice *leapmuxv1.AutomationNotice) *leapmuxv1.WorkerLiveCommand {
	return &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{AutomationNotice: notice}}
}

func TestEventAutomations_EachNotice(t *testing.T) {
	id := fullTestID("3kf82m1q")
	run := &leapmuxv1.AutomationRun{RunId: fullTestID("8f2k3m1q"), Title: diskCheckTitle, AgentId: fullTestID("87a19d5f"), Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FAILED, Failure: "The program ended with 1."}
	for kind, want := range map[leapmuxv1.AutomationNoticeKind]streamEvent{
		leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED:          {Kind: kindAutomationCreated, Summary: `"Disk"`},
		leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_STARTED:      {Kind: kindAutomationRunStarted, Summary: `"Disk" started a run: ` + diskCheckTitle},
		leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_ENDED:        {Kind: kindAutomationRunEnded, Summary: `"Disk": failed: The program ended with 1.`},
		leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED:     {Kind: kindAutomationCheckFailed, Summary: `the check "` + diskCheckTitle + `" of "Disk" cannot look: df: no such file`},
		leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED: {Kind: kindAutomationConditionFailed, Summary: `the condition of "Disk" failed: The program ended with 1.`},
	} {
		t.Run(want.Kind, func(t *testing.T) {
			d := newDirectStream(t)
			d.stateUpdate(t, automationLevel(id, "ws-1"))
			notice := &leapmuxv1.AutomationNotice{Kind: kind, AutomationId: id, AutomationName: "Disk", EventId: "event-1"}
			hasRun := kind != leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED && kind != leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED
			if hasRun {
				notice.Run = run
			}
			d.liveCommand(t, automationNoticeCommand(notice))
			got := d.events(t)
			require.Len(t, got, 1)
			assert.Equal(t, want.Kind, got[0].Kind)
			assert.Equal(t, want.Summary, got[0].Summary)
			assert.Equal(t, []string{id, "ws-1", "worker-A", "Disk", "event-1"}, []string{got[0].AutomationID, got[0].WorkspaceID, got[0].WorkerID, got[0].Title, got[0].AutomationEventID})
			if hasRun {
				assert.Equal(t, []string{run.GetRunId(), run.GetAgentId(), "agent", "failed", "The program ended with 1."}, []string{got[0].RunID, got[0].TabID, got[0].TabType, got[0].Status, got[0].Error})
				assert.Contains(t, got[0].TextLine(), " workspace=ws-1 tab=87a19d5f worker=worker-A automation=3kf82m1q run=8f2k3m1q ")
			}
		})
	}
	t.Run("a kind of a later version", func(t *testing.T) {
		d := newDirectStream(t)
		d.liveCommand(t, automationNoticeCommand(&leapmuxv1.AutomationNotice{Kind: 99, AutomationId: id}))
		assert.Empty(t, d.events(t))
	})
}

func TestEventAutomations_OfOneWorkspace(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = "ws-1"
	d.stateUpdate(t, automationLevel("in", "ws-1"))
	d.stateUpdate(t, automationLevel("out", "ws-2"))
	d.stateUpdate(t, automationLevel("gone", "ws-1"))
	d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{AutomationRemoved: &leapmuxv1.AutomationRemoved{AutomationId: "gone"}}})
	for _, id := range []string{"in", "out", "gone", "unknown"} {
		d.liveCommand(t, automationNoticeCommand(&leapmuxv1.AutomationNotice{Kind: leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED, AutomationId: id}))
	}
	got := d.events(t)
	require.Len(t, got, 1)
	assert.Equal(t, "in", got[0].AutomationID)
}

// An Automation needs no tab, so the stream watches each online Worker, also one that comes later.
func TestEventAutomations_WatchEveryOnlineWorker(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"automation"}})
	hub := h.session()
	workers := func(rev uint64, workers ...*leapmuxv1.Worker) *leapmuxv1.WatchUserEvent {
		return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{Rev: rev, Workers: &leapmuxv1.WorkersDelta{Workers: workers}}}}
	}
	start := snapshotEvent([]string{"ws-1"})
	start.GetBootstrap().Workers = &leapmuxv1.WorkersDelta{Workers: append(onlineWorkers("worker-B", "worker-C"), workerRows("worker-D")...)}
	hub.send(start)
	b, c, d := h.worker("worker-B"), h.worker("worker-C"), h.worker("worker-D")
	for _, worker := range []*fakeWorkerSide{b, c} {
		receive(t, h.ctx, worker.priv.opened)
		h.bringLive(worker)
	}
	assert.Contains(t, h.nextNotice(), " stream.ready ")
	c.priv.push(privateCommandEvent(automationNoticeCommand(&leapmuxv1.AutomationNotice{Kind: leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED, AutomationId: "a-1", AutomationName: "Disk"})))
	got := h.next()
	assert.Equal(t, kindAutomationCreated, got.Kind)
	assert.Equal(t, "worker-C", got.WorkerID)

	// B goes offline and keeps its stream, which tries again. C leaves the account. D comes online.
	hub.send(workers(2, append(workerRows("worker-B"), onlineWorkers("worker-D")...)...))
	receive(t, h.ctx, c.priv.cancelled)
	receive(t, h.ctx, d.priv.opened)
	h.bringLive(d)
	b.priv.push(privateCommandEvent(automationNoticeCommand(&leapmuxv1.AutomationNotice{Kind: leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED, AutomationId: "a-2"})))
	assert.Equal(t, "worker-B", h.next().WorkerID)
}

// Without --kind, the command opens no stream that a user would not expect. A stream of one tab needs no other Worker.
func TestEventAutomations_NoStreamForEveryWorker(t *testing.T) {
	for name, opts := range map[string]streamHarnessOptions{
		"no kind":    {},
		"one tab":    {kinds: []string{"automation", "agent"}, tabID: directAgent},
		"other kind": {kinds: []string{"agent"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := startStreamHarness(t, opts)
			start := snapshotEvent([]string{"ws-1"}, agentTabRecord(directAgent, "ws-1", "worker-A"))
			start.GetBootstrap().Workers = &leapmuxv1.WorkersDelta{Workers: onlineWorkers("worker-A", "worker-B")}
			h.session().send(start)
			a := h.worker("worker-A")
			receive(t, h.ctx, a.priv.opened)
			h.bringLive(a, &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{AgentId: directAgent}}})
			if len(opts.kinds) == 0 {
				assert.Equal(t, kindStreamReady, h.next().Kind)
			} else {
				assert.Contains(t, h.nextNotice(), " stream.ready ")
			}
			select {
			case <-h.worker("worker-B").priv.opened:
				t.Error("the stream watches a Worker without a tab")
			default:
			}
		})
	}
}

func TestEventAutomations_HaveNoReplay(t *testing.T) {
	startOneMachine(t)
	f := runControl(t, "events", "--kind", "automation.run_ended", "--checkpoint", t.TempDir()+"/events.json").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "live-only")
}
