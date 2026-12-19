package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

type codedWorkerDispatcher struct {
	fn func(method string, body []byte) (proto.Message, error)
}

func (w *codedWorkerDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	msg, err := w.fn(req.GetMethod(), req.GetPayload())
	if err != nil {
		code := int32(connect.CodeOf(err))
		if code == 0 {
			code = int32(connect.CodeInternal)
		}
		var ce *connect.Error
		if connectErr, ok := err.(*connect.Error); ok {
			ce = connectErr
		}
		text := err.Error()
		if ce != nil {
			text = ce.Message()
		}
		_ = rw.SendError(code, text)
		return
	}
	writeProtoResponse(rw, msg)
}

func startForkIPC(t *testing.T, hubFn func(string, []byte) (proto.Message, error), workerFn func(string, []byte) (proto.Message, error)) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{}, &codedWorkerDispatcher{fn: workerFn}, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: hubFn}
		r.CrossWorker = &terminalPSCrossWorker{call: func(_ context.Context, target string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
			if target != "worker-B" {
				return nil, assert.AnError
			}
			msg, err := workerFn(req.GetMethod(), req.GetPayload())
			if err != nil {
				return nil, err
			}
			if resp, ok := msg.(*leapmuxv1.OpenAgentResponse); ok {
				resp.Agent.WorkerId = target
			}
			return proto.Marshal(msg)
		}}
	})
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
}

func TestAgentFork_UseWorktreeDirectoryValidation(t *testing.T) {
	srcID := fullTestID("ag-fksrc")
	wsID := fullTestID("ws-fkwt")
	tileID := fullTestID("tl-fkwt")

	makeEnv := func(t *testing.T, captured *[]*leapmuxv1.OpenAgentRequest) {
		t.Helper()
		startForkIPC(t,
			func(method string, _ []byte) (proto.Message, error) {
				tab := &leapmuxv1.WorkspaceTab{
					Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
					WorkspaceId: wsID,
					TileId:      tileID,
					WorkerId:    "worker-A",
				}
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
				case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
					return &leapmuxv1.ListWorkersResponse{
						Workers: []*leapmuxv1.Worker{
							{Id: "worker-A", Online: true},
							{Id: "worker-B", Online: true},
						},
					}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
					return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true, SupportsAdditionalDirsOnFork: true}}}, nil
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					var request leapmuxv1.ListAgentsRequest
					if err := proto.Unmarshal(body, &request); err != nil {
						return nil, err
					}
					for _, launched := range *captured {
						if request.GetTabIds()[0] == launched.GetCreation().GetTabId() {
							return &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{{
								Id: launched.GetCreation().GetTabId(), Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
							}}}, nil
						}
					}
					return &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{{
							Id:         srcID,
							Title:      "Source",
							WorkerId:   "worker-A",
							WorkingDir: "/repo/source", AdditionalDirs: []string{"/private"},
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						}},
					}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					var req leapmuxv1.OpenAgentRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					*captured = append(*captured, &req)
					return &leapmuxv1.OpenAgentResponse{
						Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
							WorkspaceId: wsID,
							TileId:      tileID,
							Position:    "a1",
						},
					}, nil
				default:
					return nil, assert.AnError
				}
			},
		)
	}

	t.Run("new branch and base preserve Unicode whitespace", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		const branch = "topic\u00a0"
		runControl(t, "agent", "fork", srcID, "--new-branch", branch, "--base", "origin/"+branch, "--no-focus").Data(t)
		require.Len(t, captured, 1)
		creation := captured[0].GetGitSetup().GetCreateBranch()
		assert.Equal(t, branch, creation.GetName())
		assert.Equal(t, "origin/"+branch, creation.GetBaseBranch())
	})

	t.Run("only explicit additional directories reach each fork", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		runControl(t, "agent", "fork", srcID, "--scratch").requireFailure(t, cli.CodeUsage)
		runControl(t, "agent", "fork", srcID, "--add-dir", "/other", "--no-focus").Data(t)
		runControl(t, "agent", "fork", srcID, "--fresh", "--worker", "worker-B", "--scratch", "--no-focus").Data(t)
		require.Len(t, captured, 2)
		require.Equal(t, []string{"/other"}, captured[0].GetAdditionalDirs())
		require.Empty(t, captured[1].GetAdditionalDirs())
		require.Empty(t, captured[1].GetWorkingDir())
		require.True(t, captured[1].GetScratch())
	})

	t.Run("use-worktree path clears inherited source WorkingDir", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		_ = runControl(t, "agent", "fork", srcID, "--use-worktree", "path:/wt/existing", "--no-focus").Data(t)
		require.Len(t, captured, 1)
		assert.Equal(t, "", captured[0].GetWorkingDir())
		assert.Equal(t, "/wt/existing", captured[0].GetGitSetup().GetUseWorktree().GetPath())
	})

	t.Run("use-worktree branch on same worker defaults to source WorkingDir", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		_ = runControl(t, "agent", "fork", srcID, "--use-worktree", "branch:feat-1", "--no-focus").Data(t)
		require.Len(t, captured, 1)
		assert.Equal(t, "/repo/source", captured[0].GetWorkingDir())
		assert.Equal(t, "feat-1", captured[0].GetGitSetup().GetUseWorktree().GetBranch())
	})

	t.Run("use-worktree with whitespace-only --dir fails with usage error", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		f := runControl(t, "agent", "fork", srcID, "--use-worktree", "branch:feat-1", "--dir", "   ", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--dir is empty")
		assert.Empty(t, captured)
	})

	t.Run("use-worktree branch across workers without --dir fails with usage error", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		f := runControl(t, "agent", "fork", srcID, "--fresh", "--worker", "worker-B", "--use-worktree", "branch:feat-1", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "branch selection requires --dir on the selected worker")
		assert.Empty(t, captured)
	})
}

func TestAgentFork_HistoryForkFreshAndPositionalPrompt(t *testing.T) {
	srcID := fullTestID("ag-fkhist")
	wsID := fullTestID("ws-fkhist")
	tileID := fullTestID("tl-fkhist")

	makeEnv := func(t *testing.T, captured *[]*leapmuxv1.OpenAgentRequest) {
		t.Helper()
		tab := &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		}
		startForkIPC(t,
			func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
				case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
					return &leapmuxv1.ListWorkersResponse{
						Workers: []*leapmuxv1.Worker{
							{Id: "worker-A", Online: true},
							{Id: "worker-B", Online: true},
						},
					}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					return &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{{
							Id:               srcID,
							Title:            "Source",
							WorkerId:         "worker-A",
							WorkingDir:       "/repo/source",
							ForkCapabilities: &leapmuxv1.AgentForkCapabilities{ActiveSource: true, StoredSource: true},
							AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						}},
					}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					var req leapmuxv1.OpenAgentRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					*captured = append(*captured, &req)
					return &leapmuxv1.OpenAgentResponse{
						Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
							WorkspaceId: wsID,
							TileId:      tileID,
							Position:    "a1",
						},
					}, nil
				default:
					return nil, assert.AnError
				}
			},
		)
	}

	t.Run("default fork populates ForkSource with source agent ID", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		_ = runControl(t, "agent", "fork", srcID, "--no-focus").Data(t)
		require.Len(t, captured, 1)
		require.NotNil(t, captured[0].GetForkSource())
		assert.Equal(t, srcID, captured[0].GetForkSource().GetSourceAgentId())
	})

	t.Run("history requires the source directory", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		failure := runControl(t, "agent", "fork", srcID, "--dir", "/other", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, failure.Message, "--fresh")
		assert.Empty(t, captured)
	})

	t.Run("default cross-worker fork fails with usage error pointing at --fresh", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)
		f := runControl(t, "agent", "fork", srcID, "--worker", "worker-B", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "cannot fork native conversation history across Workers")
		assert.Contains(t, f.Message, "--fresh")
		assert.Empty(t, captured)
	})

	t.Run("--fresh omits ForkSource and allows cross-worker clone", func(t *testing.T) {
		var openReq *leapmuxv1.OpenAgentRequest
		tab := &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		}
		disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
				return &leapmuxv1.ListAgentsResponse{
					Agents: []*leapmuxv1.AgentInfo{{
						Id:            srcID,
						Title:         "Source",
						WorkerId:      "worker-A",
						WorkingDir:    "/repo/source",
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					}},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
				var req leapmuxv1.OpenAgentRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				openReq = &req
				return &leapmuxv1.OpenAgentResponse{
					Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-B", Title: req.GetTitle()},
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
						WorkspaceId: wsID,
						TileId:      tileID,
						Position:    "a1",
					},
				}, nil
			default:
				return nil, assert.AnError
			}
		}}
		hub := &recordingHub{
			workers:   workerRows("worker-A", "worker-B"),
			locateTab: tab,
		}
		h := startHubChannelHarness(t, hub, disp)
		dB := harnessDispatcher(disp)
		h.managerForWorker("worker-B").SetDispatcher(dB)

		data := runControl(t, "agent", "fork", srcID, "--fresh", "--worker", "worker-B", "--no-focus", "--hub", h.url).Data(t)
		assert.Equal(t, "worker-B", data["worker_id"])
		require.NotNil(t, openReq)
		assert.Nil(t, openReq.GetForkSource())
	})

	t.Run("accepts positional prompt and -m shorthand, and rejects conflicting inputs", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)

		_ = runControl(t, "agent", "fork", srcID, "Try positional prompt", "--no-focus").Data(t)
		require.Len(t, captured, 1)
		assert.Equal(t, "Try positional prompt", captured[0].GetInitialMessage())
		assert.Equal(t, srcID, captured[0].GetForkSource().GetSourceAgentId())

		_ = runControl(t, "agent", "fork", srcID, "-m", "Try short flag", "--no-focus").Data(t)
		require.Len(t, captured, 2)
		assert.Equal(t, "Try short flag", captured[1].GetInitialMessage())

		f := runControl(t, "agent", "fork", srcID, "Positional", "-m", "Flag", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "not more than one")

		f = runControl(t, "agent", "fork", srcID, "Positional", "--file", "prompt.md", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "not more than one")

		f = runControl(t, "agent", "fork", srcID, "   ", "--no-focus").requireFailure(t, cli.CodeUsage)
		assert.Equal(t, "prompt is empty", f.Message)
		assert.Len(t, captured, 2)
	})

	t.Run("positional dash reads stdin, rejects whitespace-only stdin, and guards shared stdin with --output-schema -", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		makeEnv(t, &captured)

		_ = runControlIn(t, "Fork prompt from stdin\n", "agent", "fork", srcID, "-", "--no-focus", "--json").Data(t)
		require.Len(t, captured, 1)
		assert.Equal(t, "Fork prompt from stdin\n", captured[0].GetInitialMessage())
		assert.Equal(t, srcID, captured[0].GetForkSource().GetSourceAgentId())

		f := runControlIn(t, "  \t\n ", "agent", "fork", srcID, "-", "--no-focus", "--json").requireFailure(t, cli.CodeUsage)
		assert.Equal(t, "prompt is empty", f.Message)

		f = runControlIn(t, "Fork prompt\n", "agent", "fork", srcID, "-", "--wait", "--output-schema", "-", "--no-focus", "--json").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--output-schema cannot read stdin because the prompt already reads stdin")
		assert.Len(t, captured, 1, "failed stdin validations must not open a forked agent")
	})
}

func TestAgentFork_RejectsMismatchedWorkspaceAndTile(t *testing.T) {
	srcID := fullTestID("ag-fkpl")
	ws1 := fullTestID("ws-pl1")
	ws2 := fullTestID("ws-pl2")
	tileInWS1 := fullTestID("tl-pl1")
	openCalled := false

	startForkIPC(t,
		func(method string, _ []byte) (proto.Message, error) {
			tab := &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
				WorkspaceId: ws1,
				TileId:      tileInWS1,
				WorkerId:    "worker-A",
			}
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			case leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
				return &leapmuxv1.ListWorkspacesResponse{
					Workspaces: []*leapmuxv1.Workspace{
						{Id: ws1, Title: "WS 1"},
						{Id: ws2, Title: "WS 2"},
					},
				}, nil
			case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
				return &leapmuxv1.LocateTileResponse{WorkspaceId: ws1}, nil
			default:
				return &leapmuxv1.ListWorkspacesResponse{}, nil
			}
		},
		func(method string, _ []byte) (proto.Message, error) {
			if method == leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure {
				openCalled = true
			}
			return &leapmuxv1.ListAgentsResponse{}, nil
		},
	)

	f := runControl(t, "agent", "fork", srcID, "--workspace", ws2, "--tile", tileInWS1, "--no-focus").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "conflicting inputs")
	assert.False(t, openCalled)
}

func TestAgentFork_PostOpenEnqueueFailureReportsInProgressWithCreatedAgentHint(t *testing.T) {
	srcID := fullTestID("ag-fkpo")
	wsID := fullTestID("ws-fkpo")
	tileID := fullTestID("tl-fkpo")
	attachPath := filepath.Join(t.TempDir(), "note.txt")
	require.NoError(t, os.WriteFile(attachPath, []byte("hello"), 0o600))

	var openedID string
	var rpcOrder []string

	startForkIPC(t,
		func(method string, _ []byte) (proto.Message, error) {
			tab := &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
				WorkspaceId: wsID,
				TileId:      tileID,
				WorkerId:    "worker-A",
			}
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			default:
				return &leapmuxv1.ListWorkspacesResponse{}, nil
			}
		},
		func(method string, body []byte) (proto.Message, error) {
			rpcOrder = append(rpcOrder, method)
			switch method {
			case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
				return &leapmuxv1.ListAgentsResponse{
					Agents: []*leapmuxv1.AgentInfo{{
						Id:            srcID,
						Title:         "Source",
						WorkerId:      "worker-A",
						WorkingDir:    "/repo",
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					}},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
				var req leapmuxv1.OpenAgentRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				openedID = req.GetCreation().GetTabId()
				return &leapmuxv1.OpenAgentResponse{
					Agent: &leapmuxv1.AgentInfo{Id: openedID, WorkerId: "worker-A", Title: req.GetTitle()},
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabId: openedID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
						WorkspaceId: wsID,
						TileId:      tileID,
						Position:    "a1",
					},
				}, nil
			case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
				return nil, connect.NewError(connect.CodeInvalidArgument, "unsupported attachment type")
			default:
				return nil, assert.AnError
			}
		},
	)

	outcome := runControl(t, "agent", "fork", srcID, "--message", "check this", "--attach", attachPath, "--request-id", "fork-req-1", "--no-focus")
	require.NotEqual(t, cli.ExitOK, outcome.Code)
	lines := outcome.lines()
	require.NotEmpty(t, lines)

	var env struct {
		Error struct {
			Code    cli.Code          `json:"code"`
			Message string            `json:"message"`
			Hints   []string          `json:"hints"`
			Receipt *cli.RetryReceipt `json:"receipt"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &env), "stdout: %s", outcome.Stdout)
	assert.Equal(t, cli.CodeInvalidArgument, env.Error.Code)
	require.NotNil(t, env.Error.Receipt)
	assert.Equal(t, dispositionInProgress, env.Error.Receipt.Disposition, "must not report not_sent after the tab was already created")
	assert.Equal(t, "fork-req-1", env.Error.Receipt.RequestID)
	assert.Contains(t, env.Error.Receipt.QueryCommand, openedID)
	assert.Empty(t, env.Error.Receipt.RetryCommand, "the original attachment bytes may have changed")
	assert.Contains(t, env.Error.Hints, "agent "+openedID+" was already created")
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
		leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure,
		leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
	}, rpcOrder)
}

func TestAgentFork_DerivesDistinctRequestScopeFromAgentOpen(t *testing.T) {
	const reqID = "shared-req-1"
	srcID := fullTestID("ag-fkscope")
	wsID := fullTestID("ws-fkscope")
	tileID := fullTestID("tl-fkscope")
	openTabID := requestScopedID(reqID, requestScopeAgentOpen, "worker-A")
	forkTabID := requestScopedID(reqID, requestScopeAgentFork, "worker-A")
	require.NotEqual(t, openTabID, forkTabID)

	startEnv := func(t *testing.T, captured *[]*leapmuxv1.OpenAgentRequest) {
		t.Helper()
		srcTab := &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		}
		allTabs := []*leapmuxv1.WorkspaceTab{srcTab}
		allAgents := []*leapmuxv1.AgentInfo{{
			Id:            srcID,
			Title:         "Source",
			WorkerId:      "worker-A",
			WorkingDir:    "/repo",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}}
		startForkIPC(t,
			func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					return &leapmuxv1.LocateTabResponse{Tab: srcTab}, nil
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: allTabs}, nil
				case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
					return &leapmuxv1.ListWorkersResponse{
						Workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
					}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					return &leapmuxv1.ListAgentsResponse{Agents: allAgents}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					var req leapmuxv1.OpenAgentRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					*captured = append(*captured, &req)
					return &leapmuxv1.OpenAgentResponse{
						Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
							WorkspaceId: wsID,
							TileId:      tileID,
							Position:    "a1",
						},
					}, nil
				default:
					return nil, assert.AnError
				}
			},
		)
	}

	t.Run("derives tab ID under agent fork scope instead of agent open scope", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		startEnv(t, &captured)

		data := runControl(t, "agent", "fork", srcID, "--request-id", reqID, "--no-focus").Data(t)
		require.Len(t, captured, 1)
		assert.Equal(t, forkTabID, captured[0].GetCreation().GetTabId())
		assert.NotEqual(t, openTabID, captured[0].GetCreation().GetTabId())
		assert.Equal(t, forkTabID, data["id"])
	})
}

func TestAgentFork_SetsDeterministicInitialMessageID(t *testing.T) {
	srcID := fullTestID("ag-fkinit")
	wsID := fullTestID("ws-fkinit")
	tileID := fullTestID("tl-fkinit")

	startEnv := func(t *testing.T, captured *[]*leapmuxv1.OpenAgentRequest) {
		t.Helper()
		srcTab := &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		}
		startForkIPC(t,
			func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					return &leapmuxv1.LocateTabResponse{Tab: srcTab}, nil
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{srcTab}}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					return &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{{
							Id:            srcID,
							Title:         "Source",
							WorkerId:      "worker-A",
							WorkingDir:    "/repo",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						}},
					}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					var req leapmuxv1.OpenAgentRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					*captured = append(*captured, &req)
					return &leapmuxv1.OpenAgentResponse{
						Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
							WorkspaceId: wsID,
							TileId:      tileID,
							Position:    "a1",
						},
					}, nil
				default:
					return nil, assert.AnError
				}
			},
		)
	}

	t.Run("with initial message and request-id sets deterministic initial_message_id", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		startEnv(t, &captured)

		const reqID = "fork-msg-1"
		data := runControl(t, "agent", "fork", srcID, "--message", "Try alternative", "--request-id", reqID, "--no-focus").Data(t)

		wantTab := requestScopedID(reqID, requestScopeAgentFork, "worker-A")
		assert.Equal(t, wantTab, data["id"])
		require.Len(t, captured, 1)
		require.NotNil(t, captured[0].InitialMessage)
		assert.Equal(t, "Try alternative", captured[0].GetInitialMessage())
		require.NotNil(t, captured[0].InitialMessageId)
		assert.Equal(t, requestScopedID(reqID, requestScopeAgentSend, wantTab), captured[0].GetInitialMessageId())
	})

	t.Run("without initial message leaves initial_message_id nil even when request-id is set", func(t *testing.T) {
		var captured []*leapmuxv1.OpenAgentRequest
		startEnv(t, &captured)

		const reqID = "fork-nomsg-1"
		data := runControl(t, "agent", "fork", srcID, "--request-id", reqID, "--no-focus").Data(t)

		wantTab := requestScopedID(reqID, requestScopeAgentFork, "worker-A")
		assert.Equal(t, wantTab, data["id"])
		require.Len(t, captured, 1)
		assert.Nil(t, captured[0].InitialMessage)
		assert.Nil(t, captured[0].InitialMessageId)
	})
}

func TestAgentFork_SameWorkerWithAttachReusesSingleChannel(t *testing.T) {
	srcID := fullTestID("ag-fkch")
	wsID := fullTestID("ws-fkch")
	tileID := fullTestID("tl-fkch")
	attachPath := filepath.Join(t.TempDir(), "spec.txt")
	require.NoError(t, os.WriteFile(attachPath, []byte("attachment body"), 0o600))

	var (
		mu         sync.Mutex
		rpcOrder   []string
		openReq    *leapmuxv1.OpenAgentRequest
		enqueueReq *leapmuxv1.EnqueueAgentInputRequest
	)
	disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
		mu.Lock()
		rpcOrder = append(rpcOrder, method)
		mu.Unlock()
		switch method {
		case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
			return &leapmuxv1.ListAgentsResponse{
				Agents: []*leapmuxv1.AgentInfo{{
					Id:            srcID,
					Title:         "Source",
					WorkerId:      "worker-A",
					WorkingDir:    "/repo",
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				}},
			}, nil
		case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
			var req leapmuxv1.OpenAgentRequest
			require.NoError(t, proto.Unmarshal(body, &req))
			mu.Lock()
			openReq = &req
			mu.Unlock()
			tabID := req.GetCreation().GetTabId()
			return &leapmuxv1.OpenAgentResponse{
				Agent: &leapmuxv1.AgentInfo{Id: tabID, WorkerId: "worker-A", Title: req.GetTitle()},
				Publication: &leapmuxv1.PublishedTab{
					Tab:         &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
					WorkspaceId: wsID,
					TileId:      tileID,
					Position:    "a1",
				},
			}, nil
		case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
			var req leapmuxv1.EnqueueAgentInputRequest
			require.NoError(t, proto.Unmarshal(body, &req))
			mu.Lock()
			enqueueReq = &req
			mu.Unlock()
			return &leapmuxv1.EnqueueAgentInputResponse{}, nil
		default:
			return nil, assert.AnError
		}
	}}

	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		},
	}
	h := startHubChannelHarness(t, hub, disp)

	const reqID = "fork-attach-ch-1"
	data := runControl(t, "agent", "fork", srcID, "--message", "check attachment", "--attach", attachPath, "--request-id", reqID, "--no-focus", "--hub", h.url).Data(t)

	wantTabID := requestScopedID(reqID, requestScopeAgentFork, "worker-A")
	assert.Equal(t, wantTabID, data["id"])
	assert.Equal(t, 1, h.channelOpens(), "same-worker agent fork with --attach must reuse one E2EE channel")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
		leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure,
		leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
	}, rpcOrder)
	require.NotNil(t, openReq)
	assert.Nil(t, openReq.InitialMessage, "message with attachment travels via EnqueueAgentInput instead of OpenAgent")
	require.NotNil(t, enqueueReq)
	assert.Equal(t, wantTabID, enqueueReq.GetAgentId())
	assert.Equal(t, requestScopedID(reqID, requestScopeAgentSend, wantTabID), enqueueReq.GetInputId())
	assert.Equal(t, "check attachment", enqueueReq.GetText())
	require.Len(t, enqueueReq.GetAttachments(), 1)
	assert.Equal(t, "spec.txt", enqueueReq.GetAttachments()[0].GetFilename())
	assert.Equal(t, []byte("attachment body"), enqueueReq.GetAttachments()[0].GetData())
}

func TestAgentFork_NativePreconditionErrorAttachesFreshHint(t *testing.T) {
	srcID := fullTestID("ag-fkpre")
	wsID := fullTestID("ws-fkpre")
	tileID := fullTestID("tl-fkpre")

	startEnv := func(t *testing.T) {
		t.Helper()
		srcTab := &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    "worker-A",
		}
		startForkIPC(t,
			func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					return &leapmuxv1.LocateTabResponse{Tab: srcTab}, nil
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{srcTab}}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, _ []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					return &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{{
							Id:            srcID,
							Title:         "Source",
							WorkerId:      "worker-A",
							WorkingDir:    "/repo",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						}},
					}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					return nil, connect.NewError(connect.CodeFailedPrecondition, "source agent is busy")
				default:
					return nil, assert.AnError
				}
			},
		)
	}

	t.Run("native fork attaches actionable --fresh hint on FailedPrecondition", func(t *testing.T) {
		startEnv(t)
		f := runControl(t, "agent", "fork", srcID, "--no-focus").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, "source agent is busy")
		assert.Contains(t, f.Hints, "wait for the source agent to finish or pass --fresh to clone settings without history")
	})

	t.Run("--fresh fork does not attach native-fork hint on FailedPrecondition", func(t *testing.T) {
		startEnv(t)
		f := runControl(t, "agent", "fork", srcID, "--fresh", "--no-focus").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, "source agent is busy")
		assert.NotContains(t, f.Hints, "wait for the source agent to finish or pass --fresh to clone settings without history")
	})
}

func TestAgentFork_PlacementOverridesAndAmbientIsolation(t *testing.T) {
	srcID := fullTestID("ag-fkpl-s")
	ambientID := fullTestID("ag-fkpl-a")
	refID := fullTestID("ag-fkpl-r")
	wsSrc := fullTestID("ws-fkpl-s")
	wsOther := fullTestID("ws-fkpl-o")
	wsRef := fullTestID("ws-fkpl-r")
	tileSrc := fullTestID("tl-fkpl-s")
	tileOther := fullTestID("tl-fkpl-o")
	tileRef := fullTestID("tl-fkpl-r")

	srcTab := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabId: srcID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		WorkspaceId: wsSrc,
		TileId:      tileSrc,
		WorkerId:    "worker-A",
	}
	ambientTab := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabId: ambientID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		WorkspaceId: wsOther,
		TileId:      tileOther,
		WorkerId:    "worker-B",
	}
	refTab := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabId: refID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		WorkspaceId: wsRef,
		TileId:      tileRef,
		WorkerId:    "worker-A",
	}

	makeEnv := func(t *testing.T) (captured *[]*leapmuxv1.OpenAgentRequest, hubMethods *[]string) {
		t.Helper()
		var (
			mu      sync.Mutex
			reqs    []*leapmuxv1.OpenAgentRequest
			methods []string
		)
		startForkIPC(t,
			func(method string, body []byte) (proto.Message, error) {
				mu.Lock()
				methods = append(methods, method)
				mu.Unlock()
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					var req leapmuxv1.LocateTabRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					switch req.GetTabId() {
					case refID:
						return &leapmuxv1.LocateTabResponse{Tab: refTab}, nil
					case ambientID:
						return &leapmuxv1.LocateTabResponse{Tab: ambientTab}, nil
					default:
						return &leapmuxv1.LocateTabResponse{Tab: srcTab}, nil
					}
				case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
					var req leapmuxv1.LocateTileRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					switch req.GetTileId() {
					case tileOther:
						return &leapmuxv1.LocateTileResponse{WorkspaceId: wsOther}, nil
					case tileRef:
						return &leapmuxv1.LocateTileResponse{WorkspaceId: wsRef}, nil
					default:
						return &leapmuxv1.LocateTileResponse{WorkspaceId: wsSrc}, nil
					}
				case leapmuxv1connect.WorkspaceServiceListTabsProcedure:
					return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{srcTab, ambientTab, refTab}}, nil
				case leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure:
					return &leapmuxv1.ListWorkspacesResponse{
						Workspaces: []*leapmuxv1.Workspace{
							{Id: wsSrc, Title: "Src"},
							{Id: wsOther, Title: "Other"},
							{Id: wsRef, Title: "Ref"},
						},
					}, nil
				case leapmuxv1connect.WorkerManagementServiceListWorkersProcedure:
					return &leapmuxv1.ListWorkersResponse{
						Workers: []*leapmuxv1.Worker{
							{Id: "worker-A", Online: true},
							{Id: "worker-B", Online: true},
						},
					}, nil
				default:
					return &leapmuxv1.ListWorkspacesResponse{}, nil
				}
			},
			func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					return &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{{
							Id:            srcID,
							Title:         "Source",
							WorkerId:      "worker-A",
							WorkingDir:    "/repo",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						}},
					}, nil
				case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
					var req leapmuxv1.OpenAgentRequest
					require.NoError(t, proto.Unmarshal(body, &req))
					mu.Lock()
					reqs = append(reqs, &req)
					mu.Unlock()
					pubTile := req.GetCreation().GetPlacement().GetTileId()
					if pubTile == "" {
						pubTile = "first-leaf"
					}
					return &leapmuxv1.OpenAgentResponse{
						Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
							WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
							TileId:      pubTile,
							Position:    "a1",
						},
					}, nil
				default:
					return nil, assert.AnError
				}
			},
		)
		// Point ambient tab and worker env vars at a completely different
		// tab/workspace/worker to ensure they never override src placement.
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", ambientID)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-B")
		return &reqs, &methods
	}

	t.Run("bare fork keeps source placement despite ambient tab and worker env vars and makes no extra hub RPCs", func(t *testing.T) {
		reqs, methods := makeEnv(t)
		data := runControl(t, "agent", "fork", srcID, "--no-focus").Data(t)
		assert.Equal(t, wsSrc, data["workspace_id"])
		assert.Equal(t, tileSrc, data["tile_id"])
		assert.Equal(t, "worker-A", data["worker_id"])
		require.Len(t, *reqs, 1)
		pl := (*reqs)[0].GetCreation().GetPlacement()
		assert.Equal(t, wsSrc, pl.GetWorkspaceId())
		assert.Equal(t, tileSrc, pl.GetTileId())
		assert.Equal(t, []string{
			leapmuxv1connect.WorkspaceServiceLocateTabProcedure,
			leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure,
		}, *methods,
			"bare agent fork must locate only the source tab and preflight its worker with zero extra placement RPCs")
	})

	t.Run("--before follows reference tab workspace and tile", func(t *testing.T) {
		reqs, _ := makeEnv(t)
		data := runControl(t, "agent", "fork", srcID, "--before", refID, "--no-focus").Data(t)
		assert.Equal(t, wsRef, data["workspace_id"])
		assert.Equal(t, tileRef, data["tile_id"])
		assert.Equal(t, "worker-A", data["worker_id"])
		require.Len(t, *reqs, 1)
		pl := (*reqs)[0].GetCreation().GetPlacement()
		assert.Equal(t, wsRef, pl.GetWorkspaceId())
		assert.Equal(t, tileRef, pl.GetTileId())
		assert.Equal(t, refID, pl.GetRelativeTabId())
		assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, pl.GetInsertion())
	})

	t.Run("--after follows reference tab workspace and tile", func(t *testing.T) {
		reqs, _ := makeEnv(t)
		data := runControl(t, "agent", "fork", srcID, "--after", refID, "--no-focus").Data(t)
		assert.Equal(t, wsRef, data["workspace_id"])
		assert.Equal(t, tileRef, data["tile_id"])
		assert.Equal(t, "worker-A", data["worker_id"])
		require.Len(t, *reqs, 1)
		pl := (*reqs)[0].GetCreation().GetPlacement()
		assert.Equal(t, wsRef, pl.GetWorkspaceId())
		assert.Equal(t, tileRef, pl.GetTileId())
		assert.Equal(t, refID, pl.GetRelativeTabId())
		assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, pl.GetInsertion())
	})

	t.Run("--workspace alone clears source tile and uses FirstLeaf in target workspace", func(t *testing.T) {
		reqs, _ := makeEnv(t)
		data := runControl(t, "agent", "fork", srcID, "--workspace", wsOther, "--no-focus").Data(t)
		assert.Equal(t, wsOther, data["workspace_id"])
		assert.Equal(t, "worker-A", data["worker_id"])
		require.Len(t, *reqs, 1)
		pl := (*reqs)[0].GetCreation().GetPlacement()
		assert.Equal(t, wsOther, pl.GetWorkspaceId())
		assert.Empty(t, pl.GetTileId())
		assert.NotNil(t, pl.GetFirstLeaf())
	})

	t.Run("--tile alone derives target workspace from the tile", func(t *testing.T) {
		reqs, _ := makeEnv(t)
		data := runControl(t, "agent", "fork", srcID, "--tile", tileOther, "--no-focus").Data(t)
		assert.Equal(t, wsOther, data["workspace_id"])
		assert.Equal(t, tileOther, data["tile_id"])
		assert.Equal(t, "worker-A", data["worker_id"])
		require.Len(t, *reqs, 1)
		pl := (*reqs)[0].GetCreation().GetPlacement()
		assert.Equal(t, wsOther, pl.GetWorkspaceId())
		assert.Equal(t, tileOther, pl.GetTileId())
	})

	t.Run("--worker override with --fresh targets explicit worker while preserving source workspace and tile", func(t *testing.T) {
		var openReq *leapmuxv1.OpenAgentRequest
		disp := &codedWorkerDispatcher{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
				return &leapmuxv1.ListAgentsResponse{
					Agents: []*leapmuxv1.AgentInfo{{
						Id:            srcID,
						Title:         "Source",
						WorkerId:      "worker-A",
						WorkingDir:    "/repo",
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					}},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
				var req leapmuxv1.OpenAgentRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				openReq = &req
				return &leapmuxv1.OpenAgentResponse{
					Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-B", Title: req.GetTitle()},
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
						WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
						TileId:      req.GetCreation().GetPlacement().GetTileId(),
						Position:    "a1",
					},
				}, nil
			default:
				return nil, assert.AnError
			}
		}}
		hub := &recordingHub{
			workers:   workerRows("worker-A", "worker-B"),
			locateTab: srcTab,
		}
		h := startHubChannelHarness(t, hub, disp)
		h.managerForWorker("worker-B").SetDispatcher(harnessDispatcher(disp))
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", ambientID)
		t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")

		data := runControl(t, "agent", "fork", srcID, "--fresh", "--worker", "worker-B", "--no-focus", "--hub", h.url).Data(t)
		assert.Equal(t, wsSrc, data["workspace_id"])
		assert.Equal(t, tileSrc, data["tile_id"])
		assert.Equal(t, "worker-B", data["worker_id"])
		require.NotNil(t, openReq)
		assert.Equal(t, wsSrc, openReq.GetCreation().GetPlacement().GetWorkspaceId())
		assert.Equal(t, tileSrc, openReq.GetCreation().GetPlacement().GetTileId())
	})
}
