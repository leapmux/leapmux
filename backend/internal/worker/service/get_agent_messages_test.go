package service

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func getAgentMessages(t *testing.T, d testRPCDispatcher, req *leapmuxv1.GetAgentMessagesRequest) (*leapmuxv1.GetAgentMessagesResponse, *testResponseWriter) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, req, w)
	if len(w.responses) == 0 {
		return nil, w
	}
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp, w
}

func TestMessageSupplementProjectionGetRejectsShadowedPrivateState(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	agentID, _, seq := createShadowedPrivateProjectionRow(t, svc)
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: agentID,
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: seq}},
	}, writer)
	assertPrivateProjectionRefusal(t, writer)
}

func TestGetAgentMessages_ReturnsTheRowOfASequence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                 "m2", AgentID: "agent-1", Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:   []byte(`{"content":"other"}`),
		CreatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	seq, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                 "m1",
		AgentID:            "agent-1",
		Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:            []byte(`{"content":"hello world"}`),
		LandmarkKind:       workerdb.OptionalStorageEnum(leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE),
		CreatedAt:          sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: seq}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(1), resp.GetServedLookups())
	require.Len(t, resp.GetMessages(), 1)
	assert.Equal(t, "m1", resp.GetMessages()[0].GetId())
	assert.Equal(t, seq, resp.GetMessages()[0].GetSeq())
	assert.Equal(t, []byte(`{"content":"hello world"}`), resp.GetMessages()[0].GetContent())
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, resp.GetMessages()[0].GetLandmarkKind())
}

func TestGetAgentMessages_OmitsAMissingSequence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	seedLandmark(t, svc, "agent-1", "existing-message", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 999}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Empty(t, resp.GetMessages())
	assert.Equal(t, int32(1), resp.GetServedLookups())
}

func TestGetAgentMessages_ReturnsThePrecedingRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 6; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}
	_, err := svc.Queries.DeleteMessageByAgentAndID(ctx, db.DeleteMessageByAgentAndIDParams{AgentID: "agent-1", ID: "m4"})
	require.NoError(t, err)

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 6, PrecedingRows: 3}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(1), resp.GetServedLookups())
	var seqs []int64
	for _, msg := range resp.GetMessages() {
		seqs = append(seqs, msg.GetSeq())
	}
	assert.Equal(t, []int64{2, 3, 5, 6}, seqs)
}

func TestGetAgentMessages_ReturnsEachRowOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 5; i++ {
		seedLandmark(t, svc, "agent-1", fmt.Sprintf("m%d", i), leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	}

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{
			{Seq: 5, PrecedingRows: 2},
			{Seq: 4, PrecedingRows: 2},
		},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(2), resp.GetServedLookups())
	var seqs []int64
	for _, msg := range resp.GetMessages() {
		seqs = append(seqs, msg.GetSeq())
	}
	assert.Equal(t, []int64{2, 3, 4, 5}, seqs)
}

func TestGetAgentMessages_RefusesANegativePrecedingCount(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1, PrecedingRows: -1}},
	})
	assert.Nil(t, resp)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestGetAgentMessages_RefusesASequenceBelowOne(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	for _, seq := range []int64{0, -5} {
		resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
			AgentId: "agent-1",
			Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: seq}},
		})
		assert.Nil(t, resp)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	}
}

func TestGetAgentMessages_RefusesMoreRowsThanOnePage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	lookups := make([]*leapmuxv1.AgentMessageLookup, 26)
	for i := range lookups {
		lookups[i] = &leapmuxv1.AgentMessageLookup{Seq: int64(i + 1), PrecedingRows: 1}
	}
	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{AgentId: "agent-1", Lookups: lookups})
	assert.Nil(t, resp)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestGetAgentMessages_RefusesAHugePrecedingCount(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1, PrecedingRows: math.MaxInt32}},
	})
	assert.Nil(t, resp)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestGetAgentMessages_AcceptsExactlyOnePage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	lookups := make([]*leapmuxv1.AgentMessageLookup, 25)
	for i := range lookups {
		lookups[i] = &leapmuxv1.AgentMessageLookup{Seq: int64(i + 1), PrecedingRows: 1}
	}
	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{AgentId: "agent-1", Lookups: lookups})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(25), resp.GetServedLookups())
}

func TestGetAgentMessages_AcceptsOneLookupWithAWholePage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 50, PrecedingRows: 49}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(1), resp.GetServedLookups())
}

func TestGetAgentMessages_StopsAtThePayloadBudget(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	payload := []byte(strings.Repeat("a", 512))
	for i := 1; i <= 3; i++ {
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
			ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID:                 fmt.Sprintf("m%d", i),
			AgentID:            "agent-1",
			Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			Content:            payload,
			CreatedAt:          sqltime.NewSQLiteTime(time.Unix(1700000000, 0).UTC()),
		})
		require.NoError(t, err)
	}

	// Measure the exact size of one converted message, then size MaxMessageSize to fit two.
	probe, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}, {Seq: 3}},
	})
	require.Empty(t, w.errors)
	require.Len(t, probe.GetMessages(), 3)
	twoSize := proto.Size(probe.GetMessages()[0]) + proto.Size(probe.GetMessages()[1])
	threeSize := twoSize + proto.Size(probe.GetMessages()[2])
	svc.MaxMessageSize = twoSize + (threeSize-twoSize)/2

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}, {Seq: 3}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Equal(t, int32(2), resp.GetServedLookups())
	require.Len(t, resp.GetMessages(), 2)
	assert.Equal(t, int64(1), resp.GetMessages()[0].GetSeq())
	assert.Equal(t, int64(2), resp.GetMessages()[1].GetSeq())
}

func TestGetAgentMessages_ServesRowsThatFillTheBudgetExactly(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	payload := []byte(strings.Repeat("b", 256))
	for i := 1; i <= 2; i++ {
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
			ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID:                 fmt.Sprintf("m%d", i),
			AgentID:            "agent-1",
			Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			Content:            payload,
			CreatedAt:          sqltime.NewSQLiteTime(time.Unix(1700000000, 0).UTC()),
		})
		require.NoError(t, err)
	}

	probe, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}},
	})
	require.Empty(t, w.errors)
	require.Len(t, probe.GetMessages(), 2)
	exactBudget := proto.Size(probe.GetMessages()[0]) + proto.Size(probe.GetMessages()[1])

	svc.MaxMessageSize = exactBudget
	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}},
	})
	require.Empty(t, w.errors)
	assert.Equal(t, int32(2), resp.GetServedLookups())
	require.Len(t, resp.GetMessages(), 2)

	svc.MaxMessageSize = exactBudget - 1
	resp, w = getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}},
	})
	require.Empty(t, w.errors)
	assert.Equal(t, int32(1), resp.GetServedLookups())
	require.Len(t, resp.GetMessages(), 1)
	assert.Equal(t, int64(1), resp.GetMessages()[0].GetSeq())
}

func TestGetAgentMessages_ServesNothingWhenTheFirstLookupExceedsTheBudget(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	for i := 1; i <= 2; i++ {
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
			ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID:                 fmt.Sprintf("m%d", i),
			AgentID:            "agent-1",
			Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			Content:            []byte(strings.Repeat("c", 512)),
			CreatedAt:          sqltime.NewSQLiteTime(time.Unix(1700000000, 0).UTC()),
		})
		require.NoError(t, err)
	}

	svc.MaxMessageSize = 64
	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Empty(t, resp.GetMessages())
	assert.Equal(t, int32(0), resp.GetServedLookups())
}

func TestGetAgentMessages_EmptyList(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{AgentId: "agent-1"})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Empty(t, resp.GetMessages())
	assert.Equal(t, int32(0), resp.GetServedLookups())
}

func TestGetAgentMessages_ClosedAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	seedLandmark(t, svc, "agent-1", "m1", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	seedLandmark(t, svc, "agent-1", "m2", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-1")))

	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "agent-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}, {Seq: 2}},
	})
	require.Empty(t, w.errors)
	require.NotNil(t, resp)
	assert.Empty(t, resp.GetMessages())
	assert.Equal(t, int32(2), resp.GetServedLookups())
}

func TestGetAgentMessages_UnknownAgent(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	resp, w := getAgentMessages(t, d, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "nope",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}},
	})
	assert.Nil(t, resp)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)
}
