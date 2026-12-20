package cmd

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func restartSuccess() *leapmuxv1.RestartAgentResponse {
	return &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_Restarted{Restarted: &leapmuxv1.AgentRestartSuccess{ActiveStatus: &leapmuxv1.AgentStatusChange{Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}}}}
}

func restartSuccessWithWarnings() *leapmuxv1.RestartAgentResponse {
	reply := restartSuccess()
	reply.GetRestarted().ActiveStatus.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	reply.GetRestarted().IdentityPending = true
	reply.GetRestarted().PausedChildIds = []string{"child1", "child2"}
	return reply
}

type restartDispatcher struct {
	mu      sync.Mutex
	agents  []*leapmuxv1.AgentInfo
	calls   []*leapmuxv1.RestartAgentRequest
	respond func(*leapmuxv1.RestartAgentRequest, channel.ResponseWriter)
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
			d.respond(&in, w)
		} else {
			writeProtoResponse(w, restartSuccess())
		}
	default:
		_ = w.SendError(int32(codes.Unimplemented), req.Method)
	}
}

func restartCLI(t *testing.T) (*restartDispatcher, spawnedIPC) {
	t.Helper()
	d := &restartDispatcher{}
	hub := &recordingHub{workers: workerRows("worker-A")}
	for _, id := range []string{"agent-1", "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333"} {
		hub.tabs = append(hub.tabs, &leapmuxv1.WorkspaceTab{Tab: &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, WorkerId: "worker-A", WorkspaceId: "ws-1"})
		d.agents = append(d.agents, &leapmuxv1.AgentInfo{Id: id, Title: "Title " + id, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAgentRestart: true, Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE})
	}
	return d, startSpawnIPC(t, hub, d)
}

func TestAgentRestartTargets(t *testing.T) {
	d, _ := restartCLI(t)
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
	d, _ := restartCLI(t)
	runControl(t, "agent", "restart", "self").requireFailure(t, cli.CodeSelfTargetRefused)
	runControl(t, "agent", "restart", "ag-aaaa1111", "agent-1", "--allow-busy").requireFailure(t, cli.CodeSelfTargetRefused)
	d.agents[0].ActivityState = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	args := []string{"agent", "restart", "title:Title agent-1", "ag-bbbb2222"}
	runControl(t, append(args, "--allow-busy")...).requireFailure(t, cli.CodeSelfTargetRefused)
	runControl(t, append(args, "--allow-self")...).requireFailure(t, cli.CodeTabBusyRefused)
	assert.Empty(t, d.calls)
	data := runControl(t, append(args, "--allow-self", "--allow-busy")...).Data(t)
	require.Len(t, d.calls, 2)
	assert.Equal(t, "ag-bbbb2222", d.calls[0].AgentId)
	assert.False(t, d.calls[0].AllowSelf)
	assert.Equal(t, "agent-1", d.calls[1].AgentId)
	assert.True(t, d.calls[1].AllowSelf)
	assert.Equal(t, []any{map[string]any{"id": "agent-1"}, map[string]any{"id": "ag-bbbb2222"}}, data["agents"])

	t.Setenv(controlenv.TabIDVariable, "ag-aaaa1111")
	runControl(t, "agent", "restart", "ag-aaaa1111").requireFailure(t, cli.CodeSelfTargetRefused)
	assert.Len(t, d.calls, 2)
}

func TestAgentRestartBusy(t *testing.T) {
	d, _ := restartCLI(t)
	const id = "ag-aaaa1111"
	d.agents[1].ActivityState = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	runControl(t, "agent", "restart", id).requireFailure(t, cli.CodeTabBusyRefused)
	assert.Empty(t, d.calls)
	d.agents[1].ActivityState = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	approval := &leapmuxv1.AgentRestartConfirmation{AgentId: id, AgentProvider: d.agents[1].AgentProvider, ProcessInstanceId: "physical", OutputGeneration: 2, SessionLifetimeId: "lifetime", PromptPending: true}
	d.respond = func(r *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
		if r.Approval == nil {
			writeProtoResponse(w, &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: approval}})
			return
		}
		writeProtoResponse(w, restartSuccess())
	}
	runControl(t, "agent", "restart", id).requireFailure(t, cli.CodeTabBusyRefused)
	runControl(t, "agent", "restart", id, "--allow-busy").Data(t)
	require.Len(t, d.calls, 3)
	assert.True(t, proto.Equal(approval, d.calls[2].Approval))
}

func TestAgentRestartDeferredIdentity(t *testing.T) {
	d, _ := restartCLI(t)
	d.respond = func(req *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
		result := restartSuccess()
		result.GetRestarted().IdentityPending = req.AgentId == "ag-aaaa1111"
		writeProtoResponse(w, result)
	}
	out := runControl(t, "agent", "restart", "ag-aaaa1111", "ag-bbbb2222")
	assert.Equal(t, map[string]any{"agents": []any{
		map[string]any{"id": "ag-aaaa1111", "identity_pending": true},
		map[string]any{"id": "ag-bbbb2222"},
	}}, out.Data(t))
}

func TestAgentRestartSingleWarnings(t *testing.T) {
	const first = "ag-aaaa1111"
	d, _ := restartCLI(t)
	d.agents[1].AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	d.respond = func(_ *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
		writeProtoResponse(w, restartSuccessWithWarnings())
	}
	single := runControl(t, "agent", "restart", first)
	assert.Equal(t, map[string]any{"id": first, "identity_pending": true, "paused_child_ids": []any{"child1", "child2"}}, single.Data(t))
	quiet := runControlText(t, "agent", "restart", first, "--quiet")
	assert.Equal(t, first+"\n", quiet.Stdout)
}

func TestAgentRestartResultsWarnings(t *testing.T) {
	const first, second = "ag-aaaa1111", "ag-bbbb2222"
	for _, format := range []string{"json", "text", "quiet"} {
		t.Run(format, func(t *testing.T) {
			d, _ := restartCLI(t)
			d.agents[1].AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
			d.respond = func(r *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
				if r.AgentId == first {
					writeProtoResponse(w, restartSuccessWithWarnings())
					return
				}
				writeProtoResponse(w, restartSuccess())
			}
			args := []string{"agent", "restart", first, second}
			switch format {
			case "json":
				out := runControl(t, args...)
				assert.Equal(t, map[string]any{"agents": []any{
					map[string]any{"id": first, "identity_pending": true, "paused_child_ids": []any{"child1", "child2"}},
					map[string]any{"id": second},
				}}, out.Data(t))
				assert.Empty(t, out.Stderr)
			case "text":
				out := runControlText(t, args...)
				assert.Equal(t, cli.ExitOK, out.Code)
				var printedIDs []string
				for _, line := range strings.Split(out.Stdout, "\n") {
					fields := strings.Fields(line)
					if len(fields) > 0 && (fields[0] == first || fields[0] == second) {
						printedIDs = append(printedIDs, fields[0])
					}
				}
				assert.Equal(t, []string{first, second}, printedIDs)
				assert.Equal(t, []string{
					first + " restarted. The next message will verify the saved session.",
					first + " restarted. Check child queues child1, child2 before resuming them.",
				}, strings.Split(strings.TrimSpace(out.Stderr), "\n"))
			case "quiet":
				out := runControlText(t, append(args, "--quiet")...)
				assert.Equal(t, cli.ExitOK, out.Code)
				assert.Equal(t, first+"\n"+second+"\n", out.Stdout)
				assert.Empty(t, out.Stderr)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			require.Len(t, d.calls, 2)
			assert.Equal(t, first, d.calls[0].AgentId)
			assert.Equal(t, second, d.calls[1].AgentId)
		})
	}
}

func TestAgentRestartResults(t *testing.T) {
	const first, second, third = "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333"
	const startupFailure = "the replacement could not start"
	for _, failureMode := range []string{"startup error", "lost reply"} {
		for _, format := range []string{"text", "json"} {
			t.Run(failureMode+"/"+format, func(t *testing.T) {
				d, ipc := restartCLI(t)
				d.agents[1].AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
				d.respond = func(r *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
					if r.AgentId == second {
						if failureMode == "lost reply" {
							// The request is recorded before its socket closes without a reply.
							_ = ipc.Server.Close()
							return
						}
						_ = w.SendErrorWithDetails(int32(codes.FailedPrecondition), startupFailure,
							leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED,
							leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED)
						return
					}
					writeProtoResponse(w, restartSuccessWithWarnings())
				}
				args := []string{"agent", "restart", first, second, third}
				code := cli.CodeConflict
				hints := []string{
					"restarted " + first,
					first + " restarted. The next message will verify the saved session.",
					first + " restarted. Check child queues child1, child2 before resuming them.",
					"check agent " + second + " before trying again",
					"not attempted: " + third,
				}
				message := startupFailure
				if failureMode == "lost reply" {
					code = cli.CodeWorkerOffline
					message = "the worker cannot be reached"
					hints = append(hints, "the restart outcome for "+second+" is unknown")
				}
				if format == "json" {
					failure := runControl(t, args...).requireFailure(t, code)
					assert.Contains(t, failure.Message, message)
					for _, hint := range hints {
						assert.Contains(t, failure.Hints, hint)
					}
					if failureMode == "startup error" {
						assert.NotContains(t, strings.Join(failure.Hints, "\n"), "unknown")
					}
				} else {
					out := runControlText(t, args...)
					assert.Equal(t, cli.ExitCode(code), out.Code)
					assert.Contains(t, out.Stderr, message)
					for _, hint := range hints {
						assert.Contains(t, out.Stderr, hint)
					}
					if failureMode == "startup error" {
						assert.NotContains(t, out.Stderr, "unknown")
					}
				}
				d.mu.Lock()
				defer d.mu.Unlock()
				require.Len(t, d.calls, 2)
				assert.Equal(t, first, d.calls[0].AgentId)
				assert.Equal(t, second, d.calls[1].AgentId)
			})
		}
	}
}

func TestAgentRestartResultsUntimedIPC(t *testing.T) {
	d, _ := restartCLI(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	liveCtx, cancel := context.WithTimeout(t.Context(), liveStopLimit)
	defer cancel()
	defer releaseOnce.Do(func() { close(release) })
	d.respond = func(_ *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
		close(entered)
		<-release
		writeProtoResponse(w, restartSuccess())
	}
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok)
	capped := *ipc.HTTPClient
	capped.Timeout = 250 * time.Millisecond
	ipc.HTTPClient = &capped
	pool := newBrowserRunPool(liveCtx)
	defer pool.Close()
	pool.peer = ipc
	ctx := context.WithValue(liveCtx, browserRunPoolKey{}, pool)
	var out, stderr bytes.Buffer
	exit := make(chan int, 1)
	go func() {
		exit <- cli.Execute(ctx, leapmuxRoot(NewCommand()), []string{"agent", "restart", "ag-aaaa1111", "--json"}, strings.NewReader(""), &out, &stderr)
	}()
	select {
	case <-entered:
	case <-liveCtx.Done():
		t.Fatal("the Worker did not receive the restart")
	}
	// The dispatcher holds the lock while the restart response is pending.
	// A second request on the ordinary lane cannot complete before its cap.
	var list leapmuxv1.ListAgentsResponse
	err = callInnerRPC(liveCtx, ipc, "worker-A", leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{}, &list)
	require.Error(t, err)
	assert.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code)
	releaseOnce.Do(func() { close(release) })
	select {
	case code := <-exit:
		data := (cliOutcome{Stdout: out.String(), Stderr: stderr.String(), Code: code}).Data(t)
		assert.Equal(t, map[string]any{"id": "ag-aaaa1111"}, data)
	case <-liveCtx.Done():
		t.Fatal("the command did not finish after the Worker answered")
	}
}

func TestAgentRestartTargetsAcrossWorkers(t *testing.T) {
	for _, online := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing worker", true: "both workers"}[online], func(t *testing.T) {
			const first, second, third = "ag-aaaa1111", "ag-bbbb2222", "ag-cccc3333"
			hub := &recordingHub{workers: workerRows("worker-A")}
			if online {
				hub.workers = workerRows("worker-A", "worker-B")
			}
			local, remote := &restartDispatcher{}, &restartDispatcher{}
			for _, tab := range []struct {
				id, worker, title string
				dispatcher        *restartDispatcher
			}{
				{first, "worker-A", "Duplicated", local},
				{second, "worker-B", "Remote review", remote},
				{third, "worker-B", "Duplicated", remote},
			} {
				hub.tabs = append(hub.tabs, &leapmuxv1.WorkspaceTab{
					Tab:      &leapmuxv1.TabIdent{TabId: tab.id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
					WorkerId: tab.worker, WorkspaceId: "ws-1",
				})
				tab.dispatcher.agents = append(tab.dispatcher.agents, &leapmuxv1.AgentInfo{
					Id: tab.id, Title: tab.title,
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAgentRestart: true,
				})
			}
			h := startHubChannelHarness(t, hub, local)
			h.managerForWorker("worker-B").SetDispatcher(harnessDispatcher(remote))
			args := []string{"agent", "restart", "ag-aaaa", "title:Remote review", third, first, "--hub", h.url}
			if !online {
				runControl(t, "agent", "restart", first, second, "--hub", h.url).requireFailure(t, cli.CodeNotFound)
				assert.Empty(t, local.calls)
				assert.Empty(t, remote.calls)
				return
			}
			ambiguous := runControl(t, "agent", "restart", "title:Duplicated", "--hub", h.url).requireFailure(t, cli.CodeAmbiguousTarget)
			assert.Len(t, ambiguous.Candidates, 2)
			assert.Empty(t, local.calls)
			assert.Empty(t, remote.calls)
			assert.Equal(t, map[string]any{"agents": []any{
				map[string]any{"id": first}, map[string]any{"id": second}, map[string]any{"id": third},
			}}, runControl(t, args...).Data(t))
			quiet := runControlText(t, append(args, "--quiet")...)
			assert.Equal(t, cli.ExitOK, quiet.Code)
			assert.Equal(t, first+"\n"+second+"\n"+third+"\n", quiet.Stdout)
			assert.Empty(t, quiet.Stderr)
			require.Len(t, local.calls, 2)
			for _, call := range local.calls {
				assert.Equal(t, first, call.AgentId)
			}
			require.Len(t, remote.calls, 4)
			for i, id := range []string{second, third, second, third} {
				assert.Equal(t, id, remote.calls[i].AgentId)
			}
		})
	}
}

func TestAgentRestartResultsInvalidReply(t *testing.T) {
	for _, mode := range []string{"empty", "missing status", "inactive", "unsorted", "duplicate", "root", "stale", "repeated challenge"} {
		t.Run(mode, func(t *testing.T) {
			d, _ := restartCLI(t)
			d.respond = func(req *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
				switch mode {
				case "empty":
					writeProtoResponse(w, &leapmuxv1.RestartAgentResponse{})
					return
				case "unsorted", "duplicate", "root":
					result := restartSuccess()
					result.GetRestarted().PausedChildIds = map[string][]string{"unsorted": {"z", "a"}, "duplicate": {"a", "a"}, "root": {req.AgentId}}[mode]
					writeProtoResponse(w, result)
					return
				case "missing status":
					result := restartSuccess()
					result.GetRestarted().ActiveStatus = nil
					writeProtoResponse(w, result)
					return
				case "inactive":
					result := restartSuccess()
					result.GetRestarted().ActiveStatus.Status = leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE
					writeProtoResponse(w, result)
					return
				case "stale":
					if req.Approval != nil {
						_ = w.SendError(int32(codes.FailedPrecondition), "replacement refused")
						return
					}
				}
				challenge := &leapmuxv1.AgentRestartConfirmation{AgentId: req.AgentId, AgentProvider: d.agents[1].AgentProvider, SessionLifetimeId: "lifetime", ProcessInstanceId: "instance", OutputGeneration: 1, BackgroundWork: true}
				writeProtoResponse(w, &leapmuxv1.RestartAgentResponse{Result: &leapmuxv1.RestartAgentResponse_ConfirmationRequired{ConfirmationRequired: challenge}})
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
	for _, fault := range []string{"foreign agent", "provider", "stopped", "process", "generation", "lifetime", "idle"} {
		t.Run(fault, func(t *testing.T) {
			d, _ := restartCLI(t)
			d.respond = func(req *leapmuxv1.RestartAgentRequest, w channel.ResponseWriter) {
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

				}
				writeProtoResponse(w, result)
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
