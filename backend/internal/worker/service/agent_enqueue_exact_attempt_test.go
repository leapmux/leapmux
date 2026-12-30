package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestFailoverEnqueueRefusesAnExactRetryToAReplacedAttempt(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	for _, id := range []string{"old", "next"} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: id, WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: id,
			TabType: int64(v1.TabType_TAB_TYPE_AGENT), State: creationCommitted,
			RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
			PublicationResult: []byte{}, RuntimePayload: []byte{},
		}))
	}
	_, err := svc.InputQueue.SetPaused(ctx, "next", true)
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentAttemptSuccessor(ctx, db.SetAgentAttemptSuccessorParams{
		SourceID: "old", SuccessorID: "next",
	})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(ctx, "old")
	require.NoError(t, err)

	retry := &v1.EnqueueAgentInputRequest{AgentId: "old", InputId: "already-accepted", Text: "Continue.", ExactAttempt: true,
		Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE}
	refused := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentInputServiceEnqueueAgentInputProcedure, retry, refused)
	require.Len(t, refused.rejections(), 1)
	assert.EqualValues(t, codes.NotFound, refused.rejections()[0].code)

	fresh := &v1.EnqueueAgentInputRequest{AgentId: "old", InputId: "fresh", Text: "Continue.",
		Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE}
	enqueued := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentInputServiceEnqueueAgentInputProcedure, fresh, enqueued)
	require.Empty(t, enqueued.rejections())
	queue := decodeQueueResponse(t, enqueued, &v1.EnqueueAgentInputResponse{}).GetSnapshot()
	require.Len(t, queue.GetItems(), 1)
	assert.Equal(t, "fresh", queue.GetItems()[0].GetId())
}
