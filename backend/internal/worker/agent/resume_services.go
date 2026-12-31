package agent

import (
	"errors"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// ErrResumeUnverified prevents a provider from publishing before it proves identity.
var ErrResumeUnverified = errors.New("the provider did not verify the saved session")

type resumeServices struct {
	decision    *ResumeOutput
	destination ProviderServices
}

var _ PreparedTranscriptWriter = (*resumeServices)(nil)

func servicesForResume(r *ResumeOutput, original ProviderServices) ProviderServices {
	if r == nil {
		return original
	}
	return NewProviderServices(&resumeServices{decision: r, destination: original})
}

// Unexpected effects cancel the pending launch. Startup telemetry and
// local identity echoes grant no authority and need no reply.
func (s *resumeServices) admittedServices(required bool) ProviderServices {
	if s.decision.OutputAdmitted() {
		return s.destination
	}
	if required {
		s.decision.Reject(ErrResumeUnverified)
	}
	return nil
}

func (s *resumeServices) OutputQueue() *OutputQueue {
	return s.destination.OutputQueue()
}

func (s *resumeServices) CaptureSteerReport(count int, outcome SteerOutcome) func() error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.CaptureSteerReport(count, outcome)
	}
	return func() error { return ErrResumeUnverified }
}

func (s *resumeServices) CaptureSteerResolution(resolution SteerResolution) func() error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.CaptureSteerResolution(resolution)
	}
	return func() error { return ErrResumeUnverified }
}

func (s *resumeServices) CaptureBackgroundTaskExit(stopped bool) func() error {
	if dest := s.admittedServices(false); dest != nil {
		return dest.CaptureBackgroundTaskExit(stopped)
	}
	return nil
}

func (s *resumeServices) CaptureBackgroundTaskStartFailure() func() error {
	if dest := s.admittedServices(false); dest != nil {
		return dest.CaptureBackgroundTaskStartFailure()
	}
	return nil
}

func (s *resumeServices) ReportSteersEchoed(count int) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ReportSteersEchoed(count)
	}
}

func (s *resumeServices) ReportSteersDropped(count int) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ReportSteersDropped(count)
	}
}

func (s *resumeServices) ReportSteersUncertain(count int) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ReportSteersUncertain(count)
	}
}

func (s *resumeServices) ReserveTranscriptOutput(queue *OutputQueue, writes ...OutputWrite) ([]*OutputTicket, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReserveTranscriptOutput(queue, writes...)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ValidateTranscriptOutput(ticket *OutputTicket) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ValidateTranscriptOutput(ticket)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PersistWorkerNotification(content MessageContent) (bool, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistWorkerNotification(content)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) CaptureMessage(content MessageContent, span SpanInfo) MessageContent {
	if dest := s.admittedServices(true); dest != nil {
		return dest.CaptureMessage(content, span)
	}
	clone := content.Clone()
	clone.Publication = nil
	clone.WriteReceipt = nil
	clone.SupplementRead = nil
	clone.outputExecution = nil
	return clone
}

func (s *resumeServices) TranscriptScopeFor(captured CapturedTranscript) (TranscriptScope, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.TranscriptScopeFor(captured)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) HistoricalTranscriptScopeFor(captured CapturedTranscript) (TranscriptScope, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.HistoricalTranscriptScopeFor(captured)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ReadMessageByIdempotencyKey(sessionID, idempotencyKey string) (*StoredMessage, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReadMessageByIdempotencyKey(sessionID, idempotencyKey)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) RetractMessagesByIdempotencyKey(captured MessageContent, keys []string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.RetractMessagesByIdempotencyKey(captured, keys)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) IsMessageRetracted(captured MessageContent, key string) (bool, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.IsMessageRetracted(captured, key)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) ReadToolRequest(spanID string) (*StoredMessage, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReadToolRequest(spanID)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ReadToolResult(spanID string) (*StoredMessage, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReadToolResult(spanID)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ReadToolResultBySeq(seq int64) (*StoredMessage, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReadToolResultBySeq(seq)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ReadToolResultForSession(spanID, sessionID string) (*StoredMessage, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReadToolResultForSession(spanID, sessionID)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) PersistMessage(source leapmuxv1.MessageSource, content MessageContent, span SpanInfo) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistMessage(source, content, span)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) EnrichMessage(change MessageEnrichment) (bool, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.EnrichMessage(change)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) PersistNotification(source leapmuxv1.MessageSource, content MessageContent) (broadcast bool, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistNotification(source, content)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) PersistTurnEnd(content MessageContent, span SpanInfo) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistTurnEnd(content, span)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PersistTurnEndUnpublished(content MessageContent, span SpanInfo) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistTurnEndUnpublished(content, span)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) BindNativeInputTurn(receipt NativeInputReceipt, nativeTurnID string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.BindNativeInputTurn(receipt, nativeTurnID)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) RetireNativeInputTurn(receipt NativeInputReceipt, outcome leapmuxv1.AgentInputTurnOutcome) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.RetireNativeInputTurn(receipt, outcome)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PublishNativeReplyTurn(turn NativeReplyTurn) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PublishNativeReplyTurn(turn)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) SetNativeControlInputs(control NativeControlInputs) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.SetNativeControlInputs(control)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) SetTurnState(state TurnState, seq uint64) {
	if dest := s.admittedServices(false); dest != nil {
		dest.SetTurnState(state, seq)
	}
}

func (s *resumeServices) RequeueDroppedInput(dropped SteerRequest) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.RequeueDroppedInput(dropped)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) OpenSpan(spanID string, parentSpanID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.OpenSpan(spanID, parentSpanID)
	}
}

func (s *resumeServices) CloseSpan(spanID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.CloseSpan(spanID)
	}
}

func (s *resumeServices) ReleaseSpanRail(spanID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ReleaseSpanRail(spanID)
	}
}

func (s *resumeServices) ResetSpans() {
	if dest := s.admittedServices(true); dest != nil {
		dest.ResetSpans()
	}
}

func (s *resumeServices) SetSpanType(spanID, spanType string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.SetSpanType(spanID, spanType)
	}
}

func (s *resumeServices) GetSpanType(spanID string) string {
	if dest := s.admittedServices(true); dest != nil {
		return dest.GetSpanType(spanID)
	}
	return ""
}

func (s *resumeServices) ReserveSpanColor(spanID, parentSpanID string) int32 {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReserveSpanColor(spanID, parentSpanID)
	}
	return 0
}

func (s *resumeServices) ReportProgress(update ProgressUpdate) {
	if dest := s.admittedServices(false); dest != nil {
		dest.ReportProgress(update)
	}
}

func (s *resumeServices) PublishControlRequest(request ControlRequest) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PublishControlRequest(request)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) CancelControlRequest(requestID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.CancelControlRequest(requestID)
	}
}

func (s *resumeServices) CancelControlRequestInstance(requestID, instanceID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.CancelControlRequestInstance(requestID, instanceID)
	}
}

func (s *resumeServices) SessionObservationWriterFor(captured CapturedTranscript) (CapturedSessionObservationWriter, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.SessionObservationWriterFor(captured)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) MessageSessionID() string {
	if dest := s.admittedServices(false); dest != nil {
		return dest.MessageSessionID()
	}
	return s.decision.expected
}

func (s *resumeServices) UpdateSessionID(sessionID string) {
	if dest := s.admittedServices(false); dest != nil {
		dest.UpdateSessionID(sessionID)
	}
}

func (s *resumeServices) NoteEarlierCompaction() {
	if dest := s.admittedServices(false); dest != nil {
		dest.NoteEarlierCompaction()
	}
}

func (s *resumeServices) NoteMemoryBlocksLost() {
	if dest := s.admittedServices(false); dest != nil {
		dest.NoteMemoryBlocksLost()
	}
}

func (s *resumeServices) NoteUntrustedFolder(path string, configuration []string) {
	if dest := s.admittedServices(false); dest != nil {
		dest.NoteUntrustedFolder(path, configuration)
	}
}

func (s *resumeServices) UpdateSessionHandle(handle string) {
	if dest := s.admittedServices(false); dest != nil {
		dest.UpdateSessionHandle(handle)
	}
}

func (s *resumeServices) BindChildSessionID(sessionID string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.BindChildSessionID(sessionID)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) AdoptNativeSession(sessionID string) {
	if dest := s.admittedServices(false); dest != nil {
		dest.AdoptNativeSession(sessionID)
	}
}

func (s *resumeServices) UpdatePermissionMode(mode string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.UpdatePermissionMode(mode)
	}
}

func (s *resumeServices) NotifyPermissionModeChanged(oldMode, newMode string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.NotifyPermissionModeChanged(oldMode, newMode)
	}
}

func (s *resumeServices) PersistSettingsRefresh(refresh optionmap.Map) {
	if dest := s.admittedServices(true); dest != nil {
		dest.PersistSettingsRefresh(refresh)
	}
}

func (s *resumeServices) BroadcastStatusActive(sessionID string) {
	if dest := s.admittedServices(false); dest != nil {
		dest.BroadcastStatusActive(sessionID)
	}
}

func (s *resumeServices) BroadcastSessionInfo(info map[string]any) {
	if dest := s.admittedServices(false); dest != nil {
		dest.BroadcastSessionInfo(info)
	}
}

func (s *resumeServices) PublishInputProcessState() {
	if dest := s.admittedServices(false); dest != nil {
		dest.PublishInputProcessState()
	}
}

func (s *resumeServices) NotifyCommandsChanged(commands []CommandEntry) {
	if dest := s.admittedServices(false); dest != nil {
		dest.NotifyCommandsChanged(commands)
	}
}

func (s *resumeServices) PersistLeapMuxNotification(content map[string]any) {
	if dest := s.admittedServices(true); dest != nil {
		dest.PersistLeapMuxNotification(content)
	}
}

func (s *resumeServices) PersistSubagentReport(write SubagentReportWrite) (stored bool, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistSubagentReport(write)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) PersistChildSubagentReport(write ChildSubagentReportWrite) (stored bool, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistChildSubagentReport(write)
	}
	return false, ErrResumeUnverified
}

func (s *resumeServices) PlanWriterFor(captured CapturedTranscript) (CapturedPlanWriter, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PlanWriterFor(captured)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) UpdatePlan(content []byte, compression leapmuxv1.ContentCompression, title string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.UpdatePlan(content, compression, title)
	}
}

func (s *resumeServices) PrepareTodoSnapshot(captured CapturedTranscript, items []todoevents.Item) (CapturedTodoSnapshot, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PrepareTodoSnapshot(captured, items)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) UpsertGoal(update GoalUpdate) {
	if dest := s.admittedServices(true); dest != nil {
		dest.UpsertGoal(update)
	}
}

func (s *resumeServices) UpdateGoalStatus(expected, status GoalStatus) {
	if dest := s.admittedServices(true); dest != nil {
		dest.UpdateGoalStatus(expected, status)
	}
}

func (s *resumeServices) ClearGoal(snapshot bool) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ClearGoal(snapshot)
	}
}

func (s *resumeServices) PublishGoalCapabilities() {
	if dest := s.admittedServices(false); dest != nil {
		dest.PublishGoalCapabilities()
	}
}

func (s *resumeServices) GoalWriterFor(captured CapturedTranscript) (CapturedGoalWriter, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.GoalWriterFor(captured)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) CaptureAutoRetry() AutoRetryWriter {
	if dest := s.admittedServices(true); dest != nil {
		return dest.CaptureAutoRetry()
	}
	return NopServiceFacets{}.CaptureAutoRetry()
}

func (s *resumeServices) AcquireChildSink(childAgentID string) ChildSinkLease {
	if dest := s.admittedServices(true); dest != nil {
		return dest.AcquireChildSink(childAgentID)
	}
	return NopServiceFacets{}.AcquireChildSink(childAgentID)
}

func (s *resumeServices) AcquireChildStateSink(childAgentID string) ChildSinkLease {
	if dest := s.admittedServices(true); dest != nil {
		return dest.AcquireChildStateSink(childAgentID)
	}
	return NopServiceFacets{}.AcquireChildStateSink(childAgentID)
}

func (s *resumeServices) EnsureChildAgent(spec ChildAgentSpec) (childAgentID string, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.EnsureChildAgent(spec)
	}
	return "", ErrResumeUnverified
}

func (s *resumeServices) ChildSpawnSpan(childAgentID string) (spawnSpanID string, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ChildSpawnSpan(childAgentID)
	}
	return "", ErrResumeUnverified
}

func (s *resumeServices) ChildSink(childAgentID string) ProviderServices {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ChildSink(childAgentID)
	}
	return NopServiceFacets{}.ChildSink(childAgentID)
}

func (s *resumeServices) PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span SpanInfo) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistChildMessage(childAgentID, source, content, span)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PersistChildTurnEnd(childAgentID string, content MessageContent, span SpanInfo) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistChildTurnEnd(childAgentID, content, span)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PersistChildPrompt(childAgentID, prompt string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistChildPrompt(childAgentID, prompt)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) PersistChildUserMessage(childAgentID, text string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.PersistChildUserMessage(childAgentID, text)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) CleanupChildAgent(childAgentID string) {
	if dest := s.admittedServices(true); dest != nil {
		dest.CleanupChildAgent(childAgentID)
	}
}

func (s *resumeServices) UpsertBackgroundTask(task bgtask.Upsert) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.UpsertBackgroundTask(task)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) UpdateBackgroundTaskDescription(rowKey, description string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.UpdateBackgroundTaskDescription(rowKey, description)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) UpdateBackgroundTaskStatus(rowKey string, status bgtask.Status, activeForm string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.UpdateBackgroundTaskStatus(rowKey, status, activeForm)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.CloseBackgroundTask(rowKey, status)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) RenameBackgroundTask(oldKey, newKey string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.RenameBackgroundTask(oldKey, newKey)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) LookupBackgroundTask(rowKey string) (childAgentID string, status bgtask.Status, ok bool, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.LookupBackgroundTask(rowKey)
	}
	return "", 0, false, ErrResumeUnverified
}

func (s *resumeServices) LookupChildIdentity(identity bgtask.RowIdentity) (ChildIdentity, bool, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.LookupChildIdentity(identity)
	}
	return ChildIdentity{}, false, ErrResumeUnverified
}

func (s *resumeServices) ReviveBackgroundTask(rowKey string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ReviveBackgroundTask(rowKey)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) LookupBackgroundTaskGroupLabel(groupKey string) (label string, ok bool, err error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.LookupBackgroundTaskGroupLabel(groupKey)
	}
	return "", false, ErrResumeUnverified
}

func (s *resumeServices) RelabelBackgroundTaskGroup(groupKey, label string) error {
	if dest := s.admittedServices(true); dest != nil {
		return dest.RelabelBackgroundTaskGroup(groupKey, label)
	}
	return ErrResumeUnverified
}

func (s *resumeServices) ListBackgroundTaskGroupRowKeys(groupKey string) ([]string, error) {
	if dest := s.admittedServices(true); dest != nil {
		return dest.ListBackgroundTaskGroupRowKeys(groupKey)
	}
	return nil, ErrResumeUnverified
}

func (s *resumeServices) ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ScheduleUsageLimitRetry(resetAt, sourcePayload)
	}
}

func (s *resumeServices) ScheduleServerErrorRetry(sourcePayload []byte) {
	if dest := s.admittedServices(true); dest != nil {
		dest.ScheduleServerErrorRetry(sourcePayload)
	}
}

func (s *resumeServices) CancelUsageLimitRetry(match UsageLimitMatch) {
	if dest := s.admittedServices(true); dest != nil {
		dest.CancelUsageLimitRetry(match)
	}
}

func (s *resumeServices) CancelServerErrorRetry() {
	if dest := s.admittedServices(true); dest != nil {
		dest.CancelServerErrorRetry()
	}
}

func (s *resumeServices) RecordUsage(record UsageRecord) {
	if dest := s.admittedServices(false); dest != nil {
		dest.RecordUsage(record)
	}
}

func (s *resumeServices) RecordUsageAccount(account UsageAccountInfo) {
	if dest := s.admittedServices(false); dest != nil {
		dest.RecordUsageAccount(account)
	}
}

func (s *resumeServices) RecordUsageQuota(accountIdentityKey string, observations []UsageQuotaObservation) {
	if dest := s.admittedServices(false); dest != nil {
		dest.RecordUsageQuota(accountIdentityKey, observations)
	}
}

func (s *resumeServices) PersistPreparedMessage(source leapmuxv1.MessageSource, template MessageContent, span SpanInfo, prepare func() []byte) error {
	if dest := s.admittedServices(true); dest != nil {
		writer := preparedTranscriptWriterFor(dest)
		if writer == nil {
			return ErrResumeUnverified
		}
		return writer.PersistPreparedMessage(source, template, span, prepare)
	}
	return ErrResumeUnverified
}
