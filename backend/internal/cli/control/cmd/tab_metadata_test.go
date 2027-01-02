package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type tabMetadataDispatcher struct {
	mu             sync.Mutex
	agentRequests  [][]string
	viewerRequests []string
	agents         []*leapmuxv1.AgentInfo
}

func (d *tabMetadataDispatcher) DispatchWith(_ context.Context, _ channel.Caller, request *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
	switch request.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var input leapmuxv1.ListAgentsRequest
		if err := proto.Unmarshal(request.GetPayload(), &input); err != nil {
			_ = writer.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.agentRequests = append(d.agentRequests, slices.Clone(input.GetTabIds()))
		d.mu.Unlock()
		agents := d.agents
		if agents == nil {
			agents = []*leapmuxv1.AgentInfo{
				{Id: "agent-alpha", Title: "First review", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ActivityState: idle},
				{Id: "agent-beta", Title: "Second review", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ActivityState: working},
			}
		}
		writeProtoResponse(writer, &leapmuxv1.ListAgentsResponse{Agents: agents})
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(writer, &leapmuxv1.GetWorkerSystemInfoResponse{Name: "build-box"})
	case leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure:
		var input leapmuxv1.GetTabPayloadRequest
		if err := proto.Unmarshal(request.GetPayload(), &input); err != nil {
			_ = writer.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.viewerRequests = append(d.viewerRequests, input.GetTabId())
		d.mu.Unlock()
		payload := &leapmuxv1.TabPayload{}
		var details *leapmuxv1.ArtifactTabDetails
		var groupDetails *leapmuxv1.ArtifactGroupTabDetails
		switch input.GetTabId() {
		case "artifact-plan":
			payload.Kind = &leapmuxv1.TabPayload_Artifact{Artifact: &leapmuxv1.ArtifactAddress{}}
			details = &leapmuxv1.ArtifactTabDetails{Title: "Rollout plan", Ordinal: 3}
		case "group-steps":
			payload.Kind = &leapmuxv1.TabPayload_ArtifactGroup{ArtifactGroup: &leapmuxv1.ArtifactGroupAddress{}}
			groupDetails = &leapmuxv1.ArtifactGroupTabDetails{Title: "Checkout steps", ItemCount: 6}
		case "file-win":
			payload.Kind = &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: `C:\repo\readme.md`}}
		case "file-posix":
			payload.Kind = &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: `/src/notes\archived.md`}}
		case "image-chart":
			payload.Kind = &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{Title: "Chart "}}
		case "memory":
			payload.Kind = &leapmuxv1.TabPayload_Memory{Memory: &leapmuxv1.MemoryTabPayload{}}
		case "automation":
			payload.Kind = &leapmuxv1.TabPayload_Automation{Automation: &leapmuxv1.AutomationTabPayload{AutomationId: "saved"}}
		case "previous-attempt":
			payload.Kind = &leapmuxv1.TabPayload_PreviousAttempt{PreviousAttempt: &leapmuxv1.PreviousAttemptTabPayload{AgentId: "attempt"}}
		case "overview":
			payload.Kind = &leapmuxv1.TabPayload_Overview{Overview: &leapmuxv1.OverviewTabPayload{}}
		case "search":
			payload.Kind = &leapmuxv1.TabPayload_Search{Search: &leapmuxv1.SearchTabPayload{}}
		case "browser-dev":
			payload.Kind = &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "http://ada:s3cret@localhost:5173/settings?token=abc"}}
		case "browser-blank":
			payload.Kind = &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "about:blank"}}
		default:
			_ = writer.SendError(int32(codes.NotFound), "no viewer payload")
			return
		}
		writeProtoResponse(writer, &leapmuxv1.GetTabPayloadResponse{Payload: payload, ArtifactDetails: details, ArtifactGroupDetails: groupDetails})
	default:
		_ = writer.SendError(int32(codes.Unimplemented), "unexpected method: "+request.GetMethod())
	}
}

func TestRunTabList_UsesBatchedAgentDetailsAndWorkerViewerTitles(t *testing.T) {
	hub := &recordingHub{layout: newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab("agent-alpha", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab("agent-beta", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab("file-win", "root-1", leapmuxv1.TabType_TAB_TYPE_FILE).
		tab("file-posix", "root-1", leapmuxv1.TabType_TAB_TYPE_FILE).
		tab("image-chart", "root-1", leapmuxv1.TabType_TAB_TYPE_IMAGE).
		tab("artifact-plan", "root-1", leapmuxv1.TabType_TAB_TYPE_ARTIFACT).
		tab("memory", "root-1", leapmuxv1.TabType_TAB_TYPE_MEMORY).
		tab("automation", "root-1", leapmuxv1.TabType_TAB_TYPE_AUTOMATION).
		tab("previous-attempt", "root-1", leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT).
		tab("overview", "root-1", leapmuxv1.TabType_TAB_TYPE_OVERVIEW).
		tab("search", "root-1", leapmuxv1.TabType_TAB_TYPE_SEARCH).
		tab("group-steps", "root-1", leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP).st}
	dispatcher := &tabMetadataDispatcher{}
	startSpawnIPC(t, hub, dispatcher)
	data := runControl(t, "tab", "list").Data(t)
	list, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, list, 12)
	rows := make(map[string]map[string]any, len(list))
	for _, item := range list {
		row := item.(map[string]any)
		rows[row["id"].(string)] = row
	}
	assert.Equal(t, "codex", rows["agent-alpha"]["provider"])
	assert.Equal(t, "claude-code", rows["agent-beta"]["provider"])
	assert.Equal(t, "working", rows["agent-beta"]["state"])
	assert.Equal(t, "build-box", rows["agent-alpha"]["worker"])
	assert.Equal(t, "readme.md", rows["file-win"]["title"])
	assert.Equal(t, `notes\archived.md`, rows["file-posix"]["title"])
	assert.Equal(t, "Chart ", rows["image-chart"]["title"])
	assert.Equal(t, "Rollout plan", rows["artifact-plan"]["title"])
	assert.Equal(t, "Checkout steps", rows["group-steps"]["title"])
	assert.Equal(t, "Memory", rows["memory"]["title"])
	assert.Equal(t, "Automation", rows["automation"]["title"])
	assert.Equal(t, "Previous Attempt", rows["previous-attempt"]["title"])
	assert.Equal(t, "Overview", rows["overview"]["title"])
	assert.Equal(t, "Search", rows["search"]["title"])

	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	require.Len(t, dispatcher.agentRequests, 1)
	assert.ElementsMatch(t, []string{"agent-alpha", "agent-beta"}, dispatcher.agentRequests[0])
	assert.ElementsMatch(t, []string{"file-win", "file-posix", "image-chart", "artifact-plan", "group-steps", "memory", "automation", "previous-attempt", "overview", "search"}, dispatcher.viewerRequests)
}

// `tab list` asks the Worker for the payload of each Browser tab, as it does
// for a file or an image tab, and titles the tab with the host of its page.
// The title never shows the credentials or the query of the URL.
func TestRunTabList_TitlesABrowserTabByTheHostOfItsPage(t *testing.T) {
	hub := &recordingHub{layout: newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab("browser-dev", "root-1", leapmuxv1.TabType_TAB_TYPE_BROWSER).
		tab("browser-blank", "root-1", leapmuxv1.TabType_TAB_TYPE_BROWSER).st}
	dispatcher := &tabMetadataDispatcher{}
	startSpawnIPC(t, hub, dispatcher)

	o := runControl(t, "tab", "list")
	data := o.Data(t)
	list, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, list, 2)
	rows := make(map[string]map[string]any, len(list))
	for _, item := range list {
		row := item.(map[string]any)
		rows[row["id"].(string)] = row
	}
	assert.Equal(t, "localhost:5173", rows["browser-dev"]["title"])
	assert.Equal(t, "Browser", rows["browser-blank"]["title"])
	assert.NotContains(t, o.Stdout, "s3cret")
	assert.NotContains(t, o.Stdout, "token=abc")

	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.ElementsMatch(t, []string{"browser-dev", "browser-blank"}, dispatcher.viewerRequests)
	assert.Empty(t, dispatcher.agentRequests, "a Browser tab is no agent")
}

func TestViewerTabTitleDistinguishesEmptyAndUnknownPayloads(t *testing.T) {
	file := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{}}}
	image := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{}}}
	artifact := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: &leapmuxv1.ArtifactAddress{}}}
	group := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactGroup{ArtifactGroup: &leapmuxv1.ArtifactGroupAddress{}}}
	computerPayload := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{Place: "Display 1"}}}
	browserAt := func(url string) *leapmuxv1.TabPayload {
		return &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: url}}}
	}
	browserTitled := func(title, url string) *leapmuxv1.TabPayload {
		return &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Title: title, Url: url}}}
	}
	for _, tc := range []struct {
		name         string
		kind         leapmuxv1.TabType
		payload      *leapmuxv1.TabPayload
		details      *leapmuxv1.ArtifactTabDetails
		groupDetails *leapmuxv1.ArtifactGroupTabDetails
		computer     *leapmuxv1.ComputerTabDetails
		title        string
		known        bool
	}{
		{name: "missing payload", kind: leapmuxv1.TabType_TAB_TYPE_FILE},
		{name: "wrong payload", kind: leapmuxv1.TabType_TAB_TYPE_FILE, payload: image},
		{name: "empty file path", kind: leapmuxv1.TabType_TAB_TYPE_FILE, payload: file, title: "File", known: true},
		{name: "empty image title", kind: leapmuxv1.TabType_TAB_TYPE_IMAGE, payload: image, title: "Image", known: true},
		{name: "artifact revision title", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, payload: artifact, details: &leapmuxv1.ArtifactTabDetails{Title: "Rollout plan", Ordinal: 2}, title: "Rollout plan", known: true},
		{name: "artifact without its details", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, payload: artifact},
		{name: "artifact kind with a file payload", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, payload: file, details: &leapmuxv1.ArtifactTabDetails{Title: "Rollout plan"}},
		{name: "artifact group title", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, payload: group, groupDetails: &leapmuxv1.ArtifactGroupTabDetails{Title: "Checkout steps", ItemCount: 6}, title: "Checkout steps", known: true},
		{name: "artifact group without its details", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, payload: group},
		{name: "artifact group kind with an artifact payload", kind: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, payload: artifact, groupDetails: &leapmuxv1.ArtifactGroupTabDetails{Title: "Checkout steps"}},
		{name: "browser offline artifact title", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserTitled("Design Preview", "http://d0123456789abcdef.doc.leapmux.invalid/index.html"), title: "Design Preview", known: true},
		{name: "browser untitled offline document hides synthetic host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("https://d0123456789abcdef.doc.leapmux.invalid/index.html"), title: "Browser", known: true},
		{name: "browser untitled offline internal host hides synthetic host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("https://d0123456789abcdef.doc.leapmux.internal/index.html"), title: "Browser", known: true},
		{name: "browser untitled bare offline host hides synthetic host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("https://doc.leapmux.invalid./"), title: "Browser", known: true},
		{name: "browser trimmed page title", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserTitled("  Dashboard  ", "http://localhost:5173/x"), title: "Dashboard", known: true},
		{name: "browser whitespace title falls back to host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserTitled("   ", "http://localhost:5173/x"), title: "localhost:5173", known: true},
		{name: "browser page host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("http://localhost:5173/x"), title: "localhost:5173", known: true},
		{name: "browser about:blank", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("about:blank"), title: "Browser", known: true},
		{name: "browser with no URL", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt(""), title: "Browser", known: true},
		{name: "browser URL with credentials", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("https://ada:s3cret@example.com:8443/x?q=1"), title: "example.com:8443", known: true},
		{name: "browser IPv6 host", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("http://[::1]:5173/"), title: "[::1]:5173", known: true},
		{name: "browser URL that does not parse", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: browserAt("http://[::1"), title: "Browser", known: true},
		{name: "browser kind with no payload", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: &leapmuxv1.TabPayload{}},
		{name: "browser kind with a file payload", kind: leapmuxv1.TabType_TAB_TYPE_BROWSER, payload: file},
		{name: "computer title of its Worker", kind: leapmuxv1.TabType_TAB_TYPE_COMPUTER, payload: computerPayload, computer: &leapmuxv1.ComputerTabDetails{Title: "imac · Display 1"}, title: "imac · Display 1", known: true},
		{name: "computer without its details", kind: leapmuxv1.TabType_TAB_TYPE_COMPUTER, payload: computerPayload},
		{name: "computer kind with a file payload", kind: leapmuxv1.TabType_TAB_TYPE_COMPUTER, payload: file, computer: &leapmuxv1.ComputerTabDetails{Title: "imac · Display 1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			title, known := viewerTabTitle(tc.kind, &leapmuxv1.GetTabPayloadResponse{Payload: tc.payload, ArtifactDetails: tc.details, ArtifactGroupDetails: tc.groupDetails, ComputerDetails: tc.computer})
			assert.Equal(t, tc.title, title)
			assert.Equal(t, tc.known, known)
		})
	}
}
