package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

// workspaceNudges records which Workers a deletion tells.
type workspaceNudges struct{ reconcile, accounts []string }

func (n *workspaceNudges) NudgeReconcile(workerID string) {
	n.reconcile = append(n.reconcile, workerID)
}

func (n *workspaceNudges) NudgeAccountStore(workerID string) {
	n.accounts = append(n.accounts, workerID)
}

// automationWorkspaceFixture has one user with two machines, and a stranger with one.
type automationWorkspaceFixture struct {
	st                                     store.Store
	client                                 leapmuxv1connect.WorkerConnectorServiceClient
	workspaces                             *WorkspaceService
	nudges                                 *workspaceNudges
	owner, stranger                        userid.UserID
	worker, second, foreign                string
	workerToken, secondToken, foreignToken string
}

func newAutomationWorkspaceFixture(t *testing.T) *automationWorkspaceFixture {
	t.Helper()
	f := &automationWorkspaceFixture{st: hubtestutil.OpenTestStore(t), nudges: &workspaceNudges{}}
	f.owner = userid.MustNew(storetest.SeedUser(t, f.st, "automation-owner").ID)
	f.stranger = userid.MustNew(storetest.SeedUser(t, f.st, "automation-stranger").ID)
	f.worker, f.workerToken = f.register(t, f.owner)
	f.second, f.secondToken = f.register(t, f.owner)
	f.foreign, f.foreignToken = f.register(t, f.stranger)
	engine := layout.NewEngine(f.st, nil, NewLayoutAuthChecker(f.st))
	t.Cleanup(engine.Close)
	f.workspaces = NewWorkspaceService(f.st, nil)
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, NewWorkerConnectorService(WorkerConnectorServiceDeps{
		Store: f.st, Hasher: hubtestutil.TestSecretHasher(), LayoutEngine: engine, Nudger: f.nudges,
		QueuePool: sendq.NewMaxBytesPoolForTest(), Clock: quartz.NewReal(), DeregisterEffects: NewWorkerDeregisterEffects(nil, nil, nil),
		Notices: NewCredentialNotices(nil, mail.Renderer{}), Approvals: testRegistrationApprovals(),
	}))
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(4<<20))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	f.client = workerhub.NewConnectorClient(httpServer.Client(), httpServer.URL)
	return f
}

func (f *automationWorkspaceFixture) register(t *testing.T, owner userid.UserID) (workerID, token string) {
	t.Helper()
	worker, token := hubtestutil.CreateTestWorker(t, f.st, owner.String())
	return worker.ID, token
}

func (f *automationWorkspaceFixture) create(t *testing.T, token, workspaceID string) error {
	t.Helper()
	_, err := f.client.CreateAutomationWorkspace(publicationConnectorContext(t.Context(), token), &leapmuxv1.CreateAutomationWorkspaceRequest{WorkspaceId: workspaceID})
	return err
}

// created returns the ID of a new workspace of an Automation.
func (f *automationWorkspaceFixture) created(t *testing.T, token string) string {
	t.Helper()
	workspaceID := id.Generate()
	require.NoError(t, f.create(t, token, workspaceID))
	return workspaceID
}

func (f *automationWorkspaceFixture) delete(t *testing.T, token, workspaceID string) error {
	t.Helper()
	_, err := f.client.DeleteAutomationWorkspace(publicationConnectorContext(t.Context(), token), &leapmuxv1.DeleteAutomationWorkspaceRequest{WorkspaceId: workspaceID})
	return err
}

func (f *automationWorkspaceFixture) list(t *testing.T, token string, workspaceIDs ...string) map[string]*leapmuxv1.AutomationWorkspace {
	t.Helper()
	resp, err := f.client.ListAutomationWorkspaces(publicationConnectorContext(t.Context(), token), &leapmuxv1.ListAutomationWorkspacesRequest{WorkspaceIds: workspaceIDs})
	require.NoError(t, err)
	workspaces := make(map[string]*leapmuxv1.AutomationWorkspace)
	for _, workspace := range resp.GetWorkspaces() {
		workspaces[workspace.GetWorkspaceId()] = workspace
	}
	require.Len(t, workspaces, len(resp.GetWorkspaces()), "each workspace stands once in the list")
	return workspaces
}

func (f *automationWorkspaceFixture) ownerContext(t *testing.T) context.Context {
	return auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner})
}

// createdByUser returns the ID of a workspace that the user created.
func (f *automationWorkspaceFixture) createdByUser(t *testing.T) string {
	t.Helper()
	workspaceID := id.Generate()
	_, err := f.workspaces.CreateWorkspace(f.ownerContext(t), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: workspaceID})
	require.NoError(t, err)
	return workspaceID
}

func (f *automationWorkspaceFixture) row(t *testing.T, workspaceID string) *store.Workspace {
	t.Helper()
	workspace, err := f.st.Workspaces().GetByIDIncludeDeleted(t.Context(), workspaceID)
	require.NoError(t, err)
	return workspace
}

func (f *automationWorkspaceFixture) publish(t *testing.T, workspaceID, tabID string, pinned bool) {
	t.Helper()
	publication := firstLeafAgentPublication(workspaceID, tabID)
	resp, err := f.client.PublishTab(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.PublishTabRequest{Publication: publication})
	require.NoError(t, err)
	require.NotNil(t, resp.GetPublished(), resp)
	f.setPinned(t, tabID, pinned)
}

func (f *automationWorkspaceFixture) setPinned(t *testing.T, tabID string, pinned bool) {
	t.Helper()
	require.NoError(t, f.st.Layout().UpdateTabPinned(t.Context(), store.UpdateTabPinnedParams{UserID: f.owner, TabID: tabID, Pinned: pinned, Position: "b", UpdatedRev: 1}))
}

func (f *automationWorkspaceFixture) section(t *testing.T, kind leapmuxv1.SectionType) string {
	t.Helper()
	sectionID := id.Generate()
	require.NoError(t, f.st.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: f.owner, Name: kind.String(), Position: "z", SectionType: kind, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	return sectionID
}

// archive puts a workspace into a new section Archived.
func (f *automationWorkspaceFixture) archive(t *testing.T, workspaceID string) {
	t.Helper()
	sectionID := f.section(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
	require.NoError(t, f.st.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
		UserID: f.owner, WorkspaceID: workspaceID, SectionID: sectionID, Position: "a",
	}))
}

func TestIsAutomationWorkspaceOf_RefusesABlankIdentity(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")
	ofAutomation := &store.Workspace{OwnerUserID: "owner", ForAutomation: true}
	assert.True(t, isAutomationWorkspaceOf(ofAutomation, owner))
	assert.False(t, isAutomationWorkspaceOf(ofAutomation, userid.MustNew("other")))
	assert.False(t, isAutomationWorkspaceOf(&store.Workspace{ForAutomation: true}, userid.UserID{}))
	assert.False(t, isAutomationWorkspaceOf(&store.Workspace{OwnerUserID: "owner"}, owner), "a workspace that the user created")
}

// The token of a removed Worker stands for every token that is not the one of a Worker. No
// process in a tab has the token of its Worker.
func TestAutomationWorkspaceCalls_NeedTheTokenOfTheWorker(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	existing := f.created(t, f.secondToken)
	require.NoError(t, f.st.Workers().MarkDeleted(t.Context(), f.second))
	for name, token := range map[string]string{"no token": "", "an unknown token": id.Generate(), "a removed Worker": f.secondToken} {
		workspaceID := id.Generate()
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(f.create(t, token, workspaceID)), name)
		_, err := f.st.Workspaces().GetByIDIncludeDeleted(t.Context(), workspaceID)
		require.ErrorIs(t, err, store.ErrNotFound, name)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(f.delete(t, token, existing)), name)
		_, err = f.client.ListAutomationWorkspaces(publicationConnectorContext(t.Context(), token), &leapmuxv1.ListAutomationWorkspacesRequest{WorkspaceIds: []string{existing}})
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), name)
	}
	assert.Nil(t, f.row(t, existing).DeletedAt)
}

func TestCreateAutomationWorkspace(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	earlier := f.createdByUser(t)
	workspaceID := f.created(t, f.workerToken)

	createdRev, err := f.st.UserSync().GetLastLayoutRev(t.Context(), f.owner)
	require.NoError(t, err)
	head, err := f.st.UserSync().GetRev(t.Context(), f.owner)
	require.NoError(t, err)
	assert.Equal(t, head, createdRev)
	require.Positive(t, head)
	created := f.row(t, workspaceID)
	assert.Equal(t, f.owner.String(), created.OwnerUserID)
	assert.True(t, created.ForAutomation)
	assert.False(t, created.Pinned)
	later := f.createdByUser(t)

	// It takes the same place in the list as a workspace of the user.
	items, err := f.st.WorkspaceSectionItems().ListByUser(t.Context(), f.owner)
	require.NoError(t, err)
	order := store.MapSlice(items, func(item store.WorkspaceSectionItem) string {
		assert.Empty(t, item.SectionID)
		return item.WorkspaceID
	})
	assert.Equal(t, []string{earlier, workspaceID, later}, order)
	nodes, err := f.st.Layout().ListNodesByWorkspace(t.Context(), f.owner, workspaceID)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, created.RootNodeID, nodes[0].NodeID)
	f.publish(t, workspaceID, "first-tab", false)

	rev, err := f.st.UserSync().GetRev(t.Context(), f.owner)
	require.NoError(t, err)
	f.archive(t, workspaceID)
	require.NoError(t, f.create(t, f.workerToken, workspaceID))
	assert.Equal(t, created, f.row(t, workspaceID), "a repeated call changes nothing")
	repeated, err := f.st.UserSync().GetRev(t.Context(), f.owner)
	require.NoError(t, err)
	assert.Equal(t, rev, repeated)
}

func TestCreateAutomationWorkspace_RefusesAnIDInUse(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	deleted := f.created(t, f.workerToken)
	require.NoError(t, f.delete(t, f.workerToken, deleted))
	for name, workspaceID := range map[string]string{
		"a workspace of the user":             f.createdByUser(t),
		"a workspace of another user":         f.created(t, f.foreignToken),
		"a workspace that the Worker deleted": deleted,
	} {
		before := f.row(t, workspaceID)
		assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(f.create(t, f.workerToken, workspaceID)), name)
		assert.Equal(t, before, f.row(t, workspaceID), name)
	}
	for _, workspaceID := range []string{"", "short"} {
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(f.create(t, f.workerToken, workspaceID)))
	}

	// The user cannot get the workspace of an Automation as a new one of their own.
	_, err := f.workspaces.CreateWorkspace(f.ownerContext(t), &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: f.created(t, f.workerToken)})
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
}

func TestDeleteAutomationWorkspace(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	workspaceID, kept := f.created(t, f.workerToken), f.created(t, f.workerToken)
	f.publish(t, workspaceID, "plain", false)
	f.publish(t, workspaceID, "pinned", true)
	f.publish(t, kept, "elsewhere", false)
	f.archive(t, workspaceID)

	require.NoError(t, f.st.Layout().MarkLocationsArranged(t.Context(), f.owner, workspaceID))
	require.NoError(t, f.st.Layout().InsertLocationRank(t.Context(), store.LocationRank{UserID: f.owner, WorkspaceID: workspaceID, WorkerID: f.worker, LocationID: make([]byte, 32)}))
	before, err := f.st.UserSync().GetRev(t.Context(), f.owner)
	require.NoError(t, err)
	require.NoError(t, f.delete(t, f.workerToken, workspaceID))

	deletedRev, err := f.st.UserSync().GetLastLayoutRev(t.Context(), f.owner)
	require.NoError(t, err)
	assert.Equal(t, before+1, deletedRev)
	ranks, err := f.st.Layout().ListLocationRanksByWorkspaces(t.Context(), f.owner, []string{workspaceID})
	require.NoError(t, err)
	assert.Empty(t, ranks)
	assert.NotNil(t, f.row(t, workspaceID).DeletedAt)
	tabs, err := f.st.Layout().ListTabsByWorkspaces(t.Context(), f.owner, []string{workspaceID, kept})
	require.NoError(t, err)
	require.Len(t, tabs, 1, "the workspace goes with all of its tabs, also with the pinned one")
	assert.Equal(t, "elsewhere", tabs[0].TabID)
	assert.Equal(t, []string{f.worker}, f.nudges.reconcile, "the Worker of the tabs closes them")
	assert.ElementsMatch(t, []string{f.worker, f.second}, f.nudges.accounts, "each machine deletes the title")

	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(f.delete(t, f.workerToken, workspaceID)), "it is deleted already")
}

// One answer for every other workspace, so the call tells nothing about them.
func TestDeleteAutomationWorkspace_RefusesEveryOtherWorkspace(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	deleted := f.created(t, f.workerToken)
	require.NoError(t, f.delete(t, f.workerToken, deleted))
	workspaces := map[string]string{
		"that an earlier call deleted": deleted,
		"that the user created":        f.createdByUser(t),
		"of another user":              f.created(t, f.foreignToken),
	}
	var texts []string
	for name, workspaceID := range workspaces {
		before := f.row(t, workspaceID)
		err := f.delete(t, f.workerToken, workspaceID)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), name)
		texts = append(texts, err.Error())
		assert.Equal(t, before, f.row(t, workspaceID), name)
	}
	err := f.delete(t, f.workerToken, id.Generate())
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	texts = append(texts, err.Error())
	assert.Len(t, slices.Compact(texts), 1)
	assert.Empty(t, f.nudges.reconcile)
}

func TestListAutomationWorkspaces(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	assert.Empty(t, f.list(t, f.workerToken))
	active, archived, deleted, empty, unasked := f.created(t, f.workerToken), f.created(t, f.workerToken), f.created(t, f.workerToken), f.created(t, f.workerToken), f.created(t, f.workerToken)
	f.publish(t, active, "plain", false)
	f.publish(t, active, "pinned", true)
	f.publish(t, archived, "pinned-before-the-archive", true)
	_, err := f.client.PlaceNativeAgentTab(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation: firstLeafAgentPublication(active, "view").GetCreation(), RootAgentId: "plain",
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	})
	require.NoError(t, err)
	f.setPinned(t, "view", true)
	f.archive(t, archived)
	require.NoError(t, f.delete(t, f.workerToken, deleted))

	workspaces := f.list(t, f.workerToken, active, archived, deleted, empty, active, "unknown", "")
	require.Len(t, workspaces, 3)
	assert.NotContains(t, workspaces, unasked)
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, workspaces[active].GetArchiveState())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, workspaces[archived].GetArchiveState())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, workspaces[empty].GetArchiveState())
	pinned := func(workspaceID string) []string {
		return store.MapSlice(workspaces[workspaceID].GetPinnedTabs(), func(tab *leapmuxv1.TabIdent) string {
			assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, tab.GetTabType())
			return tab.GetTabId()
		})
	}
	assert.ElementsMatch(t, []string{"pinned", "view"}, pinned(active), "a view of a subagent keeps the run of its agent")
	assert.Equal(t, []string{"pinned-before-the-archive"}, pinned(archived))
	assert.Empty(t, pinned(empty))

	require.Len(t, f.list(t, f.workerToken, make([]string, maxAutomationWorkspaceIDs)...), 0)
	_, err = f.client.ListAutomationWorkspaces(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.ListAutomationWorkspacesRequest{WorkspaceIds: make([]string, maxAutomationWorkspaceIDs+1)})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestListAutomationWorkspaces_GivesNoOtherWorkspace(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	assert.Empty(t, f.list(t, f.workerToken, f.createdByUser(t), f.created(t, f.foreignToken)))
}

// A new registration gives the same machine a new ID, and its database still has the Automations.
func TestAutomationWorkspaces_AfterANewRegistration(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	workspaceID := f.created(t, f.secondToken)
	require.NoError(t, f.st.Workers().MarkDeleted(t.Context(), f.second))
	_, token := f.register(t, f.owner)

	require.NoError(t, f.create(t, token, workspaceID), "the repeated creation finds its workspace")
	workspaces := f.list(t, token, workspaceID)
	require.Len(t, workspaces, 1)
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, workspaces[workspaceID].GetArchiveState())
	require.NoError(t, f.delete(t, token, workspaceID))
	assert.Empty(t, f.list(t, token, workspaceID))
}

// An Automation can have no tab in its workspace. Its machine still hears that the workspace goes to the archive and that
// it returns, and about its deletion, because the Automation pauses and goes on with it. The Hub does not know which
// machine this is.
func TestWorkspaceService_TellsTheMachinesAboutAnAutomation(t *testing.T) {
	t.Parallel()
	f := newAutomationWorkspaceFixture(t)
	f.workspaces = NewWorkspaceService(f.st, f.nudges)
	workspaceID, ofUser := f.created(t, f.workerToken), f.createdByUser(t)
	inProgress, archived := f.section(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS), f.section(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
	move := func(id, sectionID string, expected leapmuxv1.WorkspaceArchiveState) []string {
		t.Helper()
		f.nudges.reconcile = nil
		_, err := f.workspaces.MoveWorkspace(f.ownerContext(t), &leapmuxv1.MoveWorkspaceRequest{WorkspaceId: id, SectionId: sectionID, ExpectedArchiveState: expected})
		require.NoError(t, err)
		return f.nudges.reconcile
	}
	const active, inArchive = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	both := []string{f.worker, f.second}
	assert.ElementsMatch(t, both, move(workspaceID, archived, active), "it goes")
	assert.ElementsMatch(t, both, move(workspaceID, inProgress, inArchive), "it returns")
	assert.Empty(t, move(workspaceID, inProgress, active), "nothing changes")
	assert.Empty(t, move(ofUser, archived, active), "a workspace of the user without a tab concerns no machine")

	for id, want := range map[string][]string{workspaceID: both, ofUser: nil} {
		f.nudges.reconcile = nil
		_, err := f.workspaces.DeleteWorkspace(f.ownerContext(t), &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: id})
		require.NoError(t, err)
		assert.ElementsMatch(t, want, f.nudges.reconcile)
	}
}
