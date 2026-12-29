package worker_test

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/worker"
)

// automationsHub is a Hub that creates the workspace of an Automation, and that refuses each tab, because the workspace
// went to the archive a moment before. So no program starts.
type automationsHub struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	created, listed, published chan string
	// archived has the ID of each workspace in the archive.
	archived sync.Map
}

func (h *automationsHub) CreateAutomationWorkspace(_ context.Context, r *leapmuxv1.CreateAutomationWorkspaceRequest) (*emptypb.Empty, error) {
	h.created <- r.GetWorkspaceId()
	return &emptypb.Empty{}, nil
}

func (h *automationsHub) ListAutomationWorkspaces(_ context.Context, r *leapmuxv1.ListAutomationWorkspacesRequest) (*leapmuxv1.ListAutomationWorkspacesResponse, error) {
	answer := &leapmuxv1.ListAutomationWorkspacesResponse{}
	for _, id := range r.GetWorkspaceIds() {
		h.listed <- id
		state := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
		if _, archived := h.archived.Load(id); archived {
			state = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
		}
		answer.Workspaces = append(answer.Workspaces, &leapmuxv1.AutomationWorkspace{WorkspaceId: id, ArchiveState: state})
	}
	return answer, nil
}

func (h *automationsHub) ListOwnedTabsForWorker(context.Context, *leapmuxv1.ListOwnedTabsForWorkerRequest) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
	return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: "user-1"}, nil
}

func (h *automationsHub) PublishTab(_ context.Context, r *leapmuxv1.PublishTabRequest) (*leapmuxv1.PublishTabResponse, error) {
	workspaceID := r.GetPublication().GetCreation().GetPlacement().GetWorkspaceId()
	h.archived.Store(workspaceID, true)
	h.published <- workspaceID
	return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{
		Reason:  leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED,
		Message: "The workspace is archived. Unarchive it first.",
	}}}, nil
}

// A Worker with stored Automations connects to its Hub. It decides about the runs of the last Worker, creates the
// workspace that a stop left in the middle, asks for the workspaces at a sign of the Hub, starts the run of a time that
// passed, goes on with a run that did nothing yet, and deletes the run beyond the newest finished one.
func TestRun_HandlesItsAutomations(t *testing.T) {
	t.Parallel()
	hub := &automationsHub{created: make(chan string, 10), listed: make(chan string, 100), published: make(chan string, 10)}
	mux := http.NewServeMux()
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, hub)
	connecthttp.Mount(mux, server)
	nudge := make(chan struct{})
	url := fakehubtest.StartOnMux(t, mux, "", func(ctx context.Context, stream *fakehubtest.Stream) {
		if _, err := stream.Receive(ctx); err != nil {
			return
		}
		if err := stream.Greet(ctx, "user-1"); err != nil {
			return
		}
		go func() {
			for {
				message, err := stream.Receive(ctx)
				if err != nil {
					return
				}
				if message.GetWorkerTabInventory().GetComplete() {
					_ = stream.Send(ctx, &leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_WorkerTabInventoryResp{WorkerTabInventoryResp: &leapmuxv1.WorkerTabInventoryResponse{}}})
				}
			}
		}()
		select {
		case <-nudge:
			_ = stream.Send(ctx, &leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}}})
		case <-ctx.Done():
		}
		<-ctx.Done()
	})

	lease := workerLeaseForTest(t)
	path := filepath.Join(lease.Path(), "worker.db")
	readDatabase := func(read func(*db.Queries)) {
		t.Helper()
		database, err := workerdb.Open(path, sqlitedb.Config{})
		require.NoError(t, err)
		defer func() { require.NoError(t, database.Close()) }()
		require.NoError(t, workerdb.Migrate(t.Context(), database))
		read(db.New(database))
	}
	past := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	readDatabase(func(q *db.Queries) {
		for id, state := range map[string]leapmuxv1.AutomationWorkspaceState{
			"new":      leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_CREATING,
			"hourly":   leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_READY,
			"starting": leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_READY,
		} {
			spec, err := proto.Marshal(&leapmuxv1.AutomationSpec{
				Name: id, Instruction: "Look.", RunLimitMs: 7200000, Launch: &leapmuxv1.AgentLaunch{Scratch: true},
				Events: []*leapmuxv1.AutomationEvent{{EventId: "time", Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{
					Expression: "0 * * * *", TimeZone: "UTC", RunAfterAbsence: true,
				}}}},
			})
			require.NoError(t, err)
			require.NoError(t, q.InsertAutomation(t.Context(), db.InsertAutomationParams{
				ID: id, OwnerUserID: "user-1", HubUrl: huburl.Canonical(url), WorkspaceID: "workspace-of-" + id, WorkspaceState: state,
				Spec: spec, CreatedAt: past,
			}))
		}
		require.NoError(t, q.UpsertAutomationEvent(t.Context(), db.UpsertAutomationEventParams{AutomationID: "hourly", EventID: "time", NextDueAt: past, PlannedAt: sqltime.SQLiteNullTimeOf(past.Time)}))
		require.NoError(t, q.InsertAutomationRun(t.Context(), db.InsertAutomationRunParams{
			ID: "did-nothing-yet", AutomationID: "starting", EventID: "time", Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING,
			Title: "Hourly", AgentID: "agent", InputID: "input", StartedAt: past,
		}))
		for _, id := range []string{"old", "finished"} {
			require.NoError(t, q.InsertAutomationRun(t.Context(), db.InsertAutomationRunParams{
				ID: id, AutomationID: "starting", EventID: "", Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING,
				Title: "Run Now", AgentID: "agent-of-" + id, InputID: "input-of-" + id, StartedAt: past,
			}))
			finish := db.FinishAutomationRunParams{
				ID: id, Finished: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED, EndedAt: sqltime.SQLiteNullTimeOf(past.Time),
			}
			if id == "old" {
				finish.ReleasedAt = finish.EndedAt
			}
			changed, err := q.FinishAutomationRun(t.Context(), finish)
			require.NoError(t, err)
			require.Equal(t, int64(1), changed)
		}
		require.NoError(t, q.SetAutomationKeepRuns(t.Context(), db.SetAutomationKeepRunsParams{KeepRuns: 1, UpdatedAt: past}))
	})

	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx, worker.RunConfig{
			HubURL: url, Directory: lease, AuthToken: "token", CompositeKey: key, WorkerID: "worker-1",
			EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, SetupAccount: testSetupAccount(t),
		})
	}()
	assert.Equal(t, "workspace-of-new", testutil.Receive(t, hub.created, "the workspace of the new Automation"))
	assert.ElementsMatch(t, []string{"workspace-of-hourly", "workspace-of-starting"}, []string{
		testutil.Receive(t, hub.published, "the tab of the first run"), testutil.Receive(t, hub.published, "the tab of the second run"),
	})
	testutil.RequireEventually(t, func() (cleaned bool) {
		readDatabase(func(q *db.Queries) {
			run, err := q.GetAutomationRun(t.Context(), "old")
			require.NoError(t, err)
			cleaned = run.CleanedAt.Valid
		})
		return cleaned
	}, "the cleanup deletes the run beyond the newest one")
	for len(hub.listed) > 0 {
		<-hub.listed
	}
	close(nudge)
	testutil.Receive(t, hub.listed, "the question about the workspaces, after a sign of the Hub")
	stored := func() (pauses, open int) {
		readDatabase(func(q *db.Queries) {
			for _, id := range []string{"hourly", "starting"} {
				row, err := q.GetAutomation(t.Context(), id)
				require.NoError(t, err)
				if row.PauseReason != nil {
					assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED, *row.PauseReason)
					pauses++
				}
			}
			runs, err := q.ListOpenRuns(t.Context())
			require.NoError(t, err)
			open = len(runs)
		})
		return pauses, open
	}
	testutil.RequireEventually(t, func() bool {
		pauses, open := stored()
		return pauses == 2 && open == 0
	}, "both Automations pause, and their runs end")
	cancel()
	require.NoError(t, testutil.Receive(t, done, "the end of the Worker"))
	readDatabase(func(q *db.Queries) {
		for id, status := range map[string]leapmuxv1.AutomationRunStatus{
			"did-nothing-yet": leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STOPPED,
			"finished":        leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED,
		} {
			run, err := q.GetAutomationRun(t.Context(), id)
			require.NoError(t, err)
			assert.Equal(t, status, run.Status, id)
			assert.True(t, run.ReleasedAt.Valid, id)
		}
	})
}
