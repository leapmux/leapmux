package cmd

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// automationProcedures returns each call of WorkerAutomationService.
func automationProcedures() []string {
	methods := leapmuxv1.File_leapmux_v1_automation_proto.Services().ByName("WorkerAutomationService").Methods()
	procedures := make([]string, methods.Len())
	for i := range methods.Len() {
		procedures[i] = "/leapmux.v1.WorkerAutomationService/" + string(methods.Get(i).Name())
	}
	return procedures
}

// requestOf returns an empty request of a procedure.
func requestOf(procedure string) (proto.Message, error) {
	name := protoreflect.FullName(strings.ReplaceAll(strings.TrimPrefix(procedure, "/"), "/", "."))
	method, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
	if err != nil {
		return nil, err
	}
	kind, err := protoregistry.GlobalTypes.FindMessageByName(method.(protoreflect.MethodDescriptor).Input().FullName())
	if err != nil {
		return nil, err
	}
	return kind.New().Interface(), nil
}

// fakeAutomations answers the calls about Automations as one machine does. It knows no rules: a test states what the machine
// decides.
type fakeAutomations struct {
	mu   sync.Mutex
	name string
	// automations has what the machine knows about each Automation. The level is the one of the list also.
	automations []*leapmuxv1.GetAutomationResponse
	// versions has every earlier version of each Automation, the newest first, when ListAutomationVersions is called.
	versions map[string][]*leapmuxv1.AutomationEarlierVersion
	// runs has the list of each Automation, the newest run first.
	runs     map[string][]*leapmuxv1.AutomationRun
	settings *leapmuxv1.AutomationSettings
	roles    []*leapmuxv1.MemoryRoleView
	agents   []*leapmuxv1.AgentInfo
	// pins has the folder of each pin.
	pins map[string]string
	// answers replaces the answer of a call.
	answers map[string]func(in proto.Message) (proto.Message, *titleFailure)

	calls []memoryRPC
}

func (f *fakeAutomations) answer(procedure string, answer func(in proto.Message) (proto.Message, *titleFailure)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answers == nil {
		f.answers = map[string]func(in proto.Message) (proto.Message, *titleFailure){}
	}
	f.answers[procedure] = answer
}

func (f *fakeAutomations) fail(procedure string, code codes.Code, message string) {
	f.answer(procedure, func(proto.Message) (proto.Message, *titleFailure) { return nil, &titleFailure{code, message} })
}

// requests returns the requests of one procedure, in their order.
func requests[R proto.Message](f *fakeAutomations, procedure string) []R {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []R
	for _, call := range f.calls {
		if call.procedure == procedure {
			found = append(found, call.request.(R))
		}
	}
	return found
}

func (f *fakeAutomations) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	in, err := requestOf(req.GetMethod())
	if err == nil {
		err = proto.Unmarshal(req.GetPayload(), in)
	}
	if err != nil {
		_ = w.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, memoryRPC{req.GetMethod(), in})
	var out proto.Message
	var failure *titleFailure
	if own := f.answers[req.GetMethod()]; own != nil {
		out, failure = own(in)
	} else {
		out, failure = f.defaultAnswer(in)
	}
	if failure != nil {
		_ = w.SendError(int32(failure.code), failure.message)
		return
	}
	writeProtoResponse(w, out)
}

func (f *fakeAutomations) find(id string) *leapmuxv1.GetAutomationResponse {
	for _, known := range f.automations {
		if known.GetAutomation().GetAutomationId() == id {
			return known
		}
	}
	return nil
}

func (f *fakeAutomations) defaultAnswer(in proto.Message) (proto.Message, *titleFailure) {
	gone := &titleFailure{codes.NotFound, "This Automation does not exist any more."}
	switch r := in.(type) {
	case *leapmuxv1.GetWorkerSystemInfoRequest:
		return &leapmuxv1.GetWorkerSystemInfoResponse{Name: f.name}, nil
	case *leapmuxv1.GetAccountStoreRequest:
		return &leapmuxv1.GetAccountStoreResponse{Level: &leapmuxv1.AccountStoreLevel{Status: storeReady}}, nil
	case *leapmuxv1.ListMemoryRequest:
		return &leapmuxv1.ListMemoryResponse{}, nil
	case *leapmuxv1.ListMemoryRolesRequest:
		return &leapmuxv1.ListMemoryRolesResponse{Roles: f.roles}, nil
	case *leapmuxv1.ListAgentsRequest:
		resp := &leapmuxv1.ListAgentsResponse{}
		for _, agent := range f.agents {
			if slices.Contains(r.GetTabIds(), agent.GetId()) || slices.Contains(r.GetSpawnedByAgentIds(), agent.GetSpawnedByAgentId()) {
				resp.Agents = append(resp.Agents, agent)
			}
		}
		return resp, nil
	case *leapmuxv1.ResolveCheckoutPinsRequest:
		resp := &leapmuxv1.ResolveCheckoutPinsResponse{}
		for _, id := range r.GetPinIds() {
			resp.Locations = append(resp.Locations, &leapmuxv1.CheckoutPinLocation{PinId: id, Path: f.pins[id], State: leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_READY})
		}
		return resp, nil
	case *leapmuxv1.ListAutomationsRequest:
		resp := &leapmuxv1.ListAutomationsResponse{}
		for _, known := range f.automations {
			resp.Automations = append(resp.Automations, known.GetAutomation())
		}
		return resp, nil
	case *leapmuxv1.GetAutomationRequest:
		known := f.find(r.GetAutomationId())
		if known == nil {
			return nil, gone
		}
		return known, nil
	case *leapmuxv1.ListAutomationVersionsRequest:
		known := f.find(r.GetAutomationId())
		if known == nil {
			return nil, gone
		}
		all := f.versions[r.GetAutomationId()]
		if all == nil {
			all = known.GetEarlierVersions()
		}
		var filtered []*leapmuxv1.AutomationEarlierVersion
		for _, v := range all {
			if r.GetBeforeVersion() == 0 || v.GetNumber() < r.GetBeforeVersion() {
				filtered = append(filtered, v)
			}
		}
		size := min(len(filtered), min(int(cmp.Or(r.GetPageSize(), 20)), 100))
		return &leapmuxv1.ListAutomationVersionsResponse{Versions: filtered[:size], HasMore: size < len(filtered)}, nil
	case *leapmuxv1.SaveAutomationRequest:
		return f.save(r), nil
	case *leapmuxv1.PreviewAutomationTimeRequest:
		planned := automationTestTime.Add(time.Hour)
		return &leapmuxv1.PreviewAutomationTimeResponse{
			PlannedAt: timestamppb.New(planned), LatestAt: timestamppb.New(planned.Add(time.Duration(r.GetTime().GetRandomDelaySeconds()) * time.Second)),
		}, nil
	case *leapmuxv1.ListAutomationRunsRequest:
		runs := f.runs[r.GetAutomationId()]
		if before := r.GetBeforeRunId(); before != "" {
			runs = runs[slices.IndexFunc(runs, func(run *leapmuxv1.AutomationRun) bool { return run.GetRunId() == before })+1:]
		}
		size := min(len(runs), int(cmp.Or(r.GetPageSize(), 50)))
		return &leapmuxv1.ListAutomationRunsResponse{Runs: runs[:size], HasMore: size < len(runs)}, nil
	case *leapmuxv1.RunAutomationRequest:
		return &leapmuxv1.RunAutomationResponse{Run: &leapmuxv1.AutomationRun{RunId: r.GetRequestId(), AutomationId: r.GetAutomationId(), Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING}}, nil
	case *leapmuxv1.StopAutomationRunRequest:
		for _, runs := range f.runs {
			for _, run := range runs {
				if run.GetRunId() == r.GetRunId() {
					stopped := proto.CloneOf(run)
					if stopped.GetEndedAt() == nil {
						stopped.Status = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STOPPED
					}
					return &leapmuxv1.StopAutomationRunResponse{Run: stopped}, nil
				}
			}
		}
		return nil, &titleFailure{codes.NotFound, "This run does not exist any more."}
	case *leapmuxv1.ChangeAutomationStateRequest:
		return &leapmuxv1.ChangeAutomationStateResponse{Changed: 1}, nil
	case *leapmuxv1.RetryAutomationEventRequest:
		return &leapmuxv1.RetryAutomationEventResponse{}, nil
	case *leapmuxv1.SetAutomationNoticeRequest:
		return &leapmuxv1.SetAutomationNoticeResponse{}, nil
	case *leapmuxv1.GetAutomationSettingsRequest:
		return &leapmuxv1.GetAutomationSettingsResponse{Settings: f.settings}, nil
	case *leapmuxv1.SetAutomationSettingsRequest:
		return &leapmuxv1.SetAutomationSettingsResponse{}, nil
	default:
		return nil, &titleFailure{codes.Unimplemented, "the fake machine does not know this call"}
	}
}

// save stores a spec as the machine does: it checks nothing, and it fills in the zone and the IDs of the events.
func (f *fakeAutomations) save(r *leapmuxv1.SaveAutomationRequest) *leapmuxv1.SaveAutomationResponse {
	spec := proto.CloneOf(r.GetSpec())
	known := f.find(r.GetAutomationId())
	automationfile.KeepEventIDs(spec, known.GetSpec())
	for i, event := range spec.GetEvents() {
		if event.GetEventId() == "" {
			event.EventId = fullTestID("event" + string(rune('a'+i)))
		}
		if schedule := event.GetTime(); schedule != nil && schedule.GetTimeZone() == "" {
			schedule.TimeZone = "Asia/Seoul"
		}
	}
	if known == nil {
		known = testAutomation(r.GetAutomationId(), spec)
		known.Automation.Revision = 1
		f.automations = append(f.automations, known)
	} else if !proto.Equal(known.GetSpec(), spec) {
		next := testAutomation(r.GetAutomationId(), spec)
		next.Automation.Revision = known.GetAutomation().GetRevision() + 1
		known.Automation, known.Spec, known.File = next.Automation, next.Spec, next.File
	}
	return &leapmuxv1.SaveAutomationResponse{Automation: known.GetAutomation()}
}

// automationTestTime is a Monday, 08:00 in Seoul.
var automationTestTime = time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC)

func atTestTime(after time.Duration) *timestamppb.Timestamp {
	return timestamppb.New(automationTestTime.Add(after))
}

// testAutomation is an Automation with a spec, as its machine answers GetAutomation.
func testAutomation(id string, spec *leapmuxv1.AutomationSpec) *leapmuxv1.GetAutomationResponse {
	level := &leapmuxv1.Automation{
		AutomationId: id, WorkspaceId: fullTestID("ws-" + id[:4]), Revision: 4, Name: spec.GetName(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		PermissionPreset: spec.GetLaunch().GetPermissionPreset(), CreatedAt: atTestTime(-time.Hour), UpdatedAt: atTestTime(0),
	}
	for _, event := range spec.GetEvents() {
		state := &leapmuxv1.AutomationEventState{EventId: event.GetEventId(), Title: automation.EventTitle(event), NextDueAt: atTestTime(time.Hour)}
		if check := event.GetCheck(); check != nil {
			state.Kind = &leapmuxv1.AutomationEventState_Check{Check: &leapmuxv1.AutomationCheckState{CommandStart: check.GetCommand(), CommandBytes: uint32(len(check.GetCommand())), IntervalSeconds: check.GetIntervalSeconds()}}
			state.NextDueAt = atTestTime(5 * time.Minute)
		} else {
			state.Kind = &leapmuxv1.AutomationEventState_Time{Time: event.GetTime()}
		}
		level.Events = append(level.Events, state)
	}
	if condition := spec.GetOnlyIf(); condition != nil {
		level.Condition = &leapmuxv1.AutomationConditionState{CommandStart: condition.GetCommand(), CommandBytes: uint32(len(condition.GetCommand()))}
	}
	file, err := automationfile.Write(spec, "mac-mini", func(string) string { return "" })
	if err != nil {
		panic(err)
	}
	return &leapmuxv1.GetAutomationResponse{Automation: level, Spec: spec, File: file}
}

const (
	diskCheckTitle = "The disk is more than 90 % full"
	diskCommand    = "df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 \" is \" $5 \" full\"; exit 1 }'"
)

var (
	watchID     = fullTestID("3kf82m1q")
	watchTimeID = fullTestID("4tm2event")
	watchDiskID = fullTestID("8dk3event")
)

// watchSpec is an Automation with a time, a check, and a condition.
func watchSpec() *leapmuxv1.AutomationSpec {
	return &leapmuxv1.AutomationSpec{
		Name: "Watch payments-api", Instruction: "Find the cause, and open a pull request with the fix.\n", RunLimitMs: 7200000,
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Options: map[string]string{"model": "opus"},
			PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, WorkingDir: "~/src/payments-api",
			GitSetup: &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: "automation/watch", BaseBranch: "origin/main"}}},
		},
		Events: []*leapmuxv1.AutomationEvent{
			{EventId: watchTimeID, Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "weekdays 09:00", TimeZone: "Asia/Seoul", RunAfterAbsence: true, RandomDelaySeconds: 900}}},
			{EventId: watchDiskID, Title: diskCheckTitle, Kind: &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{Shell: "zsh", Command: diskCommand, IntervalSeconds: 300}}},
		},
		OnlyIf: &leapmuxv1.AutomationCondition{Shell: "bash", Command: "git diff --quiet origin/main -- infra"},
	}
}

func byAgentCodex() *leapmuxv1.AgentActor {
	return &leapmuxv1.AgentActor{AgentId: "agent-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Title: "Fix the retry"}
}

// startAutomations serves machines to a command outside a tab. The names of the machines are their IDs without "worker-".
func startAutomations(t *testing.T, machines map[string]*fakeAutomations, workers ...*leapmuxv1.Worker) *hubChannelHarness {
	t.Helper()
	hub := &recordingHub{workers: workers, workspaces: []*leapmuxv1.Workspace{{Id: ciWorkspace, CreatedBy: hubChannelUser}}, titles: map[string]string{ciWorkspace: "CI"}, layout: &leapmuxv1.LayoutStateSnapshot{}}
	harness := startHubChannelHarness(t, hub, nil)
	harness.perWorker = map[string]controlipc.LocalDispatcher{}
	for workerID, machine := range machines {
		harness.perWorker[workerID] = machine
	}
	t.Setenv("LEAPMUX_HUB", harness.url)
	return harness
}

// startOneMachine serves the machine mac-mini with some Automations.
func startOneMachine(t *testing.T, automations ...*leapmuxv1.GetAutomationResponse) (*fakeAutomations, *hubChannelHarness) {
	t.Helper()
	machine := &fakeAutomations{name: "mac-mini", automations: automations, runs: map[string][]*leapmuxv1.AutomationRun{}}
	return machine, startAutomations(t, map[string]*fakeAutomations{"worker-A": machine}, onlineWorkers("worker-A")...)
}

// startAutomationTab serves a machine to a process in the tab of an agent.
func startAutomationTab(t *testing.T, machine *fakeAutomations) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{workers: onlineWorkers("worker-A")}, machine)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")
}

const (
	callGetAutomation    = leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure
	callListVersions     = leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure
	callSaveAutomation   = leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure
	callChangeState      = leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure
	callRestore          = leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure
	callRunAutomation    = leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure
	callStopRun          = leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure
	callRetryEvent       = leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure
	callListRuns         = leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure
	callTestCommand      = leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure
	callSetNotice        = leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure
	callSetSettings      = leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure
	callPreviewTime      = leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure
	callListAutomations  = leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure
	callGetWorkerInfo    = leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure
	callAutomationConfig = leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure
)
