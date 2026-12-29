package cmd

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func inGit(key string) tabFolder { return folderInGit("w1", key, "/src/"+key) }

func TestGroupRowsByRepository(t *testing.T) {
	t.Parallel()
	app, web, other := inGit("github.com/acme/app"), inGit("github.com/acme/Web"), inGit("github.com/globex/app")
	folders := map[string]*workspaceFolders{}
	var rows []workspaceRow
	workspace := func(id string, unknown bool, inGit ...tabFolder) {
		rows, folders[id] = append(rows, workspaceRow{ID: id}), &workspaceFolders{unknown: unknown}
		for _, folder := range inGit {
			folders[id].add(folder, true)
		}
	}
	workspace("lost", true)
	workspace("both", false, app, web)
	workspace("web-1", false, web)
	workspace("scratch", false, tabFolder{})
	workspace("empty", false)
	workspace("app", true, app, app, tabFolder{})
	workspace("web-2", false, web)
	workspace("other", false, other)

	type line struct {
		id, group    string
		repositories []string
	}
	var got []line
	for _, row := range groupRowsByRepository(rows, folders, nil) {
		got = append(got, line{row.ID, row.Group, row.Repositories})
	}
	assert.Equal(t, []line{
		{"app", "acme/app", []string{"github.com/acme/app"}},
		{"other", "globex/app", []string{"github.com/globex/app"}},
		{"web-1", "Web", []string{"github.com/acme/Web"}},
		{"web-2", "Web", []string{"github.com/acme/Web"}},
		{"both", groupSeveral, []string{"github.com/acme/Web", "github.com/acme/app"}},
		{"scratch", groupNone, []string{}},
		{"empty", groupNone, []string{}},
		{"lost", groupUnknown, []string{}},
	}, got)

	t.Run("linked repositories count as one", func(t *testing.T) {
		t.Parallel()
		linked := groupRowsByRepository(rows, folders, []*leapmuxv1.MemoryRepositoryGroup{{}, {RepositoryKeys: []string{"github.com/globex/app", "github.com/acme/app", "gitlab.com/acme/app"}}})
		groups := map[string]string{}
		for _, row := range linked {
			groups[row.ID] = row.Group
		}
		assert.Equal(t, "app", groups["app"])
		assert.Equal(t, "app", groups["other"])
		assert.Equal(t, groupSeveral, groups["both"])
	})
}

func TestShortRepositoryNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]string{"a": "acme/api", "b": "globex/api", "c": "web", "d": "notes", "e": "draft", "f": "same", "g": "same", "h": "/"},
		shortRepositoryNames(map[string]string{
			"a": "github.com/acme/api", "b": "github.com/globex/api", "c": "github.com/acme/web",
			"d": "/home/me/notes", "e": `C:\src\draft`,
			// Two machines have a repository without a remote in the same folder.
			"f": "same", "g": "same",
			"h": "/",
		}))
	assert.Empty(t, shortRepositoryNames(nil))
}

// folderWorker answers for the tabs and the pins of one machine.
type folderWorker struct {
	agents    map[string]*leapmuxv1.GitRepoStatus
	terminals map[string]*leapmuxv1.GitRepoStatus
	// dirs has the folder of each other tab.
	dirs map[string]string
	// pins has the folder of each pin that is as the user saved it.
	pins map[string]string
	fail bool
}

func (f folderWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	var resp proto.Message
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		if f.fail {
			_ = w.SendError(14, "the database is locked")
			return
		}
		var in leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		out := &leapmuxv1.ListAgentsResponse{}
		for _, id := range in.GetTabIds() {
			if git, ok := f.agents[id]; ok {
				out.Agents = append(out.Agents, &leapmuxv1.AgentInfo{Id: id, GitStatus: git})
			}
		}
		resp = out
	case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
		out := &leapmuxv1.ListTerminalsResponse{}
		for id, git := range f.terminals {
			out.Terminals = append(out.Terminals, &leapmuxv1.TerminalInfo{TerminalId: id, GitStatus: git})
		}
		resp = out
	case leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure:
		var in leapmuxv1.GetTabPayloadRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		dir, ok := f.dirs[in.GetTabId()]
		if !ok {
			_ = w.SendError(5, "no tab")
			return
		}
		resp = &leapmuxv1.GetTabPayloadResponse{Payload: &leapmuxv1.TabPayload{WorkingDir: dir}}
	case leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure:
		var in leapmuxv1.ResolveCheckoutPinsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if f.fail || len(in.GetPinIds()) > contracts.MaxArtifactBatch {
			_ = w.SendError(3, "too many pins")
			return
		}
		out := &leapmuxv1.ResolveCheckoutPinsResponse{}
		for _, id := range in.GetPinIds() {
			location := &leapmuxv1.CheckoutPinLocation{PinId: id, Path: "/gone", State: leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_MISSING}
			if dir, ok := f.pins[id]; ok {
				location.Path, location.State = dir, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_READY
			}
			out.Locations = append(out.Locations, location)
		}
		resp = out
	default:
		_ = w.SendError(12, req.GetMethod())
		return
	}
	payload, err := proto.Marshal(resp)
	if err != nil {
		panic(err)
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
}

func TestWorkspaceList_ByRepository(t *testing.T) {
	tab := func(id, workspaceID, workerID string, kind leapmuxv1.TabType) *leapmuxv1.WorkspaceTab {
		return &leapmuxv1.WorkspaceTab{WorkspaceId: workspaceID, WorkerId: workerID, Tab: &leapmuxv1.TabIdent{TabId: id, TabType: kind}}
	}
	const agent, terminal, file = leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE
	checkout := func(key, root string) *leapmuxv1.GitRepoStatus {
		return &leapmuxv1.GitRepoStatus{Toplevel: root, RepoRoot: root, RepositoryKey: key}
	}
	mac, box, broken := newFakeMemory(), newFakeMemory(), newFakeMemory()
	mac.others = folderWorker{
		agents:    map[string]*leapmuxv1.GitRepoStatus{"a1": checkout("github.com/acme/app", "/app"), "a2": nil, "a6": checkout("github.com/acme/app", "/app")},
		terminals: map[string]*leapmuxv1.GitRepoStatus{"t1": checkout("", "/home/me/notes")},
		dirs:      map[string]string{"f1": "/web/docs", "f2": "/web/docs"},
	}
	mac.git = &leapmuxv1.GetGitInfoResponse{IsGitRepo: true, RepoRoot: "/web", RepositoryKey: "github.com/acme/web"}
	box.others = folderWorker{agents: map[string]*leapmuxv1.GitRepoStatus{"a3": checkout("gitlab.com/acme/app", "/app")}}
	box.links = []*leapmuxv1.MemoryRepositoryGroup{{RepositoryKeys: []string{"gitlab.com/acme/app", "github.com/acme/app"}}}
	mac.links = box.links
	broken.others = folderWorker{fail: true}
	workers := append(onlineWorkers("mac", "box", "broken"), &leapmuxv1.Worker{Id: "off"}, &leapmuxv1.Worker{Id: "unused"})
	harness := startMemory(t, map[string]*fakeMemory{"mac": mac, "box": box, "broken": broken}, workers...)
	harness.hub.workspaces, harness.hub.titles = nil, map[string]string{}
	for _, id := range []string{"notes", "app", "moved", "both", "scratch", "off", "broken", "empty"} {
		harness.hub.workspaces = append(harness.hub.workspaces, &leapmuxv1.Workspace{Id: "ws-" + id, CreatedBy: hubChannelUser})
		harness.hub.titles["ws-"+id] = "Title " + id
	}
	harness.hub.layout = &leapmuxv1.LayoutStateSnapshot{}
	harness.hub.tabs = []*leapmuxv1.WorkspaceTab{
		tab("t1", "ws-notes", "mac", terminal),
		tab("a1", "ws-app", "mac", agent),
		tab("a3", "ws-moved", "box", agent),
		tab("a6", "ws-both", "mac", agent), tab("f1", "ws-both", "mac", file), tab("f2", "ws-both", "mac", file),
		tab("a2", "ws-scratch", "mac", agent), tab("gone", "ws-scratch", "mac", file),
		tab("a4", "ws-off", "off", agent),
		tab("a5", "ws-broken", "broken", agent),
	}

	out := runControl(t, "workspace", "list", "--by-repository")
	data := out.Data(t)
	type line struct{ id, group string }
	var got []line
	repositories := map[any]any{}
	for _, row := range rowsOf(t, data, "workspaces") {
		got = append(got, line{row["id"].(string), row["group"].(string)})
		repositories[row["id"]] = row["repositories"]
	}
	assert.Equal(t, []line{
		{"ws-app", "app"}, {"ws-moved", "app"},
		{"ws-notes", "notes"},
		{"ws-both", groupSeveral},
		{"ws-empty", groupNone},
		{"ws-scratch", groupUnknown}, {"ws-off", groupUnknown}, {"ws-broken", groupUnknown},
	}, got)
	assert.Equal(t, []any{"github.com/acme/app"}, repositories["ws-moved"], "a linked repository has the name of the first one")
	assert.Equal(t, []any{"/home/me/notes"}, repositories["ws-notes"])
	assert.Equal(t, []any{"github.com/acme/app", "github.com/acme/web"}, repositories["ws-both"])
	assert.Equal(t, []any{}, repositories["ws-empty"])
	assert.Len(t, called[*leapmuxv1.GetGitInfoRequest](mac, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure), 1, "two files in one folder")

	warnings := rowsOf(t, data, "worker_warnings")
	require.Len(t, warnings, 2, "a Worker without a tab in the list is no loss: %v", warnings)
	assert.Equal(t, map[string]any{"worker_id": "off", "reason": "offline"}, warnings[0])
	assert.Equal(t, "broken", warnings[1]["worker_id"])
	assert.Contains(t, warnings[1]["reason"], "the database is locked")

	text := runControlText(t, "workspace", "list", "--by-repository")
	require.Zero(t, text.Code, text.Stderr)
	assert.Regexp(t, `(?s)REPOSITORY +ID +TITLE.*app +ws-app .*Several repositories +ws-both`, text.Stdout)
	assert.NotContains(t, text.Stdout, "offline", "a notice says it")
	assert.Contains(t, text.Stderr, "Worker off skipped: offline")
}

// A pinned checkout and a pinned folder count as in the sidebar, also without a tab there.
func TestWorkspaceList_ByRepositoryCountsThePins(t *testing.T) {
	mac, box := newFakeMemory(), newFakeMemory()
	mac.others = folderWorker{
		agents: map[string]*leapmuxv1.GitRepoStatus{"a1": {Toplevel: "/app", RepoRoot: "/app", RepositoryKey: "github.com/acme/app"}},
		pins:   map[string]string{"web-1": "/web", "web-2": "/web", "web-3": "/web"},
	}
	mac.git = &leapmuxv1.GetGitInfoResponse{IsGitRepo: true, RepoRoot: "/web", RepositoryKey: "github.com/acme/web"}
	plain := map[string]string{}
	var manyPins []string
	for i := range contracts.MaxArtifactBatch + 1 {
		id := fmt.Sprintf("plain-%d", i)
		manyPins = append(manyPins, id)
		plain[id] = "/notes"
	}
	box.others = folderWorker{pins: plain}
	harness := startMemory(t, map[string]*fakeMemory{"mac": mac, "box": box}, append(onlineWorkers("mac", "box"), &leapmuxv1.Worker{Id: "off"}, &leapmuxv1.Worker{Id: "unused"})...)
	harness.hub.workspaces, harness.hub.titles, harness.hub.layout = nil, map[string]string{}, &leapmuxv1.LayoutStateSnapshot{}
	workspace := func(id, workerID string, pinIDs ...string) {
		harness.hub.workspaces = append(harness.hub.workspaces, &leapmuxv1.Workspace{Id: "ws-" + id, CreatedBy: hubChannelUser})
		summary := &leapmuxv1.WorkspaceLayoutSummary{WorkspaceId: "ws-" + id}
		for _, pinID := range pinIDs {
			summary.Pins = append(summary.Pins, &leapmuxv1.CheckoutPinRecord{PinId: pinID, WorkerId: workerID})
		}
		harness.hub.layout.Workspaces = append(harness.hub.layout.Workspaces, summary)
	}
	workspace("gone", "mac", "missing")
	workspace("away", "off", "away-1")
	workspace("folders", "box", manyPins...)
	workspace("mixed", "mac", "web-1")
	workspace("pinned", "mac", "web-2", "web-3")
	harness.hub.tabs = []*leapmuxv1.WorkspaceTab{{WorkspaceId: "ws-mixed", WorkerId: "mac", Tab: &leapmuxv1.TabIdent{TabId: "a1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}}}

	data := runControl(t, "workspace", "list", "--by-repository").Data(t)
	groups := map[any]any{}
	for _, row := range rowsOf(t, data, "workspaces") {
		groups[row["id"]] = row["group"]
	}
	assert.Equal(t, map[any]any{
		"ws-pinned": "web", "ws-mixed": groupSeveral, "ws-folders": groupNone, "ws-gone": groupUnknown, "ws-away": groupUnknown,
	}, groups)
	assert.Equal(t, []any{map[string]any{"worker_id": "off", "reason": "offline"}}, data["worker_warnings"])
	for _, machine := range []*fakeMemory{mac, box} {
		assert.Len(t, called[*leapmuxv1.GetGitInfoRequest](machine, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure), 1, "several pins of one folder")
	}

	mac.set(func() {
		mac.git = &leapmuxv1.GetGitInfoResponse{ErrorHint: "dubious ownership", CheckoutDiscovery: leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE}
	})
	for _, row := range rowsOf(t, runControl(t, "workspace", "list", "--by-repository").Data(t), "workspaces") {
		groups[row["id"]] = row["group"]
	}
	assert.Equal(t, groupUnknown, groups["ws-pinned"], "Git could not read the folder")
	assert.Equal(t, "app", groups["ws-mixed"])
}

func TestWorkspaceList_ByRepositoryWithoutAWorkspace(t *testing.T) {
	machine := newFakeMemory()
	harness := startMemory(t, map[string]*fakeMemory{"mac": machine}, onlineWorkers("mac")...)
	harness.hub.workspaces = []*leapmuxv1.Workspace{}
	data := runControl(t, "workspace", "list", "--by-repository").Data(t)
	assert.Equal(t, map[string]any{"workspaces": []any{}}, data)
	assert.Zero(t, machine.countCalls())
}
