package agent_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type resumeRecorder struct {
	spanID, sessionID string
	queue             *agent.OutputQueue
	writes            []agent.OutputWrite
	calls             []string
	capturedMessage   agent.MessageContent
	capturedSpan      agent.SpanInfo
	steerCount        int
	steerOutcome      agent.SteerOutcome
	retired           bool
	preparedSource    leapmuxv1.MessageSource
	preparedPayload   []byte
	childID           string
	retryPayload      []byte
}

func (r *resumeRecorder) record(method string) { r.calls = append(r.calls, method) }

func (r *resumeRecorder) OutputQueue() *agent.OutputQueue { r.record("OutputQueue"); return nil }
func (r *resumeRecorder) CaptureSteerReport(count int, outcome agent.SteerOutcome) func() error {
	r.record("CaptureSteerReport")
	r.steerCount, r.steerOutcome = count, outcome
	return func() error {
		if r.retired {
			r.record("historical steer")
		}
		return assert.AnError
	}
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
	r.queue, r.writes = queue, writes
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
	r.capturedMessage, r.capturedSpan = content, span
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
	r.spanID, r.sessionID = spanID, sessionID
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
func (r *resumeRecorder) ReleaseSpanRail(spanID string)               { r.record("ReleaseSpanRail") }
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
func (r *resumeRecorder) NoteEarlierCompaction()            { r.record("NoteEarlierCompaction") }
func (r *resumeRecorder) NoteMemoryBlocksLost()             { r.record("NoteMemoryBlocksLost") }
func (r *resumeRecorder) UpdateSessionHandle(handle string) { r.record("UpdateSessionHandle") }
func (r *resumeRecorder) BindChildSessionID(sessionID string) error {
	r.record("BindChildSessionID")
	return assert.AnError
}
func (r *resumeRecorder) NoteUntrustedFolder(path string, configuration []string) {
	r.record("NoteUntrustedFolder")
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
func (r *resumeRecorder) BroadcastSessionInfo(info map[string]any) {
	r.record("BroadcastSessionInfo")
}
func (r *resumeRecorder) PublishInputProcessState() { r.record("PublishInputProcessState") }
func (r *resumeRecorder) NotifyCommandsChanged([]agent.CommandEntry) {
	r.record("NotifyCommandsChanged")
}
func (r *resumeRecorder) PersistLeapMuxNotification(content map[string]any) {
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
	return r
}
func (r *resumeRecorder) AcquireChildSink(childAgentID string) agent.ChildSinkLease {
	r.record("AcquireChildSink")
	r.childID = childAgentID
	return agent.ChildSinkLease{
		Sink:           agent.NewProviderServices(r),
		CaptureMessage: r.CaptureMessage,
		Cleanup: func() bool {
			r.record("cleanup child")
			return true
		},
	}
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
	r.retryPayload = sourcePayload
}
func (r *resumeRecorder) CancelUsageLimitRetry(match agent.UsageLimitMatch) {
	r.record("CancelUsageLimitRetry")
}
func (r *resumeRecorder) CancelServerErrorRetry() { r.record("CancelServerErrorRetry") }
func (r *resumeRecorder) RecordUsage(agent.UsageRecord) {
	r.record("RecordUsage")
}
func (r *resumeRecorder) RecordUsageAccount(agent.UsageAccountInfo) {
	r.record("RecordUsageAccount")
}
func (r *resumeRecorder) RecordUsageQuota(string, []agent.UsageQuotaObservation) {
	r.record("RecordUsageQuota")
}
func (r *resumeRecorder) PersistPreparedMessage(source leapmuxv1.MessageSource, template agent.MessageContent, span agent.SpanInfo, prepare func() []byte) error {
	r.record("PersistPreparedMessage")
	r.preparedSource, r.capturedMessage, r.capturedSpan = source, template, span
	if prepare != nil {
		r.preparedPayload = prepare()
	}
	return assert.AnError
}

// Exercise every facet against a private destination. An effect that rejects
// one decision cannot hide an unauthorized call to another pending effect.
func TestResumeServicesCoverage(t *testing.T) {
	t.Parallel()
	registry, err := agent.NewRegistry()
	require.NoError(t, err)
	manager := agent.NewManager(registry, nil)
	dir := t.TempDir()
	start := func(t *testing.T, recorder *resumeRecorder, state string, exercise func(agent.ProviderServices, *agent.ResumeOutput)) {
		t.Helper()
		var decision *agent.ResumeOutput
		decision = agent.NewResumeOutput("session", "session", func(agent.ResumeProof) error {
			return decision.CommitIfPending(func() error { return nil })
		}, nil)
		_, err := manager.StartAgentWith(t.Context(), agent.Options{AgentID: "resume", WorkingDir: dir, ResumeOutput: decision},
			agent.NewProviderServices(recorder), func(_ context.Context, _ agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				switch state {
				case "admitted":
					require.NoError(t, decision.Confirm(agent.ResumeProof{ExpectedID: "session", ObservedID: "session"}))
				case "rejected":
					decision.Reject(assert.AnError)
				}
				exercise(sink, decision)
				return nil, assert.AnError
			})
		require.ErrorIs(t, err, assert.AnError)
	}
	t.Run("admitted argument order", func(t *testing.T) {
		recorder := &resumeRecorder{}
		start(t, recorder, "admitted", func(sink agent.ProviderServices, _ *agent.ResumeOutput) {
			_, err := sink.ReadToolResultForSession("tool-span", "saved-session")
			require.ErrorIs(t, err, assert.AnError)
			assert.Equal(t, "tool-span", recorder.spanID)
			assert.Equal(t, "saved-session", recorder.sessionID)
			queue := &agent.OutputQueue{}
			writes := []agent.OutputWrite{{ScopeID: "first", RetainedBytes: 7}, {ScopeID: "second", RetainedBytes: 12}}
			_, err = sink.ReserveTranscriptOutput(queue, writes...)
			require.ErrorIs(t, err, assert.AnError)
			assert.Same(t, queue, recorder.queue)
			assert.Equal(t, writes, recorder.writes)
		})
	})
	facets := reflect.TypeFor[agent.ServiceFacets]()
	for _, state := range []string{"pending", "rejected", "admitted"} {
		t.Run(state, func(t *testing.T) {
			for method := range facets.Methods() {
				t.Run(method.Name, func(t *testing.T) {
					recorder := &resumeRecorder{}
					start(t, recorder, state, func(sink agent.ProviderServices, _ *agent.ResumeOutput) {
						invoke := reflect.ValueOf(sink).MethodByName(method.Name)
						args := make([]reflect.Value, invoke.Type().NumIn())
						for index := range args {
							args[index] = reflect.Zero(invoke.Type().In(index))
						}
						call := func(receiver reflect.Value) []reflect.Value {
							if receiver.Type().IsVariadic() {
								return receiver.CallSlice(args)
							}
							return receiver.Call(args)
						}
						results := call(invoke)
						if state == "admitted" || method.Name == "OutputQueue" {
							assert.Equal(t, []string{method.Name}, recorder.calls)
							baseline := &resumeRecorder{}
							directResults := call(reflect.ValueOf(baseline).MethodByName(method.Name))
							for i, want := range directResults {
								// The separate launch tests call the returned writers.
								if want.Kind() != reflect.Func && want.Type() != reflect.TypeFor[agent.ChildSinkLease]() &&
									want.Type() != reflect.TypeFor[agent.AutoRetryWriter]() {
									assert.Equal(t, want.Interface(), results[i].Interface())
								}
							}
						} else {
							assert.Empty(t, recorder.calls)
						}
					})
				})
			}
			t.Run("prepared message", func(t *testing.T) {
				recorder := &resumeRecorder{}
				start(t, recorder, state, func(sink agent.ProviderServices, _ *agent.ResumeOutput) {
					err := agent.PersistPreparedMessage(sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte("{}")}, agent.SpanInfo{}, func() []byte { return []byte("prepared") })
					if state == "admitted" {
						assert.ErrorIs(t, err, assert.AnError)
						assert.Equal(t, []string{"PersistPreparedMessage"}, recorder.calls)
						assert.Equal(t, []byte("prepared"), recorder.preparedPayload)
					} else {
						assert.ErrorIs(t, err, agent.ErrResumeUnverified)
						assert.Empty(t, recorder.calls)
					}
				})
			})
		})
	}
	t.Run("pending child lease stays inert", func(t *testing.T) {
		recorder := &resumeRecorder{}
		start(t, recorder, "pending", func(sink agent.ProviderServices, decision *agent.ResumeOutput) {
			lease := agent.NewOrderedProviderServices(&agent.OutputQueue{}, sink).AcquireChildSink("unsupported child")
			require.NotNil(t, lease.Sink)
			content := agent.MessageContent{Original: []byte(`{"text":"candidate child output"}`)}
			captured := lease.CaptureMessage(content, agent.SpanInfo{SpanID: "candidate"})
			require.ErrorIs(t, decision.Confirm(agent.ResumeProof{ExpectedID: "session", ObservedID: "session"}), agent.ErrResumeUnverified)
			_ = lease.Sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, captured, agent.SpanInfo{})
			lease.Cleanup()
			assert.Empty(t, recorder.calls)
		})
	})
	for _, direct := range []bool{false, true} {
		for _, state := range []string{"pending", "admitted"} {
			recorder := &resumeRecorder{}
			start(t, recorder, state, func(sink agent.ProviderServices, decision *agent.ResumeOutput) {
				queue := &agent.OutputQueue{}
				sink = agent.NewOrderedProviderServices(queue, sink)
				if direct {
					sink = agent.DirectProviderServices(sink)
				}
				const count = 3
				const outcome = agent.SteerOutcomeUncertain
				got := sink.CaptureSteerReport(count, outcome)
				if state == "pending" {
					decision.Reject(assert.AnError)
					assert.ErrorIs(t, got(), agent.ErrResumeUnverified)
					assert.Empty(t, recorder.calls)
					assert.False(t, queue.HasPending())
					return
				}
				content := agent.MessageContent{Original: []byte(`{"message":"kept"}`), AgentSessionID: "session", IdempotencyKey: "receipt"}
				span := agent.SpanInfo{SpanID: "tool", Opening: true}
				assert.Equal(t, content, sink.CaptureMessage(content, span))
				assert.Equal(t, content, recorder.capturedMessage)
				assert.Equal(t, span, recorder.capturedSpan)
				assert.Equal(t, count, recorder.steerCount)
				assert.Equal(t, outcome, recorder.steerOutcome)
				recorder.retired = true
				decision.Reject(assert.AnError)
				assert.ErrorIs(t, got(), assert.AnError)
				assert.Equal(t, []string{"CaptureSteerReport", "CaptureMessage", "historical steer"}, recorder.calls)

				source := leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
				prepared := []byte(`{"text":"prepared"}`)
				assert.ErrorIs(t, agent.PersistPreparedMessage(sink, source, content, span, func() []byte { return prepared }), assert.AnError)
				assert.Equal(t, source, recorder.preparedSource)
				assert.Equal(t, content, recorder.capturedMessage)
				assert.Equal(t, span, recorder.capturedSpan)
				assert.Equal(t, prepared, recorder.preparedPayload)

				lease := sink.AcquireChildSink("native-child")
				require.NotNil(t, lease.Sink)
				assert.Equal(t, "native-child", recorder.childID)
				assert.Equal(t, content, lease.CaptureMessage(content, span))
				assert.True(t, lease.Cleanup())
				assert.Equal(t, "cleanup child", recorder.calls[len(recorder.calls)-1])

				retry := sink.CaptureAutoRetry()
				require.NotNil(t, retry)
				retry.ScheduleServerErrorRetry([]byte("native error"))
				assert.Equal(t, []byte("native error"), recorder.retryPayload)

				captured := agent.CaptureTranscript(sink, content, span)
				_, err := sink.PlanWriterFor(captured)
				assert.ErrorIs(t, err, assert.AnError)
				_, err = sink.GoalWriterFor(captured)
				assert.ErrorIs(t, err, assert.AnError)
				_, err = sink.SessionObservationWriterFor(captured)
				assert.ErrorIs(t, err, assert.AnError)
				_, err = sink.PrepareTodoSnapshot(captured, []todoevents.Item{{ID: "todo", Content: "saved", Status: todoevents.StatusPending}})
				assert.ErrorIs(t, err, assert.AnError)
			})
		}
	}
}

func TestResumeOutputCannotCommitAfterRegistrationEnds(t *testing.T) {
	t.Parallel()
	for _, replace := range []bool{false, true} {
		name := "manager closes"
		if replace {
			name = "registration replaced"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			registry, err := agent.NewRegistry()
			require.NoError(t, err)
			manager := agent.NewManager(registry, nil)
			const id = "resume"
			t.Cleanup(func() { manager.StopAndWaitAgent(id) })
			entered, resume := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(resume) })
			defer unblock()
			writes := 0
			var decision *agent.ResumeOutput
			decision = agent.NewResumeOutput("thread", "thread", func(agent.ResumeProof) error {
				close(entered)
				<-resume
				return decision.CommitIfPending(func() error { writes++; return nil })
			}, nil)
			decision.AwaitFirstInput()
			decision.OnDeferredSettings(func(map[string]string, []*leapmuxv1.AvailableOptionGroup) error { return nil })
			opts := agent.Options{AgentID: id, WorkingDir: t.TempDir(), ResumeOutput: decision}
			start := func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				return agenttest.NewRunningAgent(id), nil
			}
			_, err = manager.StartAgentWith(t.Context(), opts, agenttest.Nop(), start)
			require.NoError(t, err)
			result := make(chan error, 1)
			go func() { result <- decision.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"}) }()
			testutil.Receive(t, entered, "proof before commit")
			if replace {
				require.True(t, manager.StopAndWaitAgent(id))
				opts.ResumeOutput = nil
				_, err = manager.StartAgentWith(t.Context(), opts, agenttest.Nop(), start)
				require.NoError(t, err)
			} else {
				assert.Empty(t, manager.StopAll(time.Second))
			}
			testutil.Receive(t, decision.Settled(), "retired decision settles")
			unblock()
			require.ErrorIs(t, testutil.Receive(t, result, "late identity proof"), agent.ErrResumeUnverified)
			assert.False(t, decision.OutputAdmitted())
			assert.Zero(t, writes)
			assert.Equal(t, replace, manager.AgentAlive(id))
		})
	}
}
