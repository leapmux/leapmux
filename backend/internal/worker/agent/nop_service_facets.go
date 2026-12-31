package agent

import (
	"errors"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// NopServiceFacets is a zero-size no-op ServiceFacets base that side-effect-free
// sinks (such as ephemeral catalog probes and agenttest.Nop) can embed and
// selectively override.
//
// Recording test fakes (such as agenttest.Sink) must NOT embed NopServiceFacets
// so that adding a method to ServiceFacets stays a compile-time error on them.
type NopServiceFacets struct{}

var _ ServiceFacets = NopServiceFacets{}

func (NopServiceFacets) OutputQueue() *OutputQueue { return nil }
func (NopServiceFacets) CaptureSteerReport(int, SteerOutcome) func() error {
	return func() error { return nil }
}
func (NopServiceFacets) CaptureSteerResolution(SteerResolution) func() error {
	return func() error { return nil }
}
func (NopServiceFacets) CaptureBackgroundTaskExit(bool) func() error     { return nil }
func (NopServiceFacets) CaptureBackgroundTaskStartFailure() func() error { return nil }

func (NopServiceFacets) ReportSteersEchoed(int)    {}
func (NopServiceFacets) ReportSteersDropped(int)   {}
func (NopServiceFacets) ReportSteersUncertain(int) {}

func (NopServiceFacets) ReserveTranscriptOutput(queue *OutputQueue, writes ...OutputWrite) ([]*OutputTicket, error) {
	if queue == nil {
		return nil, errors.New("the transcript reservation has no output queue")
	}
	return queue.Append(writes...), nil
}
func (NopServiceFacets) ValidateTranscriptOutput(ticket *OutputTicket) error {
	return ValidateTranscriptOutputTicket(ticket)
}
func (NopServiceFacets) PersistWorkerNotification(MessageContent) (bool, error) { return false, nil }
func (NopServiceFacets) CaptureMessage(content MessageContent, _ SpanInfo) MessageContent {
	return content.Clone()
}
func (NopServiceFacets) TranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return nil, errors.New("the no-op sink has no captured transcript authority")
}
func (NopServiceFacets) HistoricalTranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return nil, errors.New("the no-op sink has no historical transcript authority")
}
func (NopServiceFacets) ReadMessageByIdempotencyKey(string, string) (*StoredMessage, error) {
	return nil, nil
}
func (NopServiceFacets) RetractMessagesByIdempotencyKey(MessageContent, []string) error { return nil }
func (NopServiceFacets) IsMessageRetracted(MessageContent, string) (bool, error)        { return false, nil }
func (NopServiceFacets) ReadToolRequest(string) (*StoredMessage, error)                 { return nil, nil }
func (NopServiceFacets) ReadToolResult(string) (*StoredMessage, error)                  { return nil, nil }
func (NopServiceFacets) ReadToolResultBySeq(int64) (*StoredMessage, error)              { return nil, nil }
func (NopServiceFacets) ReadToolResultForSession(string, string) (*StoredMessage, error) {
	return nil, nil
}
func (NopServiceFacets) PersistMessage(leapmuxv1.MessageSource, MessageContent, SpanInfo) error {
	return nil
}
func (NopServiceFacets) EnrichMessage(MessageEnrichment) (bool, error) { return false, nil }
func (NopServiceFacets) PersistNotification(leapmuxv1.MessageSource, MessageContent) (bool, error) {
	return false, nil
}
func (NopServiceFacets) PersistTurnEnd(MessageContent, SpanInfo) error            { return nil }
func (NopServiceFacets) PersistTurnEndUnpublished(MessageContent, SpanInfo) error { return nil }

func (NopServiceFacets) BindNativeInputTurn(NativeInputReceipt, string) error { return nil }
func (NopServiceFacets) RetireNativeInputTurn(NativeInputReceipt, leapmuxv1.AgentInputTurnOutcome) error {
	return nil
}
func (NopServiceFacets) PublishNativeReplyTurn(NativeReplyTurn) error     { return nil }
func (NopServiceFacets) SetNativeControlInputs(NativeControlInputs) error { return nil }
func (NopServiceFacets) SetTurnState(TurnState, uint64)                   {}
func (NopServiceFacets) RequeueDroppedInput(SteerRequest) error           { return nil }

func (NopServiceFacets) OpenSpan(string, string)               {}
func (NopServiceFacets) CloseSpan(string)                      {}
func (NopServiceFacets) ReleaseSpanRail(string)                {}
func (NopServiceFacets) ResetSpans()                           {}
func (NopServiceFacets) SetSpanType(string, string)            {}
func (NopServiceFacets) GetSpanType(string) string             { return "" }
func (NopServiceFacets) ReserveSpanColor(string, string) int32 { return 0 }

func (NopServiceFacets) ReportProgress(ProgressUpdate) {}

func (NopServiceFacets) PublishControlRequest(ControlRequest) error  { return nil }
func (NopServiceFacets) CancelControlRequest(string)                 {}
func (NopServiceFacets) CancelControlRequestInstance(string, string) {}

func (NopServiceFacets) SessionObservationWriterFor(CapturedTranscript) (CapturedSessionObservationWriter, error) {
	return nopSessionObservationWriter{}, nil
}
func (NopServiceFacets) MessageSessionID() string                                { return "" }
func (NopServiceFacets) UpdateSessionID(string)                                  {}
func (NopServiceFacets) NoteEarlierCompaction()                                  {}
func (NopServiceFacets) NoteMemoryBlocksLost()                                   {}
func (NopServiceFacets) NoteUntrustedFolder(string, []string)                    {}
func (NopServiceFacets) UpdateSessionHandle(string)                              {}
func (NopServiceFacets) BindChildSessionID(string) error                         { return nil }
func (NopServiceFacets) AdoptNativeSession(string)                               {}
func (NopServiceFacets) UpdatePermissionMode(string)                             {}
func (NopServiceFacets) NotifyPermissionModeChanged(string, string)              {}
func (NopServiceFacets) PersistSettingsRefresh(optionmap.Map)                    {}
func (NopServiceFacets) BroadcastStatusActive(string)                            {}
func (NopServiceFacets) BroadcastSessionInfo(map[string]any)                     {}
func (NopServiceFacets) PublishInputProcessState()                               {}
func (NopServiceFacets) NotifyCommandsChanged([]CommandEntry)                    {}
func (NopServiceFacets) PersistLeapMuxNotification(map[string]any)               {}
func (NopServiceFacets) PersistSubagentReport(SubagentReportWrite) (bool, error) { return false, nil }
func (NopServiceFacets) PersistChildSubagentReport(ChildSubagentReportWrite) (bool, error) {
	return false, nil
}

func (NopServiceFacets) PlanWriterFor(CapturedTranscript) (CapturedPlanWriter, error) {
	return nopPlanWriter{}, nil
}
func (NopServiceFacets) UpdatePlan([]byte, leapmuxv1.ContentCompression, string) {}

func (NopServiceFacets) PrepareTodoSnapshot(CapturedTranscript, []todoevents.Item) (CapturedTodoSnapshot, error) {
	return nopTodoSnapshot{}, nil
}

func (NopServiceFacets) UpsertGoal(GoalUpdate)                   {}
func (NopServiceFacets) UpdateGoalStatus(GoalStatus, GoalStatus) {}
func (NopServiceFacets) ClearGoal(bool)                          {}
func (NopServiceFacets) PublishGoalCapabilities()                {}
func (NopServiceFacets) GoalWriterFor(CapturedTranscript) (CapturedGoalWriter, error) {
	return nil, errors.New("the no-op sink captures no goal authority")
}

func (NopServiceFacets) ScheduleUsageLimitRetry(time.Time, []byte)   {}
func (NopServiceFacets) ScheduleServerErrorRetry([]byte)             {}
func (NopServiceFacets) CancelUsageLimitRetry(match UsageLimitMatch) {}
func (NopServiceFacets) CancelServerErrorRetry()                     {}
func (NopServiceFacets) CaptureAutoRetry() AutoRetryWriter           { return NopServiceFacets{} }

func (NopServiceFacets) EnsureChildAgent(ChildAgentSpec) (string, error) { return "", nil }
func (NopServiceFacets) ChildSpawnSpan(string) (string, error)           { return "", nil }
func (NopServiceFacets) ChildSink(string) ProviderServices {
	return NewProviderServices(NopServiceFacets{})
}
func (NopServiceFacets) AcquireChildSink(string) ChildSinkLease {
	return ChildSinkLease{
		Sink:           NewProviderServices(NopServiceFacets{}),
		CaptureMessage: func(c MessageContent, _ SpanInfo) MessageContent { return c.Clone() },
		Cleanup:        func() bool { return true },
	}
}
func (n NopServiceFacets) AcquireChildStateSink(childID string) ChildSinkLease {
	return n.AcquireChildSink(childID)
}
func (NopServiceFacets) PersistChildMessage(string, leapmuxv1.MessageSource, []byte, SpanInfo) error {
	return nil
}
func (NopServiceFacets) PersistChildTurnEnd(string, MessageContent, SpanInfo) error { return nil }
func (NopServiceFacets) PersistChildPrompt(string, string) error                    { return nil }
func (NopServiceFacets) PersistChildUserMessage(string, string) error               { return nil }
func (NopServiceFacets) CleanupChildAgent(string)                                   {}

func (NopServiceFacets) UpsertBackgroundTask(bgtask.Upsert) error             { return nil }
func (NopServiceFacets) UpdateBackgroundTaskDescription(string, string) error { return nil }
func (NopServiceFacets) UpdateBackgroundTaskStatus(string, bgtask.Status, string) error {
	return nil
}
func (NopServiceFacets) CloseBackgroundTask(string, bgtask.Status) error { return nil }
func (NopServiceFacets) RenameBackgroundTask(string, string) error       { return nil }
func (NopServiceFacets) LookupBackgroundTask(string) (string, bgtask.Status, bool, error) {
	return "", 0, false, nil
}
func (NopServiceFacets) LookupChildIdentity(bgtask.RowIdentity) (ChildIdentity, bool, error) {
	return ChildIdentity{}, false, nil
}
func (NopServiceFacets) ReviveBackgroundTask(string) error { return nil }
func (NopServiceFacets) LookupBackgroundTaskGroupLabel(string) (string, bool, error) {
	return "", false, nil
}
func (NopServiceFacets) RelabelBackgroundTaskGroup(string, string) error { return nil }
func (NopServiceFacets) ListBackgroundTaskGroupRowKeys(string) ([]string, error) {
	return nil, nil
}

func (NopServiceFacets) RecordUsage(UsageRecord)                          {}
func (NopServiceFacets) RecordUsageAccount(UsageAccountInfo)              {}
func (NopServiceFacets) RecordUsageQuota(string, []UsageQuotaObservation) {}

type nopSessionObservationWriter struct{}

func (nopSessionObservationWriter) PersistSettingsRefresh(optionmap.Map)   {}
func (nopSessionObservationWriter) PublishSessionInfo(map[string]any) bool { return false }
func (nopSessionObservationWriter) Retire()                                {}

type nopPlanWriter struct{}

func (nopPlanWriter) UpdatePlan([]byte, leapmuxv1.ContentCompression, string) error { return nil }

type nopTodoSnapshot struct{}

func (nopTodoSnapshot) Persist() (bool, error) { return false, nil }
