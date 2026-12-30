package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func withInstalledProviders(t *testing.T, installed ...leapmuxv1.AgentProvider) setupOption {
	t.Helper()
	want := map[leapmuxv1.AgentProvider]bool{}
	for _, p := range installed {
		want[p] = true
	}
	regs := providers.Registrations()
	for i := range regs {
		if want[regs[i].Provider] {
			regs[i].Locator = agenttest.RetryableLocator("program", func(context.Context) bool { return true })
		} else {
			regs[i].Locator = agenttest.MissingLocator()
		}
	}
	reg, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	return withRegistry(reg)
}

const (
	smartPreset  = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART
	bypassPreset = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS
	noPreset     = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
)

// callsFixture is a Worker whose clients call WorkerAutomationService. The Hub has its workspaces and its tabs, and the
// engine publishes as in production.
type callsFixture struct {
	*cleanupFixture
	workspaces *workspacesHub
}

func newCallsFixture(t *testing.T, spec *leapmuxv1.AutomationSpec, opts ...setupOption) *callsFixture {
	t.Helper()
	f := newEventsFixture(t, spec, opts...)
	workspaces := f.workspacesAtHub()
	listed := f.svc.ListAutomationWorkspaces
	c := &callsFixture{workspaces: workspaces, cleanupFixture: withTabsHub(t, f, &tabsHub{tabs: map[string]*tabAtHub{}, published: map[string]bool{}})}
	f.svc.ListAutomationWorkspaces = listed
	// The Hub takes the tabs together with their workspace.
	deleteWorkspace := f.svc.DeleteAutomationWorkspace
	f.svc.DeleteAutomationWorkspace = func(ctx context.Context, id string) error {
		if err := deleteWorkspace(ctx, id); err != nil {
			return err
		}
		c.hub.mu.Lock()
		defer c.hub.mu.Unlock()
		for tabID, tab := range c.hub.tabs {
			if tab.workspaceID == id {
				delete(c.hub.tabs, tabID)
			}
		}
		return nil
	}
	f.opensAccountStore(t)
	f.engine().changed, f.engine().runsChanged = f.svc.publishAutomation, f.svc.publishAutomationRuns
	f.engine().machineZone = func() (string, error) { return "Asia/Seoul", nil }
	return c
}

type message[T any] interface {
	*T
	proto.Message
}

// callRPC calls a procedure as a client does. The error is nil when the call succeeded.
func callRPC[T any, PT message[T]](t *testing.T, f *callsFixture, caller channel.Caller, procedure string, request proto.Message) (PT, *testError) {
	t.Helper()
	return callRPCUntil[T, PT](t, testutil.WallClockContext(t), f, caller, procedure, request)
}

func callRPCUntil[T any, PT message[T]](t *testing.T, ctx context.Context, f *callsFixture, caller channel.Caller, procedure string, request proto.Message) (PT, *testError) {
	t.Helper()
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(f.d, ctx, caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: payload}, w)
	if refused := w.rejections(); len(refused) > 0 {
		return nil, &refused[0]
	}
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	response := PT(new(T))
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), response))
	return response, nil
}

func (f *callsFixture) saves(t *testing.T, caller channel.Caller, id string, revision uint64, spec *leapmuxv1.AutomationSpec) (*leapmuxv1.SaveAutomationResponse, *testError) {
	t.Helper()
	return callRPC[leapmuxv1.SaveAutomationResponse](t, f, caller, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure,
		&leapmuxv1.SaveAutomationRequest{AutomationId: id, ExpectedRevision: revision, Spec: spec})
}

// saved saves a spec that has no fault.
func (f *callsFixture) saved(t *testing.T, caller channel.Caller, id string, revision uint64, spec *leapmuxv1.AutomationSpec) *leapmuxv1.Automation {
	t.Helper()
	response, refused := f.saves(t, caller, id, revision, spec)
	require.Nil(t, refused)
	require.Empty(t, response.GetFaults())
	require.NotNil(t, response.GetAutomation())
	return response.GetAutomation()
}

func (f *callsFixture) row(t *testing.T, id string) db.Automation {
	t.Helper()
	row, err := f.svc.Queries.GetAutomation(t.Context(), id)
	require.NoError(t, err)
	return row
}

func (f *callsFixture) specOf(t *testing.T, id string) *leapmuxv1.AutomationSpec {
	t.Helper()
	spec, err := decodeAutomationSpec(f.row(t, id))
	require.NoError(t, err)
	return spec
}

func (f *callsFixture) requireNone(t *testing.T, id string) {
	t.Helper()
	_, err := f.svc.Queries.GetAutomation(t.Context(), id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// newSpec is what a client sends for a new Automation.
func newSpec(events ...*leapmuxv1.AutomationEvent) *leapmuxv1.AutomationSpec {
	spec := scratchSpec(events...)
	spec.Name = "Watch CI"
	for _, event := range spec.Events {
		event.EventId = ""
	}
	return spec
}

func requireCallRefused(t *testing.T, refused *testError, code codes.Code, message string) {
	t.Helper()
	require.NotNil(t, refused)
	assert.Equal(t, int32(code), refused.code, refused.message)
	assert.Contains(t, refused.message, message)
}

func TestSaveAutomation_CreatesIt(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(timeEvent("", "daily 09:00"), checkEvent("disk", 5*time.Minute))
	level := f.saved(t, userCaller(), "ci", 0, spec)

	row := f.row(t, "ci")
	assert.Equal(t, workspaceReady, row.WorkspaceState)
	assert.Nil(t, row.CreatedBy)
	assert.Nil(t, row.News, "the user knows it")
	assert.Equal(t, int64(1), row.Revision)
	assert.Contains(t, f.workspaces.states, row.WorkspaceID)
	assert.True(t, proto.Equal(&leapmuxv1.WorkspaceInfo{Title: "Watch CI", AutomationId: "ci", AutomationWorkerId: "worker-1"}, f.infoOf(t, row.WorkspaceID)))

	stored := f.specOf(t, "ci")
	require.Len(t, stored.GetEvents(), 2)
	for i, event := range stored.GetEvents() {
		require.NotEmpty(t, event.GetEventId())
		state, err := f.svc.Queries.GetAutomationEvent(t.Context(), db.GetAutomationEventParams{AutomationID: "ci", EventID: event.GetEventId()})
		require.NoError(t, err)
		assert.Equal(t, state.NextDueAt.UTC(), level.GetEvents()[i].GetNextDueAt().AsTime())
	}
	assert.Equal(t, "Watch CI", level.GetName())
	assert.Equal(t, uint64(1), level.GetRevision())
	assert.Equal(t, row.WorkspaceID, level.GetWorkspaceId())
	assert.Nil(t, level.GetCreatedBy())
	assert.Equal(t, "Daily at 09:00", level.GetEvents()[0].GetTitle())

	// A client without an answer sends the same request again.
	again := f.saved(t, userCaller(), "ci", 0, spec)
	assert.True(t, proto.Equal(level, again), "%v", again)
	assert.Len(t, f.workspaces.states, 2, "one workspace for each Automation")
	other := proto.CloneOf(spec)
	other.Name = "Another one"
	_, refused := f.saves(t, userCaller(), "ci", 0, other)
	requireCallRefused(t, refused, codes.AlreadyExists, "another Automation with this ID")
	_, refused = f.saves(t, userCaller(), "a b", 0, spec)
	requireCallRefused(t, refused, codes.InvalidArgument, "automation_id must have")
}

// A save says everything that is wrong, in the order of a file, and it stores nothing.
func TestSaveAutomation_SaysEachFault(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(timeEvent("", "daily 09:00"), checkEvent("disk", time.Minute))
	spec.Name = ""
	spec.Events[1].Title = ""
	spec.Events[1].GetCheck().Shell = "lm-no-such-shell"
	spec.Launch = &leapmuxv1.AgentLaunch{WorkingDir: filepath.Join(t.TempDir(), "gone")}
	spec.Instruction = " "
	response, refused := f.saves(t, userCaller(), "ci", 0, spec)
	require.Nil(t, refused, "the call itself succeeds")
	assert.Nil(t, response.GetAutomation())
	fields := []string{}
	for _, fault := range response.GetFaults() {
		assert.NotEmpty(t, fault.GetText())
		fields = append(fields, fault.GetField())
	}
	assert.Equal(t, []string{"name", "agent.working_dir", "events[1].shell", "events[1].title", "instruction"}, fields)
	f.requireNone(t, "ci")
	assert.Len(t, f.workspaces.states, 1, "no workspace")

	spec.Name, spec.Instruction, spec.Events[1].Title, spec.Events[1].GetCheck().Shell = "CI", "Fix it.", "CI is red", ""
	spec.Launch.WorkingDir = t.TempDir()
	f.saved(t, userCaller(), "ci", 0, spec)

	// A change with a fault changes nothing either.
	spec.Name = ""
	response, refused = f.saves(t, userCaller(), "ci", 1, spec)
	require.Nil(t, refused)
	assert.Len(t, response.GetFaults(), 1)
	assert.Equal(t, int64(1), f.row(t, "ci").Revision)
}

// What only this machine can find.
func TestSaveAutomation_FaultsOfTheMachine(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	file := filepath.Join(folder, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	repo := initRepo(t)
	inFolder := func(dir string, change func(*leapmuxv1.AgentLaunch)) func(*leapmuxv1.AutomationSpec) {
		return func(s *leapmuxv1.AutomationSpec) {
			s.Launch.Scratch, s.Launch.WorkingDir = false, dir
			if change != nil {
				change(s.Launch)
			}
		}
	}
	setup := func(setup *leapmuxv1.GitSetup) func(*leapmuxv1.AgentLaunch) {
		return func(l *leapmuxv1.AgentLaunch) { l.GitSetup = setup }
	}
	gone := filepath.Join(folder, "gone")
	_, goneErr := os.Stat(gone)
	require.Error(t, goneErr)
	missingText := errors.Unwrap(goneErr).Error()
	f := newCallsFixture(t, scratchSpec())
	f.saveRole(t, "role", false, &leapmuxv1.MemoryRole{Name: "Reviewer"})
	for name, tc := range map[string]struct {
		change      func(*leapmuxv1.AutomationSpec)
		field, text string // Empty: no fault.
	}{
		"no folder means the home folder":      {inFolder("", nil), "", ""},
		"a folder":                             {inFolder(folder, nil), "", ""},
		"a file":                               {inFolder(file, nil), "agent.working_dir", file + " is a file, and no folder."},
		"a relative folder":                    {inFolder("src", nil), "agent.working_dir", "must be absolute"},
		"an additional folder that is gone":    {inFolder(folder, func(l *leapmuxv1.AgentLaunch) { l.AdditionalDirs = []string{gone} }), "agent.additional_dirs", missingText},
		"a worktree outside of a repository":   {inFolder(folder, setup(&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "a"}}})), "agent.worktree", "is in no Git repository"},
		"a new branch outside of a repository": {inFolder(folder, setup(&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateBranch{CreateBranch: &leapmuxv1.GitCreateBranch{Name: "a"}}})), "agent.new_branch", "is in no Git repository"},
		"a checkout outside of a repository":   {inFolder(folder, setup(&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: "a"}})), "agent.checkout", "is in no Git repository"},
		"a worktree in a repository":           {inFolder(repo, setup(&leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "a"}}})), "", ""},
		"cmd.exe for a check":                  {func(s *leapmuxv1.AutomationSpec) { s.Events[0].GetCheck().Shell = "cmd.exe" }, "events[0].shell", "cmd.exe cannot run a check"},
		"cmd.exe for the condition":            {func(s *leapmuxv1.AutomationSpec) { withCondition(s).OnlyIf.Shell = "cmd.exe" }, "only_if_shell", "cmd.exe cannot run a condition"},
		"a role that does not exist":           {func(s *leapmuxv1.AutomationSpec) { s.Launch.RoleId = new("gone") }, "agent.role", "This role does not exist."},
		"a role":                               {func(s *leapmuxv1.AutomationSpec) { s.Launch.RoleId = new("reviewer") }, "", ""},
		"permissions that the program lacks": {func(s *leapmuxv1.AutomationSpec) {
			s.Launch.AgentProvider, s.Launch.PermissionPreset = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, bypassPreset
		}, "agent.permissions", "Pi has no permissions with the name bypass."},
		"another option against the permissions": {func(s *leapmuxv1.AutomationSpec) {
			s.Launch.AgentProvider, s.Launch.PermissionPreset = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, bypassPreset
			s.Launch.Options = map[string]string{contracts.CodexOptionPermissionProfile: "read-only"}
		}, "agent.permissions", "Another option of the agent contradicts these permissions."},
	} {
		spec := newSpec(checkEvent("disk", time.Minute))
		tc.change(spec)
		_, faults, err := f.svc.prepareAutomationSpec(t.Context(), spec, nil, true)
		require.NoError(t, err, name)
		if tc.field == "" {
			assert.Empty(t, faults, name)
			continue
		}
		if assert.Len(t, faults, 1, name) {
			assert.Equal(t, tc.field, faults[0].Field, name)
			assert.Contains(t, faults[0].Text, tc.text, name)
		}
	}

	f.engine().machineZone = func() (string, error) { return "", errors.New("LeapMux cannot find it") }
	event := timeEvent("", "daily 09:00")
	event.GetTime().TimeZone = ""
	_, faults, err := f.svc.prepareAutomationSpec(t.Context(), newSpec(event), nil, true)
	require.NoError(t, err)
	require.Len(t, faults, 1)
	assert.Equal(t, "events[0].zone", faults[0].Field)
	assert.Equal(t, "LeapMux cannot find it. Give the time a zone, such as Asia/Seoul.", faults[0].Text)
}

// What the save fills in, and what it leaves out.
func TestSaveAutomation_FillsIn(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	repo := initRepo(t)
	branch := git(t, repo, "branch", "--show-current")
	git(t, repo, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
	git(t, repo, "remote", "add", "origin", "https://github.com/acme/payments-api.git")
	git(t, repo, "branch", "--set-upstream-to", "origin/"+branch, branch)
	git(t, repo, "branch", "--track", "of-a-local-branch", branch)
	// A local branch can have the name of a remote one.
	git(t, repo, "update-ref", "refs/remotes/origin/twin", "HEAD")
	git(t, repo, "branch", "origin/twin")
	git(t, repo, "branch", "--set-upstream-to", "refs/remotes/origin/"+branch, "origin/twin")

	for base, want := range map[string]string{
		branch: "origin/" + branch, "refs/heads/" + branch: "refs/remotes/origin/" + branch, "origin/" + branch: "origin/" + branch,
		"refs/remotes/origin/" + branch: "refs/remotes/origin/" + branch, "": "", "of-a-local-branch": "of-a-local-branch", "gone": "gone",
		"refs/remotes/origin/twin": "refs/remotes/origin/twin",
	} {
		event := timeEvent("stated-by-the-client", "daily 09:00")
		event.GetTime().TimeZone = ""
		spec := newSpec(event, timeEvent("", "daily 10:00"))
		spec.Launch = &leapmuxv1.AgentLaunch{
			WorkingDir: repo, CheckoutPinId: "pin", Options: map[string]string{"model": "opus", "effort": ""},
			GitSetup: &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "automation/ci", BaseBranch: base}}},
		}
		stored, faults, err := f.svc.prepareAutomationSpec(t.Context(), spec, nil, true)
		require.NoError(t, err)
		require.Empty(t, faults, base)
		assert.Equal(t, want, stored.GetLaunch().GetGitSetup().GetCreateWorktree().GetBaseBranch(), base)
		assert.Equal(t, "Asia/Seoul", stored.GetEvents()[0].GetTime().GetTimeZone())
		assert.Equal(t, "UTC", stored.GetEvents()[1].GetTime().GetTimeZone())
		assert.NotEqual(t, stored.GetEvents()[0].GetEventId(), stored.GetEvents()[1].GetEventId())
		assert.NotContains(t, []string{"", "stated-by-the-client"}, stored.GetEvents()[0].GetEventId(), "only the Worker creates an ID")
		launch := stored.GetLaunch()
		assert.Empty(t, launch.GetCheckoutPinId())
		assert.False(t, launch.GetDefaultPermissions())
		assert.Equal(t, map[string]string{"model": "opus"}, launch.GetOptions())
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, launch.GetAgentProvider())
		assert.Equal(t, smartPreset, launch.GetPermissionPreset())
		assert.Empty(t, spec.GetEvents()[0].GetTime().GetTimeZone(), "the request does not change")
	}
}

// A field of a later version would do something that nobody saw in the review.
func TestSaveAutomation_DropsWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("disk", time.Minute))
	unknown := protowire.AppendVarint(protowire.AppendTag(nil, 4000, protowire.VarintType), 1)
	spec.ProtoReflect().SetUnknown(unknown)
	spec.Launch.ProtoReflect().SetUnknown(unknown)
	spec.Events[0].GetCheck().ProtoReflect().SetUnknown(unknown)
	f.saved(t, userCaller(), "ci", 0, spec)
	stored := f.specOf(t, "ci")
	assert.Empty(t, stored.ProtoReflect().GetUnknown())
	assert.Empty(t, stored.GetLaunch().ProtoReflect().GetUnknown())
	assert.Empty(t, stored.GetEvents()[0].GetCheck().ProtoReflect().GetUnknown())
}

// roleWithMode is a role with a permission mode, which always belongs to a program.
func roleWithMode(mode string) *leapmuxv1.MemoryRole {
	return &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: mode}}}}
}

func roleWithPreset(kind leapmuxv1.PermissionPresetKind) *leapmuxv1.MemoryRole {
	return &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: []*leapmuxv1.RoleAgent{{Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: kind}}}}
}

// The permissions belong to the Automation. The first one that says something counts: the request, the role, and Smart.
func TestSaveAutomation_StoresThePermissions(t *testing.T) {
	t.Parallel()
	const pi = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	mode := func(mode string) map[string]string {
		if mode == "" {
			return nil
		}
		return map[string]string{agent.OptionIDPermissionMode: mode}
	}
	for name, tc := range map[string]struct {
		launch     *leapmuxv1.AgentLaunch
		role       *leapmuxv1.MemoryRole // Nil: no role.
		wantPreset leapmuxv1.PermissionPresetKind
		wantMode   string
	}{
		"nothing":                         {&leapmuxv1.AgentLaunch{}, nil, smartPreset, ""},
		"a preset":                        {&leapmuxv1.AgentLaunch{PermissionPreset: bypassPreset}, nil, bypassPreset, ""},
		"a mode":                          {&leapmuxv1.AgentLaunch{Options: mode("plan")}, nil, noPreset, "plan"},
		"a program without Smart":         {&leapmuxv1.AgentLaunch{AgentProvider: pi}, nil, noPreset, ""},
		"a role without permissions":      {&leapmuxv1.AgentLaunch{}, &leapmuxv1.MemoryRole{Name: "Reviewer"}, smartPreset, ""},
		"a role with a mode":              {&leapmuxv1.AgentLaunch{}, roleWithMode("acceptEdits"), noPreset, "acceptEdits"},
		"a role with a preset":            {&leapmuxv1.AgentLaunch{}, roleWithPreset(bypassPreset), bypassPreset, ""},
		"a preset against a role":         {&leapmuxv1.AgentLaunch{PermissionPreset: smartPreset}, roleWithPreset(bypassPreset), smartPreset, ""},
		"a mode against a role":           {&leapmuxv1.AgentLaunch{Options: mode("plan")}, roleWithMode("acceptEdits"), noPreset, "plan"},
		"a role with a mode of a program": {&leapmuxv1.AgentLaunch{AgentProvider: pi}, roleWithMode("acceptEdits"), noPreset, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t, scratchSpec(), withInstalledProviders(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, pi))
			spec := newSpec(checkEvent("disk", time.Minute))
			spec.Launch = proto.CloneOf(tc.launch)
			spec.Launch.Scratch = true
			if tc.role != nil {
				f.saveRole(t, "role", false, tc.role)
				spec.Launch.RoleId = new("reviewer")
			}
			level := f.saved(t, userCaller(), "ci", 0, spec)
			stored := f.specOf(t, "ci").GetLaunch()
			assert.Equal(t, tc.wantPreset, stored.GetPermissionPreset())
			assert.Equal(t, tc.wantMode, stored.GetOptions()[agent.OptionIDPermissionMode])
			assert.Equal(t, tc.wantPreset, level.GetPermissionPreset())
			assert.Equal(t, tc.wantMode, level.GetPermissionMode())
			if tc.role != nil && tc.wantMode+tc.wantPreset.String() != noPreset.String() {
				// The role becomes more open. The Automation does not.
				f.saveRole(t, "later", false, roleWithPreset(bypassPreset))
				role, err := f.svc.memoryRole(t.Context(), "reviewer", "")
				require.NoError(t, err)
				choices, err := f.svc.choicesOfRole(t.Context(), role, stored, nil, true, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil)
				require.NoError(t, err)
				assert.Equal(t, noPreset, choices.preset)
				assert.Empty(t, choices.options[agent.OptionIDPermissionMode])
			}
		})
	}
}

// A save with a role stores the program and permissions that start now; later role edits
// keep the stored program and permissions while runs read non-permission options from the role.
func TestSaveAutomation_TheProgramOfARole(t *testing.T) {
	t.Parallel()
	const (
		codexProg  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		claudeProg = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	)
	f := newCallsFixture(t, scratchSpec(), withInstalledProviders(t, claudeProg, codexProg))
	f.svc.setDisplayName("mac-mini")
	f.saveRole(t, "role", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{
			{
				Provider:    codexProg,
				Effort:      "medium",
				Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "untrusted"},
				Options:     map[string]string{contracts.CodexOptionPermissionProfile: "read-only"},
			},
			{Provider: claudeProg},
		},
	})
	spec := newSpec(checkEvent("disk", time.Minute))
	spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
	level := f.saved(t, userCaller(), "ci", 0, spec)
	stored := f.specOf(t, "ci").GetLaunch()
	assert.Equal(t, codexProg, stored.GetAgentProvider())
	assert.Equal(t, codexProg, level.GetAgentProvider())
	assert.Equal(t, "untrusted", stored.GetOptions()[agent.OptionIDPermissionMode])
	assert.Equal(t, "read-only", stored.GetOptions()[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, noPreset, stored.GetPermissionPreset())

	// Role with only a permission_profile stores it and does not apply the user preference.
	f.saveRole(t, "profile-only", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: codexProg,
			Options:  map[string]string{contracts.CodexOptionPermissionProfile: "workspace-write"},
		}},
	})
	spec2 := newSpec(checkEvent("disk", time.Minute))
	spec2.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
	f.saved(t, userCaller(), "ci-profile", 0, spec2)
	stored2 := f.specOf(t, "ci-profile").GetLaunch()
	assert.Equal(t, codexProg, stored2.GetAgentProvider())
	assert.Equal(t, "workspace-write", stored2.GetOptions()[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, noPreset, stored2.GetPermissionPreset())
	assert.False(t, stored2.GetDefaultPermissions())

	// Role with only a permission_mode (no permission_profile): ensures a later permission_profile on
	// the role is filtered out by BelongsToPermissions rather than skipped only because stored already
	// had permission_profile set.
	f.saveRole(t, "mode-only", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProg,
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "untrusted"},
		}},
	})
	specMode := newSpec(checkEvent("disk", time.Minute))
	specMode.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
	f.saved(t, userCaller(), "ci-mode", 0, specMode)
	storedMode := f.specOf(t, "ci-mode").GetLaunch()
	assert.Equal(t, codexProg, storedMode.GetAgentProvider())
	assert.Equal(t, "untrusted", storedMode.GetOptions()[agent.OptionIDPermissionMode])
	assert.NotContains(t, storedMode.GetOptions(), contracts.CodexOptionPermissionProfile)

	// The role gets another first agent and a full-access permission_profile on Codex:
	// the Automation keeps its stored program/mode/profile, and choicesOfRole picks the new effort
	// without taking the full-access permission_profile (even when storedMode had no permission_profile).
	f.saveRole(t, "reordered", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{
			{Provider: claudeProg, Effort: "low"},
			{
				Provider: codexProg,
				Effort:   "high",
				Options:  map[string]string{contracts.CodexOptionPermissionProfile: "danger-full-access"},
			},
		},
	})
	role, err := f.svc.memoryRole(t.Context(), "reviewer", "")
	require.NoError(t, err)
	choices, err := f.svc.choicesOfRole(t.Context(), role, stored, nil, true, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil)
	require.NoError(t, err)
	assert.Equal(t, codexProg, choices.provider)
	assert.Equal(t, "high", choices.options[agent.OptionIDEffort])
	assert.NotContains(t, choices.options, contracts.CodexOptionPermissionProfile)

	for _, ignorePerms := range []bool{false, true} {
		modeChoices, modeErr := f.svc.choicesOfRole(t.Context(), role, storedMode, nil, ignorePerms, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil)
		require.NoError(t, modeErr)
		assert.Equal(t, codexProg, modeChoices.provider)
		assert.Equal(t, "high", modeChoices.options[agent.OptionIDEffort])
		assert.NotContains(t, modeChoices.options, contracts.CodexOptionPermissionProfile)
	}

	// The role loses Codex: the run starts with the instructions, stored program, and stored mode.
	f.saveRole(t, "lost-codex", false, &leapmuxv1.MemoryRole{
		Name:   "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{Provider: claudeProg, Effort: "low"}},
	})
	role, err = f.svc.memoryRole(t.Context(), "reviewer", "")
	require.NoError(t, err)
	choices, err = f.svc.choicesOfRole(t.Context(), role, stored, nil, true, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil)
	require.NoError(t, err)
	assert.Equal(t, codexProg, choices.provider)
	assert.Empty(t, choices.options)

	// The Codex agent gets a limit to another machine: choicesOfRole fails with the reason.
	f.saveRole(t, "other-machine", false, &leapmuxv1.MemoryRole{
		Name:   "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{Provider: codexProg, Workers: []string{"gpu-1"}}},
	})
	role, err = f.svc.memoryRole(t.Context(), "reviewer", "")
	require.NoError(t, err)
	_, err = f.svc.choicesOfRole(t.Context(), role, stored, nil, true, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mac-mini")
}

// An Automation saved with only a non-mode permission option (Codex permission_profile) keeps its
// stored permissions when its role later adds a permission_mode or a compatible permission_preset,
// both on a run and on an unrelated edit and re-save. Changing the role or provider on edit still
// resolves permissions from the new role/provider.
func TestSaveAutomation_PermissionProfileOnlyIgnoresLaterRolePermissions(t *testing.T) {
	t.Parallel()
	const (
		codexProg  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		claudeProg = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	)
	f := newCallsFixture(t, scratchSpec(), withInstalledProviders(t, claudeProg, codexProg))

	launched := make(chan agent.Options, 4)
	origStart := f.svc.startAgentFn
	f.svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		res, startErr := origStart(ctx, opts, sink)
		launched <- opts
		return res, startErr
	}
	runNow := func(automationID, reqID string) agent.Options {
		t.Helper()
		resp, refused := callRPC[leapmuxv1.RunAutomationResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure,
			&leapmuxv1.RunAutomationRequest{AutomationId: automationID, RequestId: reqID})
		require.Nil(t, refused)
		f.quiet(t)
		opts := testutil.Receive(t, launched, "the agent of the run starts")
		require.NoError(t, f.engine().stopRun(t.Context(), resp.GetRun().GetRunId()))
		require.NoError(t, f.engine().stops.wait(t.Context(), resp.GetRun().GetRunId()))
		return opts
	}

	// Save two Automations whose role sets only permission_profile (no mode, no preset).
	f.saveRole(t, "profile-only", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: codexProg,
			Options:  map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace},
		}},
	})
	for _, id := range []string{"ci-profile", "ci-profile-preset"} {
		spec := newSpec(checkEvent("disk", time.Minute))
		spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
		f.saved(t, userCaller(), id, 0, spec)
		stored := f.specOf(t, id).GetLaunch()
		assert.Equal(t, codexProg, stored.GetAgentProvider())
		assert.Equal(t, codex.ProfileWorkspace, stored.GetOptions()[contracts.CodexOptionPermissionProfile])
		assert.Empty(t, stored.GetOptions()[agent.OptionIDPermissionMode])
		assert.Equal(t, noPreset, stored.GetPermissionPreset())
		assert.False(t, stored.GetDefaultPermissions())
	}

	// Later, the role adds permission_mode: never. Neither a run nor an unrelated re-save takes it.
	f.saveRole(t, "add-never", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProg,
			Effort:      "high",
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: codex.ModeNever},
			Options:     map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace},
		}},
	})
	runOpts := runNow("ci-profile", "run-after-mode")
	assert.Equal(t, codex.ProfileWorkspace, runOpts.Options[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, "high", runOpts.Options[agent.OptionIDEffort])
	assert.Equal(t, codex.DefaultPermissionMode, runOpts.Options[agent.OptionIDPermissionMode], "run must not inherit role permission_mode: never")
	assert.Nil(t, runOpts.RequiredPermissionPreset)
	assert.Nil(t, runOpts.PreferredPermissionPreset)

	edit1 := f.specOf(t, "ci-profile")
	edit1.Instruction = "Updated instruction."
	f.saved(t, userCaller(), "ci-profile", 1, edit1)
	storedAfterMode := f.specOf(t, "ci-profile").GetLaunch()
	assert.Equal(t, codex.ProfileWorkspace, storedAfterMode.GetOptions()[contracts.CodexOptionPermissionProfile])
	assert.Empty(t, storedAfterMode.GetOptions()[agent.OptionIDPermissionMode], "unrelated re-save must not inherit role permission_mode: never")
	assert.Equal(t, noPreset, storedAfterMode.GetPermissionPreset())
	assert.False(t, storedAfterMode.GetDefaultPermissions())

	// Later, the role switches to a compatible permission_preset (Smart uses ProfileWorkspace).
	// Neither a run nor an unrelated re-save takes Smart.
	f.saveRole(t, "add-smart", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProg,
			Effort:      "low",
			Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: smartPreset},
		}},
	})
	runOpts = runNow("ci-profile-preset", "run-after-preset")
	assert.Equal(t, codex.ProfileWorkspace, runOpts.Options[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, "low", runOpts.Options[agent.OptionIDEffort])
	assert.Equal(t, codex.DefaultPermissionMode, runOpts.Options[agent.OptionIDPermissionMode], "run must not inherit role permission_preset: smart")
	assert.Nil(t, runOpts.RequiredPermissionPreset)
	assert.Nil(t, runOpts.PreferredPermissionPreset)

	edit2 := f.specOf(t, "ci-profile-preset")
	edit2.Name = "Renamed CI"
	f.saved(t, userCaller(), "ci-profile-preset", 1, edit2)
	storedAfterPreset := f.specOf(t, "ci-profile-preset").GetLaunch()
	assert.Equal(t, codex.ProfileWorkspace, storedAfterPreset.GetOptions()[contracts.CodexOptionPermissionProfile])
	assert.Empty(t, storedAfterPreset.GetOptions()[agent.OptionIDPermissionMode])
	assert.Equal(t, noPreset, storedAfterPreset.GetPermissionPreset(), "unrelated re-save must not inherit role permission_preset: smart")
	assert.False(t, storedAfterPreset.GetDefaultPermissions())

	// Changing the role or provider on edit still resolves permissions from the new role/provider.
	writeObjects(t, f.svc.AccountStore, "strict-role", &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + "strict",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{
			Name: "Strict",
			Agents: []*leapmuxv1.RoleAgent{
				{
					Provider:    codexProg,
					Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: codex.ModeUnlessTrusted},
				},
				{
					Provider:    claudeProg,
					Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "acceptEdits"},
				},
			},
		}},
	})
	editRole := f.specOf(t, "ci-profile-preset")
	editRole.Launch.RoleId = new("strict")
	f.saved(t, userCaller(), "ci-profile-preset", 2, editRole)
	storedNewRole := f.specOf(t, "ci-profile-preset").GetLaunch()
	assert.Equal(t, codex.ModeUnlessTrusted, storedNewRole.GetOptions()[agent.OptionIDPermissionMode])
	assert.Equal(t, codex.ProfileWorkspace, storedNewRole.GetOptions()[contracts.CodexOptionPermissionProfile])

	editProvider := f.specOf(t, "ci-profile-preset")
	editProvider.Launch.AgentProvider = claudeProg
	editProvider.Launch.Options = nil
	f.saved(t, userCaller(), "ci-profile-preset", 3, editProvider)
	storedNewProvider := f.specOf(t, "ci-profile-preset").GetLaunch()
	assert.Equal(t, claudeProg, storedNewProvider.GetAgentProvider())
	assert.Equal(t, "acceptEdits", storedNewProvider.GetOptions()[agent.OptionIDPermissionMode])
}

func TestSaveAutomation_ChangesIt(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("a", 5*time.Minute), checkEvent("b", 5*time.Minute), checkEvent("c", 5*time.Minute)))
	stored := f.specOf(t, "ci")
	ids := map[string]string{}
	for _, event := range stored.GetEvents() {
		ids[event.GetTitle()] = event.GetEventId()
	}
	f.exec(t, `UPDATE automation_events SET failures = 5, failing_since = '2026-12-28T07:00:00.000Z', failure = 'refused' WHERE automation_id = 'ci'`)

	// The user reorders the events, renames one, and changes the command of another one. The form sends the IDs back.
	next := proto.CloneOf(stored)
	next.Events[0], next.Events[2] = next.Events[2], next.Events[0]
	next.Events[1].Title = "Another title"
	next.Events[2].GetCheck().Command = "another command"
	next.Name = "Another name"
	level := f.saved(t, userCaller(), "ci", 1, next)
	assert.Equal(t, uint64(2), level.GetRevision())
	assert.Equal(t, "Another name", level.GetName())
	for title, wantFailures := range map[string]int64{"Problem of a": 0, "Problem of b": 5, "Problem of c": 5} {
		state, err := f.svc.Queries.GetAutomationEvent(t.Context(), db.GetAutomationEventParams{AutomationID: "ci", EventID: ids[title]})
		require.NoError(t, err)
		assert.Equal(t, wantFailures, state.Failures, "only the event with another command starts again: %s", title)
	}
	testutil.Receive(t, f.svc.automationWorkspaces, "a new name asks for a pass over the workspaces")
	f.syncs(t)
	assert.Equal(t, "Another name", f.infoOf(t, f.row(t, "ci").WorkspaceID).GetTitle())

	// The same save again, such as after a lost answer or with an unchanged file.
	again := f.saved(t, userCaller(), "ci", 1, next)
	assert.Equal(t, uint64(2), again.GetRevision(), "nothing changed")
	fromFile := proto.CloneOf(next)
	for _, event := range fromFile.GetEvents() {
		event.EventId = ""
	}
	assert.Equal(t, uint64(2), f.saved(t, userCaller(), "ci", 2, fromFile).GetRevision(), "a file has no IDs")
}

// Several devices and agents edited the same version. Only the first save counts, so nobody overwrites a change that they did
// not see.
func TestSaveAutomation_SeveralAtOnce(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("a", 5*time.Minute)))
	callers := []channel.Caller{userCaller()}
	for _, id := range []string{"one", "two"} {
		seedAgentOpenedBy(t, f.svc, id)
		callers = append(callers, agentTabCaller(id))
	}
	stored := f.specOf(t, "ci")
	results := make([]*testError, 8)
	var saves sync.WaitGroup
	for i := range results {
		saves.Go(func() {
			next := proto.CloneOf(stored)
			next.Instruction = "Version " + string(rune('a'+i))
			_, results[i] = f.saves(t, callers[i%len(callers)], "ci", 1, next)
		})
	}
	saves.Wait()
	winners := 0
	for i, refused := range results {
		if refused == nil {
			winners++
			assert.Equal(t, "Version "+string(rune('a'+i)), f.specOf(t, "ci").GetInstruction())
			continue
		}
		requireCallRefused(t, refused, codes.Aborted, "changed after you looked at it, so nothing was saved")
	}
	assert.Equal(t, 1, winners)
	assert.Equal(t, int64(2), f.row(t, "ci").Revision)

	// Both can have read the same version before the first one stored its own.
	seen, now := f.row(t, "ci"), f.specOf(t, "ci")
	first, second := proto.CloneOf(now), proto.CloneOf(now)
	first.Instruction, second.Instruction = "First", "Second"
	require.NoError(t, f.svc.storeAutomationSpec(t.Context(), automationAuthor{}, &seen, now, first, nil))
	require.ErrorIs(t, f.svc.storeAutomationSpec(t.Context(), automationAuthor{}, &seen, now, second, nil), errAutomationChanged)
	assert.Equal(t, "First", f.specOf(t, "ci").GetInstruction())
	assert.Equal(t, int64(3), f.row(t, "ci").Revision)
}

// Two creations with one ID and one spec at the same moment are one creation.
func TestSaveAutomation_TheSameCreationTwiceAtOnce(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("a", 5*time.Minute))
	var saves sync.WaitGroup
	revisions := make([]uint64, 4)
	for i := range revisions {
		saves.Go(func() { revisions[i] = f.saved(t, userCaller(), "ci", 0, spec).GetRevision() })
	}
	saves.Wait()
	assert.Equal(t, []uint64{1, 1, 1, 1}, revisions)
	assert.Len(t, f.workspaces.states, 2)
}

// The Hub got the call, or not, and its answer is lost. The Automation stays, and the next pass does the rest.
func TestSaveAutomation_ALostAnswerOfTheHub(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("a", 5*time.Minute))
	f.workspaces.fails = connect.NewError(connect.CodeUnavailable, "the connection broke")
	l := f.listens(t)
	l.hears(t)
	_, refused := f.saves(t, userCaller(), "ci", 0, spec)
	requireCallRefused(t, refused, codes.Unavailable, "LeapMux finishes the creation at the next connection.")
	assert.Equal(t, workspaceCreating, f.row(t, "ci").WorkspaceState)
	assert.Contains(t, l.hears(t), "level ci", "the list shows it already")
	testutil.Receive(t, f.svc.automationWorkspaces, "a pass comes soon")
	f.syncs(t)
	assert.Equal(t, workspaceReady, f.row(t, "ci").WorkspaceState)
	assert.Equal(t, uint64(1), f.saved(t, userCaller(), "ci", 0, spec).GetRevision(), "the caller repeats the creation")

	f.workspaces.fails = connect.NewError(connect.CodeUnavailable, "the connection broke")
	_, refused = f.saves(t, userCaller(), "second", 0, spec)
	require.NotNil(t, refused)
	f.saved(t, userCaller(), "second", 0, spec)
	assert.Equal(t, workspaceReady, f.row(t, "second").WorkspaceState, "a repeated creation also does the rest")
}

// Without the Hub, a new Automation could have no workspace. A present one can change.
func TestSaveAutomation_WithoutTheHub(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("a", 5*time.Minute))
	f.saved(t, userCaller(), "ci", 0, spec)
	f.offline.Store(true)
	_, refused := f.saves(t, userCaller(), "second", 0, spec)
	requireCallRefused(t, refused, codes.Unavailable, "This machine has no connection to the Hub")
	f.requireNone(t, "second")

	next := f.specOf(t, "ci")
	next.Name = "Offline"
	assert.Equal(t, "Offline", f.saved(t, userCaller(), "ci", 1, next).GetName())
	f.offline.Store(false)
	f.syncs(t)
	assert.Equal(t, "Offline", f.infoOf(t, f.row(t, "ci").WorkspaceID).GetTitle(), "the title follows at the next connection")
}

// The rows of another owner and of another Hub do not exist for a caller, and neither does a deleted Automation.
func TestSaveAutomation_OfNobody(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.create(t, "elsewhere", "user-1", "https://other.example.test", scratchSpec())
	f.create(t, "deleting", "user-1", testHub, scratchSpec())
	f.create(t, "deleted", "user-1", testHub, scratchSpec())
	f.exec(t, `UPDATE automations SET workspace_state = 3 WHERE id = 'deleting'`)
	f.exec(t, `UPDATE automations SET workspace_state = 4 WHERE id = 'deleted'`)
	spec := newSpec(checkEvent("a", 5*time.Minute))
	for _, id := range []string{"foreign", "elsewhere", "deleting", "deleted", "unknown"} {
		_, refused := f.saves(t, userCaller(), id, 1, spec)
		requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
	}
	for _, id := range []string{"foreign", "elsewhere", "deleted"} {
		_, refused := f.saves(t, userCaller(), id, 0, spec)
		requireCallRefused(t, refused, codes.AlreadyExists, "another Automation with this ID")
	}

	f.saved(t, userCaller(), "ci", 0, spec)
	f.exec(t, `UPDATE automations SET workspace_state = 3 WHERE id = 'ci'`)
	_, refused := f.saves(t, userCaller(), "ci", 0, spec)
	requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
}

// The Automation knows who made it, and each agent that saved a version. The user adds nobody.
func TestSaveAutomation_ByAgents(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	seedAgentOpenedBy(t, f.svc, "opener")
	seedAgentOpenedBy(t, f.svc, "author", "opener")
	f.exec(t, `UPDATE agents SET title = 'Fix CI', workspace_id = 'w' WHERE id = 'author'`)
	level := f.saved(t, tabCaller("author", claudeAgent("author"), claudeAgent("opener")), "ci", 0, newSpec(checkEvent("a", 5*time.Minute)))
	assert.True(t, proto.Equal(&leapmuxv1.AgentActor{AgentId: "author", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Title: "Fix CI", WorkspaceId: "w"}, level.GetCreatedBy()), "%v", level.GetCreatedBy())
	assert.Empty(t, level.GetAncestors())
	assert.Equal(t, stored.IDs{"author", "opener"}, f.row(t, "ci").Agents)

	seedAgentOpenedBy(t, f.svc, "third")
	for i, caller := range []channel.Caller{agentTabCaller("third"), userCaller(), agentTabCaller("third")} {
		next := f.specOf(t, "ci")
		next.Instruction = "Text " + string(rune('a'+i))
		level = f.saved(t, caller, "ci", uint64(i+1), next)
		assert.Equal(t, "author", level.GetCreatedBy().GetAgentId())
		assert.Equal(t, stored.IDs{"author", "opener", "third"}, f.row(t, "ci").Agents)
		assert.Equal(t, next.GetInstruction(), f.specOf(t, "ci").GetInstruction())
	}
}

// The agent of a run creates an Automation, also over another machine. It belongs to the family of the run.
func TestSaveAutomation_ByAnAgentOfARun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	calling := &leapmuxv1.CallingRun{
		Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "earlier", Name: "Tidy up"}, {AutomationId: "nearest", Name: "Watch"}},
		AgentIds: []string{"behind-the-run", "own"},
	}
	relayed := channel.CallingAgent{ID: "own", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Title: "Run", WorkspaceID: "far"}
	caller := tabCaller("", relayed)
	caller.Run = calling
	level := f.saved(t, caller, "ci", 0, newSpec(checkEvent("a", 5*time.Minute)))
	assert.True(t, proto.Equal(&leapmuxv1.AgentActor{AgentId: "own", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Title: "Run", WorkspaceId: "far"}, level.GetCreatedBy()))
	require.Len(t, level.GetAncestors(), 2)
	for i, ancestor := range level.GetAncestors() {
		assert.True(t, proto.Equal(calling.GetCreators()[i], ancestor))
	}
	assert.Equal(t, stored.IDs{"own", "behind-the-run"}, f.row(t, "ci").Agents)
}

func TestSaveAutomation_LaunchDefaultsRoleAndEditBoundaries(t *testing.T) {
	t.Parallel()
	const (
		claudeProg = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		codexProg  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		hermesProg = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	)
	f := newCallsFixture(t, scratchSpec(), withInstalledProviders(t, claudeProg, codexProg))
	f.svc.AccountStore.Refresh(t.Context())

	// 1. Provider-less Role with Codex permission_profile + new_automations = Codex / gpt-5.4 / high / Bypass:
	// preserves Codex permission_profile (evaluated against Codex, not Claude) and applies Codex model/effort.
	f.saveRole(t, "r-providerless-codex", false, &leapmuxv1.MemoryRole{
		Name: "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{
			Options: map[string]string{contracts.CodexOptionPermissionProfile: "workspace-write"},
		}},
	})
	_, refusal := callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-ld-1",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   codexProg,
				Model:      "gpt-5.4",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Nil(t, refusal)

	spec := newSpec(timeEvent("", "daily 09:00"))
	spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
	f.saved(t, userCaller(), "auto-providerless", 0, spec)
	storedLaunch := f.specOf(t, "auto-providerless").GetLaunch()
	assert.Equal(t, codexProg, storedLaunch.GetAgentProvider())
	assert.Equal(t, "gpt-5.4", storedLaunch.GetOptions()[agent.OptionIDModel])
	assert.Equal(t, "high", storedLaunch.GetOptions()[agent.OptionIDEffort])
	assert.Equal(t, "workspace-write", storedLaunch.GetOptions()[contracts.CodexOptionPermissionProfile])
	assert.Equal(t, noPreset, storedLaunch.GetPermissionPreset())

	// 2. Role setting model: haiku (no effort axis on Claude) does NOT freeze new_automations.effort.
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-ld-2",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   claudeProg,
				Model:      "opus",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			},
		},
	})
	require.Nil(t, refusal)
	f.saveRole(t, "r-haiku", false, &leapmuxv1.MemoryRole{
		Name:   "Reviewer",
		Agents: []*leapmuxv1.RoleAgent{{Provider: claudeProg, Model: "haiku"}},
	})
	specHaiku := newSpec(timeEvent("", "daily 09:00"))
	specHaiku.Launch = &leapmuxv1.AgentLaunch{Scratch: true, RoleId: new("reviewer")}
	f.saved(t, userCaller(), "auto-haiku", 0, specHaiku)
	storedHaiku := f.specOf(t, "auto-haiku").GetLaunch()
	assert.Equal(t, claudeProg, storedHaiku.GetAgentProvider())
	assert.Empty(t, storedHaiku.GetOptions()[agent.OptionIDModel], "role model is not frozen into Automation options")
	assert.Empty(t, storedHaiku.GetOptions()[agent.OptionIDEffort], "haiku has no effort axis so default effort is skipped")

	// 3. Unavailable new_automations.provider (Hermes not installed) falls back cleanly to Claude while keeping Bypass permission.
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-ld-3",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   hermesProg,
				Model:      "hermes-1",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Nil(t, refusal)
	specFallback := newSpec(timeEvent("", "daily 09:00"))
	specFallback.Launch = &leapmuxv1.AgentLaunch{Scratch: true}
	f.saved(t, userCaller(), "auto-fallback", 0, specFallback)
	storedFallback := f.specOf(t, "auto-fallback").GetLaunch()
	assert.Equal(t, claudeProg, storedFallback.GetAgentProvider())
	assert.Empty(t, storedFallback.GetOptions()[agent.OptionIDModel])
	assert.Empty(t, storedFallback.GetOptions()[agent.OptionIDEffort])
	assert.Equal(t, bypassPreset, storedFallback.GetPermissionPreset())

	// 4. Editing an existing Automation (expected > 0) ignores new_automations provider/model/effort,
	// while still applying new_automations.permission if permissions are stripped.
	// (a) Same provider (claudeProg) with empty stored model/effort: edit must NOT inject new_automations model/effort.
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-ld-4a",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   claudeProg,
				Model:      "opus",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
		},
	})
	require.Nil(t, refusal)
	existing := f.specOf(t, "auto-fallback")
	existing.Launch.PermissionPreset = noPreset
	existing.Launch.DefaultPermissions = false
	f.saved(t, userCaller(), "auto-fallback", uint64(f.row(t, "auto-fallback").Revision), existing)
	afterEdit := f.specOf(t, "auto-fallback").GetLaunch()
	assert.Equal(t, claudeProg, afterEdit.GetAgentProvider())
	assert.Empty(t, afterEdit.GetOptions()[agent.OptionIDModel])
	assert.Empty(t, afterEdit.GetOptions()[agent.OptionIDEffort])
	assert.True(t, afterEdit.GetDefaultPermissions(), "stripped permissions fall back to new_automations.permission (Agent Default)")

	// (b) Edit with UNSPECIFIED provider while new_automations sets codexProg: must resolve via ProviderOrDefault (claudeProg), not new_automations.Provider.
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-ld-4b",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   codexProg,
				Model:      "gpt-5.4",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Nil(t, refusal)
	existing = f.specOf(t, "auto-fallback")
	existing.Launch.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	existing.Launch.PermissionPreset = noPreset
	existing.Launch.DefaultPermissions = false
	f.saved(t, userCaller(), "auto-fallback", uint64(f.row(t, "auto-fallback").Revision), existing)
	afterEditUnspecified := f.specOf(t, "auto-fallback").GetLaunch()
	assert.Equal(t, claudeProg, afterEditUnspecified.GetAgentProvider())
	assert.Empty(t, afterEditUnspecified.GetOptions()[agent.OptionIDModel])
	assert.Empty(t, afterEditUnspecified.GetOptions()[agent.OptionIDEffort])
	assert.Equal(t, bypassPreset, afterEditUnspecified.GetPermissionPreset())
}
