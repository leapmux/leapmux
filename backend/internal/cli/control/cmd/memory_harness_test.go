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
	mu       sync.Mutex
	name     string
	status   leapmuxv1.AccountStoreStatus
	machines []*leapmuxv1.AccountStoreMachine
	state    *leapmuxv1.MemoryState
	entries  []*leapmuxv1.MemoryEntryView
	gone     []*leapmuxv1.MemoryGoneLevel
	// history has the versions of an entry, the newest first.
	history      map[string][]*leapmuxv1.MemoryEntryView
	instructions []*leapmuxv1.MemoryInstructionsView
	requests     []*leapmuxv1.MemoryRequestView
	roles        []*leapmuxv1.MemoryRoleView
	// deletedEntries is what the deletion of a role answers.
	deletedEntries uint32
	programs       []*leapmuxv1.MemoryProgram
	items          []*leapmuxv1.ImportableMemory
	git            *leapmuxv1.GetGitInfoResponse
	// links are the repositories that the user declared to be the same ones.
	links    []*leapmuxv1.MemoryRepositoryGroup
	markdown string
	// byAgent refuses each call that belongs to the user, as the Worker does for an agent.
	byAgent bool
	// outcome is what becomes of each change. UNSPECIFIED saves it.
	outcome leapmuxv1.MemoryChangeOutcome
	// changedItems are the items of an import whose source changed.
	changedItems []*leapmuxv1.ImportableMemory
	// failure answers a call with an error.
	failure map[string]*titleFailure
	// hangs blocks each call until the test ends.
	hangs <-chan struct{}
	// others answers each call that does not belong to the memory.
	others controlipc.LocalDispatcher

	calls []memoryRPC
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
		name: "mac-mini", status: storeReady, state: &leapmuxv1.MemoryState{Enabled: true, Mode: leapmuxv1.MemoryMode_MEMORY_MODE_SMART},
		entries: entries, history: map[string][]*leapmuxv1.MemoryEntryView{}, failure: map[string]*titleFailure{}, git: &leapmuxv1.GetGitInfoResponse{},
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
	leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure,
	leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure,
	leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure,
	leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure,
}

var memoryRequestTypes = map[string]proto.Message{
	leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure:               &leapmuxv1.SaveMemoryRoleRequest{},
	leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure:             &leapmuxv1.DeleteMemoryRoleRequest{},
	leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure:             &leapmuxv1.GetAccountStoreRequest{},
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
	if failure := f.failure[req.GetMethod()]; failure != nil {
		_ = w.SendError(int32(failure.code), failure.message)
		return
	}
	if f.byAgent && slices.Contains(userOnlyMemoryCalls, req.GetMethod()) {
		_ = w.SendError(int32(codes.PermissionDenied), "Only the user can change this.")
		return
	}
	answer := f.answer(in)
	if answer == nil {
		_ = w.SendError(int32(codes.NotFound), "There is no such entry.")
		return
	}
	writeProtoResponse(w, answer)
}

func (f *fakeMemory) entry(id string) *leapmuxv1.MemoryEntryView {
	if i := slices.IndexFunc(f.entries, func(e *leapmuxv1.MemoryEntryView) bool { return e.GetEntryId() == id }); i >= 0 {
		return f.entries[i]
	}
	return nil
}

func (f *fakeMemory) answer(in proto.Message) proto.Message {
	switch r := in.(type) {
	case *leapmuxv1.GetAccountStoreRequest:
		return &leapmuxv1.GetAccountStoreResponse{Level: &leapmuxv1.AccountStoreLevel{Status: f.status}, Machines: f.machines}
	case *leapmuxv1.GetWorkerSystemInfoRequest:
		return &leapmuxv1.GetWorkerSystemInfoResponse{Name: f.name}
	case *leapmuxv1.GetGitInfoRequest:
		return f.git
	case *leapmuxv1.GetMemoryStateRequest:
		return &leapmuxv1.GetMemoryStateResponse{State: f.state}
	case *leapmuxv1.ListMemoryRequest:
		resp := &leapmuxv1.ListMemoryResponse{RepositoryGroups: f.links, State: f.state, Instructions: f.instructions, GoneLevels: f.gone}
		for _, e := range f.entries {
			if (r.GetIncludeDeleted() || !e.GetDeleted()) && strings.Contains(e.GetEntry().GetTitle()+e.GetEntry().GetText(), r.GetSearch()) {
				resp.Entries = append(resp.Entries, e)
			}
		}
		return resp
	case *leapmuxv1.GetMemoryEntryRequest:
		if f.entry(r.GetEntryId()) == nil {
			return nil
		}
		history := f.history[r.GetEntryId()]
		if len(history) == 0 && f.entry(r.GetEntryId()) != nil {
			history = []*leapmuxv1.MemoryEntryView{f.entry(r.GetEntryId())}
		}
		return &leapmuxv1.GetMemoryEntryResponse{Entry: f.entry(r.GetEntryId()), History: history}
	case *leapmuxv1.ListMemoryRequestsRequest:
		resp := &leapmuxv1.ListMemoryRequestsResponse{}
		for _, request := range f.requests {
			if r.GetIncludeDecided() || request.GetRequest().GetState() == leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING {
				resp.Requests = append(resp.Requests, request)
			}
		}
		return resp
	case *leapmuxv1.ListMemoryRolesRequest:
		return &leapmuxv1.ListMemoryRolesResponse{Roles: f.roles}
	case *leapmuxv1.SaveMemoryRoleRequest:
		return &leapmuxv1.SaveMemoryRoleResponse{Role: &leapmuxv1.MemoryRoleView{RoleId: r.GetRoleId(), Role: r.GetRole(), ChangeId: r.GetChangeId()}}
	case *leapmuxv1.DeleteMemoryRoleRequest:
		return &leapmuxv1.DeleteMemoryRoleResponse{DeletedEntries: f.deletedEntries}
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
		return &leapmuxv1.SetMemoryInstructionsResponse{Instructions: &leapmuxv1.MemoryInstructionsView{
			Instructions: &leapmuxv1.MemoryInstructions{Level: r.GetLevel(), Text: r.GetText()}, Revision: 2, ChangeId: r.GetChangeId(),
		}}
	case *leapmuxv1.SetMemorySettingsRequest:
		if r.Enabled != nil {
			f.state.Enabled = r.GetEnabled()
		}
		if r.Mode != nil {
			f.state.Mode = r.GetMode()
		}
		return &leapmuxv1.SetMemorySettingsResponse{State: f.state}
	case *leapmuxv1.DecideMemoryRequestRequest:
		i := slices.IndexFunc(f.requests, func(q *leapmuxv1.MemoryRequestView) bool { return q.GetRequestId() == r.GetRequestId() })
		decided := proto.CloneOf(f.requests[i])
		decided.Request.State, decided.Request.DecisionNote = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED, r.GetNote()
		if r.GetAllow() {
			decided.Request.State = leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED
		}
		resp := &leapmuxv1.DecideMemoryRequestResponse{Request: decided}
		if present := decided.GetPresent(); r.GetAllow() && r.GetLevel() != nil && decided.GetRequest().GetChange().GetEdit() != nil && !proto.Equal(r.GetLevel(), present.GetEntry().GetLevel()) {
			decided.Request.SavedEntryId = "newentry0000"
			resp.SavedEntry = &leapmuxv1.MemoryEntryView{
				EntryId: "newentry0000", ChangeId: r.GetChangeId(), Revision: 1,
				Entry: &leapmuxv1.MemoryEntry{Title: present.GetEntry().GetTitle(), Text: "The new text.", Level: r.GetLevel(), Confirmed: true},
			}
		}
		return resp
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
		result := &leapmuxv1.MemoryChangeResult{Outcome: f.outcome, Entry: f.entry(change.GetEntryId())}
		switch f.outcome {
		case leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_UNSPECIFIED:
			result.Outcome = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED
			if add := change.GetAdd(); add != nil {
				result.Entry = memoryTestEntry(change.GetEntryId(), 1, add.GetTitle(), add.GetText())
				result.Entry.Entry.Level, result.Entry.Waiting = add.GetLevel(), f.status != storeReady
				if result.Entry.GetWaiting() {
					result.Entry.Revision = 0
				}
			}
		case leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_WAITING:
			result.RequestId = "question-" + change.GetEntryId()
		case leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED, leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT:
		}
		resp.Results = append(resp.Results, result)
	}
	return resp
}

// startMemory serves machines to a command outside a tab.
func startMemory(t *testing.T, machines map[string]*fakeMemory, workers ...*leapmuxv1.Worker) *hubChannelHarness {
	t.Helper()
	hub := &recordingHub{workers: workers, workspaces: []*leapmuxv1.Workspace{{Id: ciWorkspace, CreatedBy: hubChannelUser}}, titles: map[string]string{ciWorkspace: "CI"}}
	harness := startHubChannelHarness(t, hub, nil)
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
