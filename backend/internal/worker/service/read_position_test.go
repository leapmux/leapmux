package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func getAgentReadPosition(t *testing.T, d testRPCDispatcher, agentID string) (*leapmuxv1.GetAgentReadPositionResponse, *testResponseWriter) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentReadPositionProcedure, &leapmuxv1.GetAgentReadPositionRequest{AgentId: agentID}, w)
	if len(w.responses) == 0 {
		return nil, w
	}
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetAgentReadPositionResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp, w
}

func advanceAgentReadPosition(t *testing.T, d testRPCDispatcher, agentID string, seq int64) *testResponseWriter {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure, &leapmuxv1.AdvanceAgentReadPositionRequest{
		AgentId: agentID,
		Seq:     seq,
	}, w)
	return w
}

func TestGetAgentReadPosition_IsEmptyBeforeTheFirstReport(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int64(0), resp.GetSeq())
	assert.Empty(t, resp.GetReadAt())
}

func TestGetAgentReadPosition_AnswersTheStoredValuesOfAClosedAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	clock.Set(t1)
	svc.Clock = clock

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 5; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}

	w := advanceAgentReadPosition(t, d, "agent-1", 4)
	require.Empty(t, w.errors)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-1")))

	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int64(4), resp.GetSeq())
	assert.Equal(t, timefmt.Format(t1), resp.GetReadAt())
}

func TestAdvanceAgentReadPosition_StoresTheHighestSequenceAndTheLastTime(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	clock.Set(t1)
	svc.Clock = clock

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 10; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}

	require.Empty(t, advanceAgentReadPosition(t, d, "agent-1", 4).errors)
	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	assert.Equal(t, int64(4), resp.GetSeq())
	assert.Equal(t, timefmt.Format(t1), resp.GetReadAt())

	clock.Set(t2)
	require.Empty(t, advanceAgentReadPosition(t, d, "agent-1", 2).errors)
	resp, w = getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	assert.Equal(t, int64(4), resp.GetSeq())
	assert.Equal(t, timefmt.Format(t2), resp.GetReadAt())
}

func TestAdvanceAgentReadPosition_LimitsTheSequenceToTheHighWaterMark(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	clock.Set(t1)
	svc.Clock = clock

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 10; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}

	require.Empty(t, advanceAgentReadPosition(t, d, "agent-1", 50).errors)
	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	assert.Equal(t, int64(10), resp.GetSeq())
}

func TestAdvanceAgentReadPosition_RefusesANegativeSequence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	w := advanceAgentReadPosition(t, d, "agent-1", -1)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestAdvanceAgentReadPosition_IgnoresAClosedAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	clock.Set(t1)
	svc.Clock = clock

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 5; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}
	require.Empty(t, advanceAgentReadPosition(t, d, "agent-1", 2).errors)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-1")))

	clock.Set(t2)
	w := advanceAgentReadPosition(t, d, "agent-1", 5)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	assert.Equal(t, int64(2), resp.GetSeq())
	assert.Equal(t, timefmt.Format(t1), resp.GetReadAt())
}

func TestAdvanceAgentReadPosition_IsRefusedInAnArchivedWorkspace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	clock.Set(t1)
	svc.Clock = clock

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: t.TempDir(),
	}))
	for i := 1; i <= 5; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}
	require.Empty(t, advanceAgentReadPosition(t, d, "agent-1", 2).errors)

	_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner, []*leapmuxv1.TabIdent{agentTabIdent("agent-1")})
	require.NoError(t, err)

	w := advanceAgentReadPosition(t, d, "agent-1", 5)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)

	resp, w := getAgentReadPosition(t, d, "agent-1")
	require.Empty(t, w.errors)
	assert.Equal(t, int64(2), resp.GetSeq())
	assert.Equal(t, timefmt.Format(t1), resp.GetReadAt())
}

func TestAdvanceAgentReadPosition_UnknownAgent(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	w := advanceAgentReadPosition(t, d, "nope", 1)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)
}
