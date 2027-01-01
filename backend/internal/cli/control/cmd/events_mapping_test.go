package cmd

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// directStream is an eventStream that a test drives without run: the test
// places the tabs, and the stream prints JSON into its buffers.
type directStream struct {
	*eventStream
	cliPrinter *cli.Printer
	feed       *workerFeed
	titles     *fakeTitles
	out        bytes.Buffer
	errOut     bytes.Buffer
}

// The tabs of a directStream: an agent and a terminal on worker-A in ws-1. A
// test that needs the Browser tab adds it.
const (
	directAgent    = "ag-1"
	directTerminal = "tm-1"
	directBrowser  = "br-1"
)

func newDirectStream(t *testing.T, kinds ...string) *directStream {
	t.Helper()
	filter, err := parseKindFilter(kinds)
	require.NoError(t, err)
	d := &directStream{feed: &workerFeed{workerID: "worker-A"}, titles: newFakeTitles(map[string]string{"ws-1": "First", "ws-2": "Backend"})}
	d.cliPrinter = &cli.Printer{Out: &d.out, Err: &d.errOut, Format: cli.FormatJSON}
	d.eventStream = newEventStream(eventStreamConfig{
		printer:    newEventPrinter(d.cliPrinter, filter, 0),
		clock:      testutil.NewQuartzMock(t),
		readTitles: d.titles.readForStream,
	})
	d.layout = indexLayoutSnapshot(layoutSnapshotFor([]string{"ws-1"},
		agentTabRecord(directAgent, "ws-1", "worker-A"),
		terminalTabRecord(directTerminal, "ws-1", "worker-A"),
	))
	d.ready = true
	d.hub = sourceHealth{live: true, everLive: true}
	d.refreshTitles("")
	d.titleWorkerID = "worker-A"
	d.workspaces = map[string]streamWorkspace{"ws-1": {title: "First"}}
	d.tabs = map[string]scopedTab{
		directAgent:    {ID: directAgent, Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkspaceID: "ws-1", WorkerID: "worker-A"},
		directTerminal: {ID: directTerminal, Type: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkspaceID: "ws-1", WorkerID: "worker-A"},
	}
	d.feeds["worker-A"] = &feedState{
		workerID: "worker-A", feed: d.feed, settled: true, everBootstrapped: true,
		health: sourceHealth{live: true, everLive: true},
	}
	return d
}

// stateUpdate feeds one WorkerStateUpdate frame on the worker feed.
func (d *directStream) stateUpdate(t *testing.T, u *leapmuxv1.WorkerStateUpdate) {
	t.Helper()
	require.NoError(t, d.onFeed(feedOutput{feed: d.feed, kind: feedEvent, event: privateStateEvent(u)}))
}

// liveCommand feeds one WorkerLiveCommand frame on the worker feed.
func (d *directStream) liveCommand(t *testing.T, c *leapmuxv1.WorkerLiveCommand) {
	t.Helper()
	require.NoError(t, d.onFeed(feedOutput{feed: d.feed, kind: feedEvent, event: privateCommandEvent(c)}))
}

// rename gives a workspace another title on the Worker, whose stream then reports the new level.
func (d *directStream) rename(t *testing.T, workspaceID, title string) {
	t.Helper()
	d.stateUpdate(t, d.titles.rename(workspaceID, title))
}

// agentState feeds one AgentStateLevel frame of the agent tab.
func (d *directStream) agentState(t *testing.T, level *leapmuxv1.AgentStateLevel) {
	t.Helper()
	if level.AgentId == "" {
		level.AgentId = directAgent
	}
	d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level},
	})
}

// agentControls feeds one AgentControlsState snapshot of the agent tab.
func (d *directStream) agentControls(t *testing.T, reqs ...*leapmuxv1.AgentControlRequest) {
	t.Helper()
	d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
			AgentControls: &leapmuxv1.AgentControlsState{AgentId: directAgent, Requests: reqs},
		},
	})
}

// terminalState feeds one TerminalStateLevel frame of the terminal tab.
func (d *directStream) terminalState(t *testing.T, level *leapmuxv1.TerminalStateLevel) {
	t.Helper()
	if level.TerminalId == "" {
		level.TerminalId = directTerminal
	}
	d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
	})
}

// terminalSignal feeds one TerminalSignalEvent command of the terminal tab.
func (d *directStream) terminalSignal(t *testing.T, sig *leapmuxv1.TerminalSignalEvent) {
	t.Helper()
	if sig.TerminalId == "" {
		sig.TerminalId = directTerminal
	}
	d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{TerminalSignal: sig},
	})
}

// events decodes and drains every event that the stream printed on stdout.
func (d *directStream) events(t *testing.T) []streamEvent {
	t.Helper()
	var out []streamEvent
	for line := range strings.SplitSeq(strings.TrimSpace(d.out.String()), "\n") {
		if line != "" {
			out = append(out, decodeEventLine(t, line))
		}
	}
	d.out.Reset()
	return out
}

// kinds lists the kind of each event.
func kindsOf(events []streamEvent) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.Kind
	}
	return out
}

// oneofFields lists the fields of the oneof that m declares as name.
func oneofFields(m proto.Message, name string) []string {
	oneof := m.ProtoReflect().Descriptor().Oneofs().ByName(protoreflect.Name(name))
	var out []string
	for i := range oneof.Fields().Len() {
		out = append(out, string(oneof.Fields().Get(i).Name()))
	}
	return out
}

// TestEventMapping_EveryWorkerPrivateEventHasADecision pins the mapping of
// every branch of WorkerPrivateEvent, WorkerStateUpdate, WorkerLiveCommand,
// and TerminalSignalEvent: the kind that it prints, or "" for a branch that
// prints nothing. A new protobuf branch fails here until someone decides its
// CLI event kind.
func TestEventMapping_EveryWorkerPrivateEventHasADecision(t *testing.T) {
	assert.ElementsMatch(t, []string{"state_update", "command", "state_batch"}, oneofFields(&leapmuxv1.WorkerPrivateEvent{}, "payload"),
		"every branch of WorkerPrivateEvent needs a decision here")

	// The CLI requests individual updates. A snapshot batch has no CLI event kind.
	t.Run("WorkerStateBatch", func(t *testing.T) {
		d := newDirectStream(t)
		batch := &leapmuxv1.WorkerStateBatch{Updates: []*leapmuxv1.WorkerStateUpdate{terminalStateLevelUpdate(directTerminal)}}
		event := &leapmuxv1.WorkerPrivateEvent{Payload: &leapmuxv1.WorkerPrivateEvent_StateBatch{StateBatch: batch}}
		require.NoError(t, d.onFeed(feedOutput{feed: d.feed, kind: feedEvent, event: event}))
		assert.Empty(t, d.events(t))
	})

	ready := leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY

	t.Run("WorkerStateUpdate", func(t *testing.T) {
		cases := map[string]struct {
			setup   func(*directStream)
			update  *leapmuxv1.WorkerStateUpdate
			kind    string
			tabID   string
			tabType string
		}{
			"bootstrap_complete": {
				setup:  func(d *directStream) { clear(d.tabs) },
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{}}},
			},
			"worker_identity": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_WorkerIdentity{WorkerIdentity: &leapmuxv1.WorkerIdentityState{}}},
			},
			"agent_state": {
				update:  &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{AgentId: directAgent, Status: statusActive}}},
				kind:    kindAgentStatus,
				tabID:   directAgent,
				tabType: "agent",
			},
			"agent_removed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{AgentRemoved: &leapmuxv1.AgentStateRemoved{AgentId: directAgent}}},
			},
			"terminal_state": {
				update:  &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: &leapmuxv1.TerminalStateLevel{TerminalId: directTerminal, Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY}}},
				kind:    kindTerminalStatus,
				tabID:   directTerminal,
				tabType: "terminal",
			},
			"terminal_removed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{TerminalRemoved: &leapmuxv1.TerminalStateRemoved{TerminalId: directTerminal}}},
			},
			"agent_controls": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentControls{AgentControls: &leapmuxv1.AgentControlsState{
					AgentId:  directAgent,
					Requests: []*leapmuxv1.AgentControlRequest{{ClaimToken: "h-1", ResponseState: ready}},
				}}},
				kind:    kindAgentRequest,
				tabID:   directAgent,
				tabType: "agent",
			},
			"tab_attention": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabAttention{TabAttention: &leapmuxv1.TabAttentionState{}}},
			},
			"git_repo": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_GitRepo{GitRepo: &leapmuxv1.GitRepoStateLevel{}}},
			},
			"tab_payload_registered": {
				setup: func(d *directStream) {
					d.tabs[directBrowser] = scopedTab{ID: directBrowser, Type: leapmuxv1.TabType_TAB_TYPE_BROWSER, WorkspaceID: "ws-1", WorkerID: "worker-A"}
					d.tabTitles[directBrowser] = "Before"
				},
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
					TabId: directBrowser,
					Payload: &leapmuxv1.TabPayload{
						Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Title: "After"}},
					},
				}}},
				kind:    kindTabRenamed,
				tabID:   directBrowser,
				tabType: "browser",
			},
			"tab_payload_revoked": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: directAgent}}},
			},
			"tab_status_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{TabStatusChanged: &leapmuxv1.TabStatusChanged{
					TabId:  directAgent,
					Status: &leapmuxv1.TabStatus{Text: "Building"},
				}}},
				kind:    kindTabStatus,
				tabID:   directAgent,
				tabType: "agent",
			},
			"side_chat_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_SideChatChanged{SideChatChanged: &leapmuxv1.SideChatChanged{ChatId: "chat-1"}}},
			},
			"review_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{ReviewChanged: &leapmuxv1.ReviewChanged{RepoRoot: "/repo", Branch: "feat"}}},
			},
			"tab_tunnels_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabTunnelsChanged{TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{}}},
			},
			"ssh_hosts_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_SshHostsChanged{SshHostsChanged: &leapmuxv1.SshHostsChanged{}}},
			},
			"user_notification_cleared": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{UserNotificationCleared: &leapmuxv1.UserNotificationCleared{Id: "n-1"}}},
				kind:   kindNotificationCleared,
			},
			"tab_close_finished": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabCloseFinished{TabCloseFinished: &leapmuxv1.TabCloseFinished{}}},
			},
			"artifact_revision_subscription_ready": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady{ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{}}},
			},
			"agent_input_queue_revision": {
				update:  &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision{AgentInputQueueRevision: &leapmuxv1.AgentInputQueueRevisionLevel{AgentId: directAgent, Revision: 7}}},
				kind:    kindAgentQueue,
				tabID:   directAgent,
				tabType: "agent",
			},
			"usage_quota": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{UsageQuota: &leapmuxv1.UsageQuotaStateLevel{}}},
			},
			"usage_live_activity": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{UsageLiveActivity: &leapmuxv1.UsageLiveActivityLevel{}}},
			},
			"account_store": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AccountStore{AccountStore: &leapmuxv1.AccountStoreLevel{Position: 3}}},
			},
			"automation": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_Automation{Automation: &leapmuxv1.Automation{AutomationId: "a-1"}}},
			},
			"automation_removed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{AutomationRemoved: &leapmuxv1.AutomationRemoved{AutomationId: "a-1"}}},
			},
			"automation_runs_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRunsChanged{AutomationRunsChanged: &leapmuxv1.AutomationRunsChanged{AutomationId: "a-1"}}},
			},
			"browser_profiles_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{}}},
			},
			"notification_channels_changed": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{}}},
			},
			"agent_commands_revision": {
				update: &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentCommandsRevision{AgentCommandsRevision: &leapmuxv1.AgentCommandsRevisionLevel{AgentId: directAgent, Revision: 1}}},
			},
		}
		assert.ElementsMatch(t, oneofFields(&leapmuxv1.WorkerStateUpdate{}, "update"), slices.Collect(maps.Keys(cases)),
			"every branch of WorkerStateUpdate needs a decision here")
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				d := newDirectStream(t)
				if tc.setup != nil {
					tc.setup(d)
				}
				d.stateUpdate(t, tc.update)
				got := d.events(t)
				if tc.kind == "" {
					assert.Empty(t, got)
					return
				}
				require.Len(t, got, 1)
				assert.Equal(t, tc.kind, got[0].Kind)
				assert.Equal(t, "worker-A", got[0].WorkerID)
				if tc.tabID != "" {
					assert.Equal(t, tc.tabID, got[0].TabID)
					assert.Equal(t, "ws-1", got[0].WorkspaceID)
					assert.Equal(t, tc.tabType, got[0].TabType)
				}
				assert.NotEmpty(t, got[0].Summary)
			})
		}
	})

	t.Run("WorkerLiveCommand", func(t *testing.T) {
		cases := map[string]struct {
			command *leapmuxv1.WorkerLiveCommand
			kind    string
			tabID   string
			tabType string
		}{
			"quake_panel_command": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_QuakePanelCommand{QuakePanelCommand: &leapmuxv1.QuakePanelCommand{}}},
			},
			"user_notification": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_UserNotification{UserNotification: &leapmuxv1.UserNotification{Id: "n-1", Body: "done"}}},
				kind:    kindNotificationCreated,
			},
			"tab_reveal_command": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{TabRevealCommand: &leapmuxv1.TabRevealCommand{}}},
			},
			"artifact_revisions_changed": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged{ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{}}},
			},
			"agent_turn_end": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: directAgent}}},
				kind:    kindAgentTurnEnd,
				tabID:   directAgent,
				tabType: "agent",
			},
			"agent_input_reply_changed": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged{AgentInputReplyChanged: &leapmuxv1.AgentInputReplyEvent{AgentId: directAgent}}},
			},
			"automation_notice": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{AutomationNotice: &leapmuxv1.AutomationNotice{Kind: leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED, AutomationId: "a-1"}}},
				kind:    kindAutomationCreated,
			},
			"terminal_signal": {
				command: &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{TerminalSignal: &leapmuxv1.TerminalSignalEvent{
					TerminalId: directTerminal,
					Signal:     &leapmuxv1.TerminalSignalEvent_Bell{Bell: &leapmuxv1.TerminalBell{}},
				}}},
				kind:    kindTerminalBell,
				tabID:   directTerminal,
				tabType: "terminal",
			},
		}
		assert.ElementsMatch(t, oneofFields(&leapmuxv1.WorkerLiveCommand{}, "command"), slices.Collect(maps.Keys(cases)),
			"every branch of WorkerLiveCommand needs a decision here")
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				d := newDirectStream(t)
				d.liveCommand(t, tc.command)
				got := d.events(t)
				if tc.kind == "" {
					assert.Empty(t, got)
					return
				}
				require.Len(t, got, 1)
				assert.Equal(t, tc.kind, got[0].Kind)
				assert.Equal(t, "worker-A", got[0].WorkerID)
				if tc.tabID != "" {
					assert.Equal(t, tc.tabID, got[0].TabID)
					assert.Equal(t, "ws-1", got[0].WorkspaceID)
					assert.Equal(t, tc.tabType, got[0].TabType)
				}
				assert.NotEmpty(t, got[0].Summary)
			})
		}
	})

	t.Run("TerminalSignalEvent", func(t *testing.T) {
		cases := map[string]struct {
			signal *leapmuxv1.TerminalSignalEvent
			kind   string
		}{
			"bell":         {&leapmuxv1.TerminalSignalEvent{Signal: &leapmuxv1.TerminalSignalEvent_Bell{Bell: &leapmuxv1.TerminalBell{}}}, kindTerminalBell},
			"notification": {&leapmuxv1.TerminalSignalEvent{Signal: &leapmuxv1.TerminalSignalEvent_Notification{Notification: &leapmuxv1.TerminalNotification{Body: "done"}}}, kindTerminalNotification},
		}
		assert.ElementsMatch(t, oneofFields(&leapmuxv1.TerminalSignalEvent{}, "signal"), slices.Collect(maps.Keys(cases)),
			"every branch of TerminalSignalEvent needs a decision here")
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				d := newDirectStream(t)
				d.terminalSignal(t, tc.signal)
				got := d.events(t)
				require.Len(t, got, 1)
				assert.Equal(t, tc.kind, got[0].Kind)
				assert.Equal(t, directTerminal, got[0].TabID)
				assert.Equal(t, "terminal", got[0].TabType)
				assert.NotEmpty(t, got[0].Summary)
			})
		}
	})
}

// TestEventMapping_EveryHubFrameHasADecision pins what each branch of
// WatchUserEvent does on its own.
func TestEventMapping_EveryHubFrameHasADecision(t *testing.T) {
	printsAlone := map[string]string{
		"bootstrap": "", "delta": "", "presence": "", "layout_events": "", "account_state_changed": "",
	}
	assert.ElementsMatch(t, oneofFields(&leapmuxv1.WatchUserEvent{}, "event"), slices.Collect(maps.Keys(printsAlone)),
		"every branch of WatchUserEvent needs a decision here")

	d := newDirectStream(t)
	d.workspace = ""
	require.NoError(t, d.onHubEvent(workspacesDeltaEvent(
		&leapmuxv1.Workspace{Id: "ws-1"},
		&leapmuxv1.Workspace{Id: "ws-2"},
	)))
	d.rename(t, "ws-2", "Backend API")
	require.NoError(t, d.onHubEvent(workspacesDeltaEvent(
		&leapmuxv1.Workspace{Id: "ws-1"},
	)))
	require.NoError(t, d.onHubEvent(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Presence{Presence: &leapmuxv1.PresenceUpdate{ActiveClientId: "client-1"}}}))
	require.NoError(t, d.onHubEvent(workersChangedEvent()))
	require.NoError(t, d.onHubEvent(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_AccountStateChanged{AccountStateChanged: &leapmuxv1.AccountStateChanged{Domain: leapmuxv1.AccountStateDomain_ACCOUNT_STATE_DOMAIN_PROFILE}}}))
	got := d.events(t)
	require.Equal(t, []string{kindWorkspaceCreated, kindWorkspaceRenamed, kindWorkspaceDeleted}, kindsOf(got))
	assert.Equal(t, "Backend", got[0].Title)
	assert.Equal(t, `"Backend"`, got[0].Summary)
	assert.Equal(t, "Backend API", got[1].Title)
	assert.Equal(t, `to "Backend API"`, got[1].Summary)
	assert.Equal(t, "ws-2", got[2].WorkspaceID)

	t.Run("a repeated workspace list announces nothing new", func(t *testing.T) {
		require.NoError(t, d.onHubEvent(workspacesDeltaEvent(
			&leapmuxv1.Workspace{Id: "ws-1"},
		)))
		assert.Empty(t, d.events(t))
	})
}

// --workspace watches one workspace, so the creation, the renaming and the
// deletion of another one print nothing, and neither does a frame without a
// workspace. The lifecycle of the watched workspace prints.
func TestEventMapping_AWatchedWorkspaceHidesTheLifecycleOfTheOthers(t *testing.T) {
	d := newDirectStream(t)
	d.workspace = "ws-1"
	for _, evt := range []*leapmuxv1.WatchUserEvent{
		workspacesDeltaEvent(&leapmuxv1.Workspace{Id: "ws-1"}, &leapmuxv1.Workspace{Id: "ws-2"}),
		workspacesDeltaEvent(&leapmuxv1.Workspace{Id: "ws-1"}),
		workspacesDeltaEvent(&leapmuxv1.Workspace{Id: "ws-1"}, &leapmuxv1.Workspace{Id: ""}),
	} {
		require.NoError(t, d.onHubEvent(evt))
	}
	d.rename(t, "ws-2", "Other API")
	d.rename(t, "ws-1", "Watched")

	got := d.events(t)
	require.Equal(t, []string{kindWorkspaceRenamed}, kindsOf(got))
	assert.Equal(t, "ws-1", got[0].WorkspaceID)
	assert.Equal(t, "Watched", got[0].Title)
	assert.Equal(t, map[string]streamWorkspace{"ws-1": {title: "Watched"}}, d.workspaces, "a workspace outside the scope never joins it")
}

// The fields of each agent event, and the repeats that the stream drops.
func TestEventMapping_AgentEvents(t *testing.T) {
	t.Run("activity: the state, the tool calls, coalesced settles, and no repeat", func(t *testing.T) {
		d := newDirectStream(t)
		three := int32(3)
		two := int32(2)
		d.agentState(t, &leapmuxv1.AgentStateLevel{PublishedActivityState: working})
		d.agentState(t, &leapmuxv1.AgentStateLevel{PublishedActivityState: working})
		d.agentState(t, &leapmuxv1.AgentStateLevel{PublishedActivityState: idle, SettleSeq: 1, LastSettleToolUses: &three})
		d.agentState(t, &leapmuxv1.AgentStateLevel{PublishedActivityState: idle, SettleSeq: 2, LastSettleToolUses: &two})
		d.agentState(t, &leapmuxv1.AgentStateLevel{})
		d.agentState(t, &leapmuxv1.AgentStateLevel{PublishedActivityState: waiting})
		got := d.events(t)
		require.Len(t, got, 4, "a repeated state and an unstated one print nothing, while a new settle_seq emits")
		assert.Equal(t, "working", got[0].State)
		assert.Equal(t, "working", got[0].Summary)
		assert.Nil(t, got[0].ToolCalls, "a turn that starts reports no count")
		assert.Equal(t, "idle", got[1].State)
		require.NotNil(t, got[1].ToolCalls)
		assert.Equal(t, int32(3), *got[1].ToolCalls)
		assert.Equal(t, "idle (3 tool calls)", got[1].Summary)
		assert.Equal(t, "idle", got[2].State)
		require.NotNil(t, got[2].ToolCalls)
		assert.Equal(t, int32(2), *got[2].ToolCalls)
		assert.Equal(t, "idle (2 tool calls)", got[2].Summary)
		assert.Equal(t, "waiting_for_user", got[3].State)
		assert.Equal(t, "waiting for user", got[3].Summary)
	})
	t.Run("status: a change of the status, with the startup error", func(t *testing.T) {
		d := newDirectStream(t)
		status := func(s leapmuxv1.AgentStatus, startupError string) {
			d.agentState(t, &leapmuxv1.AgentStateLevel{Status: s, StartupError: startupError})
		}
		status(statusStarting, "")
		status(statusStarting, "")
		status(leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, "claude: command not found")
		status(leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED, "")
		got := d.events(t)
		require.Len(t, got, 2, "a repeated or unspecified status prints nothing")
		assert.Equal(t, "starting", got[0].Status)
		assert.Equal(t, "startup_failed", got[1].Status)
		assert.Equal(t, "claude: command not found", got[1].Error)
		assert.Equal(t, "startup failed: claude: command not found", got[1].Summary)
	})
	t.Run("requests: each instance once, and its end", func(t *testing.T) {
		d := newDirectStream(t)
		mkReq := func(handle string, state leapmuxv1.ControlResponseState, nonBlocking bool) *leapmuxv1.AgentControlRequest {
			return &leapmuxv1.AgentControlRequest{
				RequestId: "req-" + handle, ClaimToken: handle, ResponseState: state, NonBlocking: nonBlocking,
				Prompt: &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Title: "Bash", Command: "rm -rf build"}}},
			}
		}
		ready := leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY
		pending := leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
		completed := leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED

		d.agentControls(t, mkReq("handle-0001", ready, false))
		d.agentControls(t, mkReq("handle-0001", ready, false))
		d.agentControls(t, mkReq("handle-0001", ready, false), mkReq("handle-0002", pending, false), mkReq("handle-0003", ready, true))
		d.agentControls(t, mkReq("handle-0001", completed, false), mkReq("handle-0002", pending, false), mkReq("handle-0003", ready, true))
		d.agentControls(t, mkReq("handle-0001", ready, false), mkReq("handle-0002", pending, false), mkReq("handle-0003", ready, true))
		got := d.events(t)
		require.Equal(t, []string{kindAgentRequest, kindAgentRequest, kindAgentRequestEnded, kindAgentRequest}, kindsOf(got),
			"a repeated announcement and one whose answer is in delivery print nothing; an ended request can print again")
		assert.Equal(t, "handle-0001", got[0].Request, "the handle is what agent approve takes")
		assert.Equal(t, "req-handle-0001", got[0].RequestID)
		assert.Equal(t, "permission", got[0].Prompt)
		require.NotNil(t, got[0].Blocking)
		assert.True(t, *got[0].Blocking)
		assert.Equal(t, "permission: Bash", got[0].Summary)
		require.NotNil(t, got[1].Blocking)
		assert.False(t, *got[1].Blocking)
		assert.Equal(t, "permission: Bash (the agent goes on working)", got[1].Summary)
		assert.Equal(t, "handle-0001", got[2].Request)
		assert.Equal(t, "completed", got[2].State)
		assert.Equal(t, "request handle-0 ended (completed)", got[2].Summary)

		// Implicit removal from the active snapshot emits agent.request_ended
		// using the last known response state (PENDING -> completed, READY -> canceled).
		d.agentControls(t)
		ended := d.events(t)
		require.Equal(t, []string{kindAgentRequestEnded, kindAgentRequestEnded, kindAgentRequestEnded}, kindsOf(ended))
		assert.Equal(t, "canceled", ended[0].State)
		assert.Equal(t, "completed", ended[1].State)
		assert.Equal(t, "canceled", ended[2].State)
	})
	t.Run("todos: count, in-progress, and active-task changes plus zero reset", func(t *testing.T) {
		d := newDirectStream(t)
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 3, TodoCompleted: 1})
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 3, TodoCompleted: 1})
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 3, TodoCompleted: 1, TodoInProgress: 1, TodoCurrent: "Running the tests"})
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 3, TodoCompleted: 1, TodoInProgress: 1, TodoCurrent: "Running the tests"})
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 3, TodoCompleted: 1, TodoInProgress: 1, TodoCurrent: "Writing docs"})
		d.agentState(t, &leapmuxv1.AgentStateLevel{TodoTotal: 0, TodoCompleted: 0})
		got := d.events(t)
		require.Len(t, got, 4, "unchanged todo summaries print nothing; in_progress and current changes emit")
		assert.Equal(t, &todoCounts{Total: 3, Completed: 1}, got[0].Todos)
		assert.Equal(t, "1 of 3 done", got[0].Summary)
		assert.Equal(t, &todoCounts{Total: 3, Completed: 1, InProgress: 1}, got[1].Todos)
		assert.Equal(t, "1 of 3 done; in progress: Running the tests", got[1].Summary)
		assert.Equal(t, &todoCounts{Total: 3, Completed: 1, InProgress: 1}, got[2].Todos)
		assert.Equal(t, "1 of 3 done; in progress: Writing docs", got[2].Summary)
		assert.Equal(t, &todoCounts{}, got[3].Todos, "an empty list prints its zero counts")
		assert.Equal(t, "0 of 0 done", got[3].Summary)
	})
	t.Run("background tasks: count changes", func(t *testing.T) {
		d := newDirectStream(t)
		d.agentState(t, &leapmuxv1.AgentStateLevel{BgTaskTotal: 2, BgTaskActive: 1})
		d.agentState(t, &leapmuxv1.AgentStateLevel{BgTaskTotal: 2, BgTaskActive: 1})
		d.agentState(t, &leapmuxv1.AgentStateLevel{BgTaskTotal: 1, BgTaskActive: 0})
		got := d.events(t)
		require.Len(t, got, 2, "unchanged background task counts print nothing")
		assert.Equal(t, &taskCounts{Total: 2, Active: 1}, got[0].Tasks)
		assert.Equal(t, "1 active of 2", got[0].Summary)
		assert.Equal(t, &taskCounts{Total: 1, Active: 0}, got[1].Tasks)
	})
	t.Run("goal: set, paused, cleared, and no repeat", func(t *testing.T) {
		d := newDirectStream(t)
		active := &leapmuxv1.AgentGoalSnapshot{Goal: &leapmuxv1.AgentGoal{Objective: "Ship v2", Status: leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_ACTIVE}}
		paused := &leapmuxv1.AgentGoalSnapshot{Goal: &leapmuxv1.AgentGoal{Objective: "Ship v2", Status: leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_PAUSED}}
		d.agentState(t, &leapmuxv1.AgentStateLevel{Goal: active})
		d.agentState(t, &leapmuxv1.AgentStateLevel{Goal: active})
		d.agentState(t, &leapmuxv1.AgentStateLevel{Goal: paused})
		d.agentState(t, &leapmuxv1.AgentStateLevel{})
		got := d.events(t)
		require.Len(t, got, 3)
		assert.Equal(t, "goal active: Ship v2", got[0].Summary)
		require.NotNil(t, got[0].GoalActive)
		assert.True(t, *got[0].GoalActive)
		assert.Equal(t, "goal paused: Ship v2", got[1].Summary)
		require.NotNil(t, got[1].GoalPaused)
		assert.True(t, *got[1].GoalPaused)
		assert.Equal(t, "goal cleared", got[2].Summary)
	})
	t.Run("an event of an agent outside the scope prints nothing", func(t *testing.T) {
		d := newDirectStream(t)
		d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: "ag-elsewhere"}}})
		d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: directTerminal}}})
		assert.Empty(t, d.events(t), "an id that is no agent of the scope is no agent event")
	})
	t.Run("an event from another Worker than the tab's prints nothing", func(t *testing.T) {
		d := newDirectStream(t)
		other := &workerFeed{workerID: "worker-B"}
		d.feeds["worker-B"] = &feedState{workerID: "worker-B", feed: other, settled: true}
		require.NoError(t, d.onFeed(feedOutput{feed: other, kind: feedEvent, event: agentTurnEndPrivateEvent(directAgent)}))
		assert.Empty(t, d.events(t))
	})
	t.Run("the output of a watch that the stream stopped prints nothing", func(t *testing.T) {
		d := newDirectStream(t)
		stale := &workerFeed{workerID: "worker-A"}
		require.NoError(t, d.onFeed(feedOutput{feed: stale, kind: feedEvent, event: agentTurnEndPrivateEvent(directAgent)}))
		assert.Empty(t, d.events(t))
	})
}

// The summary of a request states what it asks, in one line of at most
// promptDetailLength characters after its kind.
func TestPromptDetail(t *testing.T) {
	question := func(texts ...string) *leapmuxv1.ControlPrompt {
		q := &leapmuxv1.QuestionPrompt{}
		for _, text := range texts {
			q.Questions = append(q.Questions, &leapmuxv1.ControlQuestion{Question: text})
		}
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: q}}
	}
	cases := []struct {
		name   string
		prompt *leapmuxv1.ControlPrompt
		want   string
	}{
		{"a permission with a title", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Title: "Edit", Command: "x"}}}, "Edit"},
		{"a permission with a command alone", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Command: "make test"}}}, "make test"},
		{"a plan", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{Text: "1. Do it"}}}, "approve the plan"},
		{"one question", question("Which database?"), "Which database?"},
		{"three questions", question("Which database?", "Which port?", "Which user?"), "Which database? (and 2 more questions)"},
		{"no question", question(), ""},
		{"an elicitation", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{Message: "Sign in"}}}, "Sign in"},
		{"a dialog", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{Message: "Continue?"}}}, "Continue?"},
		{"an unreadable request", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_MALFORMED}}, "LeapMux cannot read it (malformed)"},
		{"an unrecognized request", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNRECOGNIZED}}, "LeapMux cannot read it (unrecognized)"},
		{"no prompt", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, semanticevents.PromptDetail(tc.prompt))
		})
	}

	t.Run("a long command is cut", func(t *testing.T) {
		long := strings.Repeat("x", 500)
		ev := agentRequestEvent(scopedTab{ID: "ag-1"}, &leapmuxv1.AgentControlRequest{
			ClaimToken: "h", Prompt: &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Command: long + "\nrm -rf /"}}},
		})
		detail := strings.TrimPrefix(ev.Summary, "permission: ")
		assert.Len(t, []rune(detail), 120)
		assert.True(t, strings.HasSuffix(detail, "…"))
		assert.NotContains(t, ev.Summary, "\n")
	})
	t.Run("a request with no prompt states its kind alone", func(t *testing.T) {
		ev := agentRequestEvent(scopedTab{ID: "ag-1"}, &leapmuxv1.AgentControlRequest{ClaimToken: "h"})
		assert.Equal(t, controlKindUnknown, ev.Summary)
	})
}

// The fields of each terminal event, and the repeats that the stream drops.
func TestEventMapping_TerminalEvents(t *testing.T) {
	d := newDirectStream(t)
	cur := &leapmuxv1.TerminalStateLevel{TerminalId: directTerminal}
	pushState := func() {
		d.terminalState(t, proto.CloneOf(cur))
	}
	cur.Status = leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING
	pushState()
	pushState()
	cur.Status = leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY
	pushState()
	cur.PtyTitle = "make test"
	pushState()
	pushState()
	cur.PtyTitle = ""
	pushState()
	d.terminalSignal(t, &leapmuxv1.TerminalSignalEvent{
		Signal: &leapmuxv1.TerminalSignalEvent_Notification{Notification: &leapmuxv1.TerminalNotification{Title: "Build", Body: "done"}},
	})
	d.terminalSignal(t, &leapmuxv1.TerminalSignalEvent{
		Signal: &leapmuxv1.TerminalSignalEvent_Notification{Notification: &leapmuxv1.TerminalNotification{Body: "done"}},
	})
	for _, p := range []*leapmuxv1.TerminalProgress{
		{State: leapmuxv1.TerminalProgress_STATE_NORMAL, Percent: 42},
		{State: leapmuxv1.TerminalProgress_STATE_ERROR, Percent: 42},
		{State: leapmuxv1.TerminalProgress_STATE_PAUSED, Percent: 7},
		{State: leapmuxv1.TerminalProgress_STATE_INDETERMINATE},
		{},
	} {
		cur.Progress = p
		pushState()
	}
	cur.Status = leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED
	cur.ExitCode = proto.Int32(0)
	cur.ShellInstanceId = "shell-1"
	pushState()
	pushState()
	cur.Status = leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED
	cur.ExitCode = nil
	cur.StartupError = "zsh: not found"
	pushState()

	got := d.events(t)
	summaries := make([]string, len(got))
	for i, ev := range got {
		summaries[i] = ev.Kind + " " + ev.Summary
	}
	assert.Equal(t, []string{
		"terminal.status starting",
		"terminal.status ready",
		`terminal.title "make test"`,
		`terminal.title ""`,
		"terminal.notification Build: done",
		"terminal.notification done",
		"terminal.progress 42%",
		"terminal.progress error at 42%",
		"terminal.progress paused at 7%",
		"terminal.progress in progress",
		"terminal.progress cleared",
		"terminal.exit the shell exited with code 0",
		"terminal.status startup failed: zsh: not found",
	}, summaries, "a repeated status and a repeated title print nothing, and the exit stands for the exited status")
	exit := got[11]
	require.NotNil(t, exit.ExitCode, "an exit code of 0 is a fact, so it prints")
	assert.Equal(t, int32(0), *exit.ExitCode)
	assert.Equal(t, &progressReport{State: "error", Percent: 42}, got[7].Progress)
	assert.Equal(t, &progressReport{}, got[10].Progress)
	assert.Equal(t, "zsh: not found", got[12].Error)
}

// An exit with no code on record prints no exit code: 0 would claim a clean
// exit that the Worker never saw.
func TestEventMapping_TerminalExitWithoutARecordedCode(t *testing.T) {
	d := newDirectStream(t)
	d.terminalState(t, &leapmuxv1.TerminalStateLevel{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED})

	got := d.events(t)
	require.Len(t, got, 1)
	assert.Equal(t, kindTerminalExit, got[0].Kind)
	assert.Nil(t, got[0].ExitCode)
	assert.Equal(t, "the shell exited; the Worker holds no record of its exit code", got[0].Summary)
}

// A permanent stream refusal prints stream.unavailable with retrying=false,
// and privateDomainsForFilter selects the narrowest safe domain list.
func TestEventMapping_FeedRefusedAndDomainFilter(t *testing.T) {
	t.Run("permanent refusal emits stream.unavailable with retrying false", func(t *testing.T) {
		d := newDirectStream(t)
		require.NoError(t, d.onFeed(feedOutput{
			feed: d.feed,
			kind: feedRefused,
			err:  connect.NewError(connect.CodePermissionDenied, "credential lacks scope"),
		}))
		got := d.events(t)
		require.Len(t, got, 1)
		assert.Equal(t, kindStreamUnavailable, got[0].Kind)
		assert.Equal(t, "worker", got[0].Source)
		assert.Equal(t, "worker-A", got[0].WorkerID)
		assert.Equal(t, string(cli.CodePermissionDenied), got[0].Code)
		require.NotNil(t, got[0].Retrying)
		assert.False(t, *got[0].Retrying)
	})

	t.Run("privateDomainsForFilter narrows single-scope filters and keeps nil for cross-scope", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			kinds []string
			want  []leapmuxv1.WorkerStateDomain
		}{
			{"unfiltered", nil, nil},
			{"agent family", []string{"agent"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
			}},
			{"agent.request only", []string{"agent.request"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
			}},
			{"terminal family", []string{"terminal"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS,
			}},
			{"tab.status only", []string{"tab.status"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES,
			}},
			{"notification family", []string{"notification"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS,
			}},
			{"workspace.renamed only", []string{"workspace"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE,
			}},
			{"the Automations", []string{"automation"}, []leapmuxv1.WorkerStateDomain{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AUTOMATIONS,
			}},
			{"an Automation and a kind of a tab", []string{"automation.created", "agent.request"}, nil},
			{"an Automation and workspace.renamed", []string{"automation.created", "workspace.renamed"}, nil},
			{"workspace.renamed and a kind of a tab", []string{"workspace.renamed", "agent.request"}, nil},
			{"tab.renamed spans multiple domains", []string{"tab.renamed"}, nil},
			{"mixed agent and terminal", []string{"agent", "terminal"}, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f, err := parseKindFilter(tc.kinds)
				require.NoError(t, err)
				assert.Equal(t, tc.want, privateDomainsForFilter(f))
			})
		}
	})
}

func TestEventMapping_PrivateEvents(t *testing.T) {
	t.Run("tab status deduplicates identical replays and formats empty text with progress", func(t *testing.T) {
		d := newDirectStream(t)
		send := func(st *leapmuxv1.TabStatus) {
			d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{
					TabStatusChanged: &leapmuxv1.TabStatusChanged{TabId: directAgent, Status: st},
				},
			})
		}
		fifty := uint32(50)
		seventy := uint32(70)
		send(&leapmuxv1.TabStatus{Text: "Building", ProgressPercent: &fifty, Tone: leapmuxv1.TabStatusTone_TAB_STATUS_TONE_UNSPECIFIED})
		send(&leapmuxv1.TabStatus{Text: "Building", ProgressPercent: &fifty, Tone: leapmuxv1.TabStatusTone_TAB_STATUS_TONE_UNSPECIFIED})
		send(&leapmuxv1.TabStatus{Text: "Building", ProgressPercent: &fifty, Tone: leapmuxv1.TabStatusTone_TAB_STATUS_TONE_WARNING})
		send(&leapmuxv1.TabStatus{Text: "", ProgressPercent: &seventy})
		send(nil)
		send(nil)

		got := d.events(t)
		require.Len(t, got, 4, "unchanged status replays and duplicate clears print nothing")
		for i, ev := range got {
			assert.Empty(t, ev.Status, "tab.status[%d] must populate TabStatus rather than Status", i)
			require.NotNil(t, ev.TabStatus, "tab.status[%d] must populate TabStatus", i)
		}
		assert.Equal(t, "Building (50%)", got[0].Summary)
		assert.Equal(t, &tabStatusReport{Text: "Building", ProgressPercent: &fifty}, got[0].TabStatus)
		assert.Equal(t, "Building (50%)", got[1].Summary, "a tone change emits")
		assert.Equal(t, &tabStatusReport{Text: "Building", Tone: "warning", ProgressPercent: &fifty}, got[1].TabStatus)
		assert.Equal(t, "(70%)", got[2].Summary, "empty text with progress omits the leading space")
		assert.Equal(t, &tabStatusReport{ProgressPercent: &seventy}, got[2].TabStatus)
		assert.Equal(t, &tabStatusReport{Cleared: true}, got[3].TabStatus)
		assert.Equal(t, "status cleared", got[3].Summary)

		// Closing and re-opening resets tracked status.
		d.forgetTab(directAgent)
		send(nil)
		require.Len(t, d.events(t), 1)
	})

	t.Run("notification summary avoids leading colon when title is empty", func(t *testing.T) {
		d := newDirectStream(t)
		notify := func(id, title, body string) {
			d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{
				Command: &leapmuxv1.WorkerLiveCommand_UserNotification{
					UserNotification: &leapmuxv1.UserNotification{Id: id, Title: title, Body: body},
				},
			})
		}
		notify("n-1", "", "Body only")
		notify("n-2", "Title only", "")
		notify("n-3", "Build", "Done")

		got := d.events(t)
		require.Len(t, got, 3)
		assert.Equal(t, "Body only", got[0].Summary)
		assert.Equal(t, "Title only", got[1].Summary)
		assert.Equal(t, "Build: Done", got[2].Summary)
	})

	t.Run("destinationless notifications are rejected when workspace or tab scope is set", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			workspace string
			tabID     string
			wantCount int
		}{
			{"unscoped accepts destinationless", "", "", 2},
			{"workspace scope rejects destinationless", "ws-1", "", 0},
			{"tab scope rejects destinationless", "", directAgent, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := newDirectStream(t)
				d.workspace = tc.workspace
				d.tabID = tc.tabID
				d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{
					Command: &leapmuxv1.WorkerLiveCommand_UserNotification{
						UserNotification: &leapmuxv1.UserNotification{Id: "n-1", Title: "Global"},
					},
				})
				d.stateUpdate(t, &leapmuxv1.WorkerStateUpdate{
					Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{
						UserNotificationCleared: &leapmuxv1.UserNotificationCleared{Id: "n-1"},
					},
				})
				assert.Len(t, d.events(t), tc.wantCount)
			})
		}
	})
}
