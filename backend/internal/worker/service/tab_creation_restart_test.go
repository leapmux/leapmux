package service

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/layout"
	hubservice "github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

type recoveryPublicationHub struct {
	store       store.Store
	broadcaster *syncbus.MemoryBroadcaster
	engine      *layout.Engine
	owner       userid.UserID
	workerID    string
	workspaceID string
}

func newRecoveryPublicationHub(t *testing.T) *recoveryPublicationHub {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "recovery-owner")
	ownerUID := userid.MustNew(owner.ID)
	worker := storetest.SeedWorker(t, st, owner.ID)
	workspace := id.Generate()
	require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
		ID:          workspace,
		OwnerUserID: ownerUID,
		SealedMeta:  sealtest.WorkspaceMeta(t, ownerUID.String(), workspace, "Recovery"),
		RootNodeID:  "root",
	}))
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID:      ownerUID,
		NodeID:      "root",
		WorkspaceID: workspace,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, hubservice.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	return &recoveryPublicationHub{
		store:       st,
		broadcaster: broadcaster,
		engine:      engine,
		owner:       ownerUID,
		workerID:    worker.ID,
		workspaceID: workspace,
	}
}

func (h *recoveryPublicationHub) tabs(t *testing.T) map[string]*leapmuxv1.LayoutTabRecord {
	t.Helper()
	snap, err := h.engine.GetSnapshot(t.Context(), h.owner, []string{h.workspaceID})
	require.NoError(t, err)
	out := make(map[string]*leapmuxv1.LayoutTabRecord, len(snap.GetTabs()))
	for _, tab := range snap.GetTabs() {
		out[tab.GetTab().GetTabId()] = tab
	}
	return out
}

func (h *recoveryPublicationHub) intent(id string) *leapmuxv1.TabCreation {
	return &leapmuxv1.TabCreation{TabId: id, Placement: &leapmuxv1.TabPlacement{WorkspaceId: h.workspaceID, Destination: &leapmuxv1.TabPlacement_TileId{TileId: "root"}, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST}}
}

func (h *recoveryPublicationHub) config(database *sql.DB, directory string) Config {
	return Config{DB: database, WorkerID: h.workerID, SeedRegisteredBy: h.owner.String(), HomeDir: directory, DataDir: directory,
		APITimeout: 30 * time.Second, AgentStartupTimeout: 30 * time.Second,
		PublishTab: func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return h.engine.PublishTab(ctx, h.owner, h.workerID, request, nil)
		},
		ResolveTabPublication: func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			return h.engine.ResolveTabPublication(ctx, h.owner, h.workerID, request)
		},
		CheckTabRetirement: func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			return h.engine.CheckTabRetirement(ctx, h.owner, h.workerID, tabs)
		},
		CancelTabPublication: func(ctx context.Context, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return h.engine.CancelTabPublication(ctx, h.owner, h.workerID, request, mode)
		},
	}
}

// newRecoveryService builds fresh managers and registries over a supplied database.
// No runtime state from an earlier Service can satisfy its recovery checks.
func newRecoveryService(t *testing.T, cfg Config) (*Service, *channel.Dispatcher) {
	t.Helper()
	cfg.Send = func(*leapmuxv1.ConnectRequest) error { return nil }
	cfg.Channels = channel.NewManager("worker-test", nil, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, channel.SendFunc(cfg.Send), nil, 0, 0)
	cfg.Agents = agent.NewManager(testRegistry, nil)
	cfg.Terminals = terminal.NewManager()
	svc := New(cfg)
	svc.ControlIPC = &fakeRemoteIPC{}
	dispatcher := channel.NewDispatcher()
	RegisterAll(dispatcher, svc)
	t.Cleanup(func() {
		dispatcher.CloseAdmission()
		svc.PrivateEvents.Stop()
		svc.Shutdown()
		cfg.Channels.CloseAll()
		require.True(t, dispatcher.WaitHandlers(30*time.Second), "recovery fixture handlers did not join")
	})
	return svc, dispatcher
}

func openRecoveryDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	database, err := workerdb.Open(path, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	return database
}

func recoveryCreationRequest(t *testing.T, kind leapmuxv1.TabType, intent *leapmuxv1.TabCreation, directory string) (string, proto.Message) {
	t.Helper()
	method, request := creationRequestForTest(t, kind, intent.GetTabId(), directory)
	switch request := request.(type) {
	case *leapmuxv1.OpenAgentRequest:
		request.Creation = intent
	case *leapmuxv1.OpenTerminalRequest:
		request.Target = &leapmuxv1.OpenTerminalRequest_Creation{Creation: intent}
	case *leapmuxv1.RegisterTabPayloadRequest:
		request.Creation = intent
		request.Payload.WorkingDir = directory
	default:
		t.Fatal("unsupported request in recovery fixture")
	}
	return method, request
}

func dispatchRecoveryRequest(ctx context.Context, svc *Service, dispatcher *channel.Dispatcher, method string, request proto.Message, writer channel.ResponseWriter) {
	payload, err := proto.Marshal(request)
	if err != nil {
		panic(err)
	}
	dispatcher.DispatchWith(ctx, channel.NewCaller(svc.RegisteredBy(), authscope.NonAdminGrant()), &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, writer)
}

func TestCreationRestart_RecoversALostHubAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			hub := newRecoveryPublicationHub(t)
			directory := t.TempDir()
			path := filepath.Join(directory, "worker.db")
			oldDatabase := openRecoveryDatabase(t, path)
			cfg := hub.config(oldDatabase, directory)
			committed := make(chan struct{})
			var once sync.Once
			cfg.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				response, err := hub.engine.PublishTab(ctx, hub.owner, hub.workerID, request, nil)
				if err != nil || response.GetPublished() == nil {
					return response, err
				}
				once.Do(func() { close(committed) })
				return nil, errors.New("the committed acknowledgement was lost")
			}
			oldService, oldDispatcher := newRecoveryService(t, cfg)
			defer oldService.Shutdown()
			oldStarts := failCreationProcessStarts(oldService)
			id := "lost-ack-" + kind.String()
			method, request := recoveryCreationRequest(t, kind, hub.intent(id), directory)
			caller := channel.NewCaller(hub.owner, authscope.NonAdminGrant())
			if open, ok := request.(*leapmuxv1.OpenAgentRequest); ok {
				createSenderAgent(t, oldService)
				caller = channel.LocalAgentCaller(hub.owner)
				caller.SourceTabID, caller.Agents = senderAgentID, []channel.CallingAgent{claudeAgent(senderAgentID)}
				open.InitialMessage = new("Review the diff")
			}
			if kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
				caller.Agents = []channel.CallingAgent{claudeAgent(senderAgentID)}
			}
			payload, err := proto.Marshal(request)
			require.NoError(t, err)
			writer, done := newTestWriter(), make(chan struct{})
			go func() {
				defer close(done)
				oldDispatcher.DispatchWith(t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, writer)
			}()
			ctx := creationOutcomeContext(t)
			select {
			case <-committed:
			case <-done:
				t.Fatalf("creation ended before a Hub commit: %v", writer.rejections())
			case <-ctx.Done():
				t.Fatal("Hub publication did not commit")
			}
			beforeTab, err := hub.store.Layout().GetTab(ctx, hub.owner, id)
			require.NoError(t, err)
			var initialID string
			if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
				queue, err := oldService.InputQueue.Snapshot(ctx, id)
				require.NoError(t, err)
				require.Len(t, queue.Items, 1, "the message must be durable before the Worker receives the publication acknowledgement")
				assert.Equal(t, "Review the diff", queue.Items[0].TextPreview)
				assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE, queue.Items[0].Kind)
				assert.Equal(t, &inputqueue.AgentSender{TabID: senderAgentID, Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, queue.Items[0].Sender)
				initialID = queue.Items[0].ID
			}
			oldService.Shutdown()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("the old creator did not stop")
			}
			require.Len(t, writer.rejections(), 1)
			assert.NotEqual(t, int32(codes.Aborted), writer.rejections()[0].code)
			assert.Zero(t, oldStarts.Load())
			require.NoError(t, oldDatabase.Close())
			freshDatabase := openRecoveryDatabase(t, path)
			fresh, freshDispatcher := newRecoveryService(t, hub.config(freshDatabase, directory))
			defer fresh.Shutdown()
			starts := failCreationProcessStarts(fresh)
			ipc := newSpawnRecorder()
			fresh.ControlIPC = ipc
			require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
			fresh.AgentStartup.WaitForInFlight()
			fresh.TerminalStartup.WaitForInFlight()
			row, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
			require.NoError(t, err)
			assert.Equal(t, creationCommitted, row.State)
			assert.Zero(t, len(row.RequestPayload))
			assert.Zero(t, len(row.RuntimePayload))
			assert.Len(t, hub.tabs(t), 1)
			receipt, err := hub.store.WorkerTabPublications().Get(ctx, store.WorkerTabPublicationKey{UserID: hub.owner, WorkerID: hub.workerID, TabID: id})
			require.NoError(t, err)
			assert.NotEmpty(t, receipt.ResponsePayload)
			afterTab, err := hub.store.Layout().GetTab(ctx, hub.owner, id)
			require.NoError(t, err)
			assert.Equal(t, beforeTab.UpdatedRev, afterTab.UpdatedRev, "recovery reuses the receipt without a second canonical creation")
			if kind == leapmuxv1.TabType_TAB_TYPE_AGENT || kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
				assert.Equal(t, int32(1), starts.Load())
			} else {
				assert.Zero(t, starts.Load())
			}
			switch kind {
			case leapmuxv1.TabType_TAB_TYPE_AGENT:
				resource, err := fresh.Queries.GetAgentByID(ctx, id)
				require.NoError(t, err)
				assert.False(t, resource.ClosedAt.Valid)

				retry := newTestWriter()
				dispatchRecoveryRequest(ctx, fresh, freshDispatcher, method, request, retry)
				require.Empty(t, retry.rejections())
				require.Len(t, retry.responsesSnapshot(), 1)
				for _, replacement := range []*string{nil, new("Review a different diff")} {
					changed := proto.CloneOf(request.(*leapmuxv1.OpenAgentRequest))
					changed.InitialMessage = replacement
					result := newTestWriter()
					dispatchRecoveryRequest(ctx, fresh, freshDispatcher, method, changed, result)
					require.Len(t, result.rejections(), 1)
					assert.EqualValues(t, codes.FailedPrecondition, result.rejections()[0].code)
				}
				queue, err := fresh.InputQueue.Snapshot(ctx, id)
				require.NoError(t, err)
				require.Len(t, queue.Items, 1)
				assert.Equal(t, initialID, queue.Items[0].ID)
				assert.Equal(t, "Review the diff", queue.Items[0].TextPreview)
				assert.Equal(t, &inputqueue.AgentSender{TabID: senderAgentID, Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, queue.Items[0].Sender,
					"the recovered message keeps its sender")
			case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
				resource, err := fresh.Queries.GetTerminal(ctx, id)
				require.NoError(t, err)
				assert.False(t, resource.ClosedAt.Valid)
				assert.Equal(t, caller.Agents, ipc.terminals[id], "the recovered terminal still acts for the agent that opened it")
			default:
				_, err := fresh.TabPayloads.Get(ctx, hub.owner.String(), id)
				assert.NoError(t, err)
			}
		})
	}
}

type recoveryCreationSeed struct {
	request     proto.Message
	publication *leapmuxv1.TabPublication
	runtime     creationRuntime
	write       func(context.Context, *db.Queries, *sql.Tx) error
	state       int64
}

func seedRecoveryCreation(t *testing.T, svc *Service, seed recoveryCreationSeed) *creationOperation {
	t.Helper()
	hash, err := tabcreation.Fingerprint(seed.request)
	require.NoError(t, err)
	op := &creationOperation{coordinator: svc.creations, caller: channel.NewCaller(svc.RegisteredBy(), authscope.NonAdminGrant()), request: seed.request, publication: seed.publication, hash: hash}
	require.NoError(t, op.persist(seed.runtime, seed.write))
	switch seed.state {
	case creationPending:
	case creationPublished:
		response, err := svc.PublishTab(t.Context(), seed.publication)
		require.NoError(t, err)
		require.NotNil(t, response.GetPublished())
		payload, err := proto.Marshal(response)
		require.NoError(t, err)
		changed, err := svc.Queries.PublishTabCreation(t.Context(), db.PublishTabCreationParams{State: creationPublished, PublicationResult: payload, UserID: op.key().owner, WorkerID: svc.WorkerID, TabID: op.key().tabID, State_2: creationPending})
		require.NoError(t, err)
		require.Equal(t, int64(1), changed)
	default:
		t.Fatal("a recovery fixture requires PENDING or PUBLISHED")
	}
	return op
}

func TestCreationRestart_RestoresTheCurrentAgentSessionAndSettings(t *testing.T) {
	t.Parallel()
	for _, state := range []int64{creationPending, creationPublished} {
		for _, session := range []struct{ label, established, pending, expected string }{
			{"established", "current-native-session", "older-pending-session", "current-native-session"},
			{"pending", "", "current-pending-session", "current-pending-session"},
			{"cleared", "", "", ""},
		} {
			t.Run(leapmuxv1.TabCreationState(state).String()+"/"+session.label, func(t *testing.T) {
				t.Parallel()
				hub := newRecoveryPublicationHub(t)
				directory := t.TempDir()
				path := filepath.Join(directory, "worker.db")
				oldDatabase := openRecoveryDatabase(t, path)
				oldService, _ := newRecoveryService(t, hub.config(oldDatabase, directory))
				defer oldService.Shutdown()
				intent := hub.intent("current-agent")
				_, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, intent, directory)
				runtime := &agentCreationRuntime{Startup: creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}}, Session: agent.ResumeSession("stale-runtime-session"), Options: OptionMap{agent.OptionIDModel: "stale-model"}, DefaultedIDs: map[string]bool{agent.OptionIDModel: true, "retired-axis": true}}
				seedRecoveryCreation(t, oldService, recoveryCreationSeed{request: request, publication: &leapmuxv1.TabPublication{Creation: intent, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, runtime: runtime, state: state,
					write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
						return q.CreateAgent(ctx, db.CreateAgentParams{ID: intent.TabId, WorkingDir: directory, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Options: marshalOptions(runtime.Options), Resumed: 1, PendingResumeSessionID: "stale-runtime-session"})
					},
				})
				current := OptionMap{agent.OptionIDModel: "recovered-custom-model", agent.OptionIDPermissionMode: "bypassPermissions"}
				_, err := oldDatabase.ExecContext(t.Context(), `UPDATE agents SET agent_session_id = ?, pending_resume_session_id = ?, options = ? WHERE id = ?`, session.established, session.pending, marshalOptions(current), intent.TabId)
				require.NoError(t, err)
				oldService.Shutdown()
				require.NoError(t, oldDatabase.Close())
				freshDatabase := openRecoveryDatabase(t, path)
				fresh, _ := newRecoveryService(t, hub.config(freshDatabase, directory))
				defer fresh.Shutdown()
				captured := make(chan agent.Options, 2)
				var starts atomic.Int32
				fresh.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
					starts.Add(1)
					opts.Options = maps.Clone(opts.Options)
					opts.NewSessionDefaultOptionIDs = maps.Clone(opts.NewSessionDefaultOptionIDs)
					select {
					case captured <- opts:
					default:
					}
					return nil, errors.New("the test captures recovered startup")
				}
				ctx := creationOutcomeContext(t)
				require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
				var opts agent.Options
				select {
				case opts = <-captured:
				case <-ctx.Done():
					t.Fatal("recovery did not start the agent")
				}
				fresh.AgentStartup.WaitForInFlight()
				assert.Equal(t, session.expected, opts.Session.ResumeID())
				assert.Equal(t, current[agent.OptionIDModel], opts.Options[agent.OptionIDModel])
				assert.Equal(t, current[agent.OptionIDPermissionMode], opts.Options[agent.OptionIDPermissionMode])
				assert.False(t, opts.NewSessionDefaultOptionIDs[agent.OptionIDModel], "an explicit current model must not retain the old default marker")
				assert.NotContains(t, opts.NewSessionDefaultOptionIDs, "retired-axis")
				require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
				assert.Equal(t, int32(1), starts.Load(), "completed recovery must not launch again")
				row, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: intent.TabId})
				require.NoError(t, err)
				assert.Equal(t, creationCommitted, row.State)
				assert.Zero(t, len(row.RuntimePayload))
			})
		}
	}
}

func TestCreationRestart_RestoresTheCurrentTerminalDimensions(t *testing.T) {
	t.Parallel()
	for _, state := range []int64{creationPending, creationPublished} {
		t.Run(leapmuxv1.TabCreationState(state).String(), func(t *testing.T) {
			t.Parallel()
			hub := newRecoveryPublicationHub(t)
			directory := t.TempDir()
			path := filepath.Join(directory, "worker.db")
			oldDatabase := openRecoveryDatabase(t, path)
			oldService, _ := newRecoveryService(t, hub.config(oldDatabase, directory))
			defer oldService.Shutdown()
			intent := hub.intent("current-terminal")
			_, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, intent, directory)
			runtime := &terminalCreationRuntime{Startup: creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}}, Options: terminalCreationOptions{ID: intent.TabId, WorkingDir: directory, Shell: testutil.TestShell(), Cols: 80, Rows: 25}, Title: "Saved terminal"}
			seedRecoveryCreation(t, oldService, recoveryCreationSeed{request: request, publication: &leapmuxv1.TabPublication{Creation: intent, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, runtime: runtime, state: state,
				write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
					return q.CreateTerminal(ctx, db.CreateTerminalParams{ID: intent.TabId, WorkingDir: directory, Shell: runtime.Options.Shell, Title: runtime.Title, Cols: 117, Rows: 53, Screen: []byte{}})
				},
			})
			oldService.Shutdown()
			require.NoError(t, oldDatabase.Close())
			freshDatabase := openRecoveryDatabase(t, path)
			fresh, _ := newRecoveryService(t, hub.config(freshDatabase, directory))
			defer fresh.Shutdown()
			captured := make(chan terminal.Options, 2)
			var starts atomic.Int32
			fresh.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
				starts.Add(1)
				select {
				case captured <- opts:
				default:
				}
				return errors.New("the test captures recovered terminal startup")
			}
			ctx := creationOutcomeContext(t)
			require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
			var opts terminal.Options
			select {
			case opts = <-captured:
			case <-ctx.Done():
				t.Fatal("recovery did not start the terminal")
			}
			fresh.TerminalStartup.WaitForInFlight()
			assert.Equal(t, uint16(117), opts.Cols)
			assert.Equal(t, uint16(53), opts.Rows)
			require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
			assert.Equal(t, int32(1), starts.Load())
			row, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: intent.TabId})
			require.NoError(t, err)
			assert.Equal(t, creationCommitted, row.State)
		})
	}
}

func TestCreationRestartDoesNotReleaseAClaimedTerminalCommandAgain(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "worker.db")
	oldDatabase := openRecoveryDatabase(t, path)
	oldService, _ := newRecoveryService(t, hub.config(oldDatabase, directory))
	defer oldService.Shutdown()

	intent := hub.intent("claimed-terminal-command")
	_, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, intent, directory)
	const command = "printf once"
	request.(*leapmuxv1.OpenTerminalRequest).InitialCommand = command
	runtime := &terminalCreationRuntime{
		Startup: creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}},
		Options: terminalCreationOptions{
			ID: intent.TabId, WorkingDir: directory, Shell: testutil.TestShell(), Cols: 80, Rows: 25,
			InitialCommand: command,
		},
		Title: "Terminal with claimed command",
	}
	operation := seedRecoveryCreation(t, oldService, recoveryCreationSeed{
		request: request, publication: &leapmuxv1.TabPublication{Creation: intent, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		runtime: runtime, state: creationPublished,
		write: func(ctx context.Context, queries *db.Queries, _ *sql.Tx) error {
			return queries.CreateTerminal(ctx, db.CreateTerminalParams{
				ID: intent.TabId, WorkingDir: directory, Shell: runtime.Options.Shell,
				Title: runtime.Title, Cols: 80, Rows: 25, Screen: []byte{},
			})
		},
	})
	oldService.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "reassigned-owner"})
	require.Error(t, operation.releaseTerminalInitialCommand(t.Context(), func() error {
		t.Error("a retired owner cannot expose the payload")
		return nil
	}), "a retired owner cannot release the command")
	oldService.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: hub.owner.String()})
	claimed, err := oldService.Queries.ClaimTerminalInitialCommand(t.Context(), db.ClaimTerminalInitialCommandParams{
		UserID: hub.owner.String(), WorkerID: oldService.WorkerID, TabID: intent.TabId,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), PublishedState: creationPublished,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), claimed, "the earlier launch persisted a release before the restart")
	repeated, err := oldService.Queries.ClaimTerminalInitialCommand(t.Context(), db.ClaimTerminalInitialCommandParams{
		UserID: hub.owner.String(), WorkerID: oldService.WorkerID, TabID: intent.TabId,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), PublishedState: creationPublished,
	})
	require.NoError(t, err)
	assert.Zero(t, repeated, "one creation can claim its command only once")
	oldService.Shutdown()
	require.NoError(t, oldDatabase.Close())

	freshDatabase := openRecoveryDatabase(t, path)
	fresh, _ := newRecoveryService(t, hub.config(freshDatabase, directory))
	defer fresh.Shutdown()
	var launches atomic.Int32
	fresh.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		launches.Add(1)
		return errors.New("the terminal startup was invoked")
	}
	ctx := creationOutcomeContext(t)
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	fresh.TerminalStartup.WaitForInFlight()
	assert.Zero(t, launches.Load(), "recovery cannot launch a claimed command")
	row, err := fresh.Queries.GetTerminal(ctx, intent.TabId)
	require.NoError(t, err)
	assert.Contains(t, row.StartupError, "cannot verify whether the initial command ran")
}

func publishRecoveryParent(t *testing.T, h *recoveryPublicationHub, id string) {
	t.Helper()
	receipt, err := h.engine.PublishTab(t.Context(), h.owner, h.workerID, &leapmuxv1.TabPublication{
		Creation: h.intent(id), TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL,
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, receipt.GetPublished())
}

func TestCreationRestart_ReusesChildPlacementAndCapturedAuthority(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	publishRecoveryParent(t, hub, "original-parent")
	publishRecoveryParent(t, hub, "other-parent")
	origin := storetest.SeedWorker(t, hub.store, hub.owner.String()).ID
	directory := t.TempDir()
	path := filepath.Join(directory, "child-replay.db")
	ctx := creationOutcomeContext(t)
	allowed := func(_ context.Context, _ store.Store, workers ...string) (bool, error) {
		return len(workers) == 2 && workers[0] == hub.workerID && workers[1] == hub.workerID, nil
	}
	intent := hub.intent("recover-child")
	intent.Placement.ParentTabId = "original-parent"
	method, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_FILE, intent, directory)
	wire, err := proto.Marshal(request)
	require.NoError(t, err)

	oldDatabase := openRecoveryDatabase(t, path)
	cfg := hub.config(oldDatabase, directory)
	committed := make(chan *leapmuxv1.TabPublication, 1)
	cfg.PublishTab = func(ctx context.Context, descriptor *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		if descriptor.GetInitiatingWorkerId() != origin {
			return nil, errors.New("publication lost the requesting Worker's authority")
		}
		response, err := hub.engine.PublishTab(ctx, hub.owner, hub.workerID, descriptor, allowed)
		if err != nil || response.GetPublished() == nil {
			return response, err
		}
		committed <- proto.CloneOf(descriptor)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	old, oldDispatcher := newRecoveryService(t, cfg)
	defer old.Shutdown()
	caller := channel.NewCaller(hub.owner, authscope.NonAdminGrant())
	caller.InitiatingWorkerID = origin
	first := make(chan struct{})
	go func() {
		defer close(first)
		oldDispatcher.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: wire}, newTestWriter())
	}()
	var descriptor *leapmuxv1.TabPublication
	select {
	case descriptor = <-committed:
	case <-ctx.Done():
		t.Fatal("the old Worker did not publish the child before losing its reply")
	}
	key := db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: intent.GetTabId()}
	saved, err := old.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	originalBytes, err := proto.Marshal(descriptor)
	require.NoError(t, err)
	assert.Equal(t, originalBytes, saved.PublicationPayload)
	assert.Equal(t, "original-parent", descriptor.GetCreation().GetPlacement().GetParentTabId())
	assert.Equal(t, origin, descriptor.GetInitiatingWorkerId())
	old.Shutdown()
	<-first
	require.NoError(t, oldDatabase.Close())

	newDatabase := openRecoveryDatabase(t, path)
	freshCfg := hub.config(newDatabase, directory)
	publishing := make(chan *leapmuxv1.TabPublication, 1)
	captured := make(chan struct{})
	release := sync.OnceFunc(func() { close(captured) })
	defer release()
	var publications atomic.Int32
	freshCfg.PublishTab = func(ctx context.Context, descriptor *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publications.Add(1)
		publishing <- proto.CloneOf(descriptor)
		select {
		case <-captured:
			return hub.engine.PublishTab(ctx, hub.owner, hub.workerID, descriptor, allowed)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fresh, freshDispatcher := newRecoveryService(t, freshCfg)
	reply, replayed := newTestWriter(), make(chan struct{})
	go func() {
		defer close(replayed)
		// Authentication now arrives through a direct channel with no stamped
		// initiating Worker. The saved publication must still use the old origin.
		dispatchRecoveryRequest(ctx, fresh, freshDispatcher, method, request, reply)
	}()
	select {
	case resumed := <-publishing:
		assert.True(t, proto.Equal(descriptor, resumed))
	case <-ctx.Done():
		t.Fatal("the incoming retry did not reach saved publication")
	}
	recovery := make(chan error, 1)
	go func() { recovery <- fresh.ResolvePendingTabCreations(ctx) }()
	release()
	select {
	case <-replayed:
	case <-ctx.Done():
		t.Fatal("the incoming retry did not finish")
	}
	require.NoError(t, <-recovery)
	require.Empty(t, reply.rejections())
	require.Len(t, reply.responsesSnapshot(), 1)
	result := &leapmuxv1.RegisterTabPayloadResponse{}
	require.NoError(t, proto.Unmarshal(reply.responsesSnapshot()[0].GetPayload(), result))
	assert.Equal(t, "original-parent", result.GetPublication().GetParentTabId())
	changed := proto.CloneOf(request.(*leapmuxv1.RegisterTabPayloadRequest))
	changed.Creation.Placement.ParentTabId = "other-parent"
	rejected := newTestWriter()
	dispatchRecoveryRequest(ctx, fresh, freshDispatcher, method, changed, rejected)
	require.Len(t, rejected.rejections(), 1)
	assert.EqualValues(t, codes.FailedPrecondition, rejected.rejections()[0].code)
	row, err := fresh.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, originalBytes, row.PublicationPayload)
	assert.Equal(t, creationCommitted, row.State)
	assert.EqualValues(t, 1, publications.Load())
	assert.Len(t, hub.tabs(t), 3, "the replay must leave exactly one new child")
}

func TestCreationRestart_FencesPayloadLostBeforeFirstPublish(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "missing-file.db"))
	cfg := hub.config(database, directory)
	var publications atomic.Int32
	cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publications.Add(1)
		return nil, errors.New("the missing resource must never reach publication")
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	const id = "missing-file"
	_, err := database.ExecContext(t.Context(), `CREATE TRIGGER lose_creation_payload AFTER INSERT ON tab_creations
		BEGIN DELETE FROM worker_tab_payloads WHERE user_id = NEW.user_id AND tab_id = NEW.tab_id; END`)
	require.NoError(t, err)
	method, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_FILE, hub.intent(id), directory)
	writer := newTestWriter()
	ctx := creationOutcomeContext(t)
	dispatchRecoveryRequest(ctx, svc, dispatcher, method, request, writer)
	require.Len(t, writer.rejections(), 1)
	assert.EqualValues(t, codes.Aborted, writer.rejections()[0].code)
	require.NoError(t, svc.ResolvePendingTabCreations(ctx))
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.Equal(t, int64(cancelLost), row.CancelMode.Int64)
	assert.Zero(t, publications.Load())
	assert.Empty(t, hub.tabs(t))
	retry := newTestWriter()
	dispatchRecoveryRequest(ctx, svc, dispatcher, method, request, retry)
	require.Len(t, retry.rejections(), 1)
	assert.EqualValues(t, codes.Aborted, retry.rejections()[0].code)
}

func TestCreationRestart_FencesImageLostWhileResumedPublishReplyIsHeld(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "missing-image.db")
	oldDatabase := openRecoveryDatabase(t, path)
	oldConfig := hub.config(oldDatabase, directory)
	publish := oldConfig.PublishTab
	committed := make(chan struct{})
	oldConfig.PublishTab = func(ctx context.Context, descriptor *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		result, err := publish(ctx, descriptor)
		if err == nil && result.GetPublished() != nil {
			close(committed)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return result, err
	}
	old, oldDispatcher := newRecoveryService(t, oldConfig)
	defer old.Shutdown()
	const id = "resumed-image"
	method, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_IMAGE, hub.intent(id), directory)
	ctx := creationOutcomeContext(t)
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		dispatchRecoveryRequest(ctx, old, oldDispatcher, method, request, newTestWriter())
	}()
	select {
	case <-committed:
	case <-ctx.Done():
		t.Fatal("the initial publication did not commit")
	}
	old.Shutdown()
	<-oldDone
	require.NoError(t, oldDatabase.Close())

	cfg := hub.config(openRecoveryDatabase(t, path), directory)
	publishResumed := cfg.PublishTab
	published := make(chan struct{})
	reply := make(chan struct{})
	release := sync.OnceFunc(func() { close(reply) })
	defer release()
	cfg.PublishTab = func(ctx context.Context, descriptor *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		receipt, err := publishResumed(ctx, descriptor)
		if err == nil && receipt.GetPublished() != nil {
			close(published)
			select {
			case <-reply:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return receipt, err
	}
	fresh, freshDispatcher := newRecoveryService(t, cfg)
	recovered := make(chan error, 1)
	go func() { recovered <- fresh.ResolvePendingTabCreations(ctx) }()
	select {
	case <-published:
	case <-ctx.Done():
		t.Fatal("the resumed publication did not reach its held committed reply")
	}
	affected, err := fresh.Queries.DeleteWorkerTabPayload(ctx, db.DeleteWorkerTabPayloadParams{UserID: hub.owner.String(), TabID: id})
	require.NoError(t, err)
	rows, err := affected.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	release()
	select {
	case err := <-recovered:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the lost resource did not converge")
	}
	row, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.Equal(t, int64(cancelLost), row.CancelMode.Int64)
	_, err = fresh.TabPayloads.Get(ctx, hub.owner.String(), id)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	retry := newTestWriter()
	dispatchRecoveryRequest(ctx, fresh, freshDispatcher, method, request, retry)
	require.Len(t, retry.rejections(), 1)
	assert.EqualValues(t, codes.Aborted, retry.rejections()[0].code)
}

func TestCreationRecovery_LiveLostStartupReleasesItsClaimForIndependentCleanup(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "lost-live-agent.db"))
	cfg := hub.config(database, directory)
	cancelPublication := cfg.CancelTabPublication
	var attempts atomic.Int32
	cfg.CancelTabPublication = func(ctx context.Context, descriptor *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		assert.Equal(t, cancelLost, mode)
		outcome, err := cancelPublication(ctx, descriptor, mode)
		if err == nil && attempts.Add(1) == 1 {
			return 0, errors.New("the committed lost-resource fence reply was lost")
		}
		return outcome, err
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	const id = "lost-live-agent"
	starting := make(chan struct{})
	started := make(chan struct{})
	release := sync.OnceFunc(func() { close(started) })
	defer release()
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		close(starting)
		<-started
		return nil, errors.New("the test released the startup after row retirement")
	}
	ctx := creationOutcomeContext(t)
	method, request := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, hub.intent(id), directory)
	reply := newTestWriter()
	dispatchRecoveryRequest(ctx, svc, dispatcher, method, request, reply)
	require.Empty(t, reply.rejections())
	select {
	case <-starting:
	case <-ctx.Done():
		t.Fatal("the live Agent did not reach its held startup")
	}
	done := svc.AgentStartup.creationCheckpointDone(id)
	require.NotNil(t, done)
	_, err := svc.Queries.CloseAgent(ctx, id)
	require.NoError(t, err)
	release()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the startup checkpoint waited for its own lost-resource cleanup")
	}
	require.NoError(t, svc.ResolvePendingTabCreations(ctx))
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: id})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.Equal(t, int64(cancelLost), row.CancelMode.Int64)
	assert.EqualValues(t, 2, attempts.Load())
}
