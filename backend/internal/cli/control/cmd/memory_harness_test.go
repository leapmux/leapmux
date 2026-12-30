package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// fakeMemory answers the calls of the shared memory as one Worker does. It knows no rules: a test states
// what the Worker decides.
type fakeMemory struct {
	mu                     sync.Mutex
	name                   string
	status                 leapmuxv1.AccountStoreStatus
	launchDefaults         *leapmuxv1.LaunchDefaults
	launchDefaultsChangeID string
	machines               []*leapmuxv1.AccountStoreMachine
	state                  *leapmuxv1.MemoryState
	entries                []*leapmuxv1.MemoryEntryView
	// elsewhere are the entries of the levels that the calling agent does not get. A list has them only
	// when it states a level.
	elsewhere []*leapmuxv1.MemoryEntryView
	gone      []*leapmuxv1.MemoryGoneLevel
	// history has the versions of an entry, the newest first.
	history      map[string][]*leapmuxv1.MemoryEntryView
	instructions []*leapmuxv1.MemoryInstructionsView
	requests     []*leapmuxv1.MemoryRequestView
	notices      []*leapmuxv1.MemoryNoticeView
	// noticeDetails maps notice_id to a custom GetMemoryNoticeResponse.
	noticeDetails map[string]*leapmuxv1.GetMemoryNoticeResponse
	roles         []*leapmuxv1.MemoryRoleView
	deletedRoles  []*leapmuxv1.MemoryRoleView
	// rolesByDir returns directory-specific repository roles and optional RoleFile fault.
	rolesByDir func(dir string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile)
	// deletedEntries is what the deletion of a role answers.
	deletedEntries    uint32
	restoreRoleResp   *leapmuxv1.RestoreMemoryRoleResponse
	restoreNoticeResp *leapmuxv1.RestoreMemoryNoticeTargetResponse
	programs          []*leapmuxv1.MemoryProgram
	items             []*leapmuxv1.ImportableMemory
	git               *leapmuxv1.GetGitInfoResponse
	// links are the repositories that the user declared to be the same ones.
	links    []*leapmuxv1.MemoryRepositoryGroup
	markdown string
	// byAgent refuses each call that belongs to the user, as the Worker does for an agent. While the
	// shared memory is off, it still admits alwaysOnMemoryCalls (roles, requests, and notices).
	byAgent bool
	// outcome is what becomes of each change. UNSPECIFIED saves it.
	outcome leapmuxv1.MemoryChangeOutcome
	// secondBatch answers each call that changes entries after the first one, in place of outcome.
	secondBatch *fakeBatch
	// changedItems are the items of an import whose source changed.
	changedItems []*leapmuxv1.ImportableMemory
	// tidyStatus, tidyNext, tidyCheck answer the Item 37a tidying RPCs.
	tidyStatus  *leapmuxv1.GetMemoryTidyStatusResponse
	tidyNext    *leapmuxv1.NextMemoryTidyPageResponse
	tidyCheck   *leapmuxv1.CheckMemoryEntryResponse
	automations []*leapmuxv1.Automation
	// failure answers a call with an error.
	failure map[string]*titleFailure
	// beforeAnswer runs before a call can fail, such as for a change of another device in this moment.
	beforeAnswer func(proto.Message)
	// hangs blocks each call until the test ends.
	hangs <-chan struct{}
	// sshHosts advertises this Worker as an SSH gateway with these hosts.
	sshHosts []*leapmuxv1.SshHost
	// others answers each call that does not belong to the memory.
	others controlipc.LocalDispatcher

	calls []memoryRPC
}

// fakeBatch is the answer to one call that changes entries.
type fakeBatch struct {
	// conflicts is the entry that somebody changed meanwhile.
	conflicts string
	failure   *titleFailure
	// lost gets the call in place of an answer.
	lost func()
}

type memoryRPC struct {
	procedure string
	request   proto.Message
}

func userLevel() *leapmuxv1.MemoryLevel {
	return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_User{User: &emptypb.Empty{}}}
}

func workspaceLevel(id string) *leapmuxv1.MemoryLevel {
	return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{WorkspaceId: id}}
}

func byCodex() *leapmuxv1.ChangeActor {
	return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_Agent{Agent: &leapmuxv1.AgentActor{AgentId: "agent-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Title: "Fix the retry"}}}
}

func byUser() *leapmuxv1.ChangeActor {
	return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_User{User: &emptypb.Empty{}}}
}

var memoryTestTime = time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)

// memoryTestEntry is a version of an entry. Its change has the ID "<entry>-change-<revision>".
func memoryTestEntry(id string, revision uint64, title, text string) *leapmuxv1.MemoryEntryView {
	return &leapmuxv1.MemoryEntryView{
		EntryId: id, Revision: revision, ChangeId: fmt.Sprintf("%s-change-%d", id, revision), ChangedAt: timestamppb.New(memoryTestTime), ChangedBy: byCodex(),
		Entry: &leapmuxv1.MemoryEntry{Title: title, Text: text, Level: repositoryKeyLevel("github.com/acme/app")},
	}
}

func newFakeMemory(entries ...*leapmuxv1.MemoryEntryView) *fakeMemory {
	return &fakeMemory{
		name: "mac-mini", status: storeReady, state: &leapmuxv1.MemoryState{Enabled: true},
		entries: entries, history: map[string][]*leapmuxv1.MemoryEntryView{}, noticeDetails: map[string]*leapmuxv1.GetMemoryNoticeResponse{}, failure: map[string]*titleFailure{}, git: &leapmuxv1.GetGitInfoResponse{},
	}
}

func (f *fakeMemory) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// called returns the requests of one procedure, in their order.
func called[R proto.Message](f *fakeMemory, procedure string) []R {
	f.mu.Lock()
	defer f.mu.Unlock()
	var requests []R
	for _, call := range f.calls {
		if call.procedure == procedure {
			requests = append(requests, call.request.(R))
		}
	}
	return requests
}

func (f *fakeMemory) countCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeMemory) changes() []*leapmuxv1.ChangeMemoryEntriesRequest {
	return called[*leapmuxv1.ChangeMemoryEntriesRequest](f, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure)
}

// userOnlyMemoryCalls are the calls that the Worker refuses for an agent.
var userOnlyMemoryCalls = []string{
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure,
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
}

var alwaysOnMemoryCalls = []string{
	leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure,
	leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure,
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure,
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure,
	leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure,
}

var memoryRequestTypes = map[string]proto.Message{
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure:               &leapmuxv1.SaveMemoryRoleRequest{},
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:             &leapmuxv1.DeleteMemoryRoleRequest{},
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure:            &leapmuxv1.RestoreMemoryRoleRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure:            &leapmuxv1.ListMemoryNoticesRequest{},
	leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure:              &leapmuxv1.GetMemoryNoticeRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure:     &leapmuxv1.ListMemoryNoticeVersionsRequest{},
	leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure:              &leapmuxv1.SetMemoryNoticeRequest{},
	leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure:    &leapmuxv1.RestoreMemoryNoticeTargetRequest{},
	leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure:             &leapmuxv1.GetAccountStoreRequest{},
	leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure:           &leapmuxv1.SetLaunchDefaultsRequest{},
	leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:          &leapmuxv1.GetWorkerSystemInfoRequest{},
	leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure:                      &leapmuxv1.GetGitInfoRequest{},
	leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure:               &leapmuxv1.GetMemoryStateRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure:                   &leapmuxv1.ListMemoryRequest{},
	leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure:               &leapmuxv1.GetMemoryEntryRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure:           &leapmuxv1.ListMemoryRequestsRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure:              &leapmuxv1.ListMemoryRolesRequest{},
	leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure:                 &leapmuxv1.ExportMemoryRequest{},
	leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure:          &leapmuxv1.ChangeMemoryEntriesRequest{},
	leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure: &leapmuxv1.GetMemoryIncorporationPromptRequest{},
	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure:        &leapmuxv1.SetMemoryInstructionsRequest{},
	leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure:            &leapmuxv1.SetMemorySettingsRequest{},
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure:          &leapmuxv1.DecideMemoryRequestRequest{},
	leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure:          &leapmuxv1.SnoozeMemoryRequestRequest{},
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure:       &leapmuxv1.LinkMemoryRepositoriesRequest{},
	leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure:       &leapmuxv1.UnlinkMemoryRepositoryRequest{},
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure:           &leapmuxv1.ListMemoryProgramsRequest{},
	leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure:       &leapmuxv1.ListImportableMemoriesRequest{},
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure:               &leapmuxv1.ImportMemoriesRequest{},
	leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure:           &leapmuxv1.NextMemoryTidyPageRequest{},
	leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure:             &leapmuxv1.CheckMemoryEntryRequest{},
	leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure:          &leapmuxv1.GetMemoryTidyStatusRequest{},
	leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure:          &leapmuxv1.ListAutomationsRequest{},
	leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure:           &leapmuxv1.SaveAutomationRequest{},
	leapmuxv1connect.SshHostServiceListSshHostsProcedure:                      &leapmuxv1.ListSshHostsRequest{},
}

func (f *fakeMemory) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	kind, ok := memoryRequestTypes[req.GetMethod()]
	if !ok && f.others != nil {
		f.others.DispatchWith(ctx, caller, req, w)
		return
	}
	if !ok {
		_ = w.SendError(int32(codes.Unimplemented), "the fake memory does not know "+req.GetMethod())
		return
	}
	in := proto.Clone(kind)
	if err := proto.Unmarshal(req.GetPayload(), in); err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	if f.hangs != nil {
		select {
		case <-f.hangs:
		case <-ctx.Done():
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, memoryRPC{req.GetMethod(), in})
	if f.beforeAnswer != nil {
		f.beforeAnswer(in)
	}
	if failure := f.failure[req.GetMethod()]; failure != nil {
		_ = w.SendError(int32(failure.code), failure.message)
		return
	}
	if f.byAgent && slices.Contains(userOnlyMemoryCalls, req.GetMethod()) {
		_ = w.SendError(int32(codes.PermissionDenied), "Only the user can change this.")
		return
	}
	if f.byAgent && !f.state.GetEnabled() && strings.HasPrefix(req.GetMethod(), "/leapmux.v1.WorkerMemoryService/") && !slices.Contains(alwaysOnMemoryCalls, req.GetMethod()) {
		_ = w.SendError(int32(codes.FailedPrecondition), "The shared memory is off. The user can turn it on in Preferences.")
		return
	}
	if _, changes := in.(*leapmuxv1.ChangeMemoryEntriesRequest); changes && f.secondBatch != nil && f.changeCalls() > 1 {
		switch batch := f.secondBatch; {
		case batch.failure != nil:
			_ = w.SendError(int32(batch.failure.code), batch.failure.message)
			return
		case batch.lost != nil:
			batch.lost()
			return
		}
	}
	answer := f.answer(in)
	if answer == nil {
		_ = w.SendError(int32(codes.NotFound), "There is no such entry.")
		return
	}
	writeProtoResponse(w, answer)
}

// changeCalls counts the calls that change entries, with the present one.
func (f *fakeMemory) changeCalls() int {
	n := 0
	for _, call := range f.calls {
		if call.procedure == leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure {
			n++
		}
	}
	return n
}

// entriesWith returns the entry with an ID, or the ones whose ID starts with it.
func (f *fakeMemory) entriesWith(idOrPrefix string) []*leapmuxv1.MemoryEntryView {
	var found []*leapmuxv1.MemoryEntryView
	for _, e := range slices.Concat(f.entries, f.elsewhere) {
		if e.GetEntryId() == idOrPrefix {
			return []*leapmuxv1.MemoryEntryView{e}
		}
		if len(idOrPrefix) >= minMemoryPrefix && strings.HasPrefix(e.GetEntryId(), idOrPrefix) {
			found = append(found, e)
		}
	}
	return found
}

func (f *fakeMemory) entry(id string) *leapmuxv1.MemoryEntryView {
	if found := f.entriesWith(id); len(found) == 1 && found[0].GetEntryId() == id {
		return found[0]
	}
	return nil
}

// levels returns the levels of a list as the Worker finds them: the key of a repository in place of its
// path, and the workspace of the calling agent.
func (f *fakeMemory) levels(stated []*leapmuxv1.MemoryLevel) []*leapmuxv1.MemoryLevel {
	levels := slices.Clone(stated)
	for i, level := range levels {
		switch l := level.GetLevel().(type) {
		case *leapmuxv1.MemoryLevel_RepositoryPath:
			if key := f.git.GetRepositoryKey(); key != "" {
				levels[i] = repositoryKeyLevel(key)
			}
		case *leapmuxv1.MemoryLevel_WorkspaceId:
			if l.WorkspaceId == "" {
				levels[i] = workspaceLevel(ciWorkspace)
			}
		}
	}
	return levels
}

func (f *fakeMemory) answer(in proto.Message) proto.Message {
	switch r := in.(type) {
	case *leapmuxv1.GetAccountStoreRequest:
		return &leapmuxv1.GetAccountStoreResponse{Level: &leapmuxv1.AccountStoreLevel{
			Status:                 f.status,
			LaunchDefaults:         proto.CloneOf(f.launchDefaults),
			LaunchDefaultsChangeId: f.launchDefaultsChangeID,
		}, Machines: f.machines}
	case *leapmuxv1.GetWorkerSystemInfoRequest:
		return &leapmuxv1.GetWorkerSystemInfoResponse{
			Name:            f.name,
			SshHostsEnabled: len(f.sshHosts) > 0,
			SshAvailable:    len(f.sshHosts) > 0,
		}
	case *leapmuxv1.ListSshHostsRequest:
		return &leapmuxv1.ListSshHostsResponse{Hosts: slices.Clone(f.sshHosts)}
	case *leapmuxv1.GetMemoryTidyStatusRequest:
		if f.tidyStatus != nil {
			return f.tidyStatus
		}
		return &leapmuxv1.GetMemoryTidyStatusResponse{
			MinChanges: 10,
			Spec: &leapmuxv1.AutomationSpec{
				Name:         "Tidy up the memory",
				TidiesMemory: true,
				Instruction:  "Tidy up.",
				Launch:       &leapmuxv1.AgentLaunch{Scratch: true, PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART},
				Events:       []*leapmuxv1.AutomationEvent{{Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "mon 09:00", TimeZone: "UTC", RunAfterAbsence: true}}}},
			},
		}
	case *leapmuxv1.NextMemoryTidyPageRequest:
		if f.tidyNext != nil {
			return f.tidyNext
		}
		return &leapmuxv1.NextMemoryTidyPageResponse{Text: "Nothing is left for this run.", Finished: true}
	case *leapmuxv1.CheckMemoryEntryRequest:
		if f.tidyCheck != nil {
			return f.tidyCheck
		}
		return &leapmuxv1.CheckMemoryEntryResponse{Branch: "main", Text: "> ok\n"}
	case *leapmuxv1.ListAutomationsRequest:
		return &leapmuxv1.ListAutomationsResponse{Automations: slices.Clone(f.automations)}
	case *leapmuxv1.SaveAutomationRequest:
		saved := &leapmuxv1.Automation{
			AutomationId: r.GetAutomationId(),
			Name:         r.GetSpec().GetName(),
			TidiesMemory: r.GetSpec().GetTidiesMemory(),
			Revision:     1,
		}
		f.automations = append(f.automations, saved)
		return &leapmuxv1.SaveAutomationResponse{Automation: saved}
	case *leapmuxv1.GetGitInfoRequest:
		return f.git
	case *leapmuxv1.GetMemoryStateRequest:
		return &leapmuxv1.GetMemoryStateResponse{State: f.state}
	case *leapmuxv1.ListMemoryRequest:
		resp := &leapmuxv1.ListMemoryResponse{RepositoryGroups: f.links, State: f.state, Instructions: f.instructions, GoneLevels: f.gone, Levels: f.levels(r.GetLevels())}
		entries := f.entries
		if len(r.GetLevels()) > 0 {
			entries = slices.Concat(f.entries, f.elsewhere)
		}
		for _, e := range entries {
			if (r.GetIncludeDeleted() || !e.GetDeleted()) && strings.Contains(e.GetEntry().GetTitle()+e.GetEntry().GetText(), r.GetSearch()) {
				resp.Entries = append(resp.Entries, e)
			}
		}
		return resp
	case *leapmuxv1.GetMemoryEntryRequest:
		found := f.entriesWith(r.GetEntryId())
		switch len(found) {
		case 0:
			return nil
		case 1:
		default:
			return &leapmuxv1.GetMemoryEntryResponse{Matches: found}
		}
		resp := &leapmuxv1.GetMemoryEntryResponse{Entry: found[0]}
		if r.GetHistory() {
			if resp.History = f.history[found[0].GetEntryId()]; len(resp.History) == 0 {
				resp.History = found
			}
		}
		return resp
	case *leapmuxv1.ListMemoryRequestsRequest:
		resp := &leapmuxv1.ListMemoryRequestsResponse{}
		for _, request := range f.requests {
			if r.GetIncludeDecided() || request.GetRequest().GetState() == leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING {
				resp.Requests = append(resp.Requests, request)
			}
		}
		return resp
	case *leapmuxv1.ListMemoryNoticesRequest:
		return &leapmuxv1.ListMemoryNoticesResponse{Notices: slices.Clone(f.notices)}
	case *leapmuxv1.GetMemoryNoticeRequest:
		if detail, ok := f.noticeDetails[r.GetNoticeId()]; ok {
			return detail
		}
		for _, n := range f.notices {
			if n.GetNoticeId() == r.GetNoticeId() {
				return &leapmuxv1.GetMemoryNoticeResponse{Notice: n}
			}
		}
		return nil
	case *leapmuxv1.ListMemoryNoticeVersionsRequest:
		return &leapmuxv1.ListMemoryNoticeVersionsResponse{}
	case *leapmuxv1.SetMemoryNoticeRequest:
		return &leapmuxv1.SetMemoryNoticeResponse{}
	case *leapmuxv1.RestoreMemoryNoticeTargetRequest:
		if f.restoreNoticeResp != nil {
			return f.restoreNoticeResp
		}
		return &leapmuxv1.RestoreMemoryNoticeTargetResponse{}
	case *leapmuxv1.ListMemoryRolesRequest:
		roles := slices.Clone(f.roles)
		if r.GetIncludeDeleted() {
			roles = append(roles, f.deletedRoles...)
		}
		if f.rolesByDir != nil {
			extra, file := f.rolesByDir(r.GetDirectory())
			return &leapmuxv1.ListMemoryRolesResponse{Roles: append(roles, extra...), File: file}
		}
		return &leapmuxv1.ListMemoryRolesResponse{Roles: roles}
	case *leapmuxv1.SaveMemoryRoleRequest:
		return &leapmuxv1.SaveMemoryRoleResponse{
			Role: &leapmuxv1.MemoryRoleView{RoleId: r.GetRoleId(), Role: r.GetRole(), ChangeId: r.GetChangeId()},
		}
	case *leapmuxv1.DeleteMemoryRoleRequest:
		return &leapmuxv1.DeleteMemoryRoleResponse{
			DeletedEntries: f.deletedEntries,
		}
	case *leapmuxv1.RestoreMemoryRoleRequest:
		if f.restoreRoleResp != nil {
			return f.restoreRoleResp
		}
		return &leapmuxv1.RestoreMemoryRoleResponse{
			Role: &leapmuxv1.MemoryRoleView{RoleId: r.GetRoleId(), Role: &leapmuxv1.MemoryRole{Name: r.GetRoleId()}, ChangeId: r.GetChangeId()},
		}
	case *leapmuxv1.ExportMemoryRequest:
		return &leapmuxv1.ExportMemoryResponse{Markdown: f.markdown}
	case *leapmuxv1.ChangeMemoryEntriesRequest:
		return f.change(r)
	case *leapmuxv1.GetMemoryIncorporationPromptRequest:
		if f.byAgent {
			return &leapmuxv1.GetMemoryIncorporationPromptResponse{Prompt: "The task."}
		}
		return &leapmuxv1.GetMemoryIncorporationPromptResponse{Prompt: "The task --task task-1.", TaskId: "task-1"}
	case *leapmuxv1.SetMemoryInstructionsRequest:
		if f.byAgent && !f.state.GetEnabled() {
			return &leapmuxv1.SetMemoryInstructionsResponse{}
		}
		return &leapmuxv1.SetMemoryInstructionsResponse{
			Instructions: &leapmuxv1.MemoryInstructionsView{
				Instructions: &leapmuxv1.MemoryInstructions{Level: r.GetLevel(), Text: r.GetText()}, Revision: 2, ChangeId: r.GetChangeId(),
			},
		}
	case *leapmuxv1.SetLaunchDefaultsRequest:
		if f.launchDefaults == nil {
			f.launchDefaults = &leapmuxv1.LaunchDefaults{
				NewTabs:        &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
				OpenedByAgents: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
				NewAutomations: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
			}
		}
		if d := r.GetDefaults(); d != nil {
			if d.GetNewTabs() != nil {
				f.launchDefaults.NewTabs = proto.CloneOf(d.GetNewTabs())
			}
			if d.GetOpenedByAgents() != nil {
				f.launchDefaults.OpenedByAgents = proto.CloneOf(d.GetOpenedByAgents())
			}
			if d.GetNewAutomations() != nil {
				f.launchDefaults.NewAutomations = proto.CloneOf(d.GetNewAutomations())
			}
		}
		if r.GetChangeId() != "" {
			f.launchDefaultsChangeID = r.GetChangeId()
		}
		return &leapmuxv1.SetLaunchDefaultsResponse{
			Defaults: proto.CloneOf(f.launchDefaults),
			ChangeId: f.launchDefaultsChangeID,
		}
	case *leapmuxv1.SetMemorySettingsRequest:
		if r.Enabled != nil {
			f.state.Enabled = r.GetEnabled()
		}
		return &leapmuxv1.SetMemorySettingsResponse{
			State: f.state,
		}
	case *leapmuxv1.DecideMemoryRequestRequest:
		i := slices.IndexFunc(f.requests, func(q *leapmuxv1.MemoryRequestView) bool { return q.GetRequestId() == r.GetRequestId() })
		decided := proto.CloneOf(f.requests[i])
		decided.Request.State, decided.Request.DecisionNote = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, r.GetNote()
		if r.GetAllow() {
			decided.Request.State = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED
		}
		return &leapmuxv1.DecideMemoryRequestResponse{Request: decided}
	case *leapmuxv1.SnoozeMemoryRequestRequest:
		return &leapmuxv1.SnoozeMemoryRequestResponse{}
	case *leapmuxv1.LinkMemoryRepositoriesRequest:
		resp := &leapmuxv1.LinkMemoryRepositoriesResponse{}
		for _, repository := range r.GetRepositories() {
			resp.RepositoryKeys = append(resp.RepositoryKeys, repository.GetRepositoryKey())
		}
		return resp
	case *leapmuxv1.UnlinkMemoryRepositoryRequest:
		return &leapmuxv1.UnlinkMemoryRepositoryResponse{}
	case *leapmuxv1.ListMemoryProgramsRequest:
		return &leapmuxv1.ListMemoryProgramsResponse{Programs: f.programs}
	case *leapmuxv1.ListImportableMemoriesRequest:
		return &leapmuxv1.ListImportableMemoriesResponse{Items: f.items}
	case *leapmuxv1.ImportMemoriesRequest:
		resp := &leapmuxv1.ImportMemoriesResponse{Changed: f.changedItems}
		for _, s := range r.GetSelections() {
			resp.Entries = append(resp.Entries, memoryTestEntry("imported-"+s.GetItemId(), 1, s.GetItemId(), "text"))
		}
		return resp
	default:
		panic(fmt.Sprintf("no answer for %T", in))
	}
}

func (f *fakeMemory) change(r *leapmuxv1.ChangeMemoryEntriesRequest) *leapmuxv1.ChangeMemoryEntriesResponse {
	resp := &leapmuxv1.ChangeMemoryEntriesResponse{}
	for _, change := range r.GetChanges() {
		outcome := f.outcome
		if f.secondBatch != nil && change.GetEntryId() == f.secondBatch.conflicts {
			outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
		}
		result := &leapmuxv1.MemoryChangeResult{Outcome: outcome, Entry: f.entry(change.GetEntryId())}
		switch outcome {
		case leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_UNSPECIFIED:
			result.Outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED
			if add := change.GetAdd(); add != nil {
				result.Entry = memoryTestEntry(change.GetEntryId(), 1, add.GetTitle(), add.GetText())
				result.Entry.Entry.Level, result.Entry.Waiting = add.GetLevel(), f.status != storeReady
				if result.Entry.GetWaiting() {
					result.Entry.Revision = 0
				}
			}
		case leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED, leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT:
		}
		resp.Results = append(resp.Results, result)
	}
	return resp
}

// startMemory serves machines to a command outside a tab over a remote-style HTTP Hub.
func startMemory(t *testing.T, machines map[string]*fakeMemory, workers ...*leapmuxv1.Worker) *hubChannelHarness {
	t.Helper()
	return startMemoryWithHarness(t, machines, startHubChannelHarness, workers...)
}

// startLocalMemory serves machines to a command outside a tab over a local-socket Hub.
func startLocalMemory(t *testing.T, machines map[string]*fakeMemory, workers ...*leapmuxv1.Worker) *hubChannelHarness {
	t.Helper()
	return startMemoryWithHarness(t, machines, startLocalHubChannelHarness, workers...)
}

func startMemoryWithHarness(
	t *testing.T,
	machines map[string]*fakeMemory,
	start func(*testing.T, *recordingHub, controlipc.LocalDispatcher) *hubChannelHarness,
	workers ...*leapmuxv1.Worker,
) *hubChannelHarness {
	t.Helper()
	prevOtherLimit, prevMachineLimit, prevNextDelay := otherMachinesLimit, memoryMachineLimit, memoryNextMachineDelay
	otherMachinesLimit, memoryMachineLimit, memoryNextMachineDelay = 30*time.Second, 30*time.Second, 30*time.Second
	t.Cleanup(func() {
		otherMachinesLimit, memoryMachineLimit, memoryNextMachineDelay = prevOtherLimit, prevMachineLimit, prevNextDelay
	})
	hub := &recordingHub{workers: workers, workspaces: []*leapmuxv1.Workspace{{Id: ciWorkspace, CreatedBy: hubChannelUser}}, titles: map[string]string{ciWorkspace: "CI"}}
	harness := start(t, hub, nil)
	harness.perWorker = map[string]controlipc.LocalDispatcher{}
	for workerID, machine := range machines {
		harness.perWorker[workerID] = machine
	}
	t.Setenv("LEAPMUX_HUB", harness.url)
	return harness
}

// startMemoryTab serves a machine to a process in the tab of an agent.
func startMemoryTab(t *testing.T, machine *fakeMemory) {
	t.Helper()
	startAgentWorker(t, "agent-1", machine)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")
}
