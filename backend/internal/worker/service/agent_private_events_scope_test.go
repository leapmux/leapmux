package service

import (
	"context"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func wrapStateUpdate(u *leapmuxv1.WorkerStateUpdate) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: u},
	}
}

func wrapLiveCommand(c *leapmuxv1.WorkerLiveCommand) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: c},
	}
}

func TestPrivateEventFixturesStateAKindOnEveryHost(t *testing.T) {
	t.Parallel()

	fileKind, err := tabPayloadType(filePayloadFor("/repo/a.txt"))
	require.NoErrorf(t, err, "the FILE fixture must state a kind on %s", runtime.GOOS)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_FILE, fileKind)

	imageKind, err := tabPayloadType(imagePayloadFor("agent-a", 42, 0, "mcp__playwright__screenshot"))
	require.NoErrorf(t, err, "the IMAGE fixture must state a kind on %s", runtime.GOOS)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_IMAGE, imageKind)
}

func TestPrivateEventVisibleRestrictsEntitiesByScope(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}
	termOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("terminal:read")}
	termAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read terminal:read")}

	agentState := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{
			AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "secret title"},
		},
	})
	terminalState := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalState{
			TerminalState: &leapmuxv1.TerminalStateLevel{TerminalId: "t1", Title: "shell"},
		},
	})
	quakeState := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalState{
			TerminalState: &leapmuxv1.TerminalStateLevel{TerminalId: "q1", IsQuake: true, WorkingDir: "/repo"},
		},
	})
	fileEvent := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
		},
	})

	assert.False(t, privateEventVisible(fileOnly, agentState), "file:read must not see agent state")
	assert.False(t, privateEventVisible(fileOnly, terminalState), "file:read must not see terminal state")
	assert.True(t, privateEventVisible(fileOnly, fileEvent), "file:read sees file tab payloads")
	assert.True(t, privateEventVisible(agentAndFile, agentState), "agent:read sees agent state")
	assert.True(t, privateEventVisible(termOnly, terminalState), "terminal:read sees non-quake terminal state")
	assert.False(t, privateEventVisible(termOnly, quakeState), "quake terminal state requires terminal:read + file:read")
	assert.True(t, privateEventVisible(termAndFile, quakeState), "terminal:read + file:read sees quake terminal state")

	usageQuota := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{UsageQuota: &leapmuxv1.UsageQuotaStateLevel{}},
	})
	usageLive := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{UsageLiveActivity: &leapmuxv1.UsageLiveActivityLevel{}},
	})
	assert.False(t, privateEventVisible(fileOnly, usageQuota), "file:read must not see usage quota")
	assert.False(t, privateEventVisible(fileOnly, usageLive), "file:read must not see usage live activity")
	assert.True(t, privateEventVisible(agentAndFile, usageQuota), "agent:read sees usage quota")
	assert.True(t, privateEventVisible(agentAndFile, usageLive), "agent:read sees usage live activity")
}

func TestPrivateEventVisibleRestrictsImagePayloadsByAgentScope(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}

	imageEvent := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId:   "i1",
				Payload: imagePayloadFor("agent-a", 42, 0, "mcp__playwright__screenshot"),
			},
		},
	})
	fileEvent := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
		},
	})

	assert.False(t, privateEventVisible(fileOnly, imageEvent))
	assert.True(t, privateEventVisible(agentAndFile, imageEvent))
	assert.True(t, privateEventVisible(fileOnly, fileEvent))
}

func TestPrivateEventVisibleRequiresTerminalAndFileReadForQuakeCommands(t *testing.T) {
	t.Parallel()
	workerOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read")}
	terminalOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read terminal:read")}
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}
	terminalAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read terminal:read")}

	quake := wrapLiveCommand(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
				WorkingDir: "/repo",
				Action:     leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE,
			},
		},
	})

	assert.False(t, privateEventVisible(workerOnly, quake))
	assert.False(t, privateEventVisible(terminalOnly, quake))
	assert.False(t, privateEventVisible(fileOnly, quake))
	assert.False(t, privateEventVisible(agentOnly, quake))
	assert.True(t, privateEventVisible(terminalAndFile, quake))
}

func TestPrivateEventVisibleRefusesAnUndecodablePayload(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	everything := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read terminal:read")}

	noKind := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "x1", Payload: &leapmuxv1.TabPayload{}},
		},
	})

	assert.False(t, privateEventVisible(fileOnly, noKind))
	assert.False(t, privateEventVisible(everything, noKind))
}

func TestPrivateEventVisiblePassesRevocations(t *testing.T) {
	t.Parallel()
	workerOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read")}
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	artifactOnly := channel.NewCaller(userid.MustNew("u1"), mustScopes("artifact:read").Close())
	artifactOnly.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	delegatedArtifact := artifactOnly
	delegatedArtifact.RelayWorkerID = "other-worker"
	localIPCArtifact := channel.NewCaller(userid.MustNew("u1"), mustScopes("artifact:read").Close())
	localIPCArtifact.ControlLaunchID = "launch-1"
	revokedUnspecified := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "i1"},
		},
	})
	revokedImage := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "image", TabType: leapmuxv1.TabType_TAB_TYPE_IMAGE},
		},
	})
	revokedFile := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "f1", TabType: leapmuxv1.TabType_TAB_TYPE_FILE},
		},
	})
	revokedArtifact := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
		},
	})
	revokedGroup := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "g1", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP},
		},
	})
	fileReg := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
		},
	})
	groupReg := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId: "g1",
				Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactGroup{
					ArtifactGroup: &leapmuxv1.ArtifactGroupAddress{
						Ref:    &leapmuxv1.ArtifactGroupRef{GroupId: "grp-1"},
						Source: &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_TabId{TabId: "g1"}},
					},
				}},
			},
		},
	})
	groupReveal := wrapLiveCommand(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{
				TabId: "g1", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
			},
		},
	})

	assert.False(t, privateEventVisible(workerOnly, revokedUnspecified))
	assert.False(t, privateEventVisible(workerOnly, revokedFile))
	assert.False(t, privateEventVisible(workerOnly, fileReg))
	assert.False(t, privateEventVisible(artifactOnly, fileReg))
	assert.False(t, privateEventVisible(artifactOnly, revokedFile))
	assert.True(t, privateEventVisible(fileOnly, revokedUnspecified))
	assert.True(t, privateEventVisible(fileOnly, revokedFile))
	assert.True(t, privateEventVisible(fileOnly, revokedImage))
	assert.True(t, privateEventVisible(channel.NewCaller(fileOnly.UserID, mustScopes("agent:read")), revokedImage))
	assert.False(t, privateEventVisible(workerOnly, revokedImage))
	assert.True(t, privateEventVisible(artifactOnly, revokedArtifact))
	directGroupView := channel.NewCaller(userid.MustNew("u1"), mustScopes("workspace:read artifact:read").Close())
	directGroupView.ChannelLifetime = artifactOnly.ChannelLifetime
	fileGroupView := channel.NewCaller(userid.MustNew("u1"), mustScopes("workspace:read file:read").Close())
	fileGroupView.ChannelLifetime = artifactOnly.ChannelLifetime
	delegatedGroupView := directGroupView
	delegatedGroupView.RelayWorkerID = "other-worker"
	localIPCGroupView := channel.NewCaller(userid.MustNew("u1"), mustScopes("workspace:read artifact:read").Close())
	localIPCGroupView.ControlLaunchID = "launch-1"
	for name, evt := range map[string]*leapmuxv1.WorkerPrivateEvent{
		"group registered": groupReg,
		"group revoked":    revokedGroup,
	} {
		assert.True(t, privateEventVisible(artifactOnly, evt), "direct owner: %s", name)
		assert.False(t, privateEventVisible(fileOnly, evt), "file:read only: %s", name)
		assert.False(t, privateEventVisible(workerOnly, evt), "worker:read only: %s", name)
		assert.False(t, privateEventVisible(delegatedArtifact, evt), "relayed caller: %s", name)
		assert.False(t, privateEventVisible(localIPCArtifact, evt), "local IPC caller: %s", name)
	}
	assert.True(t, privateEventVisible(directGroupView, groupReveal), "direct owner: group reveal")
	assert.False(t, privateEventVisible(artifactOnly, groupReveal), "missing workspace:read: group reveal")
	assert.False(t, privateEventVisible(fileGroupView, groupReveal), "file:read only: group reveal")
	assert.False(t, privateEventVisible(delegatedGroupView, groupReveal), "relayed caller: group reveal")
	assert.False(t, privateEventVisible(localIPCGroupView, groupReveal), "local IPC caller: group reveal")
}

// TestPrivateEventVisibleCoversEveryEventKind reflects over BOTH
// WorkerStateUpdate.update and WorkerLiveCommand.command so every new variant
// must get an explicit scope rule in privateEventVisible.
func TestPrivateEventVisibleCoversEveryEventKind(t *testing.T) {
	t.Parallel()

	agentTab := &leapmuxv1.TabIdent{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	stateFixtures := map[protoreflect.Name]*leapmuxv1.WorkerStateUpdate{
		"bootstrap_complete": {Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
			BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{WorkerBootId: "boot-1"},
		}},
		"worker_identity": {Update: &leapmuxv1.WorkerStateUpdate_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentityState{Name: "GPU Box"},
		}},
		"agent_state": {Update: &leapmuxv1.WorkerStateUpdate_AgentState{
			AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a1", Title: "Agent"},
		}},
		"agent_removed": {Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{
			AgentRemoved: &leapmuxv1.AgentStateRemoved{AgentId: "a1"},
		}},
		"terminal_state": {Update: &leapmuxv1.WorkerStateUpdate_TerminalState{
			TerminalState: &leapmuxv1.TerminalStateLevel{TerminalId: "t1", Title: "Term"},
		}},
		"terminal_removed": {Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{
			TerminalRemoved: &leapmuxv1.TerminalStateRemoved{TerminalId: "t1"},
		}},
		"agent_controls": {Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
			AgentControls: &leapmuxv1.AgentControlsState{AgentId: "a1"},
		}},
		"tab_attention": {Update: &leapmuxv1.WorkerStateUpdate_TabAttention{
			TabAttention: &leapmuxv1.TabAttentionState{Tab: agentTab, AttentionSeq: 1},
		}},
		"git_repo": {Update: &leapmuxv1.WorkerStateUpdate_GitRepo{
			GitRepo: &leapmuxv1.GitRepoStateLevel{Toplevel: "/repo"},
		}},
		"side_chat_changed": {Update: &leapmuxv1.WorkerStateUpdate_SideChatChanged{
			SideChatChanged: &leapmuxv1.SideChatChanged{ChatId: "chat-1", WorkspaceId: "ws-1"},
		}},
		"review_changed": {Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{RepoRoot: "/repo", Branch: "feat"},
		}},
		"tab_payload_registered": {Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "i1", Payload: imagePayloadFor("agent-a", 42, 0, "screenshot")},
		}},
		"tab_payload_revoked": {Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "i1"},
		}},
		"tab_status_changed": {Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		}},
		"tab_tunnels_changed": {Update: &leapmuxv1.WorkerStateUpdate_TabTunnelsChanged{
			TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{Sessions: []*leapmuxv1.TabTunnelInfo{
				{SessionId: "s1", TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TargetAddr: "10.0.0.5", TargetPort: 5432},
			}},
		}},
		"ssh_hosts_changed": {Update: &leapmuxv1.WorkerStateUpdate_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: []*leapmuxv1.SshHost{
				{Id: "ssh-1", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
			}},
		}},
		"user_notification_cleared": {Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{
			UserNotificationCleared: &leapmuxv1.UserNotificationCleared{
				Id:          "n1",
				Destination: &leapmuxv1.NotificationDestination{Target: &leapmuxv1.NotificationDestination_WorkspaceId{WorkspaceId: "ws-1"}},
			},
		}},
		"tab_close_finished": {Update: &leapmuxv1.WorkerStateUpdate_TabCloseFinished{
			TabCloseFinished: &leapmuxv1.TabCloseFinished{
				Tab: agentTab, CloseId: "close-1",
				Outcome: &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED},
			},
		}},
		"artifact_revision_subscription_ready": {Update: &leapmuxv1.WorkerStateUpdate_ArtifactRevisionSubscriptionReady{
			ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{},
		}},
		"agent_input_queue_revision": {Update: &leapmuxv1.WorkerStateUpdate_AgentInputQueueRevision{
			AgentInputQueueRevision: &leapmuxv1.AgentInputQueueRevisionLevel{AgentId: "a1", Revision: 1},
		}},
		"usage_quota": {Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{
			UsageQuota: &leapmuxv1.UsageQuotaStateLevel{},
		}},
		"usage_live_activity": {Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{
			UsageLiveActivity: &leapmuxv1.UsageLiveActivityLevel{},
		}},
		"account_store": {Update: &leapmuxv1.WorkerStateUpdate_AccountStore{
			AccountStore: &leapmuxv1.AccountStoreLevel{Position: 1},
		}},
		"automation": {Update: &leapmuxv1.WorkerStateUpdate_Automation{
			Automation: &leapmuxv1.Automation{AutomationId: "automation"},
		}},
		"automation_removed": {Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{
			AutomationRemoved: &leapmuxv1.AutomationRemoved{AutomationId: "automation"},
		}},
		"automation_runs_changed": {Update: &leapmuxv1.WorkerStateUpdate_AutomationRunsChanged{
			AutomationRunsChanged: &leapmuxv1.AutomationRunsChanged{AutomationId: "automation"},
		}},
		"browser_profiles_changed": {Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{
			BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{},
		}},
		"notification_channels_changed": {Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{
			NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{},
		}},
		"agent_commands_revision": {Update: &leapmuxv1.WorkerStateUpdate_AgentCommandsRevision{
			AgentCommandsRevision: &leapmuxv1.AgentCommandsRevisionLevel{AgentId: "a1", Revision: 1},
		}},
	}
	cmdFixtures := map[protoreflect.Name]*leapmuxv1.WorkerLiveCommand{
		"quake_panel_command": {Command: &leapmuxv1.WorkerLiveCommand_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
				WorkingDir: testutil.NativeAbsPath("/repo"),
				Action:     leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE,
			},
		}},
		"user_notification": {Command: &leapmuxv1.WorkerLiveCommand_UserNotification{
			UserNotification: &leapmuxv1.UserNotification{
				Id: "n1", Title: "done",
				Destination: &leapmuxv1.NotificationDestination{Target: &leapmuxv1.NotificationDestination_Tab{Tab: agentTab}},
			},
		}},
		"tab_reveal_command": {Command: &leapmuxv1.WorkerLiveCommand_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: "t1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		}},
		"artifact_revisions_changed": {Command: &leapmuxv1.WorkerLiveCommand_ArtifactRevisionsChanged{
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactIds: []string{"artifact-1"}},
		}},
		"agent_turn_end": {Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{
			AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: "a1"},
		}},
		"agent_input_reply_changed": {Command: &leapmuxv1.WorkerLiveCommand_AgentInputReplyChanged{
			AgentInputReplyChanged: &leapmuxv1.AgentInputReplyEvent{AgentId: "a1"},
		}},
		"terminal_signal": {Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{
			TerminalSignal: &leapmuxv1.TerminalSignalEvent{TerminalId: "t1", Signal: &leapmuxv1.TerminalSignalEvent_Bell{Bell: &leapmuxv1.TerminalBell{}}},
		}},
		"automation_notice": {Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{
			AutomationNotice: &leapmuxv1.AutomationNotice{AutomationId: "automation"},
		}},
	}

	owner := userid.MustNew("u1")
	callers := map[string]channel.Caller{
		"every grantable scope": channel.NewCaller(owner, authscope.EveryGrantableScope()),
		"the unscoped grant":    channel.LocalAgentCaller(owner),
	}

	updateOneof := (&leapmuxv1.WorkerStateUpdate{}).ProtoReflect().Descriptor().Oneofs().ByName("update")
	require.NotNil(t, updateOneof)
	for i := range updateOneof.Fields().Len() {
		kind := updateOneof.Fields().Get(i)
		t.Run("state_"+string(kind.Name()), func(t *testing.T) {
			u, ok := stateFixtures[kind.Name()]
			require.Truef(t, ok, "state update %s has no fixture", kind.Name())
			evt := wrapStateUpdate(u)
			for name, caller := range callers {
				caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
				assert.Truef(t, privateEventVisible(caller, evt), "caller with %s must see state update %s", name, kind.Name())
			}
		})
	}
	cmdOneof := (&leapmuxv1.WorkerLiveCommand{}).ProtoReflect().Descriptor().Oneofs().ByName("command")
	require.NotNil(t, cmdOneof)
	for i := range cmdOneof.Fields().Len() {
		kind := cmdOneof.Fields().Get(i)
		t.Run("cmd_"+string(kind.Name()), func(t *testing.T) {
			c, ok := cmdFixtures[kind.Name()]
			require.Truef(t, ok, "live command %s has no fixture", kind.Name())
			evt := wrapLiveCommand(c)
			for name, caller := range callers {
				caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
				assert.Truef(t, privateEventVisible(caller, evt), "caller with %s must see command %s", name, kind.Name())
			}
		})
	}
}

// Only automation:read shows an Automation, its runs, and what happens to it. An agent has this scope.
func TestPrivateEventVisible_TheAutomations(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("u1")
	events := []*leapmuxv1.WorkerPrivateEvent{
		wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_Automation{Automation: &leapmuxv1.Automation{}}}),
		wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRemoved{}}),
		wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AutomationRunsChanged{}}),
		wrapLiveCommand(&leapmuxv1.WorkerLiveCommand{Command: &leapmuxv1.WorkerLiveCommand_AutomationNotice{}}),
	}
	reader, other := channel.NewCaller(owner, mustScopes("automation:read")), channel.NewCaller(owner, mustScopes("agent:read worker:read workspace:read"))
	for _, event := range events {
		assert.True(t, privateEventVisible(reader, event))
		assert.False(t, privateEventVisible(other, event))
	}
	assert.True(t, privateDomainAllowed(reader, automationsDomain))
	assert.False(t, privateDomainAllowed(other, automationsDomain))
}

// An app gets the levels of the tabs that it can read, and the outcomes of the closes
// that it can request, with only the scope of that kind of tab.
func TestEveryTabKindOpensTheEventDomainsOfItsScope(t *testing.T) {
	t.Parallel()
	callerWith := func(scope leapmuxv1.Scope) channel.Caller {
		return channel.NewCaller(userid.MustNew("u1"), authscope.MustNew(scope))
	}
	for ordinal := range leapmuxv1.TabType_name {
		tabType := leapmuxv1.TabType(ordinal)
		readScope, governed := tabTypeReadScope(tabType)
		if !governed {
			continue
		}
		reader := callerWith(readScope)
		assert.True(t, privateDomainAllowed(reader, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES), tabType)
		assert.True(t, privateDomainAllowed(reader, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS), tabType)
		if isPayloadTabType(tabType) {
			assert.True(t, privateDomainAllowed(reader, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS), tabType)
		}
		assert.True(t, privateDomainAllowed(callerWith(authscope.TabCloseScope(tabType)), leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES), tabType)
	}
	for scope, domains := range map[leapmuxv1.Scope][]leapmuxv1.WorkerStateDomain{
		leapmuxv1.Scope_SCOPE_TERMINAL_READ: {leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES},
		leapmuxv1.Scope_SCOPE_COMPUTER_READ: {leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES},
		leapmuxv1.Scope_SCOPE_WORKER_READ: {
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_STATUSES,
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_NOTIFICATIONS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES,
		},
	} {
		for _, domain := range domains {
			assert.False(t, privateDomainAllowed(callerWith(scope), domain), "%v %v", scope, domain)
		}
	}
}

func TestPrivateEventVisibleRefusesAnEventWithoutAKind(t *testing.T) {
	t.Parallel()

	everyScope := channel.LocalAgentCaller(userid.MustNew("u1"))
	assert.False(t, privateEventVisible(everyScope, &leapmuxv1.WorkerPrivateEvent{}))
	assert.False(t, privateEventVisible(everyScope, wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{})))
	assert.False(t, privateEventVisible(everyScope, wrapLiveCommand(&leapmuxv1.WorkerLiveCommand{})))
}

func TestPrivateEventVisibleRequiresWorkerReadForSshHostsChanged(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("u1")
	evt := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: []*leapmuxv1.SshHost{
				{Id: "ssh-1", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
			}},
		},
	})

	assert.True(t, privateEventVisible(channel.NewCaller(owner, mustScopes("worker:read")), evt))
	assert.False(t, privateEventVisible(channel.NewCaller(owner, mustScopes("workspace:read")), evt))
	assert.False(t, privateEventVisible(channel.NewCaller(owner, authscope.ScopeSet{}), evt))
}

func filePayloadFor(posixPath string) *leapmuxv1.TabPayload {
	return &leapmuxv1.TabPayload{
		WorkingDir: testutil.NativeAbsPath("/repo"),
		Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{
			FilePath: testutil.NativeAbsPath(posixPath),
		}},
	}
}

func imagePayloadFor(agentID string, seq int64, index int32, title string) *leapmuxv1.TabPayload {
	return &leapmuxv1.TabPayload{
		WorkingDir: testutil.NativeAbsPath("/repo"),
		Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{
			AgentId: agentID, Seq: seq, ImageIndex: index, Title: title,
		}},
	}
}

func mustScopes(tokens string) authscope.ScopeSet {
	set, err := authscope.Parse(tokens)
	if err != nil {
		panic(err)
	}
	return set
}

func TestArtifactPrivateEventsFilterBeforeOverflow(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	bus := NewPrivateEventsBus()
	bus.cmdBufSize = 1
	t.Cleanup(bus.Stop)
	owner := userid.MustNew("artifact-owner")
	direct := channel.NewCaller(owner, mustScopes("file:read artifact:read"))
	direct.ChannelLifetime = channel.NewChannelLifetime(ctx)
	fileOnly := channel.NewCaller(owner, mustScopes("file:read agent:read"))
	fileOnly.ChannelLifetime = direct.ChannelLifetime
	delegated := direct
	delegated.RelayWorkerID = "other-worker"
	releaseSnapshot := make(chan struct{})
	type subscription struct {
		ready  chan struct{}
		events chan *leapmuxv1.WorkerPrivateEvent
		done   chan error
	}
	start := func(caller channel.Caller) subscription {
		sub := subscription{
			ready: make(chan struct{}), events: make(chan *leapmuxv1.WorkerPrivateEvent, 8), done: make(chan error, 1),
		}
		go func() {
			sub.done <- bus.SnapshotAndSubscribe(ctx, owner,
				PrivateSubscribeOptions{
					Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
				},
				func(snapshotCtx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
					close(sub.ready)
					select {
					case <-releaseSnapshot:
					case <-snapshotCtx.Done():
					}
					return PrivateSnapshotResult{}, nil
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					if evt.GetStateUpdate().GetBootstrapComplete() != nil {
						return nil
					}
					sub.events <- evt
					return nil
				})
		}()
		select {
		case <-sub.ready:
		case <-ctx.Done():
			t.Fatal("subscriber did not reach its snapshot")
		}
		return sub
	}
	receive := func(sub subscription) *leapmuxv1.WorkerPrivateEvent {
		t.Helper()
		select {
		case event := <-sub.events:
			return event
		case err := <-sub.done:
			t.Fatalf("subscriber ended before reading the event: %v", err)
		case <-ctx.Done():
			t.Fatal("subscriber did not deliver the event")
		}
		return nil
	}
	authorized, readFiles, relayed := start(direct), start(fileOnly), start(delegated)
	bus.PublishTabPayloadRevoked(owner, "file-tab", leapmuxv1.TabType_TAB_TYPE_FILE)
	bus.PublishArtifactRevisionsChanged(owner, "", "private-family-1")
	bus.PublishArtifactRevisionsChanged(owner, "", "private-family-2")
	close(releaseSnapshot)
	select {
	case err := <-authorized.done:
		require.ErrorIs(t, err, errPrivateEventOverflow)
	case <-ctx.Done():
		t.Fatal("authorized subscriber did not report overflow")
	}
	for _, sub := range []subscription{readFiles, relayed} {
		require.Equal(t, "file-tab", receive(sub).GetStateUpdate().GetTabPayloadRevoked().GetTabId())
	}

	reconnected := start(direct)
	bus.PublishTabPayloadRevoked(owner, "viewer", leapmuxv1.TabType_TAB_TYPE_ARTIFACT)
	artifact := receive(reconnected).GetStateUpdate().GetTabPayloadRevoked()
	require.Equal(t, "viewer", artifact.GetTabId())
	require.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, artifact.GetTabType())
	bus.PublishTabPayloadRevoked(owner, "group-viewer", leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP)
	groupViewer := receive(reconnected).GetStateUpdate().GetTabPayloadRevoked()
	require.Equal(t, "group-viewer", groupViewer.GetTabId())
	require.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, groupViewer.GetTabType())
	bus.PublishTabPayloadRevoked(owner, "image-tab", leapmuxv1.TabType_TAB_TYPE_IMAGE)
	require.Equal(t, "image-tab", receive(reconnected).GetStateUpdate().GetTabPayloadRevoked().GetTabId())
	require.Equal(t, "image-tab", receive(relayed).GetStateUpdate().GetTabPayloadRevoked().GetTabId())
	require.Equal(t, "image-tab", receive(readFiles).GetStateUpdate().GetTabPayloadRevoked().GetTabId())
	bus.PublishTabPayloadRevoked(owner, "next-file", leapmuxv1.TabType_TAB_TYPE_FILE)
	require.Equal(t, "next-file", receive(readFiles).GetStateUpdate().GetTabPayloadRevoked().GetTabId())
}

func TestArtifactPrivateStreamSendsReadyAfterRegistrationAndRetriesOverflow(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	svc.PrivateEvents.cmdBufSize = 1
	address := publishViewerFixture(t, svc)
	owner := artifactTestCaller(t, svc)
	var created leapmuxv1.RegisterTabPayloadResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerCreation(creationIntent("stream-viewer"), address), &created)

	ctx := testutil.DeadlineContext(t)
	const method = leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure
	start := func(ctx context.Context, onStream func(*leapmuxv1.InnerStreamMessage)) (*testResponseWriter, <-chan struct{}) {
		written := newTestWriter()
		writer := &syncBroadcastInspectWriter{testResponseWriter: written, onStream: onStream}
		done := make(chan struct{})
		go func() {
			defer close(done)
			dispatcher.DispatchWith(ctx, owner, &leapmuxv1.InnerRpcRequest{Method: method}, writer)
		}()
		return written, done
	}
	ready, release := make(chan struct{}), make(chan struct{})
	written, done := start(ctx, func(frame *leapmuxv1.InnerStreamMessage) {
		var event leapmuxv1.WorkerPrivateEvent
		if !frame.GetEnd() && proto.Unmarshal(frame.GetPayload(), &event) == nil && event.GetStateUpdate().GetArtifactRevisionSubscriptionReady() != nil {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("the direct owner did not receive the readiness event")
	}
	require.True(t, svc.PrivateEvents.HasSubscribers(owner.UserID))
	svc.PrivateEvents.PublishArtifactRevisionsChanged(owner.UserID, "", address.GetRef().GetArtifactId())
	svc.PrivateEvents.PublishArtifactRevisionsChanged(owner.UserID, "", address.GetRef().GetArtifactId()+"-2")
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("overflow did not end the stream")
	}
	frames := written.streamsSnapshot()
	require.NotEmpty(t, frames)
	require.True(t, frames[len(frames)-1].GetEnd())
	require.EqualValues(t, codes.Unavailable, frames[len(frames)-1].GetError().GetCode())

	reconnectCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	written, done = start(reconnectCtx, func(frame *leapmuxv1.InnerStreamMessage) {
		var event leapmuxv1.WorkerPrivateEvent
		if !frame.GetEnd() && proto.Unmarshal(frame.GetPayload(), &event) == nil && event.GetStateUpdate().GetArtifactRevisionSubscriptionReady() != nil {
			cancel()
		}
	})
	<-done
	var bootstrapped []string
	for _, frame := range written.streamsSnapshot() {
		var event leapmuxv1.WorkerPrivateEvent
		require.NoError(t, proto.Unmarshal(frame.GetPayload(), &event))
		if registered := event.GetStateUpdate().GetTabPayloadRegistered(); registered != nil {
			bootstrapped = append(bootstrapped, registered.GetTabId())
			require.Equal(t, address.GetRef().GetRevisionId(), registered.GetPayload().GetArtifact().GetRef().GetRevisionId())
		}
	}
	require.Equal(t, []string{"stream-viewer"}, bootstrapped)
}

func TestPrivateBatchScope(t *testing.T) {
	t.Parallel()
	for _, filtered := range []bool{false, true} {
		t.Run(map[bool]string{true: "filter", false: "scope"}[filtered], func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			seedAgent(t, svc, "excluded")
			seedTerminal(t, svc, "eligible")
			caller := channel.Caller{UserID: userid.MustNew("user-1"), Scopes: mustScopes("worker:read terminal:read")}
			if filtered {
				caller.Scopes = mustScopes("worker:read terminal:read agent:read")
			}
			req := &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true, PriorityTabId: "excluded"}
			if filtered {
				req.AgentIds = []string{"different"}
			}
			events := privateBootstrapFrames(t, dispatcher, caller, req)
			found := false
			for _, evt := range events[:len(events)-1] {
				batch := evt.GetStateBatch()
				require.NotNil(t, batch)
				assert.Empty(t, batch.Catalogs)
				for _, u := range batch.Updates {
					assert.Nil(t, u.GetAgentState())
					assert.Nil(t, u.GetAgentControls())
					if u.GetTerminalState().GetTerminalId() == "eligible" {
						found = true
					}
				}
			}
			assert.True(t, found)
		})
	}
}

type privateBootstrapWriter struct {
	*testResponseWriter
	cancel context.CancelFunc
	events []*leapmuxv1.WorkerPrivateEvent
}

func (w *privateBootstrapWriter) SendStream(ctx context.Context, frame *leapmuxv1.InnerStreamMessage) error {
	if err := w.testResponseWriter.SendStream(ctx, frame); err != nil {
		return err
	}
	if frame.GetEnd() {
		return nil
	}
	var event leapmuxv1.WorkerPrivateEvent
	if err := proto.Unmarshal(frame.GetPayload(), &event); err != nil {
		return err
	}
	w.events = append(w.events, &event)
	// Cancellation before SendStream accepts the barrier invalidates its checkpoint.
	if event.GetStateUpdate().GetBootstrapComplete() != nil {
		w.cancel()
	}
	return nil
}

func privateBootstrapFrames(t *testing.T, dispatcher testRPCDispatcher, caller channel.Caller, req *leapmuxv1.WatchWorkerPrivateEventsRequest) []*leapmuxv1.WorkerPrivateEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	writer := &privateBootstrapWriter{testResponseWriter: newTestWriter(), cancel: cancel}
	dispatchTestRequest(dispatcher, ctx, caller, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, Payload: payload}, writer)
	events := writer.events
	require.NotEmpty(t, events)
	require.NotNil(t, events[len(events)-1].GetStateUpdate().GetBootstrapComplete())
	return events
}

func TestPrivatePayloadPermissions(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	owner := userid.MustNew("user-1")
	ctx := t.Context()
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{UserID: owner.String(), TabID: "file", Payload: filePayloadFor("/repo/file")}))
	read := func(grant string, wantIncomplete bool) {
		t.Helper()
		caller := channel.NewCaller(owner, mustScopes(grant))
		caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
		events := privateBootstrapFrames(t, dispatcher, caller, &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true, ClientId: "reader", PriorityTabId: "hidden"})
		var ids []string
		for _, e := range events {
			for _, u := range e.GetStateBatch().GetUpdates() {
				if r := u.GetTabPayloadRegistered(); r != nil {
					ids = append(ids, r.TabId)
				}
			}
		}
		assert.Equal(t, []string{"file"}, ids)
		barrier := events[len(events)-1].GetStateUpdate().GetBootstrapComplete()
		assert.Equal(t, wantIncomplete, barrier.PayloadsIncomplete)
		if wantIncomplete {
			assert.Empty(t, barrier.CheckpointId)
		} else {
			assert.NotEmpty(t, barrier.CheckpointId)
		}
	}
	const files = "worker:read file:read"
	read(files, false)
	putBrokenPayload(t, svc.Queries, "hidden", leapmuxv1.TabType_TAB_TYPE_BROWSER, []byte{0xff})
	read(files, false)
	read(files+" browser:read", true)
	putBrokenPayload(t, svc.Queries, "hidden", leapmuxv1.TabType_TAB_TYPE_BROWSER, mustMarshalFilePayload("/repo/wrong-kind", ""))
	read(files, false)
	read(files+" browser:read", true)
	putBrokenPayload(t, svc.Queries, "hidden", leapmuxv1.TabType_TAB_TYPE_FILE, mustMarshalFilePayload("", ""))
	read(files, true)
}
func TestPrivateEventVisibleWorkspaceReviewChangedBlocksAgents(t *testing.T) {
	t.Parallel()
	userGit := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("git:read")}
	agentGit := agentTabCaller("agent-1")
	agentGit.Scopes = mustScopes("git:read")

	wsChanged := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_ReviewChanged{
			ReviewChanged: &leapmuxv1.ReviewChanged{WorkspaceId: "ws-1"},
		},
	})
	assert.True(t, privateEventVisible(userGit, wsChanged), "user with git:read receives workspace ReviewChanged")
	assert.False(t, privateEventVisible(agentGit, wsChanged), "agent caller must never receive workspace ReviewChanged")
}

func TestPrivateEventVisibleSideChatChangedReachesOnlyTheUser(t *testing.T) {
	t.Parallel()
	user := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("agent:read")}
	userWithoutScope := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("git:read")}
	agentCaller := agentTabCaller("agent-1")
	agentCaller.Scopes = mustScopes("agent:read")

	changed := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_SideChatChanged{
		SideChatChanged: &leapmuxv1.SideChatChanged{ChatId: "chat-1"},
	}})
	assert.True(t, privateEventVisible(user, changed))
	assert.False(t, privateEventVisible(userWithoutScope, changed))
	assert.False(t, privateEventVisible(agentCaller, changed))
}

func TestPrivateEventVisible_BrowserProfilesDomainAndFiltering(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("user-1")
	liveLifetime := channel.NewChannelLifetime(t.Context())

	directWithRead := channel.NewCaller(owner, mustScopes("worker:read browser:read").Close())
	directWithRead.ChannelLifetime = liveLifetime
	directWithoutRead := channel.NewCaller(owner, mustScopes("worker:read agent:read file:read").Close())
	directWithoutRead.ChannelLifetime = liveLifetime
	nonLiveDirect := channel.NewCaller(owner, mustScopes("worker:read browser:read").Close())
	relayedWithRead := channel.NewCaller(owner, mustScopes("worker:read browser:read").Close())
	relayedWithRead.RelayWorkerID = "worker-2"
	relayedWithRead.ChannelLifetime = liveLifetime
	localIPCWithRead := channel.NewCaller(owner, mustScopes("worker:read browser:read").Close())
	localIPCWithRead.Origin = channel.CallerOriginLocalIPC

	evt := wrapStateUpdate(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{
			BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{},
		},
	})

	// Domain and event visibility require BOTH live direct owner AND browser:read.
	assert.True(t, privateDomainAllowed(directWithRead, browserProfilesDomain))
	assert.True(t, privateEventVisible(directWithRead, evt))
	for name, denied := range map[string]channel.Caller{
		"direct without browser:read": directWithoutRead,
		"non-live direct":             nonLiveDirect,
		"relayed with browser:read":   relayedWithRead,
		"local IPC with browser:read": localIPCWithRead,
	} {
		assert.False(t, privateDomainAllowed(denied, browserProfilesDomain), name)
		assert.False(t, privateEventVisible(denied, evt), name)
	}

	// Explicit subscription + snapshot filtering for WORKER_STATE_DOMAIN_BROWSER_PROFILES.
	svc, dispatcher, _ := setupTestService(t)
	domainReq := &leapmuxv1.WatchWorkerPrivateEventsRequest{
		BatchSnapshot: true,
		Domains:       []leapmuxv1.WorkerStateDomain{browserProfilesDomain},
	}
	countProfileChanges := func(events []*leapmuxv1.WorkerPrivateEvent) int {
		n := 0
		for _, e := range events {
			if e.GetStateUpdate().GetBrowserProfilesChanged() != nil {
				n++
			}
			for _, u := range e.GetStateBatch().GetUpdates() {
				if u.GetBrowserProfilesChanged() != nil {
					n++
				}
			}
		}
		return n
	}
	assert.Equal(t, 1, countProfileChanges(privateBootstrapFrames(t, dispatcher, directWithRead, domainReq)))
	domainPayload, err := proto.Marshal(domainReq)
	require.NoError(t, err)
	for name, denied := range map[string]channel.Caller{
		"direct without browser:read": directWithoutRead,
		"non-live direct":             nonLiveDirect,
		"relayed with browser:read":   relayedWithRead,
		"local IPC with browser:read": localIPCWithRead,
	} {
		w := newTestWriter()
		dispatchTestRequest(dispatcher, t.Context(), denied, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
			Payload: domainPayload,
		}, w)
		assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, browserProfilesDomain.String(), name)
	}

	// Default unfiltered snapshot includes BrowserProfilesChanged only for the live direct owner with browser:read.
	defaultReq := &leapmuxv1.WatchWorkerPrivateEventsRequest{BatchSnapshot: true}
	assert.Equal(t, 1, countProfileChanges(privateBootstrapFrames(t, dispatcher, directWithRead, defaultReq)))
	assert.Zero(t, countProfileChanges(privateBootstrapFrames(t, dispatcher, directWithoutRead, defaultReq)))
	assert.Zero(t, countProfileChanges(privateBootstrapFrames(t, dispatcher, nonLiveDirect, defaultReq)))
	assert.Zero(t, countProfileChanges(privateBootstrapFrames(t, dispatcher, relayedWithRead, defaultReq)))
	assert.Zero(t, countProfileChanges(privateBootstrapFrames(t, dispatcher, localIPCWithRead, defaultReq)))

	// Buffered replay during SnapshotAndSubscribe filters BrowserProfilesChanged per caller.
	runReplay := func(caller channel.Caller) int {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		snapStarted := make(chan struct{})
		releaseSnap := make(chan struct{})
		count := 0
		done := make(chan error, 1)
		go func() {
			done <- svc.PrivateEvents.SnapshotAndSubscribe(ctx, owner,
				PrivateSubscribeOptions{
					Domains: map[leapmuxv1.WorkerStateDomain]bool{
						browserProfilesDomain: true,
						leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO: true,
					},
					Visible: func(e *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, e) },
				},
				func(_ context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
					close(snapStarted)
					<-releaseSnap
					return PrivateSnapshotResult{}, nil
				},
				func(_ context.Context, e *leapmuxv1.WorkerPrivateEvent) error {
					if e.GetStateUpdate().GetBrowserProfilesChanged() != nil {
						count++
					}
					if e.GetStateUpdate().GetWorkerIdentity() != nil {
						cancel()
					}
					return nil
				})
		}()
		<-snapStarted
		svc.publishBrowserProfilesChanged(owner)
		svc.PrivateEvents.PublishState(owner, workerIdentityStateUpdate("Box", "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED))
		close(releaseSnap)
		require.NoError(t, <-done)
		return count
	}
	assert.Equal(t, 1, runReplay(directWithRead))
	assert.Zero(t, runReplay(directWithoutRead))
	assert.Zero(t, runReplay(relayedWithRead))
	assert.Zero(t, runReplay(localIPCWithRead))
}
