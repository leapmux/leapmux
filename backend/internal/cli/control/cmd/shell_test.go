package cmd

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

var shellWorkspaceTitleRe = regexp.MustCompile(`^[A-Z][a-z]+ [A-Z][a-z]+ [A-Z][a-z]+$`)

func newShellInvocation(t *testing.T, args ...string) *cli.Invocation {
	t.Helper()
	cmd := newShellCommand()
	require.NoError(t, cmd.Flags().Parse(args))
	return &cli.Invocation{
		Command: cmd,
		Context: testutil.DeadlineContext(t),
	}
}

func TestResolveShellPlacement_ZeroOneMultipleAndExplicit(t *testing.T) {
	t.Run("zero workspaces auto-creates a three-word Title Case workspace", func(t *testing.T) {
		var createdTitle string
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{},
			sections:   &leapmuxv1.ListSectionsResponse{},
			createWorkspace: func(req *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
				createdTitle = req.GetTitle()
				return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: "ws-auto-1"}, nil
			},
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))
		// Clear ambient tab env so placement uses outside-tab resolution.
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		inv := newShellInvocation(t)
		s := &session{inv: inv, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}

		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-auto-1", wsID)
		assert.Empty(t, tileID)
		assert.Regexp(t, shellWorkspaceTitleRe, createdTitle)
	})

	t.Run("all workspaces archived auto-creates a new active workspace", func(t *testing.T) {
		var createdTitle string
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-old", Title: "Old"}},
			sections: &leapmuxv1.ListSectionsResponse{
				Sections: []*leapmuxv1.Section{{Id: "sec-arch", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED}},
				Items:    []*leapmuxv1.SectionItem{{SectionId: "sec-arch", WorkspaceId: "ws-old"}},
			},
			createWorkspace: func(req *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
				createdTitle = req.GetTitle()
				return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: "ws-fresh"}, nil
			},
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		inv := newShellInvocation(t)
		s := &session{inv: inv, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}

		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-fresh", wsID)
		assert.Empty(t, tileID)
		assert.Regexp(t, shellWorkspaceTitleRe, createdTitle)
	})

	t.Run("multiple active workspaces picks the first active workspace deterministically", func(t *testing.T) {
		createCalled := false
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{
				{Id: "ws-archived", Title: "Archived"},
				{Id: "ws-first-active", Title: "First Active"},
				{Id: "ws-second-active", Title: "Second Active"},
			},
			sections: &leapmuxv1.ListSectionsResponse{
				Sections: []*leapmuxv1.Section{{Id: "sec-arch", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED}},
				Items:    []*leapmuxv1.SectionItem{{SectionId: "sec-arch", WorkspaceId: "ws-archived"}},
			},
			createWorkspace: func(_ *leapmuxv1.CreateWorkspaceRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
				createCalled = true
				return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: "unexpected"}, nil
			},
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		inv := newShellInvocation(t)
		s := &session{inv: inv, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}

		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-first-active", wsID)
		assert.Empty(t, tileID)
		assert.False(t, createCalled)
	})

	t.Run("context.json workspace wins over listing", func(t *testing.T) {
		cfgDir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfgDir)
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		require.NoError(t, control.SaveContext(control.ContextConfig{Workspace: "ws-ctx-1"}))

		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{
				{Id: "ws-other", Title: "Other"},
				{Id: "ws-ctx-1", Title: "Context"},
			},
			layout:             newStateBuilder().workspace("ws-ctx-1", "root-ctx").leafNode("root-ctx", "", "m").st,
			canonicalPlacement: true,
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		inv := newShellInvocation(t)
		s := &session{inv: inv, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}

		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-ctx-1", wsID)
		assert.Empty(t, tileID)
	})

	t.Run("explicit --workspace and --tile resolve directly", func(t *testing.T) {
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{
				{Id: "ws-1", Title: "One"},
				{Id: "ws-2", Title: "Two"},
			},
			layout: newStateBuilder().
				workspace("ws-1", "root-1").leafNode("root-1", "", "m").
				workspace("ws-2", "root-2").leafNode("root-2", "", "m").st,
			canonicalPlacement: true,
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)

		invWS := newShellInvocation(t, "--workspace", "ws-2")
		s1 := &session{inv: invWS, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}
		wsID, tileID, err := resolveShellPlacement(s1, invWS)
		require.NoError(t, err)
		assert.Equal(t, "ws-2", wsID)
		assert.Empty(t, tileID)

		invTile := newShellInvocation(t, "--tile", "root-2")
		s2 := &session{inv: invTile, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}
		wsID, tileID, err = resolveShellPlacement(s2, invTile)
		require.NoError(t, err)
		assert.Equal(t, "ws-2", wsID)
		assert.Equal(t, "root-2", tileID)
	})

	t.Run("inside an ordinary tab uses calling tab workspace and tile", func(t *testing.T) {
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-tab", Title: "Tab WS"}},
			layout: newStateBuilder().
				workspace("ws-tab", "root-tab").leafNode("root-tab", "", "m").
				tabOnWorker("tab-self", "root-tab", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st,
			canonicalPlacement: true,
		}
		startSpawnIPC(t, hub, funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {}))
		t.Setenv(controlenv.TabIDVariable, "tab-self")
		t.Setenv(controlenv.TerminalIDVariable, "")

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		inv := newShellInvocation(t)
		s := &session{inv: inv, c: peer, ctx: testutil.DeadlineContext(t), located: newLocatedTabCache()}

		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-tab", wsID)
		assert.Equal(t, "root-tab", tileID)
	})

	t.Run("ephemeral SSH session uses ephemeralWorkspaceID", func(t *testing.T) {
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TerminalIDVariable, "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())

		inv := newShellInvocation(t)
		s := &session{
			inv:                  inv,
			ctx:                  testutil.DeadlineContext(t),
			ephemeral:            true,
			ephemeralWorkspaceID: "ws-ephemeral-1",
			located:              newLocatedTabCache(),
		}
		wsID, tileID, err := resolveShellPlacement(s, inv)
		require.NoError(t, err)
		assert.Equal(t, "ws-ephemeral-1", wsID)
		assert.Empty(t, tileID)
	})
}

func TestShell_OpensHomeDirSingleChannelAndClosesOnExit(t *testing.T) {
	int32Ptr := func(v int32) *int32 { return &v }
	cases := []struct {
		name         string
		exitCode     *int32
		wantExitCode int
		wantErr      bool
	}{
		{name: "clean exit 0", exitCode: int32Ptr(0), wantErr: false},
		{name: "non-zero exit 42 propagates", exitCode: int32Ptr(42), wantExitCode: 42, wantErr: true},
		{name: "signal exit -1 maps to ExitFailure", exitCode: int32Ptr(-1), wantExitCode: cli.ExitFailure, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.DeadlineContext(t)
			clock := testutil.NewQuartzMock(t)

			var (
				mu           sync.Mutex
				openReq      *leapmuxv1.OpenTerminalRequest
				openedTabID  string
				closeTabReq  *leapmuxv1.CloseTabRequest
				revealCalled bool
				submitCalled bool
				methods      []string
			)
			hub := &recordingHub{
				workers: workerRows("worker-A"),
				onGetLayoutSnapshot: func(_ context.Context) ([]byte, error) {
					mu.Lock()
					tid := openedTabID
					mu.Unlock()
					st := newStateBuilder().
						workspace("ws-1", "root-1").
						leafNode("root-1", "", "m").
						tabOnWorker(tid, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
					return proto.Marshal(&leapmuxv1.GetLayoutSnapshotResponse{Snapshot: st})
				},
				onExecuteCommand: func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
					mu.Lock()
					submitCalled = true
					mu.Unlock()
					return &leapmuxv1.LayoutCommandResult{
						ClientSeq:      env.GetClientSeq(),
						IdempotencyKey: env.GetIdempotencyKey(),
						Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 1}},
					}, nil
				},
			}
			dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
				mu.Lock()
				methods = append(methods, req.GetMethod())
				mu.Unlock()
				switch req.GetMethod() {
				case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
					var r leapmuxv1.OpenTerminalRequest
					require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
					tabID := r.GetCreation().GetTabId()
					mu.Lock()
					openReq = &r
					openedTabID = tabID
					mu.Unlock()
					writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
						TerminalId: tabID,
						Title:      "Terminal Ada",
						Publication: &leapmuxv1.PublishedTab{
							Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
							WorkspaceId: "ws-1",
							TileId:      "root-1",
							Position:    "m",
						},
					})
				case leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure:
					mu.Lock()
					revealCalled = true
					mu.Unlock()
					writeProtoResponse(rw, &leapmuxv1.RevealTabResponse{})
				case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
					var r leapmuxv1.CloseTabRequest
					require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
					mu.Lock()
					closeTabReq = &r
					mu.Unlock()
					writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
				default:
					_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
				}
			})
			startSpawnIPC(t, hub, dispatcher)
			t.Setenv(controlenv.WorkingDirVariable, "/should/not/be/inherited")

			peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
			require.NoError(t, err)
			wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
			require.NoError(t, err)
			tr := newFakeWatchTransport()
			wt.transport = tr
			var transportClosed atomic.Bool
			wt.close = func() { transportClosed.Store(true) }

			var openCount atomic.Int32
			serverConn, clientConn := net.Pipe()
			defer func() { _ = serverConn.Close() }()
			defer func() { _ = clientConn.Close() }()
			var out, errOut bytes.Buffer

			opts := shellRunOptions{
				WorkerID:       "worker-A",
				WorkspaceID:    "ws-1",
				WorkingDir:     "",
				Shell:          "/bin/zsh",
				ShellStartDir:  "/tmp",
				Title:          "My Shell",
				InitialCommand: "echo hi",
				DetachByte:     0x1d,
			}
			deps := shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) {
					if openCount.Add(1) == 1 {
						return wt, nil
					}
					return nil, errors.New("unexpected second transport open")
				},
				fallbackCall: func(context.Context, string, proto.Message, proto.Message) error {
					return errors.New("unexpected fallbackCall")
				},
				clock:            clock,
				queryInitialSize: func() (int, int, bool) { return 132, 42, true },
				prepareLocalTerminal: func() (func(), func() (int, int, bool), <-chan os.Signal, error) {
					return func() {}, func() (int, int, bool) { return 132, 42, true }, nil, nil
				},
			}

			done := make(chan error, 1)
			go func() {
				done <- runShellSession(ctx, peer, opts, serverConn, &out, &errOut, deps)
			}()

			receive(t, ctx, tr.opened)
			mu.Lock()
			tid := openedTabID
			mu.Unlock()
			require.NotEmpty(t, tid)

			tr.push(terminalFrame(tid, outputReplayDataEvent("hi\r\n", 4, false)))
			tr.push(terminalFrame(tid, &leapmuxv1.TerminalEvent{
				TerminalId: tid,
				Event: &leapmuxv1.TerminalEvent_StatusChange{
					StatusChange: &leapmuxv1.TerminalStatusChange{
						Status:   leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED,
						ExitCode: tc.exitCode,
					},
				},
			}))

			runErr := <-done
			if tc.wantErr {
				var exitErr *cli.ExitStatus
				require.ErrorAs(t, runErr, &exitErr)
				assert.Equal(t, tc.wantExitCode, exitErr.Code)
			} else {
				require.NoError(t, runErr)
			}

			assert.Equal(t, int32(1), openCount.Load(), "shell must reuse a single E2EE transport")
			assert.True(t, transportClosed.Load())
			assert.Equal(t, "hi\r\n", out.String())
			assert.Empty(t, errOut.String())

			mu.Lock()
			assert.Empty(t, openReq.GetWorkingDir(), "empty WorkingDir lets Worker default to its home directory")
			assert.Equal(t, uint32(132), openReq.GetCols())
			assert.Equal(t, uint32(42), openReq.GetRows())
			assert.Equal(t, "/bin/zsh", openReq.GetShell())
			assert.Equal(t, "/tmp", openReq.GetShellStartDir())
			assert.Equal(t, "My Shell", openReq.GetTitle())
			assert.Equal(t, "echo hi", openReq.GetInitialCommand())
			assert.False(t, revealCalled, "focus defaults to false")
			assert.True(t, submitCalled, "layout close command must be submitted on exit")
			require.NotNil(t, closeTabReq)
			assert.Equal(t, tid, closeTabReq.GetTab().GetTabId())
			assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, closeTabReq.GetWorktreeAction())
			assert.Equal(t, []string{
				leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure,
				leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			}, methods)
			mu.Unlock()
		})
	}
}

func TestShell_KeepFlagAndDetachPreserveTab(t *testing.T) {
	t.Run("--keep preserves tab on exit", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu          sync.Mutex
			openedTabID string
			closeCalled bool
		)
		hub := &recordingHub{workers: workerRows("worker-A")}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				mu.Lock()
				closeCalled = true
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x1d,
				Keep:        true,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		mu.Lock()
		tid := openedTabID
		mu.Unlock()
		tr.push(terminalFrame(tid, outputReplayDataEvent("", 0, false)))
		zero := int32(0)
		tr.push(terminalFrame(tid, &leapmuxv1.TerminalEvent{
			TerminalId: tid,
			Event: &leapmuxv1.TerminalEvent_StatusChange{
				StatusChange: &leapmuxv1.TerminalStatusChange{
					Status:   leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED,
					ExitCode: &zero,
				},
			},
		}))
		require.NoError(t, <-done)
		assert.Empty(t, errOut.String(), "clean exit with --keep must not print a detach hint")
		mu.Lock()
		assert.False(t, closeCalled, "--keep must leave the tab open")
		mu.Unlock()
	})

	t.Run("detach preserves tab and prints re-attach hint to stderr", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu          sync.Mutex
			openedTabID string
			closeCalled bool
		)
		hub := &recordingHub{workers: workerRows("worker-A")}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				mu.Lock()
				closeCalled = true
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		// Use custom detach byte Ctrl-b (0x02).
		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x02,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		_, err = clientConn.Write([]byte{0x02})
		require.NoError(t, err)
		require.NoError(t, <-done)

		mu.Lock()
		tid := openedTabID
		wasClosed := closeCalled
		mu.Unlock()
		assert.False(t, wasClosed, "detach must not close the remote tab")
		shortID := cli.ShortID(tid)
		assert.Contains(t, errOut.String(), "leapmux terminal attach "+shortID)
	})
}

func TestShell_AlreadyClosedTabAndStartupFailure(t *testing.T) {
	t.Run("already tombstoned tab skips CRDT submit and Worker CloseTab cleanly", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu           sync.Mutex
			openedTabID  string
			submitCalled bool
			closeCalled  bool
		)
		hub := &recordingHub{
			workers: workerRows("worker-A"),
			// State contains workspace + root tile, but NO live tab (already closed in UI).
			layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
			onExecuteCommand: func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				mu.Lock()
				submitCalled = true
				mu.Unlock()
				return &leapmuxv1.LayoutCommandResult{
					ClientSeq:      env.GetClientSeq(),
					IdempotencyKey: env.GetIdempotencyKey(),
				}, nil
			},
		}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				mu.Lock()
				closeCalled = true
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x1d,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		mu.Lock()
		tid := openedTabID
		mu.Unlock()
		tr.push(terminalFrame(tid, outputReplayDataEvent("", 0, false)))
		tr.push(terminalFrame(tid, &leapmuxv1.TerminalEvent{
			TerminalId: tid,
			Event:      &leapmuxv1.TerminalEvent_Closed{Closed: &leapmuxv1.TerminalClosed{}},
		}))
		require.NoError(t, <-done)
		assert.Empty(t, errOut.String())
		mu.Lock()
		assert.False(t, submitCalled)
		assert.False(t, closeCalled)
		mu.Unlock()
	})

	t.Run("async STARTUP_FAILED closes failed tab and returns startup error", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu          sync.Mutex
			openedTabID string
			closeCalled bool
		)
		hub := &recordingHub{
			workers: workerRows("worker-A"),
			onGetLayoutSnapshot: func(_ context.Context) ([]byte, error) {
				mu.Lock()
				tid := openedTabID
				mu.Unlock()
				st := newStateBuilder().
					workspace("ws-1", "root-1").
					leafNode("root-1", "", "m").
					tabOnWorker(tid, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
				return proto.Marshal(&leapmuxv1.GetLayoutSnapshotResponse{Snapshot: st})
			},
			onExecuteCommand: func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				return &leapmuxv1.LayoutCommandResult{
					ClientSeq:      env.GetClientSeq(),
					IdempotencyKey: env.GetIdempotencyKey(),
					Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 1}},
				}, nil
			},
		}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				mu.Lock()
				closeCalled = true
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x1d,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		mu.Lock()
		tid := openedTabID
		mu.Unlock()
		tr.push(terminalFrame(tid, outputReplayDataEvent("", 0, false)))
		tr.push(terminalFrame(tid, &leapmuxv1.TerminalEvent{
			TerminalId: tid,
			Event: &leapmuxv1.TerminalEvent_StatusChange{
				StatusChange: &leapmuxv1.TerminalStatusChange{
					Status:       leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
					StartupError: "exec: /bin/nope: no such file",
				},
			},
		}))
		runErr := <-done
		require.Error(t, runErr)
		assert.Contains(t, runErr.Error(), "/bin/nope")
		mu.Lock()
		assert.True(t, closeCalled, "async startup failure must close the failed tab")
		mu.Unlock()
	})
}

func TestShell_FlagValidationAndAlias(t *testing.T) {
	t.Run("worker sh and wk sh aliases resolve to worker shell", func(t *testing.T) {
		root := NewCommand()
		for _, path := range [][]string{{"worker", "sh"}, {"wk", "sh"}, {"wk", "shell"}} {
			found, _, err := root.Find(path)
			require.NoError(t, err, "path %v", path)
			assert.Equal(t, "shell", found.Name(), "path %v", path)
			require.NotNil(t, found.Parent())
			assert.Equal(t, "worker", found.Parent().Name(), "path %v", path)
		}
		_, _, err := root.Find([]string{"shell"})
		require.Error(t, err, "shell must live under worker, not at top level")
	})

	t.Run("invalid --detach fails with CodeUsage", func(t *testing.T) {
		o := runControlText(t, "worker", "shell", "--detach", "enter")
		assert.Equal(t, cli.ExitUsage, o.Code)
		assert.Contains(t, o.Stderr, "--detach")
	})

	t.Run("--focus and --no-focus exclude each other", func(t *testing.T) {
		o := runControlText(t, "worker", "shell", "--focus", "--no-focus")
		assert.Equal(t, cli.ExitUsage, o.Code)
		assert.Contains(t, o.Stderr, "--focus")
	})

	t.Run("--json and --quiet are rejected", func(t *testing.T) {
		oJSON := runControlText(t, "worker", "shell", "--json")
		assert.Equal(t, cli.ExitUsage, oJSON.Code)
		oQuiet := runControlText(t, "worker", "shell", "--quiet")
		assert.Equal(t, cli.ExitUsage, oQuiet.Code)
	})

	t.Run("positional worker conflicts with --ssh", func(t *testing.T) {
		o := runControlText(t, "worker", "shell", "name:build-box", "--ssh", "gpu-box")
		assert.Equal(t, cli.ExitUsage, o.Code)
		assert.Contains(t, o.Stderr, "--ssh")
	})

	t.Run("--command - is rejected because stdin belongs to the interactive shell", func(t *testing.T) {
		o := runControlText(t, "worker", "shell", "--command", "-")
		assert.Equal(t, cli.ExitUsage, o.Code)
		assert.Contains(t, o.Stderr, "--command")
	})

	t.Run("whitespace-only --command fails with CodeUsage", func(t *testing.T) {
		o := runControlText(t, "worker", "shell", "--command", "   ")
		assert.Equal(t, cli.ExitUsage, o.Code)
		assert.Contains(t, o.Stderr, "--command")
	})
}

func TestShell_FocusEphemeralAndCloseFailureWarning(t *testing.T) {
	t.Run("--focus reveals the newly opened terminal tab and close failure warns without masking exit code", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu          sync.Mutex
			openedTabID string
			revealedID  string
		)
		hub := &recordingHub{
			workers: workerRows("worker-A"),
			onGetLayoutSnapshot: func(_ context.Context) ([]byte, error) {
				mu.Lock()
				tid := openedTabID
				mu.Unlock()
				st := newStateBuilder().
					workspace("ws-1", "root-1").
					leafNode("root-1", "", "m").
					tabOnWorker(tid, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
				return proto.Marshal(&leapmuxv1.GetLayoutSnapshotResponse{Snapshot: st})
			},
			onExecuteCommand: func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				return &leapmuxv1.LayoutCommandResult{
					ClientSeq:      env.GetClientSeq(),
					IdempotencyKey: env.GetIdempotencyKey(),
					Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 1}},
				}, nil
			},
		}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure:
				var r leapmuxv1.RevealTabRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				mu.Lock()
				revealedID = r.GetTabId()
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.RevealTabResponse{})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				_ = rw.SendError(int32(codes.Unavailable), "worker closing")
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x1d,
				Focus:       true,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		mu.Lock()
		tid := openedTabID
		mu.Unlock()
		tr.push(terminalFrame(tid, outputReplayDataEvent("", 0, false)))
		code := int32(7)
		tr.push(terminalFrame(tid, &leapmuxv1.TerminalEvent{
			TerminalId: tid,
			Event: &leapmuxv1.TerminalEvent_StatusChange{
				StatusChange: &leapmuxv1.TerminalStatusChange{
					Status:   leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED,
					ExitCode: &code,
				},
			},
		}))

		runErr := <-done
		var exitErr *cli.ExitStatus
		require.ErrorAs(t, runErr, &exitErr)
		assert.Equal(t, 7, exitErr.Code, "CloseTab failure must not mask the remote shell exit code")
		assert.Contains(t, errOut.String(), "warning: could not close terminal tab "+cli.ShortID(tid))
		mu.Lock()
		assert.Equal(t, tid, revealedID, "--focus must reveal the newly opened tab")
		mu.Unlock()
	})

	t.Run("ephemeral session skips CloseTab on exit and prints ephemeral notice on detach", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)

		var (
			mu          sync.Mutex
			openedTabID string
			closeCalled bool
		)
		hub := &recordingHub{workers: workerRows("worker-A")}
		dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
			switch req.GetMethod() {
			case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
				var r leapmuxv1.OpenTerminalRequest
				require.NoError(t, proto.Unmarshal(req.GetPayload(), &r))
				tabID := r.GetCreation().GetTabId()
				mu.Lock()
				openedTabID = tabID
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.OpenTerminalResponse{
					TerminalId: tabID,
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: tabID},
						WorkspaceId: "ws-1",
						TileId:      "root-1",
						Position:    "m",
					},
				})
			case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
				mu.Lock()
				closeCalled = true
				mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
			default:
				_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			}
		})
		startSpawnIPC(t, hub, dispatcher)

		peer, err := newClient(&cli.Invocation{Command: &cobra.Command{}})
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(ctx, peer, "worker-A")
		require.NoError(t, err)
		tr := newFakeWatchTransport()
		wt.transport = tr
		wt.close = func() {}

		serverConn, clientConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()
		defer func() { _ = clientConn.Close() }()
		var out, errOut bytes.Buffer

		done := make(chan error, 1)
		go func() {
			done <- runShellSession(ctx, peer, shellRunOptions{
				WorkerID:    "worker-A",
				WorkspaceID: "ws-1",
				DetachByte:  0x1d,
				Ephemeral:   true,
			}, serverConn, &out, &errOut, shellRunDeps{
				openTransport: func(context.Context) (*workerWatchTransport, error) { return wt, nil },
				clock:         clock,
			})
		}()

		receive(t, ctx, tr.opened)
		_, err = clientConn.Write([]byte{0x1d})
		require.NoError(t, err)
		require.NoError(t, <-done)

		mu.Lock()
		tid := openedTabID
		wasClosed := closeCalled
		mu.Unlock()
		assert.False(t, wasClosed, "ephemeral session must skip CloseTab")
		assert.Contains(t, errOut.String(), "Detached from ephemeral terminal "+cli.ShortID(tid))
		assert.NotContains(t, errOut.String(), "leapmux terminal attach")
	})
}
