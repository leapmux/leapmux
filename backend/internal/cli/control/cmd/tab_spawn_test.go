package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/channelwire"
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

type creationPublicationDispatcher struct {
	mu             sync.Mutex
	calls          []recordedWorkerCall
	failOpen       bool
	invalidReceipt string
}

func (d *creationPublicationDispatcher) DispatchWith(_ context.Context, _ channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	var request proto.Message
	var creation *leapmuxv1.TabCreation
	var kind leapmuxv1.TabType
	switch r.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var list leapmuxv1.ListAgentsRequest
		if err := proto.Unmarshal(r.GetPayload(), &list); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		var agents []*leapmuxv1.AgentInfo
		for _, id := range list.GetTabIds() {
			agents = append(agents, &leapmuxv1.AgentInfo{Id: id, Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE})
		}
		writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{Agents: agents})
		return
	case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
		writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true}}})
		return
	case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
		request = &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{}}
		kind = leapmuxv1.TabType_TAB_TYPE_AGENT
	case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
		request = &leapmuxv1.OpenTerminalRequest{}
		kind = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	case leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure:
		request = &leapmuxv1.RegisterTabPayloadRequest{}
		kind = leapmuxv1.TabType_TAB_TYPE_FILE
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method")
		return
	}
	if err := proto.Unmarshal(r.GetPayload(), request); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	d.mu.Lock()
	d.calls = append(d.calls, recordedWorkerCall{method: r.GetMethod(), in: request})
	d.mu.Unlock()
	switch request := request.(type) {
	case *leapmuxv1.OpenAgentRequest:
		creation = request.GetCreation()
	case *leapmuxv1.OpenTerminalRequest:
		creation = request.GetCreation()
	case *leapmuxv1.RegisterTabPayloadRequest:
		creation = request.GetCreation()
	}
	if creation.GetPlacement() == nil {
		_ = w.SendError(int32(codes.InvalidArgument), "creation intent is required")
		return
	}
	if d.failOpen {
		_ = w.SendError(int32(codes.Unavailable), "publication outcome remains unknown")
		return
	}
	attentionMode := creation.GetAttentionMode()
	if attentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
		attentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
	}
	publication := &leapmuxv1.PublishedTab{
		Tab: &leapmuxv1.TabIdent{TabType: kind, TabId: creation.GetTabId()}, WorkspaceId: creation.GetPlacement().GetWorkspaceId(),
		TileId: "root-1", Position: "hub-rank", ParentTabId: creation.GetPlacement().GetParentTabId(),
		AttentionMode: attentionMode,
	}
	switch d.invalidReceipt {
	case "id":
		publication.Tab.TabId = "different"
	case "type":
		publication.Tab.TabType = leapmuxv1.TabType_TAB_TYPE_IMAGE
	case "workspace":
		publication.WorkspaceId = "different"
	case "tile":
		publication.TileId = ""
	case "position":
		publication.Position = ""
	case "attention":
		publication.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED
	}
	var response proto.Message
	switch kind {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		response = &leapmuxv1.OpenAgentResponse{Agent: &leapmuxv1.AgentInfo{Id: creation.GetTabId(), WorkerId: "worker-A"}, Publication: publication}
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		response = &leapmuxv1.OpenTerminalResponse{TerminalId: creation.GetTabId(), Publication: publication}
	default:
		response = &leapmuxv1.RegisterTabPayloadResponse{Publication: publication}
	}
	payload, err := proto.Marshal(response)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
}

func (d *creationPublicationDispatcher) recorded() []recordedWorkerCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]recordedWorkerCall(nil), d.calls...)
}

func TestTabCreationCLI_PassesPlacementAndUsesTheWorkerReceipt(t *testing.T) {
	for _, transport := range tabOpenTransports {
		for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
			for _, spec := range []positionSpec{{kind: positionFirst}, {kind: positionLast}, {kind: positionBefore, refID: "anchor"}, {kind: positionAfter, refID: "anchor"}} {
				t.Run(transport.name+"/"+kind.String()+"/"+flagLabelForPositionKind(spec.kind), func(t *testing.T) {
					state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").tabAt("anchor", "root-1", "m", leapmuxv1.TabType_TAB_TYPE_AGENT).st
					hub, dispatcher := &recordingHub{layout: state}, &creationPublicationDispatcher{}
					hubFlag := transport.start(t, hub, dispatcher)
					client, err := control.NewClientFromEnv(hubFlag)
					require.NoError(t, err)
					var resultID, resultTile, resultPosition string
					openErr := withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
						if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
							result, err := openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{WorkspaceID: "ws-1", WorkerID: "worker-A", TileID: "root-1", Launch: &leapmuxv1.AgentLaunch{WorkingDir: "/src"}, Position: spec})
							if err == nil {
								resultID, resultTile, resultPosition = result.Agent.GetId(), result.TileID, result.Position
							}
							return err
						}
						result, err := openTerminalAndAddTab(t.Context(), client, worker, openTerminalArgs{WorkspaceID: "ws-1", WorkerID: "worker-A", TileID: "root-1", WorkingDir: "/src", Position: spec})
						if err == nil {
							resultID, resultTile, resultPosition = result.TerminalID, result.TileID, result.Position
						}
						return err
					})
					require.NoError(t, openErr)
					calls := dispatcher.recorded()
					require.Len(t, calls, 1)
					var creation *leapmuxv1.TabCreation
					if request, ok := calls[0].in.(*leapmuxv1.OpenAgentRequest); ok {
						creation = request.GetCreation()
					} else {
						creation = calls[0].in.(*leapmuxv1.OpenTerminalRequest).GetCreation()
					}
					require.NotNil(t, creation)
					assert.Regexp(t, `^[A-Za-z0-9]{48}$`, creation.GetTabId())
					assert.Equal(t, creation.GetTabId(), resultID)
					assert.Equal(t, "ws-1", creation.GetPlacement().GetWorkspaceId())
					assert.Equal(t, "root-1", creation.GetPlacement().GetTileId())
					assert.Equal(t, spec.refID, creation.GetPlacement().GetRelativeTabId())
					expected := map[positionKind]leapmuxv1.TabInsertion{positionFirst: leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, positionLast: leapmuxv1.TabInsertion_TAB_INSERTION_LAST, positionBefore: leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, positionAfter: leapmuxv1.TabInsertion_TAB_INSERTION_AFTER}
					assert.Equal(t, expected[spec.kind], creation.GetPlacement().GetInsertion())
					assert.Equal(t, "root-1", resultTile)
					assert.Equal(t, "hub-rank", resultPosition)
					assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
				})
			}
		}
	}
}

func TestTabCreationCLI_RejectsAMismatchedOrIncompleteReceipt(t *testing.T) {
	for _, transport := range tabOpenTransports {
		for _, invalid := range []string{"id", "type", "workspace", "tile", "position", "attention"} {
			t.Run(transport.name+"/"+invalid, func(t *testing.T) {
				dispatcher := &creationPublicationDispatcher{invalidReceipt: invalid}
				hub := &recordingHub{}
				client, err := control.NewClientFromEnv(transport.start(t, hub, dispatcher))
				require.NoError(t, err)
				openErr := withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
					_, err := openTerminalAndAddTab(t.Context(), client, worker, openTerminalArgs{WorkspaceID: "ws-1", WorkerID: "worker-A", TileID: "root-1"})
					return err
				})
				assert.Equal(t, "internal", failureOf(t, openErr).Error["code"])
				require.Len(t, dispatcher.recorded(), 1, "a malformed reply does not authorize compensating close")
				assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
			})
		}
	}
}

func TestTabCreationCLI_PreservesAnUncertainWorkerOperation(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			dispatcher, hub := &creationPublicationDispatcher{failOpen: true}, &recordingHub{}
			client, err := control.NewClientFromEnv(transport.start(t, hub, dispatcher))
			require.NoError(t, err)
			openErr := withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
				_, err := openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{WorkspaceID: "ws-1", WorkerID: "worker-A", TileID: "root-1", Launch: &leapmuxv1.AgentLaunch{}})
				return err
			})
			assert.Contains(t, failureOf(t, openErr).Error["message"], "publication outcome remains unknown")
			calls := dispatcher.recorded()
			require.Len(t, calls, 1)
			assert.Equal(t, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, calls[0].method)
			assert.Regexp(t, `^[A-Za-z0-9]{48}$`, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetTabId())
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		})
	}
}

func TestTabCreationCLI_SendsTheInitialMessageWithTheCreation(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			dispatcher, hub := &creationPublicationDispatcher{}, &recordingHub{}
			client, err := control.NewClientFromEnv(transport.start(t, hub, dispatcher))
			require.NoError(t, err)
			var result *openAgentResult
			err = withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
				var openErr error
				result, openErr = openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{WorkspaceID: "ws-1", WorkerID: "worker-A", TileID: "root-1", Launch: &leapmuxv1.AgentLaunch{}, InitialMessage: new("inspect the workspace")})
				return openErr
			})
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, "hub-rank", result.Position)
			calls := dispatcher.recorded()
			require.Len(t, calls, 1)
			open := calls[0].in.(*leapmuxv1.OpenAgentRequest)
			assert.Equal(t, open.GetCreation().GetTabId(), result.Agent.GetId())
			assert.Equal(t, "inspect the workspace", open.GetInitialMessage())
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		})
	}
}

func TestTabCreationCLI_PublishesFilePresentationWithTheEncryptedPayload(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			dispatcher := &creationPublicationDispatcher{}
			parentID, otherID := fullTestID("file-parent"), fullTestID("other-file")
			state := newStateBuilder().
				workspace("ws-1", "root").splitNode("root", "", "m").
				leafNode("first-tile", "root", "a").leafNode("parent-tile", "root", "b").
				workspace("ws-2", "other-tile").leafNode("other-tile", "", "m").
				tabOnWorker(parentID, "parent-tile", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
				tabOnWorker(otherID, "other-tile", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).st
			hub := &recordingHub{
				workers: workerRows("worker-A"), layout: state, canonicalPlacement: true,
				workspaces: []*leapmuxv1.Workspace{{Id: "ws-1"}, {Id: "ws-2"}},
			}
			hubFlag := transport.start(t, hub, dispatcher)
			t.Setenv(controlenv.TabIDVariable, "")
			base := append([]string{"file", "open", "/private/report.txt", "--worker", "worker-A"}, testHubArgs(hubFlag)...)
			if hubFlag != "" {
				runControl(t, append(slices.Clone(base), "--child")...).requireFailure(t, cli.CodeUsage)
			}
			for _, flags := range [][]string{
				{"--parent", "id:" + parentID, "--workspace", "id:ws-2"},
				{"--parent", "id:" + parentID, "--tile", "id:other-tile"},
				{"--parent", "id:" + parentID, "--before", "id:" + otherID},
			} {
				runControl(t, append(slices.Clone(base), flags...)...).requireFailure(t, cli.CodeUsage)
			}
			require.Empty(t, dispatcher.recorded(), "invalid placement must not register a payload")
			args := append(slices.Clone(base), "--parent", "id:"+parentID, "--dir", "/private", "--display-mode", "source", "--view-mode", "head", "--first")
			o := runControl(t, args...)
			require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
			data := o.Data(t)
			assert.Equal(t, "hub-rank", data["position"])
			assert.Equal(t, parentID, data["parent_tab_id"])
			assert.Equal(t, "/private/report.txt", data["path"])
			calls := dispatcher.recorded()
			require.Len(t, calls, 1)
			request := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest)
			assert.Equal(t, "/private/report.txt", request.GetPayload().GetFile().GetFilePath())
			assert.Equal(t, "/private", request.GetPayload().GetWorkingDir())
			assert.Equal(t, parentID, request.GetCreation().GetPlacement().GetParentTabId())
			assert.Equal(t, "ws-1", request.GetCreation().GetPlacement().GetWorkspaceId())
			assert.Equal(t, "parent-tile", request.GetCreation().GetPlacement().GetTileId())
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, request.GetCreation().GetPlacement().GetInsertion())
			assert.Equal(t, leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SOURCE, request.GetCreation().GetPresentation().GetDisplayMode())
			assert.Equal(t, leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_HEAD, request.GetCreation().GetPresentation().GetFileViewMode())
			runControl(t, append(slices.Clone(base), "--parent", "id:"+parentID, "--tile", "id:first-tile", "--after", "id:"+parentID)...).ok(t)
			calls = dispatcher.recorded()
			require.Len(t, calls, 2)
			cross := calls[1].in.(*leapmuxv1.RegisterTabPayloadRequest).GetCreation().GetPlacement()
			assert.Equal(t, "first-tile", cross.GetTileId())
			assert.Equal(t, parentID, cross.RelativeTabId)
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, cross.Insertion)
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		})
	}
}

// An unknown presentation token is refused before any call: the hub and the
// worker see nothing.
func TestTabCreationCLI_RejectsAnUnknownPresentationBeforeCalls(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			for _, tc := range []struct{ flag, value string }{
				{"--display-mode", "2"},
				{"--view-mode", "2"},
				{"--diff-base", "2"},
				// The app compares a file with HEAD only. A Git reference must
				// not reach the Hub, because the Hub stores the presentation.
				{"--diff-base", "HEAD"},
				{"--diff-base", "feature/confidential-branch"},
				{"--diff-base", "head-vs-staged"},
				{"--diff-base", "unspecified"},
			} {
				t.Run(tc.flag+"="+tc.value, func(t *testing.T) {
					dispatcher := &creationPublicationDispatcher{}
					hub := &recordingHub{workers: workerRows("worker-A"), layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st}
					hubFlag := transport.start(t, hub, dispatcher)
					args := []string{"file", "open", "/private/report.txt", "--workspace", "ws-1", "--worker", "worker-A", "--tile", "root-1", tc.flag, tc.value, "--first"}
					o := runControl(t, append(args, testHubArgs(hubFlag)...)...)
					f := o.requireFailure(t, "usage")
					assert.Contains(t, f.Message, tc.flag+" must be one of")
					if tc.flag == "--diff-base" {
						assert.Contains(t, f.Message, "head_vs_working, head_vs_staged")
					}
					assert.Empty(t, hub.called())
					assert.Empty(t, dispatcher.recorded())
				})
			}
		})
	}
}

// Every presentation token reaches the worker as its enum value, and an
// absent flag leaves the register unset.
func TestTabCreationCLI_PreservesPresentationValues(t *testing.T) {
	for _, transport := range tabOpenTransports {
		t.Run(transport.name, func(t *testing.T) {
			for _, display := range append([]string{""}, enumTokens(leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_UNSPECIFIED)...) {
				t.Run("display="+display, func(t *testing.T) {
					dispatcher := &creationPublicationDispatcher{}
					hub := &recordingHub{workers: workerRows("worker-A"), layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st}
					hubFlag := transport.start(t, hub, dispatcher)
					args := []string{"file", "open", "/private/report.txt", "--workspace", "ws-1", "--worker", "worker-A", "--tile", "root-1", "--first"}
					args = append(args, testHubArgs(hubFlag)...)
					if display != "" {
						args = append(args, "--display-mode", display)
					}
					o := runControl(t, args...)
					require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
					calls := dispatcher.recorded()
					require.Len(t, calls, 1)
					presentation := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest).GetCreation().GetPresentation()
					require.NotNil(t, presentation)
					assert.Equal(t, display, enumToken(presentation.GetDisplayMode()))
					assert.Equal(t, display != "", presentation.DisplayMode != nil)
					assert.Nil(t, presentation.FileViewMode, "an absent flag leaves the register unset")
				})
			}
			for _, viewMode := range append([]string{""}, enumTokens(leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNSPECIFIED)...) {
				t.Run("view="+viewMode, func(t *testing.T) {
					dispatcher := &creationPublicationDispatcher{}
					hub := &recordingHub{workers: workerRows("worker-A"), layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st}
					hubFlag := transport.start(t, hub, dispatcher)
					args := []string{"file", "open", "/private/report.txt", "--workspace", "ws-1", "--worker", "worker-A", "--tile", "root-1", "--first"}
					args = append(args, testHubArgs(hubFlag)...)
					if viewMode != "" {
						args = append(args, "--view-mode", viewMode)
					}
					o := runControl(t, args...)
					require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
					calls := dispatcher.recorded()
					require.Len(t, calls, 1)
					presentation := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest).GetCreation().GetPresentation()
					require.NotNil(t, presentation)
					assert.Equal(t, viewMode, enumToken(presentation.GetFileViewMode()))
					assert.Equal(t, viewMode != "", presentation.FileViewMode != nil)
					assert.Nil(t, presentation.DisplayMode, "an absent flag leaves the register unset")
				})
			}
			for _, diffBase := range append([]string{""}, enumTokens(leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_UNSPECIFIED)...) {
				t.Run("base="+diffBase, func(t *testing.T) {
					dispatcher := &creationPublicationDispatcher{}
					hub := &recordingHub{workers: workerRows("worker-A"), layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st}
					hubFlag := transport.start(t, hub, dispatcher)
					args := []string{"file", "open", "/private/report.txt", "--workspace", "ws-1", "--worker", "worker-A", "--tile", "root-1", "--first"}
					args = append(args, testHubArgs(hubFlag)...)
					if diffBase != "" {
						args = append(args, "--diff-base", diffBase)
					}
					o := runControl(t, args...)
					require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
					calls := dispatcher.recorded()
					require.Len(t, calls, 1)
					presentation := calls[0].in.(*leapmuxv1.RegisterTabPayloadRequest).GetCreation().GetPresentation()
					require.NotNil(t, presentation)
					assert.Equal(t, diffBase, enumToken(presentation.GetFileDiffBase()))
					assert.Equal(t, diffBase != "", presentation.FileDiffBase != nil)
					assert.Nil(t, presentation.FileViewMode, "an absent flag leaves the register unset")
				})
			}
		})
	}
}

// `file set` refuses an unknown value before any call: a Git reference that a
// user types as the diff base never leaves the process.
func TestFileSet_RejectsAnUnknownPresentationBeforeCalls(t *testing.T) {
	for _, tc := range []struct{ flag, value, tokens string }{
		{"--display-mode", "nope", "render, source, split"},
		{"--view-mode", "nope", "working, head, staged, unified_diff, split_diff"},
		{"--diff-base", "HEAD", "head_vs_working, head_vs_staged"},
		{"--diff-base", "feature/confidential-branch", "head_vs_working, head_vs_staged"},
		{"--diff-base", "head-vs-working", "head_vs_working, head_vs_staged"},
		{"--diff-base", "", "head_vs_working, head_vs_staged"},
	} {
		t.Run(tc.flag+"="+tc.value, func(t *testing.T) {
			hub := &recordingHub{}
			dispatcher := &creationPublicationDispatcher{}
			startSpawnIPC(t, hub, dispatcher)
			f := runControl(t, "file", "set", "file-tab-1111", tc.flag, tc.value).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.flag+" must be one of "+tc.tokens)
			assert.Empty(t, hub.called())
			assert.Empty(t, dispatcher.recorded())
		})
	}
}

// REMOVALS-4: `file open` rejects an empty or whitespace-only path before
// opening any network session.
func TestFileOpen_RejectsEmptyPathBeforeOpeningSession(t *testing.T) {
	clearRemoteEnv(t)
	for _, badPath := range []string{"", "   \t"} {
		o := runControl(t, "file", "open", badPath, "--hub", "https://stub.invalid")
		f := o.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "empty")
	}
}

// REMOVALS-6: mutually exclusive position flags fail before opening a session
// across `agent open`, `terminal open`, `file open`, and `agent fork`.
func TestOpenCommands_RejectMutuallyExclusivePositionFlagsBeforeOpeningSession(t *testing.T) {
	clearRemoteEnv(t)
	cases := []struct {
		name string
		args []string
	}{
		{"agent open", []string{"agent", "open", "--first", "--last"}},
		{"terminal open", []string{"terminal", "open", "--first", "--before", fullTestID("ref-1")}},
		{"file open", []string{"file", "open", "/tmp/a.txt", "--before", fullTestID("ref-1"), "--after", fullTestID("ref-2")}},
		{"agent fork", []string{"agent", "fork", fullTestID("src-1"), "--first", "--last"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := runControl(t, append(tc.args, "--hub", "https://stub.invalid")...)
			f := o.requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "mutually exclusive")
		})
	}
}

// RIPPLE-4: `--before` / `--after` without explicit `--tile` or `--workspace`
// follows the reference tab's workspace and tile instead of pinning to the
// caller's own ambient tab (in `agent open`) or source agent (in `agent fork`).
func TestRelativePlacementFollowsTargetTabAcrossWorkspaces(t *testing.T) {
	selfID := fullTestID("self-ag")
	refID := fullTestID("ref-tab")
	ws1 := fullTestID("ws-one")
	ws2 := fullTestID("ws-two")
	tile1 := fullTestID("tl-one")
	tile2 := fullTestID("tl-two")

	tabSelf := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
		WorkspaceId: ws1,
		TileId:      tile1,
		WorkerId:    "worker-A",
	}
	tabRef := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: refID},
		WorkspaceId: ws2,
		TileId:      tile2,
		WorkerId:    "worker-A",
	}

	var capturedOpen *leapmuxv1.OpenAgentRequest
	startPhase3BIPC(t,
		func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); !assert.NoError(t, err) {
					return nil, err
				}
				if req.GetTabId() == refID {
					return &leapmuxv1.LocateTabResponse{Tab: tabRef}, nil
				}
				return &leapmuxv1.LocateTabResponse{Tab: tabSelf}, nil
			case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
				return &leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: ws2}}, nil
			case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
				return &leapmuxv1.LocateTileResponse{WorkspaceId: ws2}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "worker-A", Online: true}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tabSelf, tabRef}}, nil
			}
		},
		func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
				return &leapmuxv1.ListAgentsResponse{
					Agents: []*leapmuxv1.AgentInfo{{
						Id:            selfID,
						Title:         "Source",
						WorkerId:      "worker-A",
						WorkingDir:    "/repo",
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					}},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
				var req leapmuxv1.OpenAgentRequest
				if err := proto.Unmarshal(body, &req); !assert.NoError(t, err) {
					return nil, err
				}
				capturedOpen = &req
				return &leapmuxv1.OpenAgentResponse{
					Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: "worker-A", Title: req.GetTitle()},
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: req.GetCreation().GetTabId()},
						WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
						TileId:      req.GetCreation().GetPlacement().GetTileId(),
						Position:    "hub-rank",
					},
				}, nil
			default:
				return nil, assert.AnError
			}
		},
	)
	t.Setenv(controlenv.TabIDVariable, selfID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	t.Run("agent open --before", func(t *testing.T) {
		capturedOpen = nil
		data := runControl(t, "agent", "open", "--provider", "claude", "--before", refID, "--no-focus").Data(t)
		assert.Equal(t, ws2, data["workspace_id"])
		assert.Equal(t, tile2, data["tile_id"])
		require.NotNil(t, capturedOpen)
		pl := capturedOpen.GetCreation().GetPlacement()
		assert.Equal(t, ws2, pl.GetWorkspaceId())
		assert.Equal(t, tile2, pl.GetTileId())
		assert.Equal(t, refID, pl.GetRelativeTabId())
		assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, pl.GetInsertion())
	})

	t.Run("agent fork --after", func(t *testing.T) {
		capturedOpen = nil
		data := runControl(t, "agent", "fork", selfID, "--after", refID, "--no-focus").Data(t)
		assert.Equal(t, ws2, data["workspace_id"])
		assert.Equal(t, tile2, data["tile_id"])
		require.NotNil(t, capturedOpen)
		pl := capturedOpen.GetCreation().GetPlacement()
		assert.Equal(t, ws2, pl.GetWorkspaceId())
		assert.Equal(t, tile2, pl.GetTileId())
		assert.Equal(t, refID, pl.GetRelativeTabId())
		assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, pl.GetInsertion())
	})
}

func TestOpenAgentAndAddTab_SessionSourceOneof(t *testing.T) {
	t.Run("resume sets OpenAgentRequest_ResumeSessionId", func(t *testing.T) {
		dispatcher, hub := &creationPublicationDispatcher{}, &recordingHub{}
		client, err := control.NewClientFromEnv(tabOpenTransports[0].start(t, hub, dispatcher))
		require.NoError(t, err)
		err = withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
			_, err := openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{
				WorkspaceID: "ws-1",
				WorkerID:    "worker-A",
				TileID:      "root-1",
				Launch:      &leapmuxv1.AgentLaunch{},
				SessionID:   "sess-resume-42",
			})
			return err
		})
		require.NoError(t, err)
		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.OpenAgentRequest)
		_, isResume := req.GetSessionSource().(*leapmuxv1.OpenAgentRequest_ResumeSessionId)
		assert.True(t, isResume)
		assert.Equal(t, "sess-resume-42", req.GetResumeSessionId())
		assert.Nil(t, req.GetForkSource())
	})

	t.Run("fork sets OpenAgentRequest_ForkSource", func(t *testing.T) {
		dispatcher, hub := &creationPublicationDispatcher{}, &recordingHub{}
		client, err := control.NewClientFromEnv(tabOpenTransports[0].start(t, hub, dispatcher))
		require.NoError(t, err)
		err = withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
			_, err := openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{
				WorkspaceID: "ws-1",
				WorkerID:    "worker-A",
				TileID:      "root-1",
				Launch:      &leapmuxv1.AgentLaunch{},
				ForkSource:  &leapmuxv1.AgentForkSource{SourceAgentId: "ag-src-1"},
			})
			return err
		})
		require.NoError(t, err)
		calls := dispatcher.recorded()
		require.Len(t, calls, 1)
		req := calls[0].in.(*leapmuxv1.OpenAgentRequest)
		_, isFork := req.GetSessionSource().(*leapmuxv1.OpenAgentRequest_ForkSource)
		assert.True(t, isFork)
		assert.Equal(t, "ag-src-1", req.GetForkSource().GetSourceAgentId())
		assert.Empty(t, req.GetResumeSessionId())
	})

	t.Run("rejects setting both SessionID and ForkSource", func(t *testing.T) {
		dispatcher, hub := &creationPublicationDispatcher{}, &recordingHub{}
		client, err := control.NewClientFromEnv(tabOpenTransports[0].start(t, hub, dispatcher))
		require.NoError(t, err)
		err = withWorkerChannel(t.Context(), client, "worker-A", func(worker workerCall) error {
			_, err := openAgentAndAddTab(t.Context(), client, worker, openAgentArgs{
				WorkspaceID: "ws-1",
				WorkerID:    "worker-A",
				TileID:      "root-1",
				Launch:      &leapmuxv1.AgentLaunch{},
				SessionID:   "sess-1",
				ForkSource:  &leapmuxv1.AgentForkSource{SourceAgentId: "ag-src-1"},
			})
			return err
		})
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		assert.Empty(t, dispatcher.recorded())
	})
}

func TestOpenAttentionDefaults(t *testing.T) {
	parentID := fullTestID("attn-parent")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(parentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  state,
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabId: parentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A",
		},
	}
	dispatcher := &creationPublicationDispatcher{}
	startSpawnIPC(t, hub, dispatcher)
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/repo")

	t.Run("rejects invalid parent and attention flag combinations", func(t *testing.T) {
		res := runControl(t, "agent", "open", "--provider", "claude", "--child", "--parent", "id:"+parentID)
		res.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, res.Stderr, "--child conflicts with --parent")

		resDelegated := runControl(t, "agent", "open", "--provider", "claude", "--attention", "delegated")
		resDelegated.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, resDelegated.Stderr, "--attention delegated requires --child or --parent")

		resTopDelegated := runControl(t, "agent", "open", "--provider", "claude", "--top-level", "--attention", "delegated")
		resTopDelegated.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, resTopDelegated.Stderr, "--attention delegated requires --child or --parent")

		resForkTopDelegated := runControl(t, "agent", "fork", "id:"+parentID, "--top-level", "--attention", "delegated")
		resForkTopDelegated.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, resForkTopDelegated.Stderr, "--attention delegated requires --child or --parent")

		resBad := runControl(t, "terminal", "open", "--attention", "invalid")
		resBad.requireFailure(t, cli.CodeUsage)
	})

	t.Run("defaults to normal without parent and delegated with --child or --parent, with explicit overrides", func(t *testing.T) {
		topRes := runControl(t, "agent", "open", "--provider", "claude").Data(t)
		assert.Equal(t, "normal", topRes["attention_mode"])

		childRes := runControl(t, "agent", "open", "--provider", "claude", "--child").Data(t)
		assert.Equal(t, "delegated", childRes["attention_mode"])

		childNormalRes := runControl(t, "terminal", "open", "--parent", "id:"+parentID, "--attention", "normal").Data(t)
		assert.Equal(t, "normal", childNormalRes["attention_mode"])

		mutedFileRes := runControl(t, "file", "open", "/repo/README.md", "--attention", "muted").Data(t)
		assert.Equal(t, "muted", mutedFileRes["attention_mode"])

		calls := dispatcher.recorded()
		require.Len(t, calls, 4)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, calls[1].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, calls[2].in.(*leapmuxv1.OpenTerminalRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, calls[3].in.(*leapmuxv1.RegisterTabPayloadRequest).GetCreation().GetAttentionMode())
	})

	t.Run("agent fork defaults to normal without parent and delegated with --child or --parent, with explicit overrides", func(t *testing.T) {
		before := len(dispatcher.recorded())

		forkTop := runControl(t, "agent", "fork", "id:"+parentID).Data(t)
		assert.Equal(t, "", forkTop["parent_tab_id"])
		assert.Equal(t, "normal", forkTop["attention_mode"])

		forkChild := runControl(t, "agent", "fork", "id:"+parentID, "--child").Data(t)
		assert.Equal(t, parentID, forkChild["parent_tab_id"])
		assert.Equal(t, "delegated", forkChild["attention_mode"])

		forkParent := runControl(t, "agent", "fork", "id:"+parentID, "--parent", "id:"+parentID).Data(t)
		assert.Equal(t, parentID, forkParent["parent_tab_id"])
		assert.Equal(t, "delegated", forkParent["attention_mode"])

		forkMuted := runControl(t, "agent", "fork", "id:"+parentID, "--attention", "muted").Data(t)
		assert.Equal(t, "", forkMuted["parent_tab_id"])
		assert.Equal(t, "muted", forkMuted["attention_mode"])

		forkChildNormal := runControl(t, "agent", "fork", "id:"+parentID, "--child", "--attention", "normal").Data(t)
		assert.Equal(t, parentID, forkChildNormal["parent_tab_id"])
		assert.Equal(t, "normal", forkChildNormal["attention_mode"])

		calls := dispatcher.recorded()[before:]
		require.Len(t, calls, 5)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, calls[1].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, calls[2].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, calls[3].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, calls[4].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetAttentionMode())
	})
}
