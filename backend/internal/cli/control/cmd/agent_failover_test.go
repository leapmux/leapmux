package cmd

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func TestAgentFailover_RequiresAProvider(t *testing.T) {
	t.Parallel()
	cmd := newAgentFailoverCommand()
	_, err := runAgentFailover(&cli.Invocation{Command: cmd, Args: []string{"agent"}})
	require.ErrorContains(t, err, "--provider is required")
}

func TestAgentFailover_LocatesOnlyAReplacementOnTheSameWorker(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct{ tabID, workerID, want string }{
		{"old", "worker", ""},
		{"next", "worker", "next"},
		{"next", "different-worker", ""},
		{"", "", ""},
	} {
		got, err := locatedReplacement(t.Context(), func(_ context.Context, kind v1.TabType, id string) (*v1.WorkspaceTab, error) {
			require.Equal(t, v1.TabType_TAB_TYPE_AGENT, kind)
			require.Equal(t, "old", id)
			if fixture.tabID == "" {
				return nil, connect.NewError(connect.CodeNotFound, "missing")
			}
			return &v1.WorkspaceTab{Tab: &v1.TabIdent{TabType: kind, TabId: fixture.tabID}, WorkerId: fixture.workerID}, nil
		}, "worker", "old")
		require.NoError(t, err)
		require.Equal(t, fixture.want, got)
	}
}

func TestAgentFailoverOverIPC_UsesAnIndependentOperationContext(t *testing.T) {
	old, next := fullTestID("ag-2"), fullTestID("ag-3")
	hasDeadline := make(chan bool, 1)
	startAgentWorker(t, old, funcDispatcher(func(ctx context.Context, _ channel.Caller, req *v1.InnerRpcRequest, w channel.ResponseWriter) {
		if req.GetMethod() != rpc.WorkerAgentServiceFailoverAgentProcedure {
			return
		}
		_, limited := ctx.Deadline()
		hasDeadline <- limited
		writeProtoResponse(w, &v1.FailoverAgentResponse{Agent: &v1.AgentInfo{Id: next}, ReplacedAgentId: old})
	}))

	out := runControl(t, "agent", "failover", old, "--provider", "codex")
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	require.NotEmpty(t, hasDeadline)
	require.False(t, <-hasDeadline, "the Worker controls the startup deadline")
}

func TestAgentFailoverOverIPC_PrintsTheReplacementReceipt(t *testing.T) {
	old, next := fullTestID("ag-2"), fullTestID("ag-3")
	w := &fakeBrowserWorker{}
	w.setAnswer(rpc.WorkerAgentServiceFailoverAgentProcedure, func([]byte) (proto.Message, error) {
		return &v1.FailoverAgentResponse{
			Agent: &v1.AgentInfo{Id: next}, ReplacedAgentId: old,
			MigratedQueueItems: 3, ReparentedChildren: 2, UndeliveredQueueItems: 1,
		}, nil
	})
	startAgentWorker(t, old, w)
	args := []string{"agent", "failover", old, "--provider", "codex", "--note", "Continue the review", "--request-id", "failover-test"}

	json := runControl(t, args...)
	require.Equal(t, cli.ExitOK, json.Code, "stderr: %s", json.Stderr)
	require.JSONEq(t, fmt.Sprintf(`{"data":{"id":%q,"replaced_agent_id":%q,"request_id":"failover-test","migrated_queue_items":3,"reparented_children":2,"undelivered_queue_items":1}}`, next, old), json.Stdout)
	require.Empty(t, json.Stderr)

	text := runControlText(t, args...)
	require.Equal(t, cli.ExitOK, text.Code, "stderr: %s", text.Stderr)
	require.Equal(t, fmt.Sprintf("id:                      %s\nreplaced_agent_id:       %s\nrequest_id:              failover-test\nmigrated_queue_items:    3\nreparented_children:     2\nundelivered_queue_items: 1\n", next, old), text.Stdout)
	require.Empty(t, text.Stderr)

	calls := w.recorded(rpc.WorkerAgentServiceFailoverAgentProcedure)
	require.Len(t, calls, 2)
	for _, call := range calls {
		var request v1.FailoverAgentRequest
		require.NoError(t, proto.Unmarshal(call.payload, &request))
		require.Equal(t, old, request.GetAgentId())
		require.Equal(t, v1.AgentProvider_AGENT_PROVIDER_CODEX, request.GetTargetProvider())
		require.Equal(t, "Continue the review", request.GetHandoffNote())
		require.Equal(t, "failover-test", request.GetRequestId())
	}
}
