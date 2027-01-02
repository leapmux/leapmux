package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	memorySaved    = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED
	memoryConflict = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT

	memoryGetEntry        = leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure
	memoryPrepareAgentsMD = leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure
	memoryChangeEntries   = leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure
)

// memoryFixture has one agent, "agent-1", in the workspace "ws1" and in a repository.
type memoryFixture struct {
	*accountStoreFixture
	t       *testing.T
	repo    string
	changes int
}

const testRepositoryKey = "git.example.com/acme/payments"

func newMemoryFixture(t *testing.T, opts ...setupOption) *memoryFixture {
	t.Helper()
	f := &memoryFixture{accountStoreFixture: setupAccountStoreService(t, opts...), t: t, repo: initRepo(t)}
	f.svc.memoryOriginTimeout = inputQueueWait
	f.svc.memoryCloneReadTimeout = inputQueueWait
	run(t, f.repo, "git", "remote", "add", "origin", "https://git.example.com/acme/payments.git")
	f.agent("agent-1", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", Title: "Codex"})
	f.svc.AccountStore.Refresh(t.Context())
	return f
}

func (f *memoryFixture) agent(id string, params db.CreateAgentParams) {
	f.t.Helper()
	params.ID, params.AgentProvider = id, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	require.NoError(f.t, f.svc.Queries.CreateAgent(f.t.Context(), params))
}

func (f *memoryFixture) nextChange() string {
	f.changes++
	return fmt.Sprintf("change-%d", f.changes)
}

// call makes a call that must succeed.
func (f *memoryFixture) call(caller channel.Caller, procedure string, req, resp proto.Message) {
	f.t.Helper()
	require.Zero(f.t, f.callAs(f.t, caller, procedure, req, resp))
}

func (f *memoryFixture) enable() {
	f.t.Helper()
	resp := &leapmuxv1.SetMemorySettingsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{Enabled: new(true), ChangeId: f.nextChange()}, resp)
	require.True(f.t, resp.GetState().GetEnabled())
}

func (f *memoryFixture) apply(caller channel.Caller, changes ...*leapmuxv1.MemoryEntryChange) []*leapmuxv1.MemoryChangeResult {
	f.t.Helper()
	resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: changes}, resp)
	require.Len(f.t, resp.GetResults(), len(changes))
	return resp.GetResults()
}

func (f *memoryFixture) list(caller channel.Caller, req *leapmuxv1.ListMemoryRequest) *leapmuxv1.ListMemoryResponse {
	f.t.Helper()
	resp := &leapmuxv1.ListMemoryResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, req, resp)
	return resp
}

func (f *memoryFixture) requests(decided bool) []*leapmuxv1.MemoryRequestView {
	f.t.Helper()
	<-f.svc.Cleanup.DoneChan() // A question about a changed remote comes in the background.
	resp := &leapmuxv1.ListMemoryRequestsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, &leapmuxv1.ListMemoryRequestsRequest{IncludeDecided: decided}, resp)
	return resp.GetRequests()
}

func (f *memoryFixture) get(entryID string) *leapmuxv1.MemoryEntryView {
	f.t.Helper()
	resp := &leapmuxv1.GetMemoryEntryResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: entryID}, resp)
	return resp.GetEntry()
}

// waitForCopy lets the Hub say that another machine must send a copy first.
func (f *memoryFixture) waitForCopy() {
	f.t.Helper()
	f.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		resp.Step = &leapmuxv1.SyncAccountStoreResponse_WaitForCopy{WaitForCopy: &emptypb.Empty{}}
	}
	f.svc.AccountStore.Refresh(f.t.Context())
}

func memoryEntryIDs(views []*leapmuxv1.MemoryEntryView) []string {
	ids := make([]string, len(views))
	for i, view := range views {
		ids[i] = view.GetEntryId()
	}
	return ids
}

func onUser() *leapmuxv1.MemoryLevel { return memory.Level{Kind: memory.LevelUser}.Proto() }
func onRepository(key string) *leapmuxv1.MemoryLevel {
	return memory.Level{Kind: memory.LevelRepository, ID: key}.Proto()
}
func onWorkspace(id string) *leapmuxv1.MemoryLevel {
	return memory.Level{Kind: memory.LevelWorkspace, ID: id}.Proto()
}
func onRole(id string) *leapmuxv1.MemoryLevel {
	return memory.Level{Kind: memory.LevelRole, ID: id}.Proto()
}
func onPath(path string) *leapmuxv1.MemoryLevel {
	return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: path}}
}

func addEntry(id string, level *leapmuxv1.MemoryLevel, text string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Add{Add: &leapmuxv1.MemoryEntryDraft{Title: "Title of " + id, Text: text, Level: level}}}
}

func setText(id, expected, text string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, ExpectedChangeId: expected, Change: &leapmuxv1.MemoryEntryChange_Edit{
		Edit: &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_FullText{FullText: text}},
	}}
}

func appendText(id, text string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Edit{
		Edit: &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_Append{Append: text}},
	}}
}

func replacePart(id, oldText, with string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: &leapmuxv1.MemoryTextEdit{
		Text: &leapmuxv1.MemoryTextEdit_Replacement{Replacement: &leapmuxv1.MemoryTextReplacement{OldText: oldText, NewText: with}},
	}}}
}

func moveEntry(id string, to *leapmuxv1.MemoryLevel) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: to}}
}

func deleteEntry(id string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}}
}

func undoEntry(id, expected string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, ExpectedChangeId: expected, Change: &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}}}
}

// The three callers of the memory. A terminal that an agent opened acts for the agent.
func memoryCallers() map[string]channel.Caller {
	return map[string]channel.Caller{
		"the user": direct(), "the user in a terminal": tabCaller("terminal-of-user"),
		"an agent": agentTabCaller("agent-1"), "a terminal that an agent opened": tabCaller("terminal-1", codexAgent("agent-1")),
	}
}

// reads, memoryWrites, memoryConfigWrites, and memoryImports have each call of the service, except the change of an entry.
func (f *memoryFixture) reads() map[string]proto.Message {
	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("present-role"))
	return map[string]proto.Message{
		leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure:           &leapmuxv1.GetMemoryStateRequest{},
		leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure:               &leapmuxv1.ListMemoryRequest{},
		leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure:       &leapmuxv1.ListMemoryRequestsRequest{},
		leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure:          &leapmuxv1.ListMemoryRolesRequest{},
		leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure:        &leapmuxv1.ListMemoryNoticesRequest{},
		leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure:          &leapmuxv1.GetMemoryNoticeRequest{NoticeId: roleNoticeID},
		leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure: &leapmuxv1.ListMemoryNoticeVersionsRequest{NoticeId: roleNoticeID},
		leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure:             &leapmuxv1.ExportMemoryRequest{},
		memoryGetEntry:        &leapmuxv1.GetMemoryEntryRequest{EntryId: "present"},
		memoryPrepareAgentsMD: &leapmuxv1.GetMemoryIncorporationPromptRequest{WorkingDir: f.repo},
		leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure: &leapmuxv1.GetMemoryTidyStatusRequest{},
	}
}

func memoryWrites() map[string]proto.Message {
	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("present-role"))
	return map[string]proto.Message{
		leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure:         &leapmuxv1.MarkMemorySeenRequest{SeenUntil: timestamppb.New(time.Unix(1, 0))},
		leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure:    &leapmuxv1.DecideMemoryRequestRequest{RequestId: "q", ChangeId: "w4"},
		leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure:    &leapmuxv1.SnoozeMemoryRequestRequest{RequestId: "q", ChangeId: "w5"},
		leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure:        &leapmuxv1.SetMemoryNoticeRequest{NoticeId: roleNoticeID, Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: "w12"},
		leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure: &leapmuxv1.LinkMemoryRepositoriesRequest{Repositories: []*leapmuxv1.MemoryLevel{onRepository("a.example/x"), onRepository("a.example/y")}, ChangeId: "w6"},
		leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure: &leapmuxv1.UnlinkMemoryRepositoryRequest{Repository: onRepository("a.example/x"), ChangeId: "w7"},
	}
}

// memoryConfigWrites are configuration and restore writes that apply immediately for both user and
// agent (even when Shared Memory is Off).
func memoryConfigWrites(prefix string) map[string]proto.Message {
	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("present-role"))
	return map[string]proto.Message{
		leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure:     &leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), Text: "Answer in English.", ChangeId: prefix + "w1"},
		leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure:         &leapmuxv1.SetMemorySettingsRequest{Enabled: new(true), ChangeId: prefix + "w3"},
		leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure:            &leapmuxv1.SaveMemoryRoleRequest{RoleId: "new-role", Role: &leapmuxv1.MemoryRole{Name: "Tester"}, ChangeId: prefix + "w8"},
		leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:          &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "present-role", ChangeId: prefix + "w9"},
		leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure:         &leapmuxv1.RestoreMemoryRoleRequest{RoleId: "present-role", ChangeId: prefix + "w10"},
		leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure: &leapmuxv1.RestoreMemoryNoticeTargetRequest{NoticeId: roleNoticeID, ChangeId: prefix + "w11"},
	}
}

// memoryImports are the calls of the import. The first two change nothing, but only the user can
// make them.
func memoryImports() map[string]proto.Message {
	return map[string]proto.Message{
		leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure:     &leapmuxv1.ListMemoryProgramsRequest{},
		leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure: &leapmuxv1.ListImportableMemoriesRequest{Origin: exportOrigin(oneEntryFile)},
		leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure:         importRequest("w10", exportOrigin(oneEntryFile), selectAll(oneEntryFile)...),
	}
}

// A new call must stand in a table, so that TestMemory_WhoMayCallWhen covers it.
func TestMemory_TheTablesHaveEachCall(t *testing.T) {
	t.Parallel()
	covered := []string{
		memoryChangeEntries,
		// Covered by TestMemoryTidy_WhoMayChangeAndCheckFiles (tidying-run-only boundary).
		leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure,
		leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure,
	}
	for _, calls := range []map[string]proto.Message{(&memoryFixture{}).reads(), memoryWrites(), memoryConfigWrites(""), memoryImports()} {
		covered = slices.AppendSeq(covered, maps.Keys(calls))
	}
	service := leapmuxv1.File_leapmux_v1_memory_proto.Services().ByName("WorkerMemoryService")
	var want []string
	for i := range service.Methods().Len() {
		want = append(want, "/"+string(service.FullName())+"/"+string(service.Methods().Get(i).Name()))
	}
	assert.ElementsMatch(t, want, covered)
}

func TestMemory_WhoMayCallWhen(t *testing.T) {
	t.Parallel()
	for procedure := range userOnlyProcedures {
		if strings.HasPrefix(procedure, "/leapmux.v1.WorkerMemoryService/") {
			_, isImport := memoryImports()[procedure]
			_, isWrite := memoryWrites()[procedure]
			require.True(t, isImport || isWrite, procedure)
		}
	}
	isAgent := func(caller channel.Caller) bool { return len(caller.Agents) > 0 }
	const (
		off       = "The shared memory is off. The user can turn it on in Preferences."
		first     = "This machine waits for its first copy of the shared memory, so agents cannot use it yet."
		onlyUser  = "Only the user can change this. Tell the user what you suggest."
		noHub     = "This machine does not reach the Hub, so it can only save new entries."
		waitsCopy = "This machine waits for a copy of the shared memory, so it can only save new entries."
	)
	newEntry := func(id string) *leapmuxv1.ChangeMemoryEntriesRequest {
		return &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "new-" + id, Changes: []*leapmuxv1.MemoryEntryChange{addEntry(id, onWorkspace("ws1"), "Text.")}}
	}
	changeOld := &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "old", Changes: []*leapmuxv1.MemoryEntryChange{appendText("present", "More.")}}
	// An agent and the user can read this entry, and the task for AGENTS.md can have it.
	addPresent := func(f *memoryFixture) {
		f.apply(direct(), addEntry("present", onRepository(testRepositoryKey), "Text."))
		f.call(agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "present-role", Role: &leapmuxv1.MemoryRole{Name: "Present"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
	}

	for name, tc := range map[string]struct {
		set func(*memoryFixture)
		// agentReads is the refusal of a call that reads, for an agent.
		agentReads testError
		// agentRoles is the refusal of the call that reads the roles, for an agent.
		agentRoles testError
		// userEntry, userNotice, and userTask are the refusals of the calls that read the present entry,
		// the present notice, and the task for AGENTS.md, for the user.
		userEntry, userNotice, userTask testError
		// writes is the refusal of a call of the user that changes something else than an entry.
		writes testError
		// changes is the refusal of a change of a present entry, for the user.
		changes testError
	}{
		"the memory is off": {
			set:        addPresent,
			agentReads: testError{code: codeFailedPrecondition, message: off},
			userTask:   testError{code: codeFailedPrecondition, message: off},
		},
		"the machine waits for its first copy": {
			set:        func(f *memoryFixture) { f.waitForCopy() },
			agentReads: testError{code: codeFailedPrecondition, message: first},
			agentRoles: testError{code: codeFailedPrecondition, message: first},
			userEntry:  testError{code: codeNotFound, message: "This entry does not exist."},
			userNotice: testError{code: codeNotFound, message: "This memory notice does not exist."},
			userTask:   testError{code: codeFailedPrecondition, message: waitsCopy},
			writes:     testError{code: codeFailedPrecondition, message: waitsCopy},
			changes:    testError{code: codeFailedPrecondition, message: waitsCopy},
		},
		"the machine waits with an old copy": {
			set: func(f *memoryFixture) {
				f.enable()
				addPresent(f)
				f.waitForCopy()
			},
			writes:  testError{code: codeFailedPrecondition, message: waitsCopy},
			changes: testError{code: codeFailedPrecondition, message: waitsCopy},
		},
		"the Hub is out of reach": {
			set: func(f *memoryFixture) {
				f.enable()
				addPresent(f)
				f.offline.Store(true)
			},
			writes:  testError{code: int32(codes.Unavailable), message: noHub},
			changes: testError{code: int32(codes.Unavailable), message: noHub},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMemoryFixture(t)
			tc.set(f)
			for callerName, caller := range memoryCallers() {
				for procedure, req := range f.reads() {
					want := testError{}
					switch {
					case !isAgent(caller) && procedure == memoryGetEntry:
						want = tc.userEntry
					case !isAgent(caller) && (procedure == leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure ||
						procedure == leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure):
						want = tc.userNotice
					case !isAgent(caller) && procedure == memoryPrepareAgentsMD:
						want = tc.userTask
					case !isAgent(caller):
					case procedure == leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure ||
						procedure == leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure ||
						procedure == leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure ||
						procedure == leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure:
						want = tc.agentRoles
					default:
						want = tc.agentReads
					}
					assert.Equal(t, want, f.callAs(t, caller, procedure, req, &emptypb.Empty{}), "%s: %s", callerName, procedure)
				}
				for procedure, req := range memoryImports() {
					want := testError{}
					if isAgent(caller) {
						want = testError{code: codePermissionDenied, message: onlyUser}
					} else if procedure == leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure {
						want = tc.writes
					}
					assert.Equal(t, want, f.callAs(t, caller, procedure, req, &emptypb.Empty{}), "%s: %s", callerName, procedure)
				}
				if tc.writes == (testError{}) && !isAgent(caller) {
					continue
				}
				for procedure, req := range memoryWrites() {
					want := tc.writes
					if isAgent(caller) {
						msg := onlyUser
						if procedure == leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure {
							msg = msgMemoryNotice
						}
						want = testError{code: codePermissionDenied, message: msg}
					}
					assert.Equal(t, want, f.callAs(t, caller, procedure, req, &emptypb.Empty{}), "%s: %s", callerName, procedure)
				}
				if tc.writes == (testError{}) {
					continue
				}
				callerPrefix := strings.ReplaceAll(callerName, " ", "-") + "-"
				for procedure, req := range memoryConfigWrites(callerPrefix) {
					want := tc.writes
					if isAgent(caller) && tc.agentRoles != (testError{}) {
						want = tc.agentRoles
					}
					assert.Equal(t, want, f.callAs(t, caller, procedure, req, &emptypb.Empty{}), "%s: %s", callerName, procedure)
				}
			}
			for callerName, caller := range memoryCallers() {
				id := strings.ReplaceAll(callerName, " ", "-")
				resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
				got := f.callAs(t, caller, memoryChangeEntries, newEntry(id), resp)
				if isAgent(caller) && tc.agentReads != (testError{}) {
					assert.Equal(t, tc.agentReads, got, callerName)
					continue
				}
				require.Zero(t, got, callerName)
				assert.Equal(t, memorySaved, resp.GetResults()[0].GetOutcome(), callerName)
				assert.Equal(t, tc.changes != (testError{}), resp.GetResults()[0].GetEntry().GetWaiting(), callerName)
				if tc.changes != (testError{}) {
					assert.Equal(t, tc.changes, f.callAs(t, caller, memoryChangeEntries, changeOld, resp), "%s changes a present entry", callerName)
				}
			}
		})
	}
}

// The command line of an agent states no ID, so an agent can save a fact while the Hub is away.
func TestMemory_TheWorkspaceOfTheAgent(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	f.apply(direct(), addEntry("other", onWorkspace("ws2"), "x"))
	f.agent("agent-new", db.CreateAgentParams{WorkingDir: f.repo})
	f.offline.Store(true)
	saved := f.apply(agentTabCaller("agent-1"), addEntry("e", onWorkspace(""), "The queue is slow."))
	require.Equal(t, memorySaved, saved[0].GetOutcome())
	assert.Equal(t, "ws1", saved[0].GetEntry().GetEntry().GetLevel().GetWorkspaceId())

	own := []*leapmuxv1.MemoryLevel{onWorkspace("")}
	assert.Equal(t, []string{"e"}, memoryEntryIDs(f.list(agentTabCaller("agent-1"), &leapmuxv1.ListMemoryRequest{Levels: own}).GetEntries()))
	export := &leapmuxv1.ExportMemoryResponse{}
	f.call(agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: own}, export)
	assert.Contains(t, export.GetMarkdown(), "The queue is slow.")
	assert.NotContains(t, export.GetMarkdown(), "ws2")

	// Nobody guesses a workspace: not for the user, and not for an agent whose workspace is unknown.
	for name, tc := range map[string]struct {
		caller channel.Caller
		code   codes.Code
	}{"the user": {direct(), codes.InvalidArgument}, "a new agent": {agentTabCaller("agent-new"), codes.FailedPrecondition}} {
		refused := func(procedure string, req, resp proto.Message) {
			t.Helper()
			failed := f.callAs(t, tc.caller, procedure, req, resp)
			assert.Equal(t, int32(tc.code), failed.code, "%s: %s", name, failed.message)
		}
		refused(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: own}, &leapmuxv1.ListMemoryResponse{})
		refused(leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: own}, export)
		refused(leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
			&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "guess", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("guess", onWorkspace(""), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
	}
}

// What waits for the Hub shows at once, and the Hub gets it later.
func TestMemory_ANewEntryWaitsForTheHub(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	f.offline.Store(true)
	saved := f.apply(agentTabCaller("agent-1"), addEntry("e", onPath(f.repo), "Run the linter."), appendText("e", "Then the tests."))
	require.Equal(t, memorySaved, saved[0].GetOutcome())
	assert.True(t, proto.Equal(saved[0], saved[1]), "both changes of one entry are one write")
	entry := saved[0].GetEntry()
	assert.True(t, entry.GetWaiting())
	assert.Zero(t, entry.GetRevision())
	assert.Nil(t, entry.GetChangedAt())
	assert.Equal(t, "Run the linter.\nThen the tests.", entry.GetEntry().GetText())
	assert.Equal(t, testRepositoryKey, entry.GetEntry().GetLevel().GetRepositoryKey())
	by := entry.GetEntry().GetCreatedBy().GetAgent()
	assert.Equal(t, []string{"agent-1", "Codex", "ws1"}, []string{by.GetAgentId(), by.GetTitle(), by.GetWorkspaceId()})

	listed := f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries()
	require.Len(t, listed, 1)
	assert.True(t, proto.Equal(entry, listed[0]))
	history := &leapmuxv1.GetMemoryEntryResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: "e", History: true}, history)
	assert.Len(t, history.GetHistory(), 1)

	// A high-impact new entry also saves offline with a notice, while editing an existing entry refuses.
	savedUser := f.apply(agentTabCaller("agent-1"), addEntry("u", onUser(), "Use tabs."))
	require.Equal(t, memorySaved, savedUser[0].GetOutcome())
	assert.True(t, savedUser[0].GetEntry().GetWaiting())
	assert.Equal(t, int32(codes.Unavailable), f.callAs(t, agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{appendText("e", "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{}).code)

	f.restartStore(t)
	assert.ElementsMatch(t, []string{"e", "u"}, memoryEntryIDs(f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries()), "the change survives a restart")
	f.offline.Store(false)
	store := &leapmuxv1.GetAccountStoreResponse{}
	f.call(direct(), leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: true}, store)
	assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY, store.GetLevel().GetStatus())
	listed = f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetEntries()
	require.Len(t, listed, 2)
	for _, item := range listed {
		assert.False(t, item.GetWaiting())
		assert.EqualValues(t, 1, item.GetRevision())
		assert.NotNil(t, item.GetChangedAt())
	}
	noticesResp := &leapmuxv1.ListMemoryNoticesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, noticesResp)
	require.Len(t, noticesResp.GetNotices(), 1)
	assert.Equal(t, memory.NoticeID(memory.EntryNoticeTarget("u")), noticesResp.GetNotices()[0].GetNoticeId())
}

func TestMemory_ARepeatedCallGetsTheFirstResult(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	f.apply(direct(), addEntry("old", onWorkspace("ws1"), "Before."))
	repeat := func(name string, caller channel.Caller, procedure string, req, resp proto.Message) {
		t.Helper()
		f.call(caller, procedure, req, resp)
		again := resp.ProtoReflect().New().Interface()
		f.call(caller, procedure, req, again)
		assert.True(t, proto.Equal(resp, again), "%s: %v, and then %v", name, resp, again)
	}
	changed := &leapmuxv1.ChangeMemoryEntriesResponse{}
	repeat("a batch", direct(), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, &leapmuxv1.ChangeMemoryEntriesRequest{
		ChangeId: "r1", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("new", onWorkspace("ws1"), "New."), appendText("old", "After.")},
	}, changed)
	assert.Equal(t, "Before.\nAfter.", changed.GetResults()[1].GetEntry().GetEntry().GetText(), "the text comes once")
	assert.Equal(t, "Before.", changed.GetResults()[1].GetPreviousText())
	f.change(t, "remote-q", &leapmuxv1.StoredObject{
		ObjectId: "memory/rq1", ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: &leapmuxv1.MemoryRequest{
			Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{
				WorkerId: "worker-1", Folder: f.repo, PreviousKey: "a.example/old", PresentKey: testRepositoryKey,
			}},
			AskedAt: timestamppb.New(f.hub.Now),
		}},
	})
	repeat("a snooze", direct(), leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure,
		&leapmuxv1.SnoozeMemoryRequestRequest{RequestId: "rq1", Until: timestamppb.New(time.Unix(2_000_000_000, 0)), ChangeId: "r3"}, &leapmuxv1.SnoozeMemoryRequestResponse{})
	decided := &leapmuxv1.DecideMemoryRequestResponse{}
	repeat("a decision", direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
		&leapmuxv1.DecideMemoryRequestRequest{RequestId: "rq1", Allow: true, ChangeId: "r4"}, decided)
	assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED, decided.GetRequest().GetRequest().GetState())
	repeat("the instructions", direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
		&leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), Text: "Answer in English.", ChangeId: "r5"}, &leapmuxv1.SetMemoryInstructionsResponse{})
	repeat("the settings", direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure,
		&leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: "r6"}, &leapmuxv1.SetMemorySettingsResponse{})
	repeat("a role", direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
		&leapmuxv1.SaveMemoryRoleRequest{RoleId: "role", Role: &leapmuxv1.MemoryRole{Name: "Tester"}, ChangeId: "r7"}, &leapmuxv1.SaveMemoryRoleResponse{})
	repeat("a link", direct(), leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure,
		&leapmuxv1.LinkMemoryRepositoriesRequest{Repositories: []*leapmuxv1.MemoryLevel{onRepository("a.example/x"), onPath(f.repo)}, ChangeId: "r8"}, &leapmuxv1.LinkMemoryRepositoriesResponse{})
	repeat("the end of a link", direct(), leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure,
		&leapmuxv1.UnlinkMemoryRepositoryRequest{Repository: onPath(f.repo), ChangeId: "r9"}, &leapmuxv1.UnlinkMemoryRepositoryResponse{})
	f.apply(direct(), addEntry("of-role", onRole("role"), "Text."))
	deleted := &leapmuxv1.DeleteMemoryRoleResponse{}
	repeat("the end of a role", direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure,
		&leapmuxv1.DeleteMemoryRoleRequest{RoleId: "role", ChangeId: "r10"}, deleted)
	assert.EqualValues(t, 1, deleted.GetDeletedEntries())

	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "r1", Changes: []*leapmuxv1.MemoryEntryChange{appendText("of-role", "x")}}, changed)
	assert.Equal(t, testError{code: codeInvalidArgument, message: "This change ID belongs to another change."}, refusal)
	for _, bad := range []string{"", "a.1", "a/b", strings.Repeat("a", 49)} {
		for procedure, req := range map[string]proto.Message{
			leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure: &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: bad, Changes: []*leapmuxv1.MemoryEntryChange{addEntry("bad", onUser(), "x")}},
			leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:    &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "role", ChangeId: bad},
		} {
			assert.Equal(t, codeInvalidArgument, f.callAs(t, direct(), procedure, req, changed).code, "%q", bad)
		}
	}
}

func TestMemory_Conflicts(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	other := f.otherMachine(t, "worker-2") // Before the first change, or it needs a full copy.
	f.enable()
	first := f.apply(direct(), addEntry("e", onWorkspace("ws1"), "One."), addEntry("untouched", onWorkspace("ws1"), "Text."))[0].GetEntry()
	second := f.apply(direct(), setText("e", first.GetChangeId(), "Two."))[0]
	require.Equal(t, memorySaved, second.GetOutcome())
	assert.Equal(t, "One.", second.GetPreviousText())

	results := f.apply(direct(), appendText("untouched", "More."), setText("e", first.GetChangeId(), "Mine."))
	assert.Equal(t, memoryConflict, results[1].GetOutcome())
	assert.Equal(t, "Two.", results[1].GetEntry().GetEntry().GetText(), "the caller gets the present entry")
	assert.Equal(t, "Text.", f.get("untouched").GetEntry().GetText(), "nothing of the batch is saved")
	assert.Equal(t, memoryConflict, f.apply(direct(), setText("e", "unknown", "Mine."))[0].GetOutcome())
	assert.Equal(t, memoryConflict, f.apply(direct(), undoEntry("e", first.GetChangeId()))[0].GetOutcome())
	undone := f.apply(direct(), undoEntry("e", second.GetEntry().GetChangeId()))[0]
	assert.Equal(t, "One.", undone.GetEntry().GetEntry().GetText())

	// The app read this entry from the other machine, and this one did not hear of it yet.
	other.Refresh(t.Context())
	writeObjects(t, other, "from-elsewhere", &leapmuxv1.StoredObject{
		ObjectId: "memory/e", ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{Title: "Title of e", Text: "Three.", Level: onWorkspace("ws1")}},
	}, &leapmuxv1.StoredObject{
		ObjectId: "memory/new", ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{Title: "New", Text: "New.", Level: onWorkspace("ws1")}},
	})
	saved := f.apply(direct(), setText("e", "from-elsewhere", "Four."), appendText("new", "Text."))
	assert.Equal(t, memorySaved, saved[0].GetOutcome())
	assert.Equal(t, memorySaved, saved[1].GetOutcome())
	other.Refresh(t.Context())
	writeObjects(t, other, "c-newest", &leapmuxv1.StoredObject{
		ObjectId: "memory/newest", ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{Title: "Newest", Text: "x", Level: onUser()}},
	})
	assert.Equal(t, "Newest", f.get("newest").GetEntry().GetTitle())

	// Instructions, roles, and questions.
	set := func(expected, text string) (string, testError) {
		resp := &leapmuxv1.SetMemoryInstructionsResponse{}
		refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
			&leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), ExpectedChangeId: expected, Text: text, ChangeId: f.nextChange()}, resp)
		return resp.GetInstructions().GetChangeId(), refusal
	}
	changedMeanwhile := testError{code: codeAborted, message: "Somebody changed this meanwhile. Look at it again."}
	one, refusal := set("", "One.")
	require.Zero(t, refusal)
	_, refusal = set("", "Two.")
	assert.Equal(t, changedMeanwhile, refusal)
	_, refusal = set(one, "Two.")
	assert.Zero(t, refusal)
	role := &leapmuxv1.SaveMemoryRoleRequest{RoleId: "role", Role: &leapmuxv1.MemoryRole{Name: "Tester"}, ChangeId: "role-1"}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, role, &leapmuxv1.SaveMemoryRoleResponse{})
	role.ChangeId = "role-2"
	assert.Equal(t, changedMeanwhile, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, role, &leapmuxv1.SaveMemoryRoleResponse{}))
	f.change(t, "remote-q", &leapmuxv1.StoredObject{
		ObjectId: "memory/rq-conflict", ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: &leapmuxv1.MemoryRequest{
			Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{
				WorkerId: "worker-1", Folder: f.repo, PreviousKey: "a.example/old", PresentKey: testRepositoryKey,
			}},
			AskedAt: timestamppb.New(f.hub.Now),
		}},
	})
	question := "rq-conflict"
	decide := func(expected string, allow bool) testError {
		return f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
			&leapmuxv1.DecideMemoryRequestRequest{RequestId: question, ExpectedChangeId: expected, Allow: allow, ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
	}
	assert.Equal(t, changedMeanwhile, decide("another", true))
	assert.Equal(t, changedMeanwhile, decide("another", false), "denying a LeapMux question also checks ExpectedChangeID")
	assert.Zero(t, decide("", false), "empty ExpectedChangeID denies the present version")
	assert.Equal(t, testError{code: codeAborted, message: "Somebody already decided this question."}, decide("", false))
	require.Len(t, f.requests(true), 1)
	assert.Equal(t, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, f.requests(true)[0].GetRequest().GetState())
	assert.Empty(t, f.requests(false))
}

// addTwin gives an object a second version with its present revision, as after a join with a machine
// that went on from a backup. It returns the change of this version.
func (f *memoryFixture) addTwin(objectID string, change func(*leapmuxv1.StoredObject)) string {
	f.t.Helper()
	versions, err := f.svc.AccountStore.Versions(f.t.Context(), objectID)
	require.NoError(f.t, err)
	require.NotEmpty(f.t, versions)
	present, object := versions[0], proto.CloneOf(versions[0].Object)
	change(object)
	require.False(f.t, proto.Equal(present.Object, object))
	raw, err := proto.Marshal(object)
	require.NoError(f.t, err)
	twin := db.PutAccountObjectVersionParams{
		OwnerUserID: "user-1", ObjectID: objectID, ChangeID: "twin-of-" + present.ChangeID, Revision: int64(object.GetRevision()),
		ChangedMs: present.ChangedAt.UnixMilli(), SupersededMs: present.ChangedAt.UnixMilli(), Object: raw,
	}
	require.NoError(f.t, f.svc.Queries.PutAccountObjectVersion(f.t.Context(), twin))
	versions, err = f.svc.AccountStore.Versions(f.t.Context(), objectID)
	require.NoError(f.t, err)
	require.True(f.t, slices.ContainsFunc(versions[1:], func(v accountstore.Version) bool {
		return v.ChangeID == twin.ChangeID && v.Object.GetRevision() == present.Object.GetRevision()
	}))
	return twin.ChangeID
}

// Two versions of one object can have the same revision, so only the change says which one the caller
// saw. The user must not replace a text that nobody showed.
func TestMemory_TwoVersionsWithThePresentRevision(t *testing.T) {
	t.Parallel()
	const (
		changeEntries = leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure
		conflict      = "a conflict"
	)
	// Each write states the version that the caller saw, and returns why the Worker refused it.
	entryChange := func(f *memoryFixture, change *leapmuxv1.MemoryEntryChange) string {
		resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
		f.call(direct(), changeEntries, &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: []*leapmuxv1.MemoryEntryChange{change}}, resp)
		if resp.GetResults()[0].GetOutcome() == memoryConflict {
			return conflict
		}
		require.Equal(f.t, memorySaved, resp.GetResults()[0].GetOutcome())
		return ""
	}
	for name, tc := range map[string]struct {
		// prepare makes the object, and returns its ID.
		prepare func(f *memoryFixture) string
		// twin changes the text of the second version.
		twin   func(*leapmuxv1.StoredObject)
		write  func(f *memoryFixture, objectID, expected string) string
		refuse string
	}{
		"a whole new text": {
			prepare: func(f *memoryFixture) string {
				f.apply(direct(), addEntry("e", onUser(), "One."))
				return "memory/e"
			},
			twin: func(o *leapmuxv1.StoredObject) { o.GetMemoryEntry().Text = "Twin." },
			write: func(f *memoryFixture, _, expected string) string {
				return entryChange(f, setText("e", expected, "New."))
			},
			refuse: conflict,
		},
		"an undo": {
			prepare: func(f *memoryFixture) string {
				f.apply(direct(), addEntry("e", onUser(), "One."))
				f.apply(direct(), appendText("e", "Two."))
				return "memory/e"
			},
			twin:   func(o *leapmuxv1.StoredObject) { o.GetMemoryEntry().Text = "Twin." },
			write:  func(f *memoryFixture, _, expected string) string { return entryChange(f, undoEntry("e", expected)) },
			refuse: conflict,
		},
		"instructions": {
			prepare: func(f *memoryFixture) string {
				f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), Text: "One.", ChangeId: f.nextChange()}, &leapmuxv1.SetMemoryInstructionsResponse{})
				view, err := f.svc.AccountStore.View(f.t.Context())
				require.NoError(f.t, err)
				return "memory/" + storedMemory(view).InstructionsOf(memory.Level{Kind: memory.LevelUser}).Objects[0].ID()
			},
			twin: func(o *leapmuxv1.StoredObject) { o.GetMemoryInstructions().Text = "Twin." },
			write: func(f *memoryFixture, _, expected string) string {
				return f.callAs(f.t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
					&leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), ExpectedChangeId: expected, Text: "New.", ChangeId: f.nextChange()}, &leapmuxv1.SetMemoryInstructionsResponse{}).message
			},
			refuse: memory.ErrChanged.Text,
		},
		"a role": {
			prepare: func(f *memoryFixture) string {
				f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: "role", Role: &leapmuxv1.MemoryRole{Name: "Tester"}, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{})
				return "memory/role"
			},
			twin: func(o *leapmuxv1.StoredObject) { o.GetMemoryRole().Instructions = "Twin." },
			write: func(f *memoryFixture, _, expected string) string {
				return f.callAs(f.t, direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
					&leapmuxv1.SaveMemoryRoleRequest{RoleId: "role", ExpectedChangeId: expected, Role: &leapmuxv1.MemoryRole{Name: "Tester", Instructions: "New."}, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{}).message
			},
			refuse: memory.ErrChanged.Text,
		},
		"a decision": {
			prepare: func(f *memoryFixture) string {
				f.change(f.t, f.nextChange(), &leapmuxv1.StoredObject{
					ObjectId: "memory/rq-twin", ChangedBy: changedByUser(),
					Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: &leapmuxv1.MemoryRequest{
						Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{
							WorkerId: "worker-1", Folder: f.repo, PreviousKey: "a.example/old", PresentKey: testRepositoryKey,
						}},
						AskedAt: timestamppb.New(f.hub.Now),
					}},
				})
				return "memory/rq-twin"
			},
			twin: func(o *leapmuxv1.StoredObject) { o.GetMemoryRequest().GetRemoteChange().PreviousKey = "a.example/twin" },
			write: func(f *memoryFixture, objectID, expected string) string {
				return f.callAs(f.t, direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
					&leapmuxv1.DecideMemoryRequestRequest{RequestId: strings.TrimPrefix(objectID, "memory/"), ExpectedChangeId: expected, Allow: true, ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{}).message
			},
			refuse: memory.ErrChanged.Text,
		},
		"a title": {
			prepare: func(f *memoryFixture) string {
				f.change(f.t, f.nextChange(), titleObject("w1", "One"))
				return "workspace/w1"
			},
			twin: func(o *leapmuxv1.StoredObject) { o.GetWorkspace().Title = "Twin" },
			write: func(f *memoryFixture, _, expected string) string {
				_, refusal := f.setTitle(f.t, direct(), &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "w1", Title: "New", ExpectedChangeId: expected, ChangeId: f.nextChange()})
				return refusal.message
			},
			refuse: "Another device renamed this workspace.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMemoryFixture(t)
			f.enable()
			objectID := tc.prepare(f)
			present := func() accountstore.Version {
				view, err := f.svc.AccountStore.View(t.Context())
				require.NoError(t, err)
				v, ok := view.Object(objectID)
				require.True(t, ok)
				return v
			}
			before := present()
			twin := f.addTwin(objectID, tc.twin)
			assert.Equal(t, tc.refuse, tc.write(f, objectID, twin))
			assert.Equal(t, before.ChangeID, present().ChangeID, "nothing is saved")
			assert.Empty(t, tc.write(f, objectID, before.ChangeID))
			assert.NotEqual(t, before.ChangeID, present().ChangeID)
		})
	}
}

// Two machines can create the instructions of one level at the same moment.
func TestMemory_InstructionsFromTwoMachines(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	instructions := func(id, text string) *leapmuxv1.StoredObject {
		return &leapmuxv1.StoredObject{ObjectId: "memory/" + id, ChangedBy: changedByUser(), Body: &leapmuxv1.StoredObject_MemoryInstructions{
			MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: onUser(), Text: text},
		}}
	}
	f.change(t, "a", instructions("first", "One."))
	f.change(t, "b", instructions("second", "Two."))
	read := func() *leapmuxv1.MemoryInstructionsView {
		t.Helper()
		views := f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetInstructions()
		require.Len(t, views, 1)
		return views[0]
	}
	assert.Equal(t, "One.\n\nTwo.", read().GetInstructions().GetText())
	f.change(t, "c", instructions("first", "One again."))
	set := func(expected string) testError {
		return f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
			&leapmuxv1.SetMemoryInstructionsRequest{Level: onUser(), ExpectedChangeId: expected, Text: "Joined.", ChangeId: f.nextChange()}, &leapmuxv1.SetMemoryInstructionsResponse{})
	}
	assert.Equal(t, codeAborted, set("b").code)
	require.Zero(t, set(read().GetChangeId()))
	assert.Equal(t, "Joined.", read().GetInstructions().GetText())
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	assert.Len(t, storedMemory(view).InstructionsOf(memory.Level{Kind: memory.LevelUser}).Objects, 1)
}

func TestMemoryLevels_WhatAnAgentGets(t *testing.T) {
	t.Parallel()
	const linkedKey, secondKey = "git.example.com/acme/payments-old", "git.example.com/acme/telemetry"
	f := newMemoryFixture(t)
	second := initRepo(t)
	run(t, second, "git", "remote", "add", "origin", "https://git.example.com/acme/telemetry")
	f.enable()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: "oncall", Role: &leapmuxv1.MemoryRole{Name: "On call"}, ChangeId: "role"}, &leapmuxv1.SaveMemoryRoleResponse{})
	f.apply(direct(),
		addEntry("user", onUser(), "x"), addEntry("repo", onPath(f.repo), "x"), addEntry("linked", onRepository(linkedKey), "x"), addEntry("second", onRepository(secondKey), "x"),
		addEntry("ws1", onWorkspace("ws1"), "x"), addEntry("ws2", onWorkspace("ws2"), "x"), addEntry("role", onRole("oncall"), "x"),
	)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := f.svc.DB.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}
	// startText returns the entries of the start text, which comes from another function than the list.
	startText := func(agentID string) []string {
		t.Helper()
		row, err := f.svc.memoryAgent(t.Context(), agentID)
		require.NoError(t, err)
		_, view, ok := f.svc.agentMemoryView(t.Context(), row)
		require.True(t, ok)
		text := memory.StartText(view)
		var ids []string
		for _, id := range []string{"user", "repo", "linked", "second", "ws1", "ws2", "role"} {
			has := slices.ContainsFunc(text.Objects, func(o memory.ObjectVersion) bool { return o.ID == id })
			assert.Equal(t, has, strings.Contains(text.Text, ": Title of "+id+"\n"), id)
			if has {
				ids = append(ids, id)
			}
		}
		return ids
	}
	gets := func(want ...string) {
		t.Helper()
		assert.ElementsMatch(t, want, startText("agent-1"))
		assert.ElementsMatch(t, want, memoryEntryIDs(f.list(agentTabCaller("agent-1"), &leapmuxv1.ListMemoryRequest{}).GetEntries()))
		assert.ElementsMatch(t, want, memoryEntryIDs(f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "agent-1"}).GetEntries()), "the user sees what the agent has")
	}
	gets("user", "repo", "ws1")

	require.NoError(t, f.svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child", ParentAgentID: sql.NullString{String: "agent-1", Valid: true}, SpawnSpanID: "span", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	assert.Len(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{AgentId: "child"}).GetEntries(), 3, "a subagent has the levels of its root")
	assert.Equal(t, []string{"user", "repo", "ws1"}, startText("child"))

	exec("UPDATE agents SET role_id = 'oncall' WHERE id = 'agent-1'")
	gets("user", "repo", "ws1", "role")
	dirs, err := json.Marshal([]string{second})
	require.NoError(t, err)
	exec("UPDATE agents SET additional_dirs = ? WHERE id = 'agent-1'", string(dirs))
	gets("user", "repo", "ws1", "role", "second")
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure,
		&leapmuxv1.LinkMemoryRepositoriesRequest{Repositories: []*leapmuxv1.MemoryLevel{onRepository(linkedKey), onRepository(testRepositoryKey)}, ChangeId: "link"}, &leapmuxv1.LinkMemoryRepositoriesResponse{})
	gets("user", "repo", "ws1", "role", "second", "linked")
	exec("UPDATE agents SET without_workspace_memory = 1 WHERE id = 'agent-1'")
	gets("user", "repo", "role", "second", "linked")
	exec("UPDATE agents SET without_workspace_memory = 0, workspace_archived = 1 WHERE id = 'agent-1'")
	gets("user", "repo", "role", "second", "linked")

	// Reading another level is open, and writing on it is not.
	other := f.list(agentTabCaller("agent-1"), &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onWorkspace("ws2")}})
	assert.Equal(t, []string{"ws2"}, memoryEntryIDs(other.GetEntries()))
	change := func(changes ...*leapmuxv1.MemoryEntryChange) testError {
		return f.callAs(t, agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
			&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: changes}, &leapmuxv1.ChangeMemoryEntriesResponse{})
	}
	refused := testError{code: codePermissionDenied, message: "This entry stands on a level that you do not get."}
	assert.Equal(t, refused, change(appendText("ws2", "x")))
	assert.Equal(t, refused, change(addEntry("n", onWorkspace("ws1"), "x")), "the workspace is archived")
	assert.Zero(t, change(addEntry("n", onRepository(linkedKey), "x")))
	assert.Equal(t, testError{code: codeFailedPrecondition, message: "This workspace is archived."}, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: f.nextChange(), Changes: []*leapmuxv1.MemoryEntryChange{addEntry("m", onWorkspace("ws1"), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{}))

	assert.Equal(t, testError{code: codeFailedPrecondition, message: "This agent runs on another machine, and only that machine knows what the agent gets."},
		f.callAs(t, agentTabCaller("elsewhere"), leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{}, &leapmuxv1.ListMemoryResponse{}))
}

func TestListMemory(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	f.apply(direct(), addEntry("a", onUser(), "Use the fake clock."))
	f.hub.Now = f.hub.Now.Add(time.Minute)
	f.apply(agentTabCaller("agent-1"), addEntry("b", onPath(f.repo), "Run make lint."))
	f.hub.Now = f.hub.Now.Add(time.Minute)
	f.apply(direct(), addEntry("c", onWorkspace("ws1"), "The clock of the server drifts."))
	f.apply(direct(), deleteEntry("a"))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{Level: onPath(f.repo), Text: "Never push.", ChangeId: "i"}, &leapmuxv1.SetMemoryInstructionsResponse{})
	edited := f.apply(agentTabCaller("agent-1"), &leapmuxv1.MemoryEntryChange{EntryId: "c", Change: appendText("c", "x").GetChange()})[0]
	require.Equal(t, memorySaved, edited.GetOutcome(), "the agent edits a confirmed entry immediately")
	assert.Equal(t, "c", edited.GetEntry().GetEntryId())

	all := f.list(direct(), &leapmuxv1.ListMemoryRequest{})
	assert.Equal(t, []string{"c", "b"}, memoryEntryIDs(all.GetEntries()), "the newest first")
	assert.True(t, all.GetState().GetEnabled())
	assert.NotZero(t, all.GetPosition())
	require.Len(t, all.GetInstructions(), 1)
	assert.Equal(t, testRepositoryKey, all.GetInstructions()[0].GetInstructions().GetLevel().GetRepositoryKey())

	deleted := f.list(direct(), &leapmuxv1.ListMemoryRequest{IncludeDeleted: true, Search: "CLOCK"})
	assert.ElementsMatch(t, []string{"a", "c"}, memoryEntryIDs(deleted.GetEntries()))
	assert.Empty(t, deleted.GetInstructions(), "the term stands in no instructions")
	assert.Len(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{Search: "never PUSH"}).GetInstructions(), 1)
	assert.Equal(t, []string{"b"}, memoryEntryIDs(f.list(direct(), &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onPath(f.repo)}}).GetEntries()))

	history := &leapmuxv1.GetMemoryEntryResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: "a", History: true}, history)
	assert.True(t, history.GetEntry().GetDeleted())
	require.Len(t, history.GetHistory(), 2)
	assert.False(t, history.GetHistory()[1].GetDeleted())

	for name, tc := range map[string]struct {
		procedure string
		req       proto.Message
		code      int32
	}{
		"an unknown entry":           {leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: "nobody"}, codeNotFound},
		"something that is no entry": {leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: "settings"}, codeNotFound},
		"an empty level":             {leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{{}}}, codeInvalidArgument},
		"an export of no repository": {leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onPath(t.TempDir())}}, codeInvalidArgument},
	} {
		assert.Equal(t, tc.code, f.callAs(t, direct(), tc.procedure, tc.req, history).code, name)
	}
	export := &leapmuxv1.ExportMemoryResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onPath(f.repo)}}, export)
	assert.Contains(t, export.GetMarkdown(), "Run make lint.")
	assert.NotContains(t, export.GetMarkdown(), "drifts")
}

// A list prints only the start of an ID, also the list of a level that the agent does not get.
func TestGetMemoryEntry_ByThePrefixOfAnID(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	f.apply(direct(), addEntry("8f2kport0000", onRepository("github.com/acme/other"), "One."), addEntry("8f2kwork0000", onWorkspace("ws2"), "Two."), addEntry("q7r2lost0000", onUser(), "Three."))
	f.apply(direct(), addEntry("q7r2", onUser(), "Four."))
	f.apply(direct(), deleteEntry("q7r2lost0000"))
	read := func(caller channel.Caller, id string) (*leapmuxv1.GetMemoryEntryResponse, testError) {
		resp := &leapmuxv1.GetMemoryEntryResponse{}
		refusal := f.callAs(t, caller, leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, &leapmuxv1.GetMemoryEntryRequest{EntryId: id, History: true}, resp)
		return resp, refusal
	}
	for name, caller := range map[string]channel.Caller{"the user": direct(), "an agent": agentTabCaller("agent-1")} {
		for prefix, want := range map[string]string{"8f2kp": "8f2kport0000", "8f2kport": "8f2kport0000", "8f2kwork0000": "8f2kwork0000", "q7r2lo": "q7r2lost0000", "q7r2": "q7r2"} {
			resp, refusal := read(caller, prefix)
			require.Zero(t, refusal, "%s: %s", name, prefix)
			assert.Equal(t, want, resp.GetEntry().GetEntryId(), "%s: %s", name, prefix)
			assert.NotEmpty(t, resp.GetHistory(), "%s: %s", name, prefix)
			assert.Equal(t, want, resp.GetHistory()[0].GetEntryId(), "%s: %s", name, prefix)
			assert.Empty(t, resp.GetMatches(), "%s: %s", name, prefix)
		}
		several, refusal := read(caller, "8f2k")
		require.Zero(t, refusal, name)
		assert.Equal(t, []string{"8f2kport0000", "8f2kwork0000"}, memoryEntryIDs(several.GetMatches()), name)
		assert.Nil(t, several.GetEntry(), name)
		assert.Empty(t, several.GetHistory(), name)
		for _, unknown := range []string{"8f2", "8f2kx", "", "sett", "settings"} {
			_, refusal := read(caller, unknown)
			assert.Equal(t, int32(codeNotFound), refusal.code, "%s: %q", name, unknown)
		}
	}
	// The agent can read the entry, and nothing else.
	refusal := f.callAs(t, agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{appendText("8f2kport0000", "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
	assert.Equal(t, testError{code: codePermissionDenied, message: "This entry stands on a level that you do not get."}, refusal)
}

// An undo returns to the version that the present one replaced. A caller must know its level before.
func TestMemoryEntryView_TheVersionBefore(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.apply(direct(), addEntry("e", onUser(), "One."))
	first := f.get("e")
	assert.Empty(t, first.GetReplacesChangeId())
	f.apply(direct(), appendText("e", "Two."))
	assert.Equal(t, first.GetChangeId(), f.get("e").GetReplacesChangeId())
	f.addTwin("memory/e", func(o *leapmuxv1.StoredObject) { o.GetMemoryEntry().Text = "Twin." })
	assert.Equal(t, first.GetChangeId(), f.get("e").GetReplacesChangeId())
}

// A list has the instructions of linked repositories and of each remote of a clone. The caller learns
// which ones belong to the level that it stated, and it writes to this level.
func TestListMemory_TheLevelsOfTheRequest(t *testing.T) {
	t.Parallel()
	const key, other, upstream = "github.com/acme/a", "github.com/acme/b", "github.com/upstream/a"
	set := func(f *memoryFixture, level *leapmuxv1.MemoryLevel, expected, text string) string {
		return f.callAs(f.t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
			&leapmuxv1.SetMemoryInstructionsRequest{Level: level, ExpectedChangeId: expected, Text: text, ChangeId: f.nextChange()}, &leapmuxv1.SetMemoryInstructionsResponse{}).message
	}
	f := newMemoryFixture(t)
	f.enable()
	require.Empty(t, set(f, onRepository(other), "", "Text of b."))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure,
		&leapmuxv1.LinkMemoryRepositoriesRequest{Repositories: []*leapmuxv1.MemoryLevel{onRepository(key), onRepository(other)}, ChangeId: f.nextChange()}, &leapmuxv1.LinkMemoryRepositoriesResponse{})
	fork, plain := initRepo(t), initRepo(t)
	run(t, fork, "git", "remote", "add", "origin", "https://github.com/acme/a.git")
	require.Empty(t, set(f, onPath(fork), "", "Text of a."))
	run(t, fork, "git", "remote", "add", "upstream", "https://github.com/upstream/a.git")
	require.Empty(t, set(f, onRepository(upstream), "", "Text of upstream."))

	// own returns the instructions of the only stated level, as a caller finds them.
	own := func(caller channel.Caller, stated *leapmuxv1.MemoryLevel) (*leapmuxv1.MemoryLevel, *leapmuxv1.MemoryInstructionsView) {
		resp := f.list(caller, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{stated}})
		require.Len(t, resp.GetLevels(), 1)
		for _, view := range resp.GetInstructions() {
			if proto.Equal(view.GetInstructions().GetLevel(), resp.GetLevels()[0]) {
				return resp.GetLevels()[0], view
			}
		}
		return resp.GetLevels()[0], nil
	}
	for _, tc := range []struct {
		stated *leapmuxv1.MemoryLevel
		key    string
		text   string
	}{
		{onRepository(key), key, "Text of a."}, {onRepository(other), other, "Text of b."}, {onPath(fork), upstream, "Text of upstream."}, {onPath(f.repo), testRepositoryKey, ""},
	} {
		level, view := own(direct(), tc.stated)
		assert.Equal(t, tc.key, level.GetRepositoryKey())
		assert.Equal(t, tc.text, view.GetInstructions().GetText(), tc.key)
		assert.Empty(t, set(f, level, view.GetChangeId(), "New text."), "%s: the change ID belongs to this level", tc.key)
	}

	level, _ := own(direct(), onPath(plain))
	assert.True(t, proto.Equal(onPath(plain), level), "it has no key yet")
	level, _ = own(agentTabCaller("agent-1"), onWorkspace(""))
	assert.Equal(t, "ws1", level.GetWorkspaceId())
	several := f.list(direct(), &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onPath(plain), onUser(), onPath(fork)}}).GetLevels()
	require.Len(t, several, 3, "one for each level of the request")
	assert.Equal(t, upstream, several[2].GetRepositoryKey())
	assert.Empty(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetLevels())
}

// The view of the user marks what is new, also after a restart. A device cannot mark what nobody
// saw yet.
func TestMarkMemorySeen(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.apply(direct(), addEntry("a", onUser(), "x"))
	mark := func(until time.Time) time.Time {
		t.Helper()
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure, &leapmuxv1.MarkMemorySeenRequest{SeenUntil: timestamppb.New(until)}, &leapmuxv1.MarkMemorySeenResponse{})
		f.restartStore(t)
		return f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetSeenUntil().AsTime()
	}
	assert.Nil(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetSeenUntil())
	changed := f.get("a").GetChangedAt().AsTime()
	assert.Equal(t, changed, mark(changed))
	assert.Equal(t, changed, mark(changed.Add(-time.Hour)), "an older view takes nothing back")
	assert.False(t, mark(changed.Add(100*24*time.Hour)).After(f.hub.Now), "a wrong clock does not hide later changes")
}

// A repository without a remote gets its ID with the first entry, and only for a caller that works
// there.
func TestMemory_ARepositoryWithoutARemote(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	local, foreign := initRepo(t), initRepo(t)
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: local, WorkspaceID: "ws1"})
	idFile := func(repo string) string { return filepath.Join(repo, ".git", "leapmux", "repository-id") }

	assert.Empty(t, f.list(agentTabCaller("agent-2"), &leapmuxv1.ListMemoryRequest{}).GetEntries())
	assert.NoFileExists(t, idFile(local), "a read creates nothing")
	saved := f.apply(agentTabCaller("agent-2"), addEntry("e", onPath(local), "Text."))[0]
	assert.Equal(t, memorySaved, saved.GetOutcome())
	key := saved.GetEntry().GetEntry().GetLevel().GetRepositoryKey()
	assert.True(t, strings.HasPrefix(key, "local/"), key)
	assert.FileExists(t, idFile(local))
	assert.Equal(t, []string{"e"}, memoryEntryIDs(f.list(agentTabCaller("agent-2"), &leapmuxv1.ListMemoryRequest{}).GetEntries()))

	refusal := f.callAs(t, agentTabCaller("agent-2"), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("f", onPath(foreign), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
	assert.Equal(t, testError{code: codePermissionDenied, message: "This folder belongs to no repository of yours."}, refusal)
	assert.NoFileExists(t, idFile(foreign))
	for _, caller := range []channel.Caller{direct(), agentTabCaller("agent-2")} {
		refusal = f.callAs(t, caller, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
			&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("f", onPath(t.TempDir()), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
		assert.Equal(t, testError{code: codeInvalidArgument, message: "This is no repository."}, refusal)
	}

	// Git gives the reason, and often the command that corrects it.
	require.NoError(t, os.WriteFile(filepath.Join(local, ".git", "config"), []byte("[core\n"), 0o600))
	for name, caller := range map[string]channel.Caller{"the user": direct(), "an agent": agentTabCaller("agent-2")} {
		refusal = f.callAs(t, caller, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
			&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("f", onPath(local), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
		assert.Equal(t, int32(codes.Internal), refusal.code, name)
		assert.Contains(t, refusal.message, "bad config line 1", name)
	}
}

func TestMemory_AChangedRemote(t *testing.T) {
	t.Parallel()
	const newKey = "git.example.org/acme/payments"
	agent := agentTabCaller("agent-1")
	setup := func(t *testing.T) *memoryFixture {
		f := newMemoryFixture(t)
		f.enable()
		f.apply(agent, addEntry("old", onPath(f.repo), "Text."))
		return f
	}
	seen := func(f *memoryFixture) []string {
		return memoryEntryIDs(f.list(agent, &leapmuxv1.ListMemoryRequest{}).GetEntries())
	}
	decide := func(f *memoryFixture, keep bool) {
		f.t.Helper()
		requests := f.requests(false)
		require.Len(f.t, requests, 1)
		change := requests[0].GetRequest().GetRemoteChange()
		assert.Equal(f.t, []string{"worker-1", f.repo, testRepositoryKey, newKey}, []string{change.GetWorkerId(), change.GetFolder(), change.GetPreviousKey(), change.GetPresentKey()})
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
			&leapmuxv1.DecideMemoryRequestRequest{RequestId: requests[0].GetRequestId(), Allow: keep, ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
	}
	for name, keep := range map[string]bool{"Keep": true, "Start Empty": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			run(t, f.repo, "git", "remote", "set-url", "origin", "https://git.example.org/acme/payments")
			assert.Empty(t, seen(f), "until the decision, the agent gets the new key only")
			assert.Empty(t, seen(f))
			assert.Equal(t, memorySaved, f.apply(agent, addEntry("new", onPath(f.repo), "x"))[0].GetOutcome())
			decide(f, keep)
			want := []string{"new"}
			if keep {
				want = []string{"new", "old"}
			}
			assert.ElementsMatch(t, want, seen(f))
			assert.Empty(t, f.requests(false), "the question comes once")
		})
	}
	t.Run("a repository gets its first remote", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		run(t, f.repo, "git", "remote", "remove", "origin")
		f.apply(agent, addEntry("old", onPath(f.repo), "Text."))
		run(t, f.repo, "git", "remote", "add", "origin", "https://git.example.org/acme/payments")
		assert.Empty(t, seen(f))
		request := f.requests(false)
		require.Len(t, request, 1)
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure,
			&leapmuxv1.DecideMemoryRequestRequest{RequestId: request[0].GetRequestId(), ChangeId: f.nextChange()}, &leapmuxv1.DecideMemoryRequestResponse{})
		assert.Empty(t, seen(f), "Start Empty holds also for the local ID, whose file is still there")
		assert.Empty(t, seen(f))
	})
	t.Run("nothing to keep", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		assert.Empty(t, seen(f))
		run(t, f.repo, "git", "remote", "set-url", "origin", "https://git.example.org/acme/payments")
		assert.Empty(t, seen(f))
		assert.Empty(t, f.requests(false))
	})
	t.Run("a fork gets the remote upstream", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		run(t, f.repo, "git", "remote", "add", "upstream", "https://git.example.org/acme/payments")
		assert.Equal(t, []string{"old"}, seen(f), "the clone still has its own remote")
		assert.Empty(t, f.requests(false))
	})
}

func TestDeleteMemoryRole_InBatches(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*memoryFixture, *accountstore.Store, *leapmuxv1.MemoryRoleView) {
		f := newMemoryFixture(t)
		other := f.otherMachine(t, "worker-2")
		role := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: "oncall", Role: &leapmuxv1.MemoryRole{Name: "On call"}, ChangeId: "role"}, role)
		for start := 0; start < 250; start += 100 {
			var changes []*leapmuxv1.MemoryEntryChange
			for i := start; i < min(start+100, 250); i++ {
				changes = append(changes, addEntry(fmt.Sprintf("e%03d", i), onRole("oncall"), "x"))
			}
			f.apply(direct(), changes...)
		}
		return f, other, role.GetRole()
	}
	roles := func(f *memoryFixture) []*leapmuxv1.MemoryRoleView {
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
		return resp.GetRoles()
	}
	t.Run("all", func(t *testing.T) {
		t.Parallel()
		f, _, role := setup(t)
		require.Len(t, roles(f), 1)
		assert.EqualValues(t, 250, roles(f)[0].GetEntries())
		resp := &leapmuxv1.DeleteMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "oncall", ExpectedChangeId: role.GetChangeId(), ChangeId: "gone"}, resp)
		assert.EqualValues(t, 250, resp.GetDeletedEntries())
		assert.Empty(t, roles(f))
		assert.Len(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{IncludeDeleted: true}).GetEntries(), 250)
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "nobody", ChangeId: "x"}, resp).code)
	})
	t.Run("somebody changes the role between two batches", func(t *testing.T) {
		t.Parallel()
		f, other, role := setup(t)
		for start := 250; start < 450; start += 100 {
			var changes []*leapmuxv1.MemoryEntryChange
			for i := start; i < min(start+100, 450); i++ {
				changes = append(changes, addEntry(fmt.Sprintf("e%03d", i), onRole("oncall"), "x"))
			}
			f.apply(direct(), changes...)
		}
		other.Refresh(t.Context())
		commits := 0
		f.calls.SetBefore(func(name string, req proto.Message) error {
			if name == "CommitAccountChange" {
				if commits++; commits == 2 {
					writeObjects(t, other, "rename", &leapmuxv1.StoredObject{ObjectId: "memory/oncall", ChangedBy: changedByUser(), Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: "Pager"}}})
				}
			}
			return nil
		})
		refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "oncall", ExpectedChangeId: role.GetChangeId(), ChangeId: "gone"}, &leapmuxv1.DeleteMemoryRoleResponse{})
		assert.Equal(t, codeAborted, refusal.code)
		left := roles(f)
		require.Len(t, left, 1, "the role stays")
		assert.Equal(t, "Pager", left[0].GetRole().GetName())
		assert.EqualValues(t, 51, left[0].GetEntries(), "it kept the entries of the batch that did not run")
	})
}

func TestListMemory_TheOrderOfRolesAndQuestions(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	for _, name := range []string{"reviewer", "On call", "Architect"} {
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: strings.ToLower(name[:2]), Role: &leapmuxv1.MemoryRole{Name: name}, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{})
	}
	roles := &leapmuxv1.ListMemoryRolesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, roles)
	names := make([]string, len(roles.GetRoles()))
	for i, role := range roles.GetRoles() {
		names[i] = role.GetRole().GetName()
	}
	assert.Equal(t, []string{"Architect", "On call", "reviewer"}, names, "by name, whatever the letter case is")

	var questions []*leapmuxv1.StoredObject
	for _, minute := range []int{2, 3, 1} {
		questions = append(questions, &leapmuxv1.StoredObject{ObjectId: fmt.Sprintf("memory/q%d", minute), ChangedBy: changedByUser(), Body: &leapmuxv1.StoredObject_MemoryRequest{MemoryRequest: &leapmuxv1.MemoryRequest{
			Question: &leapmuxv1.MemoryRequest_RemoteChange{RemoteChange: &leapmuxv1.MemoryRemoteChange{
				WorkerId: "worker-1", Folder: f.repo, PreviousKey: fmt.Sprintf("a.example/old-%d", minute), PresentKey: testRepositoryKey,
			}},
			AskedAt: timestamppb.New(time.Date(2026, 12, 25, 9, minute, 0, 0, time.UTC)),
		}}})
	}
	f.change(t, "questions", questions...)
	f.change(t, "decided", &leapmuxv1.StoredObject{ObjectId: "memory/q2", ChangedBy: changedByUser(), Deleted: true})
	ids := func(decided bool) []string {
		var out []string
		for _, view := range f.requests(decided) {
			out = append(out, view.GetRequestId())
		}
		return out
	}
	assert.Equal(t, []string{"q3", "q1"}, ids(false), "the newest question first")
	assert.Equal(t, []string{"q3", "q2", "q1"}, ids(true), "a decided one stands at its time")
}

func TestRunningAgentsOfARole(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: "oncall", Role: &leapmuxv1.MemoryRole{Name: "On call"}, ChangeId: "role"}, &leapmuxv1.SaveMemoryRoleResponse{})
	startSilentAgent(t, f.svc, "agent-2")
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET role_id = 'oncall'")
	require.NoError(t, err)
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
	require.Len(t, resp.GetRoles(), 1)
	assert.EqualValues(t, 1, resp.GetRoles()[0].GetRunningAgents(), "agent-1 has no process, so it does not count")
}

// The entries of a deleted workspace go with it, on any machine, and nothing else goes.
func TestDeletedWorkspaces(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	other := f.otherMachine(t, "worker-2")
	for _, id := range []string{"ws1", "ws2", "ws3"} {
		f.hub.CreateWorkspace(id)
	}
	f.change(t, "titles", titleObject("ws1", "One"), titleObject("ws2", "Two"))
	var onFirst []*leapmuxv1.MemoryEntryChange
	for i := range 100 {
		onFirst = append(onFirst, addEntry(fmt.Sprintf("a%03d", i), onWorkspace("ws1"), "x"))
	}
	f.apply(direct(), onFirst...)
	for i := range onFirst {
		onFirst[i] = addEntry(fmt.Sprintf("b%03d", i), onWorkspace("ws1"), "x")
	}
	f.apply(direct(), onFirst...)
	f.apply(direct(), addEntry("second", onWorkspace("ws2"), "x"), addEntry("untitled", onWorkspace("ws3"), "x"), addEntry("user", onUser(), "x"), addEntry("repo", onRepository(testRepositoryKey), "x"), addEntry("unknown", onWorkspace("nobody-knows-it"), "x"))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{Level: onWorkspace("ws1"), Text: "x", ChangeId: "i1"}, &leapmuxv1.SetMemoryInstructionsResponse{})
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{Level: onWorkspace("ws2"), Text: "x", ChangeId: "i2"}, &leapmuxv1.SetMemoryInstructionsResponse{})
	other.Refresh(t.Context())

	// This machine stops after the first batch.
	commits := 0
	f.calls.SetBefore(func(name string, _ proto.Message) error {
		if name == "CommitAccountChange" {
			if commits++; commits == 2 {
				f.offline.Store(true)
				return assert.AnError
			}
		}
		return nil
	})
	f.hub.DeleteWorkspace("ws1")
	f.hub.DeleteWorkspace("ws3")
	f.svc.AccountStore.Trigger()
	testutil.RequireEventually(t, f.offline.Load, "this machine starts the deletion")
	left := func(store *accountstore.Store) []string {
		view, err := store.View(t.Context())
		require.NoError(t, err)
		m := storedMemory(view)
		ids := make([]string, 0, len(m.Entries()))
		for _, v := range m.Entries() {
			ids = append(ids, v.ID())
		}
		for _, level := range m.LevelsWithInstructions() {
			ids = append(ids, "instructions of "+level.ID)
		}
		slices.Sort(ids)
		return ids
	}
	want := []string{"instructions of ws2", "repo", "second", "unknown", "user"}
	other.Trigger()
	testutil.RequireEventually(t, func() bool { return slices.Equal(want, left(other)) }, "the other machine completes it")
	f.offline.Store(false)
	f.svc.AccountStore.Refresh(t.Context())
	assert.Equal(t, want, left(f.svc.AccountStore))
	assert.Len(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{IncludeDeleted: true, Levels: []*leapmuxv1.MemoryLevel{onWorkspace("ws1")}}).GetEntries(), 200, "the user can still restore them")

	gone := map[string]string{}
	for _, level := range f.list(direct(), &leapmuxv1.ListMemoryRequest{IncludeDeleted: true}).GetGoneLevels() {
		gone[level.GetLevel().GetWorkspaceId()] = level.GetName()
	}
	assert.Equal(t, map[string]string{"ws1": "One"}, gone, "this machine knows a deleted workspace by its title")
	assert.Empty(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetGoneLevels())
}

func TestListMemory_TheNameOfADeletedRole(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	for _, id := range []string{"oncall", "reviewer"} {
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: id, Role: &leapmuxv1.MemoryRole{Name: "The " + id}, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.apply(direct(), addEntry("of-"+id, onRole(id), "x"), addEntry("also-of-"+id, onRole(id), "x"))
	}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "oncall", ChangeId: f.nextChange()}, &leapmuxv1.DeleteMemoryRoleResponse{})
	gone := f.list(direct(), &leapmuxv1.ListMemoryRequest{IncludeDeleted: true}).GetGoneLevels()
	require.Len(t, gone, 1)
	assert.Equal(t, "oncall", gone[0].GetLevel().GetRoleId())
	assert.Equal(t, "The oncall", gone[0].GetName())
}

func TestAccountKinds_UntitledWorkspaces(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.change(t, "title", titleObject("titled", "One"))
	f.apply(direct(), addEntry("a", onWorkspace("untitled-b"), "x"), addEntry("b", onWorkspace("titled"), "x"), addEntry("c", onWorkspace("untitled-a"), "x"), addEntry("d", onWorkspace("emptied"), "x"))
	f.apply(direct(), deleteEntry("d"))
	untitled := func() []string {
		view, err := f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		return accountKinds{}.UntitledWorkspaces(t.Context(), view)
	}
	assert.Equal(t, []string{"untitled-a", "untitled-b"}, untitled())

	// A deleted workspace entry still leaves its workspace untitled once its notice is active.
	f.enable()
	f.agent("agent-untitled-c", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "untitled-c", Title: "UntitledC"})
	f.apply(direct(), addEntry("e", onWorkspace("untitled-c"), "x"))
	f.apply(agentTabCaller("agent-untitled-c"), deleteEntry("e"))
	require.True(t, f.get("e").GetDeleted())
	require.NotNil(t, f.findNotice(direct(), memory.NoticeID(memory.EntryNoticeTarget("e"))))
	assert.Equal(t, []string{"untitled-a", "untitled-b", "untitled-c"}, untitled())
}

// A file that LeapMux cannot write must not look like a refused change.
func TestMemory_ARepositoryThatNobodyCanWrite(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can write everything")
	}
	f := newMemoryFixture(t)
	local := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(local, ".git", "leapmux"), []byte("a file in place of the folder"), 0o600))
	refusal := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure,
		&leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "x", Changes: []*leapmuxv1.MemoryEntryChange{addEntry("f", onPath(local), "x")}}, &leapmuxv1.ChangeMemoryEntriesResponse{})
	assert.Equal(t, int32(codes.Internal), refusal.code)
}
