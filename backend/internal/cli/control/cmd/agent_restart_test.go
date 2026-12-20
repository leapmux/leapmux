package cmd

import (
	"context"
	"strings"
	"sync"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func restartSuccess() *leapmuxv1.RestartAgentResponse {
	return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_Restarted{Restarted: &leapmuxv1.AgentStatusChange{Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}}}
}

type restartDispatcher struct {
	mu      sync.Mutex
	agents  []*leapmuxv1.AgentInfo
	calls   []*leapmuxv1.RestartAgentRequest
	respond func(*leapmuxv1.RestartAgentRequest) *leapmuxv1.RestartAgentResponse
}

func (d *restartDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch req.Method {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{Agents: d.agents})
	case leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure:
		var in leapmuxv1.RestartAgentRequest
		if err := proto.Unmarshal(req.Payload, &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.calls = append(d.calls, &in)
		if d.respond != nil {
			result := d.respond(&in)
			if result == nil {
				_ = w.SendError(int32(codes.FailedPrecondition), "replacement refused")
				return
			}
			writeProtoResponse(w, result)
		} else {
			writeProtoResponse(w, restartSuccess())
		}
	default:
		_ = w.SendError(int32(codes.Unimplemented), req.Method)
	}
}

func restartCLI(t *testing.T) *restartDispatcher {
	t.Helper()
	d := &restartDispatcher{}
	hub := &recordingHub{workers: workerRows("worker-A")}
	for _, id := range []string{"agent-1", "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333"} {
		hub.tabs = append(hub.tabs, &leapmuxv1.WorkspaceTab{Tab: &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, WorkerId: "worker-A", WorkspaceId: "ws-1"})
		d.agents = append(d.agents, &leapmuxv1.AgentInfo{Id: id, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAgentRestart: true, Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE})
	}
	startSpawnIPC(t, hub, d)
	return d
}

func TestAgentRestartTargets(t *testing.T) {
	d := restartCLI(t)
	for _, args := range [][]string{{}, {" "}, {"ag-aaaa1111", ""}} {
		runControl(t, append([]string{"agent", "restart"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	for _, selector := range []string{"missing-tab", "children"} {
		runControl(t, "agent", "restart", selector).Failure(t)
	}
	runControl(t, "agent", "restart", "ag-aaaa1111", "--workspace", "missing-workspace").Failure(t)
	d.agents[2].Status = leapmuxv1.AgentStatus_AGENT_STATUS_STARTING
	runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222").requireFailure(t, cli.CodeConflict)
	d.agents[2].Status = leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE
	d.agents[2].ParentAgentId = "ag-aaaa1111"
	runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222").requireFailure(t, cli.CodeConflict)
	d.agents[2].ParentAgentId = ""
	d.agents[2].AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	failure := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222").requireFailure(t, cli.CodeConflict)
	for _, part := range []string{"Worker owner", "Restart Hermes Gateway", "Hermes tab", "Worker menu"} {
		assert.Contains(t, strings.Join(failure.Hints, " "), part)
	}
	assert.Empty(t, d.calls)
}

func TestAgentRestartSelf(t *testing.T) {
	d := restartCLI(t)
	runControl(t, "agent", "restart", "self").requireFailure(t, cli.CodeSelfTargetRefused)
	runControl(t, "agent", "restart", "ag-aaaa1111", "agent-1", "--allow-busy").requireFailure(t, cli.CodeSelfTargetRefused)
	t.Setenv(controlenv.TabIDVariable, "ag-aaaa1111")
	runControl(t, "agent", "restart", "ag-aaaa1111").requireFailure(t, cli.CodeSelfTargetRefused)
	assert.Empty(t, d.calls)
	data := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222", "--allow-self").Data(t)
	require.Len(t, d.calls, 2)
	assert.Equal(t, "ag-bbbb2222", d.calls[0].AgentId)
	assert.False(t, d.calls[0].AllowSelf)
	assert.True(t, d.calls[1].AllowSelf)
	assert.Equal(t, "ag-aaaa1111", data["agents"].([]any)[0].(map[string]any)["id"])
}

func TestAgentRestartBusy(t *testing.T) {
	d := restartCLI(t)
	const id = "ag-aaaa1111"
	d.agents[1].ActivityState = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	runControl(t, "agent", "restart", id).requireFailure(t, cli.CodeTabBusyRefused)
	assert.Empty(t, d.calls)
	d.agents[1].ActivityState = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	approval := &leapmuxv1.AgentRestartConfirmation{AgentId: id, AgentProvider: d.agents[1].AgentProvider, ProcessInstanceId: "physical", OutputGeneration: 2, SessionLifetimeId: "lifetime", PromptPending: true}
	d.respond = func(r *leapmuxv1.RestartAgentRequest) *leapmuxv1.RestartAgentResponse {
		if r.Approval == nil {
			return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: approval}}
		}
		return restartSuccess()
	}
	runControl(t, "agent", "restart", id).requireFailure(t, cli.CodeTabBusyRefused)
	runControl(t, "agent", "restart", id, "--allow-busy").Data(t)
	require.Len(t, d.calls, 3)
	assert.True(t, proto.Equal(approval, d.calls[2].Approval))
}

func TestAgentRestartResults(t *testing.T) {
	d := restartCLI(t)
	d.agents[1].AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	d.respond = func(r *leapmuxv1.RestartAgentRequest) *leapmuxv1.RestartAgentResponse {
		if r.AgentId == "ag-bbbb2222" {
			return nil
		}
		reply := restartSuccess()
		if r.AgentId == "ag-cccc3333" {
			return reply
		}
		reply.GetRestarted().AgentProvider = d.agents[1].AgentProvider
		reply.IdentityPending = true
		reply.PausedChildIds = []string{"child1", "child2"}
		return reply
	}
	data := runControl(t, "agent", "restart", "ag-aaaa1111").Data(t)
	assert.Equal(t, true, data["identity_pending"])
	assert.Equal(t, []any{"child1", "child2"}, data["paused_child_ids"])
	quiet := runControlText(t, "agent", "restart", "ag-aaaa1111", "--quiet")
	assert.Equal(t, "ag-aaaa1111\n", quiet.Stdout)
	text := runControlText(t, "agent", "restart", "ag-aaaa1111")
	assert.Contains(t, text.Stderr, "child1")
	assert.Contains(t, text.Stderr, "next message")
	failure := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333").requireFailure(t, cli.CodeConflict)
	for _, part := range []string{"child1", "child2", "next message", "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333"} {
		assert.Contains(t, strings.Join(failure.Hints, " "), part)
	}
	require.Len(t, d.calls, 5)
	quietBatch := runControlText(t, "agent", "restart", "ag-aaaa1111", "ag-cccc3333", "--quiet")
	assert.Equal(t, "ag-aaaa1111\nag-cccc3333\n", quietBatch.Stdout)
	assert.Empty(t, quietBatch.Stderr)
	assert.Len(t, d.calls, 7)
}

func TestAgentRestartTargetsAcrossWorkers(t *testing.T) {
	for _, online := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing worker", true: "both workers"}[online], func(t *testing.T) {
			hub := &recordingHub{workers: workerRows("worker-A")}
			if online {
				hub.workers = workerRows("worker-A", "worker-B")
			}
			d := &restartDispatcher{}
			for i, id := range []string{"ag-aaaa1111", "ag-bbbb2222"} {
				hub.tabs = append(hub.tabs, &leapmuxv1.WorkspaceTab{Tab: &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, WorkerId: []string{"worker-A", "worker-B"}[i], WorkspaceId: "ws-1"})
				d.agents = append(d.agents, &leapmuxv1.AgentInfo{Id: id, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAgentRestart: true})
			}
			h := startHubChannelHarness(t, hub, d)
			out := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222", "ag-aaaa1111", "--hub", h.url)
			if !online {
				out.requireFailure(t, cli.CodeNotFound)
				assert.Empty(t, d.calls)
				return
			}
			data := out.Data(t)
			assert.Len(t, data["agents"], 2)
			require.Len(t, d.calls, 2)
			assert.Equal(t, "ag-aaaa1111", d.calls[0].AgentId)
			assert.Equal(t, "ag-bbbb2222", d.calls[1].AgentId)
		})
	}
}

func TestAgentRestartResultsInvalidReply(t *testing.T) {
	for _, mode := range []string{"empty", "inactive", "unexpected pending", "unsorted", "duplicate", "root", "stale", "repeated challenge"} {
		t.Run(mode, func(t *testing.T) {
			d := restartCLI(t)
			d.respond = func(req *leapmuxv1.RestartAgentRequest) *leapmuxv1.RestartAgentResponse {
				switch mode {
				case "empty":
					return &leapmuxv1.RestartAgentResponse{}
				case "unexpected pending":
					result := restartSuccess()
					result.IdentityPending = true
					return result
				case "unsorted", "duplicate", "root":
					result := restartSuccess()
					result.PausedChildIds = map[string][]string{"unsorted": {"z", "a"}, "duplicate": {"a", "a"}, "root": {req.AgentId}}[mode]
					return result
				case "inactive":
					result := restartSuccess()
					result.GetRestarted().Status = leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE
					return result
				case "stale":
					if req.Approval != nil {
						return nil
					}
				}
				challenge := &leapmuxv1.AgentRestartConfirmation{AgentId: req.AgentId, AgentProvider: d.agents[1].AgentProvider, SessionLifetimeId: "lifetime", ProcessInstanceId: "instance", OutputGeneration: 1, BackgroundWork: true}
				return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: challenge}}
			}
			failure := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222", "--allow-busy").Failure(t)
			assert.Contains(t, strings.Join(failure.Hints, " "), "ag-bbbb2222")
			if mode != "stale" && mode != "repeated challenge" {
				assert.Len(t, d.calls, 1)
				assert.Contains(t, failure.Message, "unknown")
			} else {
				assert.Len(t, d.calls, 2)
			}
		})
	}
}

func TestAgentRestartRejectsMalformedChallenge(t *testing.T) {
	for _, fault := range []string{"foreign agent", "provider", "stopped", "process", "generation", "lifetime", "idle", "pending", "children"} {
		t.Run(fault, func(t *testing.T) {
			d := restartCLI(t)
			d.respond = func(req *leapmuxv1.RestartAgentRequest) *leapmuxv1.RestartAgentResponse {
				challenge := &leapmuxv1.AgentRestartConfirmation{
					AgentId: req.AgentId, AgentProvider: d.agents[1].AgentProvider,
					SessionLifetimeId: "lifetime", ProcessInstanceId: "process",
					OutputGeneration: 1, TurnActive: true,
				}
				result := &leapmuxv1.RestartAgentResponse{
					Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: challenge},
				}
				switch fault {
				case "foreign agent":
					challenge.AgentId = "ag-bbbb2222"
				case "provider":
					challenge.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
				case "stopped":
					challenge.Stopped = true
				case "process":
					challenge.ProcessInstanceId = ""
				case "generation":
					challenge.OutputGeneration = -1
				case "lifetime":
					challenge.SessionLifetimeId = ""
				case "idle":
					challenge.TurnActive = false
				case "pending":
					result.IdentityPending = true
				case "children":
					result.PausedChildIds = []string{"child"}
				}
				return result
			}
			failure := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222", "--allow-busy").requireFailure(t, cli.CodeInternal)
			assert.Contains(t, failure.Message, "unknown")
			assert.Contains(t, strings.Join(failure.Hints, " "), "not attempted: ag-bbbb2222")
			require.Len(t, d.calls, 1)
			assert.Equal(t, "ag-aaaa1111", d.calls[0].AgentId)
			assert.Nil(t, d.calls[0].Approval)
		})
	}
}
