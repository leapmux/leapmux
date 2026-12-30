package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestBrowserProfileLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	owner := browserUserCaller()
	const create = leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure
	const list = leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure
	const rename = leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure
	const remove = leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure
	w := callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "  "})
	requireBrowserCode(t, w, codes.InvalidArgument, "profile name")
	w = callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "Work"})
	created := &v1.CreateBrowserProfileResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), created))
	id := created.GetProfile().GetId()
	require.NotEmpty(t, id)
	requireBrowserCode(t, callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "Work"}), codes.AlreadyExists, "")
	w = callBrowser(t, d, owner, rename, &v1.UpdateBrowserProfileRequest{ProfileId: id, Name: "Renamed"})
	updated := &v1.UpdateBrowserProfileResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), updated))
	assert.Equal(t, "Renamed", updated.GetProfile().GetName())

	open := func(tabID string) *testResponseWriter {
		p := browserTabPayload("", "", "")
		p.GetBrowser().ProfileId = id
		return callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, p))
	}
	requireNoRejection(t, open("profile-tab"))
	requireBrowserCode(t, open("profile-other"), codes.FailedPrecondition, "reserved")
	requireNoBrowserTab(t, svc, "profile-other")
	w = callBrowser(t, d, owner, list, &v1.ListBrowserProfilesRequest{})
	listed := &v1.ListBrowserProfilesResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), listed))
	require.Len(t, listed.GetProfiles(), 1)
	assert.Equal(t, "profile-tab", listed.GetProfiles()[0].GetActiveTabId())

	requireBrowserCode(t, callBrowser(t, d, owner, remove, &v1.DeleteBrowserProfileRequest{ProfileId: id}), codes.FailedPrecondition, "close the browser tab")
	tab := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_BROWSER, TabId: "profile-tab"}
	_, err := svc.closeRetiredTabForCaller(t.Context(), owner, tab, worktreeCloseChoice{})
	require.NoError(t, err)
	requireNoRejection(t, callBrowser(t, d, owner, remove, &v1.DeleteBrowserProfileRequest{ProfileId: id}))
	w = callBrowser(t, d, owner, list, &v1.ListBrowserProfilesRequest{})
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), listed))
	require.Empty(t, listed.GetProfiles())
}

func TestBrowserProfileLiveAccessFollowsExactBinding(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	svc.LocateBrowserAgent = func(_ context.Context, _ userid.UserID, _ string) (string, error) {
		return "worker-2", nil
	}
	const profileID = "profile-1"
	const tabID = "profile-tab"
	const agentID = "agent-1"
	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Work",
	})
	require.NoError(t, err)
	payload := browserTabPayload("", "", agentID)
	payload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, payload)))

	agent := browserRelayedCaller(agentID)
	agent.Agents = []channel.CallingAgent{{ID: agentID}}
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	requireBrowserCode(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	require.Empty(t, fake.registrations())
	require.Empty(t, listBrowserTabs(t, d, agent))
	_, err = svc.TabPayloads.getForCaller(t.Context(), agent, tabID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)

	session := openBrowserSession(t, d, fake, tabID)
	session.mu.Lock()
	session.state.ProfileSessionId = "generation-1"
	session.mu.Unlock()
	grant := &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agentID, ExpectedProfileSessionId: "generation-1",
	}
	handBack := leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure
	requireNoRejection(t, callBrowser(t, d, owner, handBack, grant))
	requireNoRejection(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)))
	wrongWorker := agent
	wrongWorker.RelayWorkerID = "worker-3"
	requireBrowserCode(t, callBrowser(t, d, wrongWorker, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	require.Len(t, listBrowserTabs(t, d, agent), 1)

	call, _, err := svc.resolveBrowserTabCore(t.Context(), agent, tabID, v1.Scope_SCOPE_BROWSER_READ, false)
	require.NoError(t, err)
	defer call.release()
	requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &v1.BindBrowserTabRequest{TabId: tabID, AgentId: "different"}))
	assert.ErrorIs(t, context.Cause(call.ctx), errBrowserProfileAccess)
	requireBrowserCode(t, callBrowser(t, d, owner, handBack, grant), codes.FailedPrecondition, "changed")
	requireBrowserCode(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
}
