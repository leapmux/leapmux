package service

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/validate"
)

// direct is the user in the app, or in a command outside a tab.
func direct() channel.Caller {
	return channel.NewCaller(userid.MustNew("user-1"), authscope.UnscopedGrant())
}

// setTitle calls SetWorkspaceTitle. refusal has the code 0 for a success.
func (f *accountStoreFixture) setTitle(t *testing.T, caller channel.Caller, req *leapmuxv1.SetWorkspaceTitleRequest) (*leapmuxv1.WorkspaceInfoView, testError) {
	t.Helper()
	resp := &leapmuxv1.SetWorkspaceTitleResponse{}
	refusal := f.callAs(t, caller, leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure, req, resp)
	return resp.GetWorkspace(), refusal
}

// callAs calls a handler, and it decodes the answer into resp.
func (f *accountStoreFixture) callAs(t *testing.T, caller channel.Caller, method string, req, resp proto.Message) testError {
	t.Helper()
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(f.d, t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
	if len(w.errors) > 0 {
		return w.errors[0]
	}
	require.Len(t, w.responses, 1)
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), resp))
	return testError{}
}

func (f *accountStoreFixture) titles(t *testing.T, refresh bool) map[string]*leapmuxv1.WorkspaceInfoView {
	t.Helper()
	resp := &leapmuxv1.ListWorkspaceInfoResponse{}
	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, &leapmuxv1.ListWorkspaceInfoRequest{Refresh: refresh}, resp)
	require.Zero(t, refusal)
	views := map[string]*leapmuxv1.WorkspaceInfoView{}
	for _, view := range resp.GetWorkspaces() {
		views[view.GetWorkspaceId()] = view
	}
	require.Len(t, views, len(resp.GetWorkspaces()), "each workspace stands once in the list")
	return views
}

func TestSetWorkspaceTitle(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	first, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "  Release\t1.4\n", ChangeId: "c1"})
	require.Zero(t, refusal)
	assert.Equal(t, "Release 1.4", first.GetInfo().GetTitle(), "the title is one line without spaces around it")
	assert.EqualValues(t, 1, first.GetRevision())
	assert.Equal(t, "c1", first.GetChangeId())
	assert.False(t, first.GetWaiting())

	second, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Release 1.5", ExpectedChangeId: "c1", ChangeId: "c2"})
	require.Zero(t, refusal)
	assert.EqualValues(t, 2, second.GetRevision())

	repeated, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Release 1.4", ChangeId: "c1"})
	require.Zero(t, refusal)
	assert.Equal(t, "Release 1.5", repeated.GetInfo().GetTitle(), "a repeated call changes nothing, and it returns the present title")
	assert.Equal(t, "Release 1.5", f.titles(t, false)["w1"].GetInfo().GetTitle())

	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Release 1.6", ExpectedChangeId: "c1", ChangeId: "c3"})
	assert.Equal(t, testError{code: codeAborted, message: "Another device renamed this workspace."}, refusal)
	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w2", Title: "New", ExpectedChangeId: "c1", ChangeId: "c3"})
	assert.Equal(t, codeAborted, refusal.code, "a version that this machine does not know is another one")
	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "New", ExpectedUntitled: true, ChangeId: "c3"})
	assert.Equal(t, codeAborted, refusal.code, "the caller saw no title")
	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w4", Title: "New", ExpectedUntitled: true, ChangeId: "c4-untitled"})
	assert.Zero(t, refusal)

	last, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Release 1.6", ChangeId: "c3"})
	require.Zero(t, refusal, "without an expected version, the last writer wins")
	assert.EqualValues(t, 3, last.GetRevision())

	same, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Release 1.6", ChangeId: "c4"})
	require.Zero(t, refusal)
	assert.Equal(t, "c3", same.GetChangeId(), "the same title makes no version")

	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w2", Title: "Other", ChangeId: "c3"})
	assert.Equal(t, codeInvalidArgument, refusal.code, "a change ID belongs to one change")
}

func TestSetWorkspaceTitle_RefusesWhatIsNoTitle(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	for name, req := range map[string]*leapmuxv1.SetWorkspaceTitleRequest{
		"an empty title":           {WorkspaceId: "w1", Title: "", ChangeId: "c1"},
		"only spaces":              {WorkspaceId: "w1", Title: " \n\t", ChangeId: "c1"},
		"a title above the limit":  {WorkspaceId: "w1", Title: strings.Repeat("x", validate.NameByteLimit+1), ChangeId: "c1"},
		"no workspace":             {Title: "Title", ChangeId: "c1"},
		"a slash in the workspace": {WorkspaceId: "../w1", Title: "Title", ChangeId: "c1"},
		"no change ID":             {WorkspaceId: "w1", Title: "Title"},
		"a slash in the change ID": {WorkspaceId: "w1", Title: "Title", ChangeId: "a/b"},
	} {
		_, refusal := f.setTitle(t, direct(), req)
		assert.Equal(t, codeInvalidArgument, refusal.code, name)
	}
	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: strings.Repeat("x", validate.NameByteLimit), ChangeId: "c1"})
	assert.Zero(t, refusal)
}

// No process in a tab renames a workspace: not an agent, not a terminal of the user, and not a
// tab of another Worker.
func TestSetWorkspaceTitle_RefusesEveryProcessInATab(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	owner := userid.MustNew("user-1")
	terminal := channel.LocalIPCCaller(owner)
	terminal.SourceTabID, terminal.SourceTabType = "t1", leapmuxv1.TabType_TAB_TYPE_TERMINAL
	agent := channel.LocalIPCCaller(owner)
	agent.Agents = []channel.CallingAgent{{}}
	relayed := direct()
	relayed.Origin = channel.CallerOriginRelay
	for name, caller := range map[string]channel.Caller{"a terminal of the user": terminal, "an agent": agent, "a tab of another Worker": relayed} {
		_, refusal := f.setTitle(t, caller, &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Title", ChangeId: "c1"})
		assert.Equal(t, testError{code: codePermissionDenied, message: "a process in a LeapMux tab cannot rename a workspace"}, refusal, name)
	}
	assert.Empty(t, f.titles(t, false))
}

// The workspace has the name of its Automation. A title without the two members of the Automation
// would also make it an ordinary workspace.
func TestSetWorkspaceTitle_RefusesTheWorkspaceOfAnAutomation(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	ofAutomation := func(workspaceID, title string) *leapmuxv1.StoredObject {
		object := titleObject(workspaceID, title)
		object.GetWorkspace().AutomationId, object.GetWorkspace().AutomationWorkerId = "a1", "worker-1"
		return object
	}
	refused := testError{code: int32(codes.FailedPrecondition), message: "This workspace belongs to an Automation. Rename the Automation."}
	f.change(t, "c1", ofAutomation("w1", "CI repair"))
	for name, req := range map[string]*leapmuxv1.SetWorkspaceTitleRequest{
		"a rename":              {WorkspaceId: "w1", Title: "Mine", ChangeId: "c2"},
		"with the seen version": {WorkspaceId: "w1", Title: "Mine", ExpectedChangeId: "c1", ChangeId: "c2"},
		"with an old version":   {WorkspaceId: "w1", Title: "Mine", ExpectedChangeId: "c0", ChangeId: "c2"},
		"the same title":        {WorkspaceId: "w1", Title: "CI repair", ChangeId: "c2"},
		"a first title":         {WorkspaceId: "w1", Title: "Mine", NewWorkspace: true, ChangeId: "c2"},
	} {
		_, refusal := f.setTitle(t, direct(), req)
		assert.Equal(t, refused, refusal, name)
	}

	// The first title waits for the Hub, as after a creation without a connection.
	f.offline.Store(true)
	f.change(t, "c3", ofAutomation("w2", "Tidy up"))
	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w2", Title: "Mine", ChangeId: "c4"})
	assert.Equal(t, refused, refusal)

	f.offline.Store(false)
	titles := f.titles(t, true)
	for workspaceID, title := range map[string]string{"w1": "CI repair", "w2": "Tidy up"} {
		assert.True(t, proto.Equal(ofAutomation(workspaceID, title).GetWorkspace(), titles[workspaceID].GetInfo()), titles[workspaceID])
	}
	_, refusal = f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w3", Title: "Mine", ChangeId: "c4"})
	assert.Zero(t, refusal, "a workspace of the user still gets its title")
}

func TestSetWorkspaceTitle_WithoutTheHub(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.change(t, "c1", titleObject("w1", "Payments"))
	f.offline.Store(true)

	waiting, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w2", Title: "First title", ChangeId: "c2", NewWorkspace: true})
	require.Zero(t, refusal)
	assert.True(t, waiting.GetWaiting())
	assert.Zero(t, waiting.GetRevision())
	assert.True(t, proto.Equal(waiting, f.titles(t, true)["w2"]), "the list has the title that waits, also when a refresh cannot reach the Hub")

	for name, req := range map[string]*leapmuxv1.SetWorkspaceTitleRequest{
		"a present title":         {WorkspaceId: "w1", Title: "Payments 2", ExpectedChangeId: "c1", ChangeId: "c3"},
		"a title that waits":      {WorkspaceId: "w2", Title: "Second title", ChangeId: "c3"},
		"the title that it shows": {WorkspaceId: "w2", Title: "Second title", ExpectedChangeId: "c2", ChangeId: "c3"},
		"a title that it lacks":   {WorkspaceId: "w1-elsewhere", Title: "A rename", ChangeId: "c3"},
		"a second first title":    {WorkspaceId: "w2", Title: "Second title", ChangeId: "c3", NewWorkspace: true},
	} {
		_, refusal = f.setTitle(t, direct(), req)
		assert.Equal(t, int32(codes.Unavailable), refusal.code, name)
		assert.Contains(t, refusal.message, "nothing is saved", name)
	}
	assert.Equal(t, "Payments", f.titles(t, false)["w1"].GetInfo().GetTitle())

	f.offline.Store(false)
	titles := f.titles(t, true)
	assert.False(t, titles["w2"].GetWaiting())
	assert.EqualValues(t, 1, titles["w2"].GetRevision())
}

// A machine without a copy cannot tell a rename from a first title. If it took a rename, the title
// would end without a word when the copy arrives.
func TestSetWorkspaceTitle_OnAMachineWithoutACopy(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		resp.Step = &leapmuxv1.SyncAccountStoreResponse_WaitForCopy{WaitForCopy: &emptypb.Empty{}}
	}
	f.svc.AccountStore.Refresh(t.Context())
	require.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY, f.svc.AccountStore.Level(t.Context()).GetStatus())

	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Billing", ChangeId: "c2"})
	assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
	waiting, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w2", Title: "New here", ChangeId: "c3", NewWorkspace: true})
	require.Zero(t, refusal)
	assert.True(t, waiting.GetWaiting())
}

// Another device can rename a workspace before its first title arrives, such as after a lost
// answer. The first title then comes too late.
func TestSetWorkspaceTitle_AFirstTitleReplacesNone(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.change(t, "c1", titleObject("w1", "Billing"))
	got, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Payments", ChangeId: "c2", NewWorkspace: true})
	require.Zero(t, refusal)
	assert.Equal(t, "Billing", got.GetInfo().GetTitle())
	assert.Equal(t, "c1", got.GetChangeId())
}

// A title that the Hub confirmed shows also when this machine did not read it back yet. One
// without an answer does not, because nobody knows whether it counts.
func TestListWorkspaceInfo_AChangeOnItsWay(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.change(t, "c1", titleObject("w1", "One"), titleObject("w2", "One"))
	commits := 0
	f.calls.SetBefore(func(name string, _ proto.Message) error {
		if commits > 0 && name == accountstoretest.Sync {
			return connect.NewError(connect.CodeUnavailable, "no answer")
		}
		if name == accountstoretest.Commit {
			if commits++; commits > 1 {
				return connect.NewError(connect.CodeUnavailable, "no answer")
			}
		}
		return nil
	})
	saved, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Two", ChangeId: "c2"})
	require.Zero(t, refusal, "the Hub has it")
	assert.True(t, proto.Equal(saved, f.titles(t, false)["w1"]))
	assert.False(t, saved.GetWaiting())
	assert.Equal(t, "One", f.titles(t, false)["w2"].GetInfo().GetTitle())
}

func TestListWorkspaceInfo_AsksTheHubOnlyForARefresh(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	other := f.otherMachine(t, "worker-2")
	writeObjects(t, other, "c1", titleObject("w1", "From another machine"))
	f.hub.CreateWorkspace("w3")
	writeObjects(t, other, "c2", titleObject("w3", "Deleted soon"))
	assert.Empty(t, f.titles(t, false))
	titles := f.titles(t, true)
	assert.Equal(t, "From another machine", titles["w1"].GetInfo().GetTitle())
	assert.Contains(t, titles, "w3")

	f.hub.DeleteWorkspace("w3")
	assert.NotContains(t, f.titles(t, true), "w3")
	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w3", Title: "Back", ChangeId: "c3"})
	assert.Equal(t, testError{code: codeNotFound, message: "This workspace does not exist any more."}, refusal)
}

// Two machines rename at the same moment. With the version that each caller saw, one of them
// learns about the other one.
func TestSetWorkspaceTitle_OnTwoMachines(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	other := f.otherMachine(t, "worker-2")
	f.change(t, "c1", titleObject("w1", "One"))
	other.Refresh(t.Context())
	writeObjects(t, other, "c2", titleObject("w1", "Two"))
	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Mine", ExpectedChangeId: "c1", ChangeId: "c3"})
	assert.Equal(t, codeAborted, refusal.code)
	assert.Equal(t, "Two", f.titles(t, false)["w1"].GetInfo().GetTitle(), "the refusal brings the new title")
}

// The user can see a title before the machine that gets the rename has it. That is no rename of
// another device.
func TestSetWorkspaceTitle_TheCallerSawANewerTitle(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	other := f.otherMachine(t, "worker-2")
	f.change(t, "c1", titleObject("w1", "One"))
	other.Refresh(t.Context())
	writeObjects(t, other, "c2", titleObject("w1", "Two"))

	f.offline.Store(true)
	_, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Three", ExpectedChangeId: "c2", ChangeId: "c3"})
	assert.Equal(t, int32(codes.Unavailable), refusal.code, "without the Hub, this machine cannot tell")
	f.offline.Store(false)

	got, refusal := f.setTitle(t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Three", ExpectedChangeId: "c2", ChangeId: "c3"})
	require.Zero(t, refusal)
	assert.Equal(t, "Three", got.GetInfo().GetTitle())
	assert.EqualValues(t, 3, got.GetRevision())
}

// Another machine renames the workspace after the commit, and before this machine reads its own
// change back. The level then says a higher position than the change of the caller, so the answer
// must have the later title.
func TestSetWorkspaceTitle_TheAnswerBelongsToItsLevel(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	other := f.otherMachine(t, "worker-2")
	f.change(t, "c1", titleObject("w1", "One"))
	other.Refresh(t.Context())
	committed, renamed := false, false
	f.calls.SetBefore(func(name string, _ proto.Message) error {
		committed = committed || name == accountstoretest.Commit
		if name == accountstoretest.Sync && committed && !renamed {
			renamed = true
			writeObjects(t, other, "c3", titleObject("w1", "From the phone"))
		}
		return nil
	})
	resp := &leapmuxv1.SetWorkspaceTitleResponse{}
	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure,
		&leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "Mine", ExpectedChangeId: "c1", ChangeId: "c2"}, resp)
	require.Zero(t, refusal)
	require.True(t, renamed)
	assert.Equal(t, "From the phone", resp.GetWorkspace().GetInfo().GetTitle())
	assert.EqualValues(t, 3, resp.GetLevel().GetWorkspacePosition())
}
