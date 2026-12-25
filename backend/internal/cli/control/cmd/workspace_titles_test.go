package cmd

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// ciTokenScope is the scope of the token in site/content/docs/guides/run-in-ci.md. It has no
// account:write, so no Worker gives it a title key.
const ciTokenScope = "workspace:write agent:write worker:exec git:read"

// ciWorker is the Worker build-box of that guide.
type ciWorker struct{ creationPublicationDispatcher }

func (d *ciWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(w, &leapmuxv1.GetWorkerSystemInfoResponse{Name: "build-box"})
	case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
		writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, PermissionPresets: []*leapmuxv1.PermissionPreset{{Kind: smartPreset}},
		}}})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, req, w)
	}
}

// ciEnv is a runner that is signed in with the token of the guide. The account has the workspaces
// CI, Old, which is archived, and one whose title key nothing holds.
type ciEnv struct {
	worker  *ciWorker
	harness *hubChannelHarness
}

var ciWorkspace, ciArchived, ciLocked = fullTestID("ci"), fullTestID("old"), fullTestID("locked")

func startCI(t *testing.T, online bool) ciEnv {
	t.Helper()
	lost, err := seal.NewMetadataKey(1)
	require.NoError(t, err)
	unreadable, err := seal.SealWorkspaceMeta(lost, hubChannelUser, ciLocked, &leapmuxv1.WorkspacePrivateMeta{Title: "CI 2"})
	require.NoError(t, err)
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: online}},
		layout: newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").
			tabOnWorker(fullTestID("agent"), "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st,
		workspaces: []*leapmuxv1.Workspace{
			{Id: ciWorkspace, CreatedBy: hubChannelUser, SealedMeta: sealtest.WorkspaceMeta(t, hubChannelUser, ciWorkspace, "CI")},
			{Id: ciArchived, CreatedBy: hubChannelUser, SealedMeta: sealtest.WorkspaceMeta(t, hubChannelUser, ciArchived, "Old")},
			{Id: ciLocked, CreatedBy: hubChannelUser, SealedMeta: unreadable},
		},
		sections: &leapmuxv1.ListSectionsResponse{
			Sections: []*leapmuxv1.Section{{Id: "archive", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED}},
			Items:    []*leapmuxv1.SectionItem{{WorkspaceId: ciArchived, SectionId: "archive"}},
		},
	}
	worker := &ciWorker{}
	harness := startHubChannelHarness(t, hub, worker)
	harness.holdAccountKey()
	grant, err := authscope.Parse(ciTokenScope)
	require.NoError(t, err)
	harness.granted = grant.Close()
	// A runner starts without the files of an earlier command.
	require.NoError(t, control.DeleteAccountKeys(harness.url))
	t.Setenv("LEAPMUX_HUB", harness.url)
	return ciEnv{worker: worker, harness: harness}
}

func listedTitles(t *testing.T) map[string]string {
	t.Helper()
	titles := map[string]string{}
	for _, row := range runControl(t, "workspace", "list", "--archived").Data(t)["workspaces"].([]any) {
		row := row.(map[string]any)
		titles[row["id"].(string)] = row["title"].(string)
		assert.Equal(t, row["title"] == lockedTitle, row["locked"] == true)
	}
	return titles
}

func TestWorkspaceTitles_TheTokenOfTheCIGuideSelectsAWorkspaceByItsTitle(t *testing.T) {
	e := startCI(t, true)

	runControl(t, "agent", "open", "--provider", "claude", "--permissions", "smart", "--worker", "name:build-box",
		"--workspace", "title:CI", "--dir", "/srv/ci/1-1", "--title", "Review 1", "--request-id", "open-1-1").ok(t)
	calls := e.worker.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, ciWorkspace, calls[0].in.(*leapmuxv1.OpenAgentRequest).GetCreation().GetPlacement().GetWorkspaceId())

	assert.Equal(t, map[string]string{ciWorkspace: "CI", ciArchived: "Old", ciLocked: lockedTitle}, listedTitles(t))
	assert.Equal(t, "CI", runControl(t, "workspace", "get", "title:CI").Data(t)["title"])
	assert.Equal(t, ciArchived, runControl(t, "workspace", "get", "title:Old").Data(t)["id"], "a title also selects an archived workspace")
	assert.Len(t, runControl(t, "tab", "list", "--workspace", "title:CI").Data(t)["tabs"], 1)
	assert.Contains(t, runControl(t, "tree").Stdout, `"CI"`)
	locked := runControl(t, "workspace", "get", "title:CI 2").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, strings.Join(locked.Hints, "\n"), "cannot open the title of 1 of your workspaces")

	state, err := control.StateDir()
	require.NoError(t, err)
	host, err := control.HubHost(e.harness.url)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(state, "account-keys", host), "the command never gets a key, so it writes no file for one")
}

// Nothing but the key of the title seals a title, and a Worker gives that key only to a credential
// with account:write.
func TestWorkspaceTitles_ATokenWithoutTheKeyWritesNoTitle(t *testing.T) {
	startCI(t, true)
	for _, args := range [][]string{{"create", "New"}, {"rename", "title:CI", "New"}} {
		failure := runControl(t, append([]string{"workspace"}, args...)...).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "recovery-key import", args)
	}
}

func TestWorkspaceTitles_WithoutAnOnlineWorkerTheTokenSeesLockedTitles(t *testing.T) {
	e := startCI(t, false)
	assert.Equal(t, map[string]string{ciWorkspace: lockedTitle, ciArchived: lockedTitle, ciLocked: lockedTitle}, listedTitles(t))
	failure := runControl(t, "workspace", "get", "title:CI").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, strings.Join(failure.Hints, "\n"), "cannot open the title of 3 of your workspaces")
	assert.Zero(t, e.harness.channelOpens(), "an offline Worker cannot answer")
}
