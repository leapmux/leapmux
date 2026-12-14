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

// TestPrivateEventFixturesStateAKindOnEveryHost pins the precondition every
// case below depends on, against the SAME tabPayloadType the code under test
// calls: each fixture payload must state a kind on the running host.
//
// privateEventVisible fails closed on a payload it cannot classify, so a
// fixture the host rejects makes a visibility assertion fail while reporting
// the scope gate -- the behavior the test exists to pin and the one part of it
// that is correct. This case reports the fixture instead.
func TestPrivateEventFixturesStateAKindOnEveryHost(t *testing.T) {
	t.Parallel()

	fileKind, err := tabPayloadType(filePayloadFor("/repo/a.txt"))
	require.NoErrorf(t, err, "the FILE fixture must state a kind on %s", runtime.GOOS)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_FILE, fileKind)

	imageKind, err := tabPayloadType(imagePayloadFor("agent-a", 42, 0, "mcp__playwright__screenshot"))
	require.NoErrorf(t, err, "the IMAGE fixture must state a kind on %s", runtime.GOOS)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_IMAGE, imageKind)
}

// A tab rename's title is exactly what the agent:read / terminal:read scopes
// govern, and the private-events bus multiplexes those renames beside the
// file-tab events. A caller granted file:read alone must keep the file-tab
// events and hear nothing about agents or terminals it holds no scope to read
// -- the same partition WatchEvents applies to its sections.
func TestPrivateEventVisibleRestrictsRenamesByTabKind(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}

	agentRename := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabRenamed{
		TabRenamed: &leapmuxv1.TabRenamed{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Title: "secret title"},
	}}
	terminalRename := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabRenamed{
		TabRenamed: &leapmuxv1.TabRenamed{TabId: "t1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, Title: "secret title"},
	}}
	fileEvent := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
		TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
	}}

	assert.False(t, privateEventVisible(fileOnly, agentRename),
		"a file:read caller must not read agent tab titles")
	assert.False(t, privateEventVisible(fileOnly, terminalRename),
		"a file:read caller must not read terminal tab titles")
	assert.True(t, privateEventVisible(fileOnly, fileEvent),
		"file-tab events ride the stream's own floor")

	assert.True(t, privateEventVisible(agentAndFile, agentRename),
		"an agent:read caller reads agent tab titles")
}

// An IMAGE payload states an agent id, a message seq and a tool-derived title.
// Those are facts about a transcript, which is what agent:read governs -- and
// file:read does not imply it (contracts/scopes.json gives SCOPE_FILE_READ only
// SCOPE_WORKER_READ). The stream is gated on file:read alone, so without a
// per-kind gate every IMAGE row of the bootstrap replay told a file:read-only
// caller which agents exist and which messages the user opened.
func TestPrivateEventVisibleRestrictsImagePayloadsByAgentScope(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}

	imageEvent := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
		TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
			TabId:   "i1",
			Payload: imagePayloadFor("agent-a", 42, 0, "mcp__playwright__screenshot"),
		},
	}}
	fileEvent := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
		TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
	}}

	assert.False(t, privateEventVisible(fileOnly, imageEvent),
		"a file:read caller must not learn an image tab's agent, seq or title")
	assert.True(t, privateEventVisible(agentAndFile, imageEvent),
		"an agent:read caller reads image payloads")
	assert.True(t, privateEventVisible(fileOnly, fileEvent),
		"a FILE payload still rides the stream's own file:read floor")
}

// A QuakePanelCommand spans the TERMINAL kind and nothing else: it gives a
// working DIRECTORY, and acting on it puts a shell in front of the user. It
// used to give an AGENT id and so needed agent:read as well -- there is no
// agent id on this wire any more, and a directory is already terminal data that
// every TerminalInfo a terminal:read caller receives carries.
func TestPrivateEventVisibleRequiresTerminalReadForQuakeCommands(t *testing.T) {
	t.Parallel()
	workerOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read")}
	terminalOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read terminal:read")}
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	agentOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read")}
	terminalAndFile := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read terminal:read")}

	quake := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_QuakePanelCommand{
		QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
			WorkingDir: "/repo",
			Action:     leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE,
		},
	}}

	assert.False(t, privateEventVisible(workerOnly, quake),
		"worker:read alone must not receive quake panel commands")
	assert.False(t, privateEventVisible(terminalOnly, quake),
		"terminal:read without file:read must not receive quake panel working_dir")
	assert.False(t, privateEventVisible(fileOnly, quake),
		"a file:read caller must not be asked to reveal a shell it cannot read")
	assert.False(t, privateEventVisible(agentOnly, quake),
		"agent:read alone must not open a shell the caller cannot read")
	assert.True(t, privateEventVisible(terminalAndFile, quake),
		"terminal:read + file:read may receive quake panel commands")
}

// A payload this binary cannot parse states no kind, so it states no scope
// either. Failing closed is the only answer that cannot leak: the alternative
// hands an unknown future payload to whichever caller happens to be listening.
func TestPrivateEventVisibleRefusesAnUndecodablePayload(t *testing.T) {
	t.Parallel()
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	everything := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read agent:read terminal:read")}

	noKind := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
		TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "x1", Payload: &leapmuxv1.TabPayload{}},
	}}

	assert.False(t, privateEventVisible(fileOnly, noKind))
	assert.False(t, privateEventVisible(everything, noKind),
		"a payload with no kind is withheld from every caller, not just an unprivileged one")
}

// The revoke event carries a bare tab id and no payload, so it states nothing
// about an agent and needs no per-kind gate. It must keep flowing, or a peer
// that closed an image tab would leave a phantom on every other client.
func TestPrivateEventVisiblePassesRevocations(t *testing.T) {
	t.Parallel()
	workerOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("worker:read")}
	fileOnly := channel.Caller{UserID: userid.MustNew("u1"), Scopes: mustScopes("file:read")}
	artifactOnly := channel.NewCaller(userid.MustNew("u1"), mustScopes("artifact:read").Close())
	artifactOnly.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	revokedUnspecified := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRevoked{
		TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "i1"},
	}}
	revokedFile := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRevoked{
		TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "f1", TabType: leapmuxv1.TabType_TAB_TYPE_FILE},
	}}
	revokedArtifact := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRevoked{
		TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
	}}
	fileReg := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
		TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "f1", Payload: filePayloadFor("/repo/a.txt")},
	}}

	assert.False(t, privateEventVisible(workerOnly, revokedUnspecified))
	assert.False(t, privateEventVisible(workerOnly, revokedFile))
	assert.False(t, privateEventVisible(workerOnly, fileReg))
	assert.False(t, privateEventVisible(artifactOnly, fileReg))
	assert.False(t, privateEventVisible(artifactOnly, revokedFile))
	assert.True(t, privateEventVisible(fileOnly, revokedUnspecified))
	assert.True(t, privateEventVisible(fileOnly, revokedFile))
	assert.True(t, privateEventVisible(artifactOnly, revokedArtifact))
}

// privateEventVisible fails closed on a kind without a case, so a kind that the
// event oneof gains reaches no caller until it gets a rule. The test reads the
// kinds from the descriptor of the oneof and needs a fixture for each, which a
// caller with every scope must see. A new kind therefore fails here until it
// has a fixture and a case.
func TestPrivateEventVisibleCoversEveryEventKind(t *testing.T) {
	t.Parallel()

	agentTab := &leapmuxv1.TabIdent{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	fixtures := map[protoreflect.Name]*leapmuxv1.WorkerPrivateEvent{
		"tab_renamed": {Event: &leapmuxv1.WorkerPrivateEvent_TabRenamed{
			TabRenamed: &leapmuxv1.TabRenamed{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Title: "title"},
		}},
		"tab_payload_registered": {Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{TabId: "i1", Payload: imagePayloadFor("agent-a", 42, 0, "screenshot")},
		}},
		"tab_payload_revoked": {Event: &leapmuxv1.WorkerPrivateEvent_TabPayloadRevoked{
			TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: "i1"},
		}},
		"quake_panel_command": {Event: &leapmuxv1.WorkerPrivateEvent_QuakePanelCommand{
			QuakePanelCommand: &leapmuxv1.QuakePanelCommand{
				WorkingDir: testutil.NativeAbsPath("/repo"),
				Action:     leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE,
			},
		}},
		"user_notification": {Event: &leapmuxv1.WorkerPrivateEvent_UserNotification{
			UserNotification: &leapmuxv1.UserNotification{
				Id: "n1", Title: "done",
				Destination: &leapmuxv1.NotificationDestination{Target: &leapmuxv1.NotificationDestination_Tab{Tab: agentTab}},
			},
		}},
		"tab_reveal_command": {Event: &leapmuxv1.WorkerPrivateEvent_TabRevealCommand{
			TabRevealCommand: &leapmuxv1.TabRevealCommand{TabId: "t1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		}},
		"tab_status_changed": {Event: &leapmuxv1.WorkerPrivateEvent_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		}},
		"user_notification_cleared": {Event: &leapmuxv1.WorkerPrivateEvent_UserNotificationCleared{
			UserNotificationCleared: &leapmuxv1.UserNotificationCleared{
				Id:          "n1",
				Destination: &leapmuxv1.NotificationDestination{Target: &leapmuxv1.NotificationDestination_WorkspaceId{WorkspaceId: "ws-1"}},
			},
		}},
		"tab_tunnels_changed": {Event: &leapmuxv1.WorkerPrivateEvent_TabTunnelsChanged{
			TabTunnelsChanged: &leapmuxv1.TabTunnelsChanged{Sessions: []*leapmuxv1.TabTunnelInfo{
				{SessionId: "s1", TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TargetAddr: "10.0.0.5", TargetPort: 5432},
			}},
		}},
		"ssh_hosts_changed": {Event: &leapmuxv1.WorkerPrivateEvent_SshHostsChanged{
			SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: []*leapmuxv1.SshHost{
				{Id: "ssh-1", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
			}},
		}},
		"artifact_revisions_changed": {Event: &leapmuxv1.WorkerPrivateEvent_ArtifactRevisionsChanged{
			ArtifactRevisionsChanged: &leapmuxv1.ArtifactRevisionsChanged{ArtifactId: "artifact-1"},
		}},
		"artifact_revision_subscription_ready": {Event: &leapmuxv1.WorkerPrivateEvent_ArtifactRevisionSubscriptionReady{
			ArtifactRevisionSubscriptionReady: &leapmuxv1.ArtifactRevisionSubscriptionReady{},
		}},
		"tab_close_finished": {Event: &leapmuxv1.WorkerPrivateEvent_TabCloseFinished{
			TabCloseFinished: &leapmuxv1.TabCloseFinished{
				Tab: agentTab, CloseId: "close-1",
				Outcome: &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED},
			},
		}},
		"worker_renamed": {Event: &leapmuxv1.WorkerPrivateEvent_WorkerRenamed{
			WorkerRenamed: &leapmuxv1.WorkerRenamed{Name: "GPU Box"},
		}},
	}
	owner := userid.MustNew("u1")
	callers := map[string]channel.Caller{
		"every grantable scope": channel.NewCaller(owner, authscope.EveryGrantableScope()),
		"the unscoped grant":    channel.LocalAgentCaller(owner),
	}

	kinds := (&leapmuxv1.WorkerPrivateEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("event")
	require.NotNil(t, kinds, "WorkerPrivateEvent must keep its event oneof")
	for i := range kinds.Fields().Len() {
		kind := kinds.Fields().Get(i)
		t.Run(string(kind.Name()), func(t *testing.T) {
			evt, ok := fixtures[kind.Name()]
			require.Truef(t, ok, "the %s kind has no fixture: give it a case in privateEventVisible and a fixture here", kind.Name())
			set := evt.ProtoReflect().WhichOneof(kinds)
			require.NotNil(t, set, "the fixture of %s states no kind", kind.Name())
			require.Equal(t, kind.Name(), set.Name(), "the fixture of %s states another kind", kind.Name())
			for name, caller := range callers {
				caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
				assert.Truef(t, privateEventVisible(caller, evt), "a caller with %s must see the %s kind", name, kind.Name())
			}
		})
	}
	for name := range fixtures {
		assert.NotNilf(t, kinds.Fields().ByName(name), "the fixture %s is not a kind of the event oneof", name)
	}
}

// An event that states no kind comes from a bug, and no caller sees it.
func TestPrivateEventVisibleRefusesAnEventWithoutAKind(t *testing.T) {
	t.Parallel()

	everyScope := channel.LocalAgentCaller(userid.MustNew("u1"))
	assert.False(t, privateEventVisible(everyScope, &leapmuxv1.WorkerPrivateEvent{}))
}

func TestPrivateEventVisibleRequiresWorkerReadForSshHostsChanged(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("u1")
	evt := &leapmuxv1.WorkerPrivateEvent{Event: &leapmuxv1.WorkerPrivateEvent_SshHostsChanged{
		SshHostsChanged: &leapmuxv1.SshHostsChanged{Hosts: []*leapmuxv1.SshHost{
			{Id: "ssh-1", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
		}},
	}}

	assert.True(t, privateEventVisible(channel.NewCaller(owner, mustScopes("worker:read")), evt),
		"a worker:read caller sees SshHostsChanged")
	assert.False(t, privateEventVisible(channel.NewCaller(owner, mustScopes("workspace:read")), evt),
		"workspace:read does not imply worker:read and must not see SshHostsChanged")
	assert.False(t, privateEventVisible(channel.NewCaller(owner, authscope.ScopeSet{}), evt),
		"an empty grant must not see SshHostsChanged")
}

// filePayloadFor builds a FILE payload from a POSIX-style path literal.
//
// The literal goes through testutil.NativeAbsPath because privateEventVisible
// reaches tabPayloadType, which asks filepath.IsAbs whether the file_path is
// absolute. That question is platform-specific: "/repo/a.txt" is NOT absolute
// on Windows, so a raw literal makes tabPayloadType fail closed and every
// assertion below that expects a visible FILE event fails there for a reason
// none of them is about. TestPrivateEventFixturesStateAKindOnEveryHost pins it.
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
	bus.bufSize = 1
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
			ready: make(chan struct{}), events: make(chan *leapmuxv1.WorkerPrivateEvent, 4), done: make(chan error, 1),
		}
		go func() {
			sub.done <- bus.SnapshotAndSubscribe(ctx, owner,
				func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
				func(snapshotCtx context.Context, _ userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
					close(sub.ready)
					select {
					case <-releaseSnapshot:
					case <-snapshotCtx.Done():
					}
					return nil
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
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
	bus.PublishArtifactRevisionsChanged(owner, "private-family")
	close(releaseSnapshot)
	select {
	case err := <-authorized.done:
		require.ErrorIs(t, err, errPrivateEventOverflow)
	case <-ctx.Done():
		t.Fatal("authorized subscriber did not report overflow")
	}
	for _, sub := range []subscription{readFiles, relayed} {
		require.Equal(t, "file-tab", receive(sub).GetTabPayloadRevoked().GetTabId())
	}

	// The new authorized subscription catches up after the typed overflow.
	reconnected := start(direct)
	bus.PublishTabPayloadRevoked(owner, "viewer", leapmuxv1.TabType_TAB_TYPE_ARTIFACT)
	artifact := receive(reconnected).GetTabPayloadRevoked()
	require.Equal(t, "viewer", artifact.GetTabId())
	require.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, artifact.GetTabType())
	bus.PublishTabPayloadRevoked(owner, "image-tab", leapmuxv1.TabType_TAB_TYPE_IMAGE)
	require.Equal(t, "image-tab", receive(reconnected).GetTabPayloadRevoked().GetTabId())
	require.Equal(t, "image-tab", receive(relayed).GetTabPayloadRevoked().GetTabId())
	require.Equal(t, "image-tab", receive(readFiles).GetTabPayloadRevoked().GetTabId())
	bus.PublishTabPayloadRevoked(owner, "next-file", leapmuxv1.TabType_TAB_TYPE_FILE)
	require.Equal(t, "next-file", receive(readFiles).GetTabPayloadRevoked().GetTabId())
}

func TestArtifactPrivateStreamSendsReadyAfterRegistrationAndRetriesOverflow(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	svc.PrivateEvents.bufSize = 1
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
		if !frame.GetEnd() && proto.Unmarshal(frame.GetPayload(), &event) == nil && event.GetArtifactRevisionSubscriptionReady() != nil {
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
	svc.PrivateEvents.PublishTabPayloadRevoked(owner.UserID, "other-file", leapmuxv1.TabType_TAB_TYPE_FILE)
	svc.PrivateEvents.PublishArtifactRevisionsChanged(owner.UserID, address.GetRef().GetArtifactId())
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
	reconnected := make(chan struct{})
	written, done = start(reconnectCtx, func(frame *leapmuxv1.InnerStreamMessage) {
		var event leapmuxv1.WorkerPrivateEvent
		if !frame.GetEnd() && proto.Unmarshal(frame.GetPayload(), &event) == nil && event.GetArtifactRevisionSubscriptionReady() != nil {
			close(reconnected)
			cancel()
		}
	})
	select {
	case <-reconnected:
	case <-ctx.Done():
		t.Fatal("the replacement stream did not receive readiness")
	}
	<-done
	var bootstrapped []string
	for _, frame := range written.streamsSnapshot() {
		var event leapmuxv1.WorkerPrivateEvent
		require.NoError(t, proto.Unmarshal(frame.GetPayload(), &event))
		if registered := event.GetTabPayloadRegistered(); registered != nil {
			bootstrapped = append(bootstrapped, registered.GetTabId())
			require.Equal(t, address.GetRef().GetRevisionId(), registered.GetPayload().GetArtifact().GetRef().GetRevisionId())
		}
	}
	require.Equal(t, []string{"stream-viewer"}, bootstrapped)
}
