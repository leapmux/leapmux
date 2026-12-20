package agent_test

import (
	"context"
	"reflect"
	"testing"

	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

type resumeRecorder struct {
	calls []string
}

func (r *resumeRecorder) record(method string) { r.calls = append(r.calls, method) }

func (r *resumeRecorder) OutputQueue() *agent.OutputQueue { r.record("OutputQueue"); return nil }
func (r *resumeRecorder) CaptureSteerReport(count int, outcome agent.SteerOutcome) func() error {
	r.record("CaptureSteerReport")
	return func() error { return assert.AnError }
}
func (r *resumeRecorder) CaptureSteerResolution(resolution agent.SteerResolution) func() error {
	r.record("CaptureSteerResolution")
	return func() error { return assert.AnError }
}
func (r *resumeRecorder) CaptureBackgroundTaskExit(stopped bool) func() error {
	r.record("CaptureBackgroundTaskExit")
	return func() error { return assert.AnError }
}
func (r *resumeRecorder) CaptureBackgroundTaskStartFailure() func() error {
	r.record("CaptureBackgroundTaskStartFailure")
	return func() error { return assert.AnError }
}
func (r *resumeRecorder) ReportSteersEchoed(count int)    { r.record("ReportSteersEchoed") }
func (r *resumeRecorder) ReportSteersDropped(count int)   { r.record("ReportSteersDropped") }
func (r *resumeRecorder) ReportSteersUncertain(count int) { r.record("ReportSteersUncertain") }
func (r *resumeRecorder) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	r.record("ReserveTranscriptOutput")
	return nil, assert.AnError
}
func (r *resumeRecorder) ValidateTranscriptOutput(ticket *agent.OutputTicket) error {
	r.record("ValidateTranscriptOutput")
	return assert.AnError
}
func (r *resumeRecorder) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	r.record("PersistWorkerNotification")
	return false, assert.AnError
}
func (r *resumeRecorder) CaptureMessage(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	r.record("CaptureMessage")
	return content
}
func (r *resumeRecorder) TranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	r.record("TranscriptScopeFor")
	return nil, assert.AnError
}
func (r *resumeRecorder) HistoricalTranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	r.record("HistoricalTranscriptScopeFor")
	return nil, assert.AnError
}
func (r *resumeRecorder) ReadMessageByIdempotencyKey(sessionID, idempotencyKey string) (*agent.StoredMessage, error) {
	r.record("ReadMessageByIdempotencyKey")
	return nil, assert.AnError
}
func (r *resumeRecorder) RetractMessagesByIdempotencyKey(captured agent.MessageContent, keys []string) error {
	r.record("RetractMessagesByIdempotencyKey")
	return assert.AnError
}
func (r *resumeRecorder) IsMessageRetracted(captured agent.MessageContent, key string) (bool, error) {
	r.record("IsMessageRetracted")
	return false, assert.AnError
}
func (r *resumeRecorder) ReadToolRequest(spanID string) (*agent.StoredMessage, error) {
	r.record("ReadToolRequest")
	return nil, assert.AnError
}
func (r *resumeRecorder) ReadToolResult(spanID string) (*agent.StoredMessage, error) {
	r.record("ReadToolResult")
	return nil, assert.AnError
}
func (r *resumeRecorder) ReadToolResultBySeq(seq int64) (*agent.StoredMessage, error) {
	r.record("ReadToolResultBySeq")
	return nil, assert.AnError
}
func (r *resumeRecorder) ReadToolResultForSession(spanID, sessionID string) (*agent.StoredMessage, error) {
	r.record("ReadToolResultForSession")
	return nil, assert.AnError
}
func (r *resumeRecorder) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	r.record("PersistMessage")
	return assert.AnError
}
func (r *resumeRecorder) EnrichMessage(change agent.MessageEnrichment) (bool, error) {
	r.record("EnrichMessage")
	return false, assert.AnError
}
func (r *resumeRecorder) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (broadcast bool, err error) {
	r.record("PersistNotification")
	return false, assert.AnError
}
func (r *resumeRecorder) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	r.record("PersistTurnEnd")
	return assert.AnError
}
func (r *resumeRecorder) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	r.record("PersistTurnEndUnpublished")
	return assert.AnError
}
func (r *resumeRecorder) BindNativeInputTurn(receipt agent.NativeInputReceipt, nativeTurnID string) error {
	r.record("BindNativeInputTurn")
	return assert.AnError
}
func (r *resumeRecorder) RetireNativeInputTurn(receipt agent.NativeInputReceipt, outcome leapmuxv1.AgentInputTurnOutcome) error {
	r.record("RetireNativeInputTurn")
	return assert.AnError
}
func (r *resumeRecorder) PublishNativeReplyTurn(turn agent.NativeReplyTurn) error {
	r.record("PublishNativeReplyTurn")
	return assert.AnError
}
func (r *resumeRecorder) SetNativeControlInputs(control agent.NativeControlInputs) error {
	r.record("SetNativeControlInputs")
	return assert.AnError
}
func (r *resumeRecorder) SetTurnState(state agent.TurnState, seq uint64) { r.record("SetTurnState") }
func (r *resumeRecorder) RequeueDroppedInput(dropped agent.SteerRequest) error {
	r.record("RequeueDroppedInput")
	return assert.AnError
}
func (r *resumeRecorder) OpenSpan(spanID string, parentSpanID string) { r.record("OpenSpan") }
func (r *resumeRecorder) CloseSpan(spanID string)                     { r.record("CloseSpan") }
func (r *resumeRecorder) ResetSpans()                                 { r.record("ResetSpans") }
func (r *resumeRecorder) SetSpanType(spanID, spanType string)         { r.record("SetSpanType") }
func (r *resumeRecorder) GetSpanType(spanID string) string            { r.record("GetSpanType"); return "" }
func (r *resumeRecorder) ReserveSpanColor(spanID, parentSpanID string) int32 {
	r.record("ReserveSpanColor")
	return 0
}
func (r *resumeRecorder) ReportProgress(update agent.ProgressUpdate) { r.record("ReportProgress") }
func (r *resumeRecorder) PublishControlRequest(request agent.ControlRequest) error {
	r.record("PublishControlRequest")
	return assert.AnError
}
func (r *resumeRecorder) CancelControlRequest(requestID string) { r.record("CancelControlRequest") }
func (r *resumeRecorder) CancelControlRequestInstance(requestID, instanceID string) {
	r.record("CancelControlRequestInstance")
}
func (r *resumeRecorder) SessionObservationWriterFor(captured agent.CapturedTranscript) (agent.CapturedSessionObservationWriter, error) {
	r.record("SessionObservationWriterFor")
	return nil, assert.AnError
}
func (r *resumeRecorder) MessageSessionID() string          { r.record("MessageSessionID"); return "" }
func (r *resumeRecorder) UpdateSessionID(sessionID string)  { r.record("UpdateSessionID") }
func (r *resumeRecorder) UpdateSessionHandle(handle string) { r.record("UpdateSessionHandle") }
func (r *resumeRecorder) BindChildSessionID(sessionID string) error {
	r.record("BindChildSessionID")
	return assert.AnError
}
func (r *resumeRecorder) AdoptNativeSession(sessionID string) { r.record("AdoptNativeSession") }
func (r *resumeRecorder) UpdatePermissionMode(mode string)    { r.record("UpdatePermissionMode") }
func (r *resumeRecorder) NotifyPermissionModeChanged(oldMode, newMode string) {
	r.record("NotifyPermissionModeChanged")
}
func (r *resumeRecorder) PersistSettingsRefresh(refresh optionmap.Map) {
	r.record("PersistSettingsRefresh")
}
func (r *resumeRecorder) BroadcastStatusActive(sessionID string) { r.record("BroadcastStatusActive") }
func (r *resumeRecorder) BroadcastSessionInfo(info map[string]interface{}) {
	r.record("BroadcastSessionInfo")
}
func (r *resumeRecorder) PublishInputProcessState() { r.record("PublishInputProcessState") }
func (r *resumeRecorder) PersistLeapMuxNotification(content map[string]interface{}) {
	r.record("PersistLeapMuxNotification")
}
func (r *resumeRecorder) PersistSubagentReport(write agent.SubagentReportWrite) (stored bool, err error) {
	r.record("PersistSubagentReport")
	return false, assert.AnError
}
func (r *resumeRecorder) PersistChildSubagentReport(write agent.ChildSubagentReportWrite) (stored bool, err error) {
	r.record("PersistChildSubagentReport")
	return false, assert.AnError
}
func (r *resumeRecorder) PlanWriterFor(captured agent.CapturedTranscript) (agent.CapturedPlanWriter, error) {
	r.record("PlanWriterFor")
	return nil, assert.AnError
}
func (r *resumeRecorder) StorePlanModeToolUse(toolUseID, targetMode string) {
	r.record("StorePlanModeToolUse")
}
func (r *resumeRecorder) LoadAndDeletePlanModeToolUse(toolUseID string) (targetMode string, ok bool) {
	r.record("LoadAndDeletePlanModeToolUse")
	return "", false
}
func (r *resumeRecorder) UpdatePlan(content []byte, compression leapmuxv1.ContentCompression, title string) {
	r.record("UpdatePlan")
}
func (r *resumeRecorder) PrepareTodoSnapshot(captured agent.CapturedTranscript, items []todoevents.Item) (agent.CapturedTodoSnapshot, error) {
	r.record("PrepareTodoSnapshot")
	return nil, assert.AnError
}
func (r *resumeRecorder) UpsertGoal(update agent.GoalUpdate) { r.record("UpsertGoal") }
func (r *resumeRecorder) UpdateGoalStatus(expected, status agent.GoalStatus) {
	r.record("UpdateGoalStatus")
}
func (r *resumeRecorder) ClearGoal(snapshot bool)  { r.record("ClearGoal") }
func (r *resumeRecorder) PublishGoalCapabilities() { r.record("PublishGoalCapabilities") }
func (r *resumeRecorder) GoalWriterFor(captured agent.CapturedTranscript) (agent.CapturedGoalWriter, error) {
	r.record("GoalWriterFor")
	return nil, assert.AnError
}
func (r *resumeRecorder) CaptureAutoRetry() agent.AutoRetryWriter {
	r.record("CaptureAutoRetry")
	return nil
}
func (r *resumeRecorder) AcquireChildSink(childAgentID string) agent.ChildSinkLease {
	r.record("AcquireChildSink")
	return agent.ChildSinkLease{}
}
func (r *resumeRecorder) AcquireChildStateSink(childAgentID string) agent.ChildSinkLease {
	r.record("AcquireChildStateSink")
	return agent.ChildSinkLease{}
}
func (r *resumeRecorder) EnsureChildAgent(spec agent.ChildAgentSpec) (childAgentID string, err error) {
	r.record("EnsureChildAgent")
	return "", assert.AnError
}
func (r *resumeRecorder) ChildSpawnSpan(childAgentID string) (spawnSpanID string, err error) {
	r.record("ChildSpawnSpan")
	return "", assert.AnError
}
func (r *resumeRecorder) ChildSink(childAgentID string) agent.ProviderServices {
	r.record("ChildSink")
	return nil
}
func (r *resumeRecorder) PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span agent.SpanInfo) error {
	r.record("PersistChildMessage")
	return assert.AnError
}
func (r *resumeRecorder) PersistChildTurnEnd(childAgentID string, content agent.MessageContent, span agent.SpanInfo) error {
	r.record("PersistChildTurnEnd")
	return assert.AnError
}
func (r *resumeRecorder) PersistChildPrompt(childAgentID, prompt string) error {
	r.record("PersistChildPrompt")
	return assert.AnError
}
func (r *resumeRecorder) PersistChildUserMessage(childAgentID, text string) error {
	r.record("PersistChildUserMessage")
	return assert.AnError
}
func (r *resumeRecorder) CleanupChildAgent(childAgentID string) { r.record("CleanupChildAgent") }
func (r *resumeRecorder) UpsertBackgroundTask(task bgtask.Upsert) error {
	r.record("UpsertBackgroundTask")
	return assert.AnError
}
func (r *resumeRecorder) UpdateBackgroundTaskDescription(rowKey, description string) error {
	r.record("UpdateBackgroundTaskDescription")
	return assert.AnError
}
func (r *resumeRecorder) UpdateBackgroundTaskStatus(rowKey string, status bgtask.Status, activeForm string) error {
	r.record("UpdateBackgroundTaskStatus")
	return assert.AnError
}
func (r *resumeRecorder) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	r.record("CloseBackgroundTask")
	return assert.AnError
}
func (r *resumeRecorder) RenameBackgroundTask(oldKey, newKey string) error {
	r.record("RenameBackgroundTask")
	return assert.AnError
}
func (r *resumeRecorder) LookupBackgroundTask(rowKey string) (childAgentID string, status bgtask.Status, ok bool, err error) {
	r.record("LookupBackgroundTask")
	return "", 0, false, assert.AnError
}
func (r *resumeRecorder) LookupChildIdentity(identity bgtask.RowIdentity) (agent.ChildIdentity, bool, error) {
	r.record("LookupChildIdentity")
	return agent.ChildIdentity{}, false, assert.AnError
}
func (r *resumeRecorder) ReviveBackgroundTask(rowKey string) error {
	r.record("ReviveBackgroundTask")
	return assert.AnError
}
func (r *resumeRecorder) LookupBackgroundTaskGroupLabel(groupKey string) (label string, ok bool, err error) {
	r.record("LookupBackgroundTaskGroupLabel")
	return "", false, assert.AnError
}
func (r *resumeRecorder) RelabelBackgroundTaskGroup(groupKey, label string) error {
	r.record("RelabelBackgroundTaskGroup")
	return assert.AnError
}
func (r *resumeRecorder) ListBackgroundTaskGroupRowKeys(groupKey string) ([]string, error) {
	r.record("ListBackgroundTaskGroupRowKeys")
	return nil, assert.AnError
}
func (r *resumeRecorder) ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte) {
	r.record("ScheduleUsageLimitRetry")
}
func (r *resumeRecorder) ScheduleServerErrorRetry(sourcePayload []byte) {
	r.record("ScheduleServerErrorRetry")
}
func (r *resumeRecorder) CancelUsageLimitRetry(match agent.UsageLimitMatch) {
	r.record("CancelUsageLimitRetry")
}
func (r *resumeRecorder) CancelServerErrorRetry() { r.record("CancelServerErrorRetry") }
func (r *resumeRecorder) PersistPreparedMessage(source leapmuxv1.MessageSource, template agent.MessageContent, span agent.SpanInfo, prepare func() []byte) error {
	r.record("PersistPreparedMessage")
	return assert.AnError
}

// Exercise every facet against a private destination. Calls through a
// rejected candidate must never reach even a read on the original sink.
func TestResumeServicesCoverage(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"pending", "rejected", "admitted"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			recorder := &resumeRecorder{}
			registry, err := agent.NewRegistry()
			require.NoError(t, err)
			manager := agent.NewManager(registry, nil)
			var decision *agent.ResumeOutput
			decision = agent.NewResumeOutput("session", "session", func(agent.ResumeProof) error { return decision.CommitIfPending(func() error { return nil }) }, nil)
			var services agent.ProviderServices
			_, err = manager.StartAgentWith(t.Context(), agent.Options{AgentID: "resume", WorkingDir: t.TempDir(), ResumeOutput: decision}, agent.NewProviderServices(recorder), func(_ context.Context, _ agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				services = sink
				if state == "admitted" {
					require.NoError(t, decision.Confirm(agent.ResumeProof{ExpectedID: "session", ObservedID: "session"}))
				}
				if state == "rejected" {
					decision.Reject(assert.AnError)
				}
				facets := reflect.TypeFor[agent.ServiceFacets]()
				for i := range facets.NumMethod() {
					method := facets.Method(i)
					invoke := reflect.ValueOf(services).MethodByName(method.Name)
					args := make([]reflect.Value, invoke.Type().NumIn())
					for index := range args {
						args[index] = reflect.Zero(invoke.Type().In(index))
					}
					recorder.calls = nil
					if invoke.Type().IsVariadic() {
						invoke.CallSlice(args)
					} else {
						invoke.Call(args)
					}
					if state == "admitted" || method.Name == "OutputQueue" {
						assert.Equal(t, []string{method.Name}, recorder.calls)
					} else {
						assert.Empty(t, recorder.calls, method.Name)
					}
				}
				recorder.calls = nil
				err := agent.PersistPreparedMessage(sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte("{}")}, agent.SpanInfo{}, func() []byte { t.Fatal("unexpected preparation"); return nil })
				if state == "admitted" {
					assert.ErrorIs(t, err, assert.AnError)
					assert.Equal(t, []string{"PersistPreparedMessage"}, recorder.calls)
				} else {
					assert.ErrorIs(t, err, agent.ErrResumeUnverified)
					assert.Empty(t, recorder.calls)
				}
				return nil, assert.AnError
			})
			require.Error(t, err)
			require.NotNil(t, services)
		})
	}
}
