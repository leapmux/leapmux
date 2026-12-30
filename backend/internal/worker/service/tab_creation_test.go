package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/util/pathutil"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func creationIntent(tabID string) *leapmuxv1.TabCreation {
	return &leapmuxv1.TabCreation{TabId: tabID, Placement: &leapmuxv1.TabPlacement{WorkspaceId: "workspace", Destination: &leapmuxv1.TabPlacement_TileId{TileId: "tile"}, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST}}
}
func TestTabCreation_PreservesEveryResourceWhilePublicationWaits(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE} {
		t.Run(kind.String(), func(t *testing.T) {
			svc, dispatcher, _ := setupTestService(t)
			defer drainAllInFlight(svc)
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, errors.New("test prevents agent startup")
			}
			svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
				return errors.New("test prevents terminal startup")
			}
			entered := make(chan struct{})
			var enteredOnce sync.Once
			release := make(chan struct{})
			svc.PublishTab = func(ctx context.Context, r *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				require.Equal(t, "pending", r.GetCreation().GetTabId())
				enteredOnce.Do(func() { close(entered) })
				select {
				case <-release:
					return fixturePublishTab(ctx, r)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			workingDir := t.TempDir()
			method, request := creationRequestForTest(t, kind, "pending", workingDir)
			writer := newTestWriter()
			done := make(chan struct{})
			go func() { defer close(done); dispatch(dispatcher, method, request, writer) }()
			released := false
			defer func() {
				if !released {
					close(release)
				}
				<-done
			}()
			select {
			case <-entered:
			case <-time.After(30 * time.Second):
				t.Fatal("creation never reached Hub publication")
			}
			assert.Empty(t, writer.responsesSnapshot(), "unary success requires a Hub commit")
			creation, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "pending"})
			require.NoError(t, err)
			var envelope struct {
				Runtime  map[string]any
				Scopes   []leapmuxv1.Scope
				Unscoped bool
			}
			require.NoError(t, json.Unmarshal(creation.RuntimePayload, &envelope))
			require.NotNil(t, envelope.Runtime)
			assert.Equal(t, authscope.UnscopedGrant().Scopes(), envelope.Scopes)
			assert.True(t, envelope.Unscoped)

			clock := time.Now()
			logs := &reconcilerLog{}
			reconciler := NewOrphanReconciler(svc.Queries, func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
				return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: "user-1"}, nil
			}, OrphanReconcilerOptions{Now: func() time.Time { return clock }, BeginTabReconciliation: svc.BeginTabReconciliation, ResumeAgents: ignoreAgentResume, Logger: logs.logger()})
			require.False(t, reconciler.reconcileOnce(t.Context()))
			clock = clock.Add(11 * time.Second)
			require.False(t, reconciler.reconcileOnce(t.Context()), "a protected creation prevents convergence")
			assert.Empty(t, logs.recorded(), "a protected creation closes nothing, so no pass reports a closure")
			switch kind {
			case leapmuxv1.TabType_TAB_TYPE_AGENT:
				row, err := svc.Queries.GetAgentByID(t.Context(), "pending")
				require.NoError(t, err)
				assert.False(t, row.ClosedAt.Valid)
				assert.Equal(t, "workspace", row.WorkspaceID, "a new agent knows the workspace of its placement")
			case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
				row, err := svc.Queries.GetTerminal(t.Context(), "pending")
				require.NoError(t, err)
				assert.False(t, row.ClosedAt.Valid)
			default:
				_, err := svc.TabPayloads.Get(t.Context(), "user-1", "pending")
				require.NoError(t, err)
			}
			close(release)
			released = true
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("creation did not return after Hub publication")
			}
			require.Empty(t, writer.rejections())
			require.Len(t, writer.responsesSnapshot(), 1)
			repeated := newTestWriter()
			dispatch(dispatcher, method, request, repeated)
			require.Empty(t, repeated.rejections())
			require.Len(t, repeated.responsesSnapshot(), 1)
		})
	}
}

func TestTabCreation_ReplaysASharedRequestOnceAndRejectsAnAlteredRequest(t *testing.T) {
	t.Parallel()
	generated := id.Generate()
	require.Regexp(t, `^[A-Za-z0-9]{48}$`, generated)
	svc, dispatcher, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	startupFailure := errors.New("test prevents agent startup")
	var startupCount atomic.Int32
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		startupCount.Add(1)
		return nil, startupFailure
	}
	var publishCount atomic.Int32
	svc.PublishTab = func(ctx context.Context, r *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publishCount.Add(1)
		return fixturePublishTab(ctx, r)
	}
	workingDir := t.TempDir()
	request := &leapmuxv1.OpenAgentRequest{
		Creation: creationIntent(generated),
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:     workingDir,
			AdditionalDirs: []string{pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir())},
		}, InitialMessage: new("Inspect both folders"),
	}
	first := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, first)
	require.Empty(t, first.rejections())
	require.Len(t, first.responsesSnapshot(), 1)
	firstResult := &leapmuxv1.OpenAgentResponse{}
	require.NoError(t, proto.Unmarshal(first.responsesSnapshot()[0].GetPayload(), firstResult))
	require.NotNil(t, firstResult.GetPublication())
	assert.Equal(t, generated, firstResult.GetPublication().GetTab().GetTabId())
	assert.Equal(t, generated, firstResult.GetAgent().GetId())
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, firstResult.GetAgent().GetStatus())
	assert.Equal(t, int32(1), publishCount.Load(), "the first dispatch publishes once")
	// Finish startup before replay so the response must reflect the new agent state.
	svc.AgentStartup.WaitForInFlight()
	_, err := svc.Queries.GetAgentByID(t.Context(), generated)
	require.NoError(t, err, "one resource exists for the generated ID")
	second := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request, second)
	require.Empty(t, second.rejections())
	require.Len(t, second.responsesSnapshot(), 1)
	secondResult := &leapmuxv1.OpenAgentResponse{}
	require.NoError(t, proto.Unmarshal(second.responsesSnapshot()[0].GetPayload(), secondResult))
	assert.True(t, proto.Equal(firstResult.GetPublication(), secondResult.GetPublication()), "the repeated dispatch replays the saved publication receipt")
	assert.Equal(t, generated, secondResult.GetAgent().GetId(), "the replay returns the original agent")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, secondResult.GetAgent().GetStatus())
	assert.Contains(t, secondResult.GetAgent().GetStartupError(), startupFailure.Error())
	assert.Equal(t, int32(1), startupCount.Load(), "the repeated dispatch starts no second process")
	assert.Equal(t, int32(1), publishCount.Load(), "the repeated dispatch publishes no second tab")
	storedAgentIDs, err := svc.Queries.ListAllAgentIDs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{generated}, storedAgentIDs, "the repeated dispatch stores no second agent")
	altered := proto.CloneOf(request)
	altered.Launch.AdditionalDirs[0], altered.Launch.AdditionalDirs[1] = altered.Launch.AdditionalDirs[1], altered.Launch.AdditionalDirs[0]
	alteredWriter := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, altered, alteredWriter)
	rejection := requireRejection(t, alteredWriter, codes.FailedPrecondition)
	assert.Contains(t, rejection.message, "different creation request")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, rejection.reason)
	assert.EqualValues(t, 1, startupCount.Load())
	assert.EqualValues(t, 1, publishCount.Load())
	queue, err := svc.InputQueue.Snapshot(t.Context(), generated)
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, request.GetInitialMessage(), queue.Items[0].TextPreview)
	assert.Equal(t, request.Launch.AdditionalDirs, secondResult.GetAgent().GetAdditionalDirs())
}

func TestTabCreation_PreservesTerminalResizeAcrossPublication(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		publicationEntered := make(chan struct{})
		releasePublication := make(chan struct{})
		svc.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			close(publicationEntered)
			select {
			case <-releasePublication:
				return fixturePublishTab(ctx, request)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		started := make(chan terminal.Options, 1)
		svc.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
			started <- opts
			return errors.New("test prevents terminal startup")
		}
		writer := newTestWriter()
		openDone := make(chan struct{})
		go func() {
			defer close(openDone)
			dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{Target: &leapmuxv1.OpenTerminalRequest_Creation{Creation: creationIntent("resize")}, WorkingDir: t.TempDir(), Cols: 80, Rows: 25}, writer)
		}()
		released := false
		defer func() {
			if !released {
				close(releasePublication)
			}
			<-openDone
		}()
		<-publicationEntered
		resize := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{TerminalId: "resize", Cols: 117, Rows: 53}, resize)
		require.Empty(t, resize.rejections())
		close(releasePublication)
		released = true
		<-openDone
		require.Empty(t, writer.rejections())
		opts := <-started
		assert.Equal(t, uint16(117), opts.Cols, "startup must use the resize accepted during publication")
		assert.Equal(t, uint16(53), opts.Rows, "startup must retain both accepted dimensions")
	})
}

func testProcessCreation(kind leapmuxv1.TabType, id, workingDir string) (string, proto.Message) {
	if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
		return leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{Creation: creationIntent(id), Launch: &leapmuxv1.AgentLaunch{WorkingDir: workingDir}}
	}
	return leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{Target: &leapmuxv1.OpenTerminalRequest_Creation{Creation: creationIntent(id)}, WorkingDir: workingDir, Cols: 80, Rows: 25}
}

func TestTabCreation_RetainsRecoveryUntilStartupFailureIsDurable(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, _ := setupTestService(t)
				table := "agents"
				if kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
					table = "terminals"
				}
				_, err := svc.DB.ExecContext(t.Context(), "CREATE TRIGGER refuse_startup_error BEFORE UPDATE OF startup_error ON "+table+" WHEN NEW.startup_error <> '' BEGIN SELECT RAISE(FAIL, 'test refuses startup error writes'); END")
				require.NoError(t, err)
				defer func() {
					_, _ = svc.DB.ExecContext(t.Context(), "DROP TRIGGER IF EXISTS refuse_startup_error")
					drainAllInFlight(svc)
				}()
				attempted := make(chan struct{})
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					close(attempted)
					return nil, errors.New("provider startup failed")
				}
				svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
					close(attempted)
					return errors.New("shell startup failed")
				}
				method, request := testProcessCreation(kind, "failure", t.TempDir())
				writer := newTestWriter()
				dispatch(dispatcher, method, request, writer)
				require.Empty(t, writer.rejections())
				<-attempted
				synctest.Wait()
				key := db.GetTabCreationParams{UserID: "user-1", WorkerID: "worker-1", TabID: "failure"}
				row, err := svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				assert.Equal(t, creationPublished, row.State, "completion must wait for a durable startup outcome")
				assert.NotEmpty(t, row.RuntimePayload, "failed persistence must retain recovery inputs")
				_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_startup_error")
				require.NoError(t, err)
				drainAllInFlight(svc)
				row, err = svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				assert.Equal(t, creationCommitted, row.State)
				assert.Empty(t, row.RuntimePayload)
				if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
					resource, err := svc.Queries.GetAgentByID(t.Context(), "failure")
					require.NoError(t, err)
					assert.Equal(t, "provider startup failed", resource.StartupError)
				} else {
					resource, err := svc.Queries.GetTerminal(t.Context(), "failure")
					require.NoError(t, err)
					assert.Equal(t, "shell startup failed", resource.StartupError)
				}
			})
		})
	}
}

func TestTabCreation_DoesNotApplyStaleActiveArchiveObservation(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, _ := setupTestService(t)
				defer drainAllInFlight(svc)
				var archived atomic.Bool
				var first atomic.Bool
				var starts atomic.Int32
				entered := make(chan struct{})
				release := make(chan struct{})
				svc.ResolveTabPublication = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
					observedArchived := archived.Load()
					if first.CompareAndSwap(false, true) {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					result, err := fixtureResolveTabPublication(ctx, request)
					if observedArchived {
						result.ArchiveState = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
					}
					return result, err
				}
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					starts.Add(1)
					return nil, errors.New("test prevents agent startup")
				}
				svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
					starts.Add(1)
					return errors.New("test prevents shell startup")
				}
				method, request := testProcessCreation(kind, "archived", t.TempDir())
				writer := newTestWriter()
				done := make(chan struct{})
				go func() { defer close(done); dispatch(dispatcher, method, request, writer) }()
				released := false
				defer func() {
					if !released {
						close(release)
					}
					<-done
				}()
				<-entered
				_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, userid.MustNew("user-1"), []*leapmuxv1.TabIdent{{TabType: kind, TabId: "archived"}})
				require.NoError(t, err)
				archived.Store(true)
				close(release)
				released = true
				<-done
				require.Empty(t, writer.rejections())
				synctest.Wait()
				assert.Zero(t, starts.Load(), "a delayed ACTIVE response must not start an archived resource")
				if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
					row, err := svc.Queries.GetAgentByID(t.Context(), "archived")
					require.NoError(t, err)
					assert.True(t, row.WorkspaceArchived)
				} else {
					row, err := svc.Queries.GetTerminal(t.Context(), "archived")
					require.NoError(t, err)
					assert.True(t, row.WorkspaceArchived)
				}
			})
		})
	}
}

func TestTabCreation_FinishesRecoveryForClosedPublishedResource(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, _ := setupTestService(t)
				svc.ResolveTabPublication = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
					result, err := fixtureResolveTabPublication(ctx, request)
					result.ArchiveState = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
					return result, err
				}
				var starts atomic.Int32
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					starts.Add(1)
					return nil, errors.New("test prevents startup")
				}
				svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
					starts.Add(1)
					return errors.New("test prevents startup")
				}
				method, request := testProcessCreation(kind, "closed", t.TempDir())
				writer := newTestWriter()
				dispatch(dispatcher, method, request, writer)
				require.Empty(t, writer.rejections())
				result := closeTabThroughRPC(t, svc, dispatcher, &leapmuxv1.TabIdent{TabType: kind, TabId: "closed"})
				assert.Equal(t, teardownConfirmed, result.GetTeardownState())
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				err := svc.ResolvePendingTabCreations(ctx)
				assert.NoError(t, err, "a durably closed resource is resolved recovery work")
				row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: "worker-1", TabID: "closed"})
				require.NoError(t, err)
				assert.Equal(t, creationCanceled, row.State)
				assert.Empty(t, row.RuntimePayload)
				assert.Empty(t, row.RequestPayload)
				assert.Zero(t, starts.Load())
			})
		})
	}
}

func TestTabCreation_WaitsForDurableCheckpointBeforeReplacement(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, _ := setupTestService(t)
				_, err := svc.DB.ExecContext(t.Context(), "CREATE TRIGGER hold_creation_completion BEFORE UPDATE OF state ON tab_creations WHEN NEW.state = 2 BEGIN SELECT RAISE(FAIL, 'test holds creation checkpoint'); END")
				require.NoError(t, err)
				defer func() {
					_, _ = svc.DB.ExecContext(t.Context(), "DROP TRIGGER IF EXISTS hold_creation_completion")
					drainAllInFlight(svc)
				}()
				attempted := make(chan struct{})
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					close(attempted)
					return nil, errors.New("provider startup failed")
				}
				svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
					close(attempted)
					return errors.New("shell startup failed")
				}
				method, request := testProcessCreation(kind, "checkpoint", t.TempDir())
				writer := newTestWriter()
				dispatch(dispatcher, method, request, writer)
				require.Empty(t, writer.rejections())
				<-attempted
				synctest.Wait()
				row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: "worker-1", TabID: "checkpoint"})
				require.NoError(t, err)
				require.Equal(t, creationPublished, row.State)
				waiter := make(chan error, 1)
				go func() { waiter <- svc.awaitCreationStartup(t.Context(), kind, "checkpoint") }()
				synctest.Wait()
				returnedEarly := false
				select {
				case err := <-waiter:
					returnedEarly = true
					assert.Fail(t, "replacement passed an unfinished creation checkpoint", "returned error: %v", err)
				default:
				}
				_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER hold_creation_completion")
				require.NoError(t, err)
				drainAllInFlight(svc)
				if !returnedEarly {
					require.NoError(t, <-waiter)
				}
			})
		})
	}
}

func TestTabCreation_ReportsStartingWhileLifecycleResolutionWaits(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, _ := setupTestService(t)
				entered := make(chan struct{})
				release := make(chan struct{})
				svc.ResolveTabPublication = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
					close(entered)
					select {
					case <-release:
						return fixtureResolveTabPublication(ctx, request)
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
					return nil, errors.New("test prevents startup")
				}
				svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
					return errors.New("test prevents startup")
				}
				method, request := testProcessCreation(kind, "status", t.TempDir())
				writer := newTestWriter()
				done := make(chan struct{})
				go func() { defer close(done); dispatch(dispatcher, method, request, writer) }()
				defer func() { close(release); <-done; drainAllInFlight(svc) }()
				<-entered
				listed := newTestWriter()
				if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
					dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: []string{"status"}}, listed)
					require.Empty(t, listed.rejections())
					require.Len(t, listed.responsesSnapshot(), 1)
					response := &leapmuxv1.ListAgentsResponse{}
					require.NoError(t, proto.Unmarshal(listed.responsesSnapshot()[0].GetPayload(), response))
					require.Len(t, response.GetAgents(), 1)
					assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, response.GetAgents()[0].GetStatus())
				} else {
					dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, &leapmuxv1.ListTerminalsRequest{TabIds: []string{"status"}}, listed)
					require.Empty(t, listed.rejections())
					require.Len(t, listed.responsesSnapshot(), 1)
					response := &leapmuxv1.ListTerminalsResponse{}
					require.NoError(t, proto.Unmarshal(listed.responsesSnapshot()[0].GetPayload(), response))
					require.Len(t, response.GetTerminals(), 1)
					assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING, response.GetTerminals()[0].GetStatus())
				}
			})
		})
	}
}

func TestTabCreation_AnnouncesGitSetupPhaseBeforeExecution(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			plan := gitModePlan{Mode: gitModeCreateBranch, WorkingDir: t.TempDir(), BranchName: "feature"}
			caller := channel.NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant())
			op := &creationOperation{coordinator: svc.creations, caller: caller, publication: &leapmuxv1.TabPublication{Creation: creationIntent("phase"), TabType: kind}}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
				op.runtime = &agentCreationRuntime{Startup: creationStartupIntent{Plan: plan}}
				handle := svc.AgentStartup.begin("phase", func() {})
				require.NotNil(t, handle)
				defer svc.AgentStartup.abandon(handle)
				require.True(t, svc.AgentStartup.bindCreation(handle, op))
				_, err := svc.runAgentPhase0(ctx, &db.Agent{ID: "phase", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, plan, handle)
				require.ErrorIs(t, err, context.Canceled)
				_, _, message, _ := svc.AgentStartup.status("phase")
				assert.Equal(t, "Creating branch \"feature\"…", message)
			} else {
				op.runtime = &terminalCreationRuntime{Startup: creationStartupIntent{Plan: plan}}
				handle := svc.TerminalStartup.begin("phase", func() {})
				require.NotNil(t, handle)
				defer svc.TerminalStartup.abandon(handle)
				require.True(t, svc.TerminalStartup.bindCreation(handle, op))
				_, err := svc.runTerminalPhase0(ctx, "phase", plan, handle)
				require.ErrorIs(t, err, context.Canceled)
				_, _, message, _ := svc.TerminalStartup.status("phase")
				assert.Equal(t, "Creating branch \"feature\"…", message)
			}
		})
	}
}

// The creation row is stored data. A blank owner must reach no row, because ""
// would match every blank-owner creation instead of none. Both rejection paths
// refuse it: the plain one and the artifact one that also retires the viewer.
func TestRejectTabCreationRefusesABlankStoredOwner(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT} {
		changed, err := svc.rejectTabCreation(t.Context(), db.TabCreation{
			WorkerID: svc.WorkerID, TabID: "blank-owner-creation", TabType: int64(kind),
		}, "refused", nil)
		require.ErrorIs(t, err, errCreationOwnerMissing, kind.String())
		require.Zero(t, changed, kind.String())
	}
}

func TestTerminalCreationAdmissionRefusalIsDefinitive(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	dir := filepath.Join(t.TempDir(), "terminal")
	require.NoError(t, os.Mkdir(dir, 0o700))
	svc.worktreeLifecycle.beforeAdmissionFn = func() {
		if err := os.Rename(dir, dir+"-old"); err != nil {
			panic(err)
		}
	}
	method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "refused-terminal", dir)
	dispatch(dispatcher, method, request, writer)
	refused := requireRejection(t, writer, codes.FailedPrecondition)
	require.Contains(t, refused.message, "directory changed during admission")
	require.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, refused.reason)
	require.Zero(t, countTerminalRows(t, svc))
}

func TestTabCreationInterruptedWaiterPreservesUncertainResult(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	ctx := testutil.WallClockContext(t)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	svc.PublishTab = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		close(entered)
		select {
		case <-release:
			return fixturePublishTab(ctx, publication)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no provider process in this test")
	}
	method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "interrupted-waiter", t.TempDir())
	writer := newTestWriter()
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchWithContext(dispatcher, waitCtx, method, request, writer)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("creation did not reach publication")
	}
	cancelWait()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the canceled waiter did not return")
	}
	refused := requireRejection(t, writer, codes.FailedPrecondition)
	require.Contains(t, refused.message, "retry the same request")
	require.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, refused.reason)

	unblock()
	retry := newTestWriter()
	dispatchWithContext(dispatcher, ctx, method, request, retry)
	requireNoRejection(t, retry)
	require.Equal(t, 1, countAgentRows(t, svc))
}

// awaitCreationRecovery waits until the recovery of the creations has no work left.
func awaitCreationRecovery(t *testing.T, svc *Service) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		svc.creations.mu.Lock()
		defer svc.creations.mu.Unlock()
		return !svc.creations.recoveryRunning
	}, "the recovery of the creations did not finish")
}

func refusedByHub(message string) *leapmuxv1.PublishTabResponse {
	return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{
		Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, Message: message,
	}}}
}

// scratchCreationRequest opens a tab that starts in a new scratch folder.
func scratchCreationRequest(kind leapmuxv1.TabType, intent *leapmuxv1.TabCreation) (string, proto.Message) {
	if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
		return leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{Creation: intent, Launch: &leapmuxv1.AgentLaunch{Scratch: true}}
	}
	return leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{Target: &leapmuxv1.OpenTerminalRequest_Creation{Creation: intent}, Scratch: true}
}

// scratchFolders returns the path of each scratch folder that the Worker lists, by its ID.
func scratchFolders(t *testing.T, svc *Service) map[string]string {
	t.Helper()
	base, err := svc.scratchBase()
	require.NoError(t, err)
	rows, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: svc.RegisteredBy().String(), PageSize: 10})
	require.NoError(t, err)
	folders := make(map[string]string, len(rows))
	for _, row := range rows {
		folders[row.ScratchID] = filepath.Join(base, row.ScratchID)
	}
	return folders
}

func TestScratch_ARefusedCreationRemovesItsFolder(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			defer drainAllInFlight(svc)
			starts := failCreationProcessStarts(svc)
			var pending map[string]string
			svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				pending = scratchFolders(t, svc)
				return refusedByHub("The workspace is archived. Unarchive it first."), nil
			}
			method, request := scratchCreationRequest(kind, creationIntent("refused"))
			writer := newTestWriter()
			dispatch(dispatcher, method, request, writer)
			require.Contains(t, requireRejection(t, writer, codes.Aborted).message, "The workspace is archived.")
			awaitCreationRecovery(t, svc)

			require.Len(t, pending, 1, "the folder exists before the Hub answers")
			for _, folder := range pending {
				assert.NoDirExists(t, folder)
			}
			assert.Empty(t, scratchFolders(t, svc), "the user finds no folder of a tab that never opened")
			assert.Zero(t, starts.Load())
			row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "refused"})
			require.NoError(t, err)
			assert.Equal(t, creationRejected, row.State)
			assert.False(t, row.TeardownPending)
		})
	}
}

// requireRefusalSettled checks that the recovery has no work left for a refused creation.
func requireRefusalSettled(t *testing.T, svc *Service, tabID string) {
	t.Helper()
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: tabID})
	require.NoError(t, err)
	assert.Equal(t, creationRejected, row.State)
	assert.False(t, row.TeardownPending)
	assert.Empty(t, row.CreatedScratchID)
	present, err := tabResourcePresent(t.Context(), svc.Queries, svc.RegisteredBy(), leapmuxv1.TabType(row.TabType), tabID)
	require.NoError(t, err)
	assert.False(t, present, "the refused tab is closed")
}

func TestScratch_ARefusedCreationKeepsAFolderInUse(t *testing.T) {
	t.Parallel()
	for name, use := range map[string]func(t *testing.T, svc *Service, folder string){
		"a file": func(t *testing.T, _ *Service, folder string) {
			require.NoError(t, os.WriteFile(filepath.Join(folder, ".hidden"), nil, 0o600))
		},
		"an empty subfolder": func(t *testing.T, _ *Service, folder string) {
			require.NoError(t, os.Mkdir(filepath.Join(folder, "notes"), 0o700))
		},
		"another tab": func(t *testing.T, svc *Service, folder string) { createTerminalForPath(t, svc, "other", folder) },
		"another folder in its place": func(t *testing.T, _ *Service, folder string) {
			require.NoError(t, os.Rename(folder, folder+"-moved"))
			require.NoError(t, os.Mkdir(folder, 0o700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			defer drainAllInFlight(svc)
			failCreationProcessStarts(svc)
			svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				return refusedByHub("refused"), nil
			}
			// Hold refusal recovery until dispatch returns and releases its
			// launch directory guards; Windows refuses os.Rename on a folder
			// that still has an open os.OpenRoot handle.
			holdRecovery := true
			svc.creations.mu.Lock()
			svc.creations.recoveryRunning = true
			svc.creations.mu.Unlock()
			releaseRecovery := func() {
				if !holdRecovery {
					return
				}
				holdRecovery = false
				svc.creations.mu.Lock()
				svc.creations.recoveryRunning = false
				svc.creations.recoveryAgain = false
				svc.creations.mu.Unlock()
			}
			defer releaseRecovery()

			method, request := scratchCreationRequest(leapmuxv1.TabType_TAB_TYPE_AGENT, creationIntent("refused"))
			writer := newTestWriter()
			dispatch(dispatcher, method, request, writer)
			requireRejection(t, writer, codes.Aborted)

			folders := scratchFolders(t, svc)
			require.Len(t, folders, 1)
			for _, folder := range folders {
				use(t, svc, folder)
			}
			releaseRecovery()
			svc.TriggerTabCreationRecovery()
			awaitCreationRecovery(t, svc)

			for _, folder := range folders {
				assert.DirExists(t, folder)
			}
			assert.Equal(t, folders, scratchFolders(t, svc), "the user still finds the folder")
			requireRefusalSettled(t, svc, "refused")
		})
	}
}

// The folder of an earlier tab does not belong to the refused creation, also not while it is empty.
func TestScratch_ARefusedCreationKeepsTheFolderOfAnEarlierTab(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		svc, dispatcher, _ := setupTestService(t)
		failCreationProcessStarts(svc)
		scratchID, path := newScratchFolder(t, svc)
		svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return refusedByHub("refused"), nil
		}
		method, request := creationRequestForTest(t, kind, "refused", path)
		writer := newTestWriter()
		dispatch(dispatcher, method, request, writer)
		requireRejection(t, writer, codes.Aborted)
		awaitCreationRecovery(t, svc)
		assert.DirExists(t, path, kind.String())
		assert.Equal(t, map[string]string{scratchID: path}, scratchFolders(t, svc), kind.String())
		requireRefusalSettled(t, svc, "refused")
		drainAllInFlight(svc)
	}
}

// The Worker can stop between each two steps after the refusal. The next start does the open steps.
func TestScratch_ARefusedFolderGoesAfterARestart(t *testing.T) {
	t.Parallel()
	const tabID = "refused"
	for name, stop := range map[string]struct {
		// trigger makes the step fail before which the Worker stops.
		trigger string
		reached func(svc *Service, creation db.TabCreation, folder string) bool
	}{
		"before the refusal is stored": {
			trigger: fmt.Sprintf(`CREATE TRIGGER fault BEFORE UPDATE OF state ON tab_creations WHEN NEW.state = %d BEGIN SELECT RAISE(ABORT, 'fault'); END`, creationRejected),
			reached: func(_ *Service, creation db.TabCreation, _ string) bool {
				return creation.State == creationPending
			},
		},
		"before the tab is closed": {
			trigger: `CREATE TRIGGER fault BEFORE UPDATE OF teardown_pending ON tab_creations WHEN NOT NEW.teardown_pending BEGIN SELECT RAISE(ABORT, 'fault'); END`,
			reached: func(_ *Service, creation db.TabCreation, _ string) bool { return creation.TeardownPending },
		},
		"before the row of the folder goes": {
			trigger: `CREATE TRIGGER fault BEFORE DELETE ON scratch_folders BEGIN SELECT RAISE(ABORT, 'fault'); END`,
			reached: func(_ *Service, _ db.TabCreation, folder string) bool {
				_, err := os.Lstat(folder)
				return errors.Is(err, os.ErrNotExist)
			},
		},
		"before the creation forgets the folder": {
			trigger: `CREATE TRIGGER fault BEFORE UPDATE OF created_scratch_id ON tab_creations BEGIN SELECT RAISE(ABORT, 'fault'); END`,
			reached: func(svc *Service, creation db.TabCreation, _ string) bool {
				_, err := svc.Queries.GetScratchFolder(bgCtx(), db.GetScratchFolderParams{OwnerUserID: creation.UserID, ScratchID: creation.CreatedScratchID})
				return errors.Is(err, sql.ErrNoRows)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := creationOutcomeContext(t)
			hub := newRecoveryPublicationHub(t)
			directory := t.TempDir()
			path := filepath.Join(directory, "worker.db")
			oldDatabase := openRecoveryDatabase(t, path)
			_, err := oldDatabase.ExecContext(ctx, stop.trigger)
			require.NoError(t, err)
			cfg := hub.config(oldDatabase, directory)
			refused := make(chan struct{}, 64)
			cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				refused <- struct{}{}
				return refusedByHub("The workspace is archived. Unarchive it first."), nil
			}
			old, dispatcher := newRecoveryService(t, cfg)
			method, request := scratchCreationRequest(leapmuxv1.TabType_TAB_TYPE_AGENT, hub.intent(tabID))
			var waiting sync.WaitGroup
			waiting.Go(func() { dispatchRecoveryRequest(ctx, old, dispatcher, method, request, newTestWriter()) })
			select {
			case <-refused:
			case <-ctx.Done():
				t.Fatal("the creation did not ask the Hub")
			}
			key := db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: tabID}
			var folder string
			testutil.RequireEventually(t, func() bool {
				creation, err := old.Queries.GetTabCreation(ctx, key)
				if err != nil || creation.CreatedScratchID == "" {
					return false
				}
				base, err := old.scratchBase()
				folder = filepath.Join(base, creation.CreatedScratchID)
				return err == nil && stop.reached(old, creation, folder)
			}, "the Worker did not reach the step")
			old.Shutdown()
			waiting.Wait()
			require.NoError(t, oldDatabase.Close())

			database := openRecoveryDatabase(t, path)
			_, err = database.ExecContext(ctx, "DROP TRIGGER fault")
			require.NoError(t, err)
			cfg = hub.config(database, directory)
			cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				return refusedByHub("The workspace is archived. Unarchive it first."), nil
			}
			fresh, _ := newRecoveryService(t, cfg)
			starts := failCreationProcessStarts(fresh)
			fresh.TriggerTabCreationRecovery()
			awaitCreationRecovery(t, fresh)
			assert.NoDirExists(t, folder)
			assert.Empty(t, scratchFolders(t, fresh))
			assert.Zero(t, starts.Load())
			requireRefusalSettled(t, fresh, tabID)
		})
	}
}

// The Hub keeps no receipt for an archived workspace. When the Worker stops before it stored the refusal, and the
// workspace returns, the tab opens after all. So its folder must exist until the refusal is stored.
func TestScratch_AForgottenRefusalKeepsTheFolderOfTheTab(t *testing.T) {
	t.Parallel()
	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "worker.db")
	oldDatabase := openRecoveryDatabase(t, path)
	_, err := oldDatabase.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER fault BEFORE UPDATE OF state ON tab_creations WHEN NEW.state = %d BEGIN SELECT RAISE(ABORT, 'fault'); END`, creationRejected))
	require.NoError(t, err)
	cfg := hub.config(oldDatabase, directory)
	refused := make(chan struct{}, 64)
	cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		refused <- struct{}{}
		return refusedByHub("The workspace is archived. Unarchive it first."), nil
	}
	old, dispatcher := newRecoveryService(t, cfg)
	method, request := scratchCreationRequest(leapmuxv1.TabType_TAB_TYPE_AGENT, hub.intent("returned"))
	var waiting sync.WaitGroup
	waiting.Go(func() { dispatchRecoveryRequest(ctx, old, dispatcher, method, request, newTestWriter()) })
	// The second question proves that the Worker failed to store the first refusal.
	for range 2 {
		select {
		case <-refused:
		case <-ctx.Done():
			t.Fatal("the creation did not ask the Hub")
		}
	}
	old.Shutdown()
	waiting.Wait()
	require.NoError(t, oldDatabase.Close())

	database := openRecoveryDatabase(t, path)
	_, err = database.ExecContext(ctx, "DROP TRIGGER fault")
	require.NoError(t, err)
	fresh, _ := newRecoveryService(t, hub.config(database, directory))
	started := make(chan agent.Options, 1)
	fresh.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts
		return nil, errors.New("the test provider fails startup")
	}
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	fresh.AgentStartup.WaitForInFlight()
	select {
	case opts := <-started:
		assert.DirExists(t, opts.WorkingDir)
		assert.Equal(t, map[string]string{opts.ScratchID: opts.WorkingDir}, scratchFolders(t, fresh))
	default:
		t.Fatal("the tab did not start")
	}
}

// A repetition gets the same answer from the Hub. So the creation ends with a permanent error, its tab goes,
// and the recovery reaches the creations behind it.
func TestPublish_EndsForAPermanentError(t *testing.T) {
	t.Parallel()
	const refusedID, nextID = "a-refused", "b-next"
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE} {
		for _, code := range []connect.Code{connect.CodeFailedPrecondition, connect.CodeInvalidArgument} {
			t.Run(kind.String()+"/"+code.String(), func(t *testing.T) {
				t.Parallel()
				ctx := creationOutcomeContext(t)
				hub := newRecoveryPublicationHub(t)
				directory := t.TempDir()
				path := filepath.Join(directory, "worker.db")

				// The Worker stops while both creations wait for a Hub that does not answer.
				oldDatabase := openRecoveryDatabase(t, path)
				cfg := hub.config(oldDatabase, directory)
				asked := make(chan string, 64)
				cfg.PublishTab = func(_ context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
					asked <- request.GetCreation().GetTabId()
					return nil, connect.NewError(connect.CodeUnavailable, "the Hub is offline")
				}
				old, oldDispatcher := newRecoveryService(t, cfg)
				var waiting sync.WaitGroup
				for _, tabID := range []string{refusedID, nextID} {
					method, request := recoveryCreationRequest(t, kind, hub.intent(tabID), directory)
					waiting.Go(func() { dispatchRecoveryRequest(ctx, old, oldDispatcher, method, request, newTestWriter()) })
					for id := ""; id != tabID; {
						select {
						case id = <-asked:
						case <-ctx.Done():
							t.Fatal("the creation did not ask the Hub")
						}
					}
				}
				old.Shutdown()
				waiting.Wait()
				require.NoError(t, oldDatabase.Close())

				// Another request took the ID at the Hub in the meantime.
				other := &leapmuxv1.TabPublication{Creation: hub.intent(refusedID), TabType: kind,
					InitiatingAuthority: &leapmuxv1.TabPublication_InitiatingWorkerId{InitiatingWorkerId: hub.workerID}}
				taken, err := hub.engine.PublishTab(ctx, hub.owner, hub.workerID, other, nil)
				require.NoError(t, err)
				require.NotNil(t, taken.GetPublished())

				cfg = hub.config(openRecoveryDatabase(t, path), directory)
				var refusals atomic.Int32
				repeated := make(chan struct{}, 64)
				var text string
				cfg.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
					response, err := hub.engine.PublishTab(ctx, hub.owner, hub.workerID, request, nil)
					if errors.Is(err, layout.ErrTabPublicationConflict) {
						if refusals.Add(1) > 1 {
							repeated <- struct{}{}
						}
						text = err.Error()
						return nil, connect.NewError(code, err.Error())
					}
					return response, err
				}
				fresh, dispatcher := newRecoveryService(t, cfg)
				starts := failCreationProcessStarts(fresh)
				resolved := make(chan error, 1)
				go func() { resolved <- fresh.ResolvePendingTabCreations(ctx) }()
				select {
				case err := <-resolved:
					require.NoError(t, err)
				case <-repeated:
					t.Fatal("the Worker repeats a publication that the Hub refuses for good")
				case <-ctx.Done():
					t.Fatal("the recovery did not end")
				}
				awaitCreationRecovery(t, fresh)
				fresh.AgentStartup.WaitForInFlight()
				fresh.TerminalStartup.WaitForInFlight()

				creation := func(tabID string) db.TabCreation {
					row, err := fresh.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: tabID})
					require.NoError(t, err)
					return row
				}
				refused := creation(refusedID)
				assert.EqualValues(t, 1, refusals.Load())
				assert.Equal(t, creationRejected, refused.State)
				assert.False(t, refused.TeardownPending, "the teardown of the refused tab ends")
				assert.Contains(t, refused.FailureMessage, text, "the user reads the text of the Hub")
				var receipt leapmuxv1.PublishTabResponse
				require.NoError(t, proto.Unmarshal(refused.PublicationResult, &receipt))
				assert.Equal(t, text, receipt.GetRejected().GetMessage())
				present, err := tabResourcePresent(ctx, fresh.Queries, hub.owner, kind, refusedID)
				require.NoError(t, err)
				assert.False(t, present)
				assert.Contains(t, hub.tabs(t), refusedID, "the tab of the other request stays")

				assert.Equal(t, creationCommitted, creation(nextID).State, "the creation behind the refused one continues")
				if kind != leapmuxv1.TabType_TAB_TYPE_FILE {
					assert.EqualValues(t, 1, starts.Load())
				}
				method, request := recoveryCreationRequest(t, kind, hub.intent(refusedID), directory)
				writer := newTestWriter()
				dispatchRecoveryRequest(ctx, fresh, dispatcher, method, request, writer)
				assert.Contains(t, requireRejection(t, writer, codes.Aborted).message, text)
			})
		}
	}
}

// Every other error can pass, so the creation asks again. An error of the confirmation says nothing about the
// publication that the Hub accepted before.
func TestPublish_RepeatsEveryOtherError(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, dispatcher, _ := setupTestService(t, withClock(clock))
	trap, stop := testutil.NewTimerTraps(t, clock, tabCreationRetryTimerTag)
	ctx := creationOutcomeContext(t)
	passing := []error{errors.New("no connection"), context.DeadlineExceeded}
	for code := connect.CodeCanceled; code <= connect.CodeUnauthenticated; code++ {
		if code != connect.CodeInvalidArgument && code != connect.CodeFailedPrecondition {
			passing = append(passing, connect.NewError(code, "this can pass"))
		}
	}
	unconfirmed := []error{connect.NewError(connect.CodeFailedPrecondition, "unconfirmed"), connect.NewError(connect.CodeInvalidArgument, "unconfirmed")}
	var publications, confirmations atomic.Int32
	svc.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		if attempt := int(publications.Add(1)); attempt <= len(passing) {
			return nil, passing[attempt-1]
		}
		return fixturePublishTab(ctx, request)
	}
	svc.ResolveTabPublication = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		if attempt := int(confirmations.Add(1)); attempt <= len(unconfirmed) {
			return nil, unconfirmed[attempt-1]
		}
		return fixtureResolveTabPublication(ctx, request)
	}
	method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_FILE, "patient", t.TempDir())
	writer, done := newTestWriter(), make(chan struct{})
	go func() { defer close(done); dispatchWithContext(dispatcher, ctx, method, request, writer) }()
	for range len(passing) + len(unconfirmed) {
		require.Equal(t, time.Second, testutil.WaitForTimer(t, ctx, trap))
		testutil.AdvanceAndAwaitStop(t, ctx, clock, time.Second, stop)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the creation did not finish")
	}
	requireNoRejection(t, writer)
	assert.EqualValues(t, len(passing)+len(unconfirmed)+1, publications.Load())
}
