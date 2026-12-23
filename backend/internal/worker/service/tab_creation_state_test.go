package service

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The Hub shows a tab to every client once PublishTab commits, and only the
// Worker can title it. So the Worker sends the tab's private state first. A
// client that receives the tab before its state shows a generic label.
func TestTabCreation_PublishesThePrivateStateBeforeTheHubShowsTheTab(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind   leapmuxv1.TabType
		domain leapmuxv1.WorkerStateDomain
	}{
		{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
		{leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS},
		{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS},
		{leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS},
		{leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS},
	} {
		t.Run(tc.kind.String(), func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			defer drainAllInFlight(svc)
			failCreationProcessStarts(svc)
			const tabID = "ordered-tab"
			key := privateStateKey{domain: tc.domain, entityKey: tabID}
			var mu sync.Mutex
			var sentBeforePublication []bool
			svc.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				_, sent := svc.PrivateEvents.SnapshotDomainVersions(tc.domain)[key]
				mu.Lock()
				sentBeforePublication = append(sentBeforePublication, sent)
				mu.Unlock()
				return fixturePublishTab(ctx, request)
			}

			if tc.kind == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
				address := publishViewerFixture(t, svc)
				callArtifactRPC(t, dispatcher, artifactTestCaller(t, svc),
					leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
					artifactViewerCreation(creationIntent(tabID), address), &leapmuxv1.RegisterTabPayloadResponse{})
			} else {
				method, request := creationRequestForTest(t, tc.kind, tabID, t.TempDir())
				writer := newTestWriter()
				dispatch(dispatcher, method, request, writer)
				require.Empty(t, writer.rejections())
			}

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []bool{true}, sentBeforePublication)
		})
	}
}

// A resume and a fork copy the subagents of the source under new ids. A copy can
// stay idle for good, so the creation must publish it.
func TestTabCreation_PublishesTheStateOfCopiedSubagents(t *testing.T) {
	t.Parallel()
	const sessionID = "native-root"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	svc, dispatcher := transcriptResumeService(t)
	workingDir := t.TempDir()
	seedTranscriptSource(t, svc, "old-root", workingDir, sessionID, provider, false)
	seedArchivedChildForResume(t, svc, "old-root", "old-root", "old-child", "first", 1, bgtask.StatusSucceeded)
	seedArchivedChildForResume(t, svc, "old-root", "old-child", "old-nested", "second", 2, bgtask.StatusSucceeded)
	for _, id := range []string{"old-nested", "old-child", "old-root"} {
		_, err := svc.Queries.CloseAgent(t.Context(), id)
		require.NoError(t, err)
	}
	events := subscribeTestPrivateEvents(t, svc.PrivateEvents, userid.MustNew("user-1"),
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	resumedID := openTranscriptResumeAgent(t, dispatcher, workingDir, sessionID, provider)

	copies, err := svc.Queries.ListAgentDescendantsForResume(t.Context(), sql.NullString{String: resumedID, Valid: true})
	require.NoError(t, err)
	require.Len(t, copies, 2)
	want := map[string]db.Agent{}
	for _, row := range copies {
		child, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
		require.NoError(t, err)
		want[child.ID] = child
	}
	for len(want) > 0 {
		level := testutil.Receive(t, events, "the state of each copied subagent").GetStateUpdate().GetAgentState()
		child, ok := want[level.GetAgentId()]
		if !ok {
			continue
		}
		assert.NotEmpty(t, child.Title)
		assert.Equal(t, child.Title, level.GetTitle())
		assert.Equal(t, child.ParentAgentID.String, level.GetParentAgentId())
		assert.Equal(t, resumedID, level.GetRootAgentId())
		delete(want, child.ID)
	}
}
