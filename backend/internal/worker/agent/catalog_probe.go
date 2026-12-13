package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

const catalogProbeStopWait = 5 * time.Second

// ErrCatalogProbeControlRefused is returned when a probed provider emits an
// interactive control request (such as folder trust) during a non-interactive
// catalog probe.
var ErrCatalogProbeControlRefused = errors.New("interactive control request refused during catalog probe")

// catalogProbeCall tracks one in-flight live catalog probe shared by concurrent
// callers for the same provider.
type catalogProbeCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	groups  []*leapmuxv1.AvailableOptionGroup
	err     error
}

// ProbeProviderOptionCatalog discovers a provider's live model, effort, and
// mode catalog without registering a live tab or leaving a persistent session
// behind. Concurrent calls for the same provider share one in-flight probe;
// the probe cancels only when every waiter has canceled or StopAll runs.
func (m *Manager) ProbeProviderOptionCatalog(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	opts Options,
) ([]*leapmuxv1.AvailableOptionGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reg, ok := m.registry.Registration(provider)
	if !ok {
		return nil, fmt.Errorf("unknown agent provider %v", provider)
	}
	if reg.StaticCatalogOnly {
		return nil, nil
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if m.catalogProbes == nil {
		m.catalogProbes = make(map[leapmuxv1.AgentProvider]*catalogProbeCall)
	}
	call, active := m.catalogProbes[provider]
	if active {
		call.waiters++
		m.mu.Unlock()
	} else {
		probeCtx, probeCancel := context.WithTimeout(context.Background(), opts.EffectiveStartupTimeout())
		call = &catalogProbeCall{
			done:    make(chan struct{}),
			cancel:  probeCancel,
			waiters: 1,
		}
		m.catalogProbes[provider] = call
		m.catalogProbeWG.Add(1)
		agentDirs := m.agentDirs
		m.mu.Unlock()

		go func() {
			defer func() {
				probeCancel()
				m.mu.Lock()
				if m.catalogProbes[provider] == call {
					delete(m.catalogProbes, provider)
				}
				m.mu.Unlock()
				close(call.done)
				m.catalogProbeWG.Done()
			}()
			call.groups, call.err = runCatalogProbe(probeCtx, reg, opts, agentDirs)
		}()
	}

	select {
	case <-call.done:
		return cloneCatalogProbeGroups(call.groups), call.err
	case <-ctx.Done():
		m.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters <= 0
		if shouldCancel && m.catalogProbes[provider] == call {
			delete(m.catalogProbes, provider)
		}
		m.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return nil, ctx.Err()
	}
}

// CatalogProbeWaitersForTest reports the number of active callers attached to
// an in-flight catalog probe for provider.
func (m *Manager) CatalogProbeWaitersForTest(provider leapmuxv1.AgentProvider) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if call := m.catalogProbes[provider]; call != nil {
		return call.waiters
	}
	return 0
}

func runCatalogProbe(
	ctx context.Context,
	reg Registration,
	opts Options,
	agentDirs *agentdir.Dirs,
) ([]*leapmuxv1.AvailableOptionGroup, error) {
	var tempDir string
	if opts.WorkingDir == "" {
		var err error
		tempDir, err = os.MkdirTemp("", "leapmux-catalog-probe-*")
		if err != nil {
			return nil, fmt.Errorf("create catalog probe directory: %w", err)
		}
		defer func() {
			_ = os.RemoveAll(tempDir)
		}()
		opts.WorkingDir = tempDir
	}
	if opts.AgentID == "" {
		opts.AgentID = "catalog-probe-" + id.Generate()
	}
	opts.AgentProvider = reg.Provider
	if opts.AgentDirs == nil {
		opts.AgentDirs = agentDirs
	}
	opts.ConfirmStartupPrompt = nil
	opts.Options = opts.Options.Clone()
	if opts.Options == nil {
		opts.Options = make(optionmap.Map)
	}

	if reg.ProbeCatalog != nil {
		return reg.ProbeCatalog(ctx, opts)
	}

	a, err := reg.Start(ctx, opts, NewProbeProviderServices())
	if err != nil {
		return nil, err
	}
	groups := a.OptionGroups()
	stopProbedAgent(reg.Provider, a)
	return groups, nil
}

func stopProbedAgent(provider leapmuxv1.AgentProvider, a Agent) {
	a.Stop()
	waited := make(chan struct{})
	go func() {
		defer close(waited)
		_ = a.Wait()
	}()
	timer := time.NewTimer(catalogProbeStopWait)
	defer timer.Stop()
	select {
	case <-waited:
	case <-timer.C:
		slog.Warn("catalog probe process teardown exceeded grace wait; reaping in background", "provider", provider)
	}
}

func cloneCatalogProbeGroups(groups []*leapmuxv1.AvailableOptionGroup) []*leapmuxv1.AvailableOptionGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.AvailableOptionGroup, 0, len(groups))
	for _, g := range groups {
		if g != nil {
			out = append(out, proto.CloneOf(g))
		}
	}
	return out
}

// NewProbeProviderServices returns a side-effect-free ProviderServices sink for
// ephemeral catalog probes. It discards transcript/session writes and refuses
// interactive control requests so a probe never stalls waiting for user input.
func NewProbeProviderServices() ProviderServices {
	return NewProviderServices(&probeSink{queue: &OutputQueue{}})
}

type probeSink struct {
	queue *OutputQueue
}

var _ ServiceFacets = (*probeSink)(nil)

func (s *probeSink) OutputQueue() *OutputQueue { return s.queue }
func (*probeSink) CaptureSteerReport(int, SteerOutcome) func() error {
	return func() error { return nil }
}
func (*probeSink) CaptureSteerResolution(SteerResolution) func() error {
	return func() error { return nil }
}
func (*probeSink) CaptureBackgroundTaskExit(bool) func() error     { return nil }
func (*probeSink) CaptureBackgroundTaskStartFailure() func() error { return nil }

func (*probeSink) ReportSteersEchoed(int)    {}
func (*probeSink) ReportSteersDropped(int)   {}
func (*probeSink) ReportSteersUncertain(int) {}

func (*probeSink) ReserveTranscriptOutput(*OutputQueue, ...OutputWrite) ([]*OutputTicket, error) {
	return nil, nil
}
func (*probeSink) ValidateTranscriptOutput(*OutputTicket) error           { return nil }
func (*probeSink) PersistWorkerNotification(MessageContent) (bool, error) { return false, nil }
func (*probeSink) CaptureMessage(content MessageContent, _ SpanInfo) MessageContent {
	return content
}
func (*probeSink) TranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{}, nil
}
func (*probeSink) HistoricalTranscriptScopeFor(CapturedTranscript) (TranscriptScope, error) {
	return &probeTranscriptScope{}, nil
}
func (*probeSink) ReadMessageByIdempotencyKey(string, string) (*StoredMessage, error) {
	return nil, nil
}
func (*probeSink) RetractMessagesByIdempotencyKey(MessageContent, []string) error { return nil }
func (*probeSink) IsMessageRetracted(MessageContent, string) (bool, error)        { return false, nil }
func (*probeSink) ReadToolRequest(string) (*StoredMessage, error)                 { return nil, nil }
func (*probeSink) ReadToolResult(string) (*StoredMessage, error)                  { return nil, nil }
func (*probeSink) ReadToolResultBySeq(int64) (*StoredMessage, error)              { return nil, nil }
func (*probeSink) ReadToolResultForSession(string, string) (*StoredMessage, error) {
	return nil, nil
}
func (*probeSink) PersistMessage(leapmuxv1.MessageSource, MessageContent, SpanInfo) error {
	return nil
}
func (*probeSink) EnrichMessage(MessageEnrichment) (bool, error) { return false, nil }
func (*probeSink) PersistNotification(leapmuxv1.MessageSource, MessageContent) (bool, error) {
	return false, nil
}
func (*probeSink) PersistTurnEnd(MessageContent, SpanInfo) error            { return nil }
func (*probeSink) PersistTurnEndUnpublished(MessageContent, SpanInfo) error { return nil }

func (*probeSink) BindNativeInputTurn(NativeInputReceipt, string) error { return nil }
func (*probeSink) RetireNativeInputTurn(NativeInputReceipt, leapmuxv1.AgentInputTurnOutcome) error {
	return nil
}
func (*probeSink) PublishNativeReplyTurn(NativeReplyTurn) error     { return nil }
func (*probeSink) SetNativeControlInputs(NativeControlInputs) error { return nil }
func (*probeSink) SetTurnState(TurnState, uint64)                   {}
func (*probeSink) RequeueDroppedInput(SteerRequest) error           { return nil }

func (*probeSink) OpenSpan(string, string)               {}
func (*probeSink) CloseSpan(string)                      {}
func (*probeSink) ResetSpans()                           {}
func (*probeSink) SetSpanType(string, string)            {}
func (*probeSink) GetSpanType(string) string             { return "" }
func (*probeSink) ReserveSpanColor(string, string) int32 { return 0 }

func (*probeSink) ReportProgress(ProgressUpdate) {}

func (*probeSink) PublishControlRequest(ControlRequest) error  { return ErrCatalogProbeControlRefused }
func (*probeSink) CancelControlRequest(string)                 {}
func (*probeSink) CancelControlRequestInstance(string, string) {}

func (*probeSink) SessionObservationWriterFor(CapturedTranscript) (CapturedSessionObservationWriter, error) {
	return probeSessionObservationWriter{}, nil
}
func (*probeSink) MessageSessionID() string                                { return "" }
func (*probeSink) UpdateSessionID(string)                                  {}
func (*probeSink) UpdateSessionHandle(string)                              {}
func (*probeSink) BindChildSessionID(string) error                         { return nil }
func (*probeSink) AdoptNativeSession(string)                               {}
func (*probeSink) UpdatePermissionMode(string)                             {}
func (*probeSink) NotifyPermissionModeChanged(string, string)              {}
func (*probeSink) PersistSettingsRefresh(optionmap.Map)                    {}
func (*probeSink) BroadcastStatusActive(string)                            {}
func (*probeSink) BroadcastSessionInfo(map[string]interface{})             {}
func (*probeSink) PublishInputProcessState()                               {}
func (*probeSink) PersistLeapMuxNotification(map[string]interface{})       {}
func (*probeSink) PersistSubagentReport(SubagentReportWrite) (bool, error) { return false, nil }
func (*probeSink) PersistChildSubagentReport(ChildSubagentReportWrite) (bool, error) {
	return false, nil
}

func (*probeSink) PlanWriterFor(CapturedTranscript) (CapturedPlanWriter, error) {
	return probePlanWriter{}, nil
}
func (*probeSink) StorePlanModeToolUse(string, string)                {}
func (*probeSink) LoadAndDeletePlanModeToolUse(string) (string, bool) { return "", false }
func (*probeSink) UpdatePlan([]byte, leapmuxv1.ContentCompression, string) {
}

func (*probeSink) PrepareTodoSnapshot(CapturedTranscript, []todoevents.Item) (CapturedTodoSnapshot, error) {
	return probeTodoSnapshot{}, nil
}

func (*probeSink) UpsertGoal(GoalUpdate)                   {}
func (*probeSink) UpdateGoalStatus(GoalStatus, GoalStatus) {}
func (*probeSink) ClearGoal(bool)                          {}
func (*probeSink) PublishGoalCapabilities()                {}
func (*probeSink) GoalWriterFor(CapturedTranscript) (CapturedGoalWriter, error) {
	return probeGoalWriter{}, nil
}

func (*probeSink) ScheduleUsageLimitRetry(time.Time, []byte) {}
func (*probeSink) ScheduleServerErrorRetry([]byte)           {}
func (*probeSink) CancelUsageLimitRetry()                    {}
func (*probeSink) CancelServerErrorRetry()                   {}
func (s *probeSink) CaptureAutoRetry() AutoRetryWriter       { return s }

func (s *probeSink) AcquireChildSink(string) ChildSinkLease {
	child := NewProbeProviderServices()
	return ChildSinkLease{
		Sink:                  child,
		CaptureMessage:        func(c MessageContent, _ SpanInfo) MessageContent { return c },
		RetainTranscriptSpans: func() bool { return false },
		Activate:              func() {},
		Cleanup:               func() bool { return false },
	}
}
func (s *probeSink) AcquireChildStateSink(id string) ChildSinkLease { return s.AcquireChildSink(id) }
func (*probeSink) EnsureChildAgent(ChildAgentSpec) (string, error)  { return "", nil }
func (*probeSink) ChildSpawnSpan(string) (string, error)            { return "", nil }
func (*probeSink) ChildSink(string) ProviderServices                { return NewProbeProviderServices() }
func (*probeSink) PersistChildMessage(string, leapmuxv1.MessageSource, []byte, SpanInfo) error {
	return nil
}
func (*probeSink) PersistChildTurnEnd(string, MessageContent, SpanInfo) error { return nil }
func (*probeSink) PersistChildPrompt(string, string) error                    { return nil }
func (*probeSink) PersistChildUserMessage(string, string) error               { return nil }
func (*probeSink) CleanupChildAgent(string)                                   {}

func (*probeSink) UpsertBackgroundTask(bgtask.Upsert) error             { return nil }
func (*probeSink) UpdateBackgroundTaskDescription(string, string) error { return nil }
func (*probeSink) UpdateBackgroundTaskStatus(string, bgtask.Status, string) error {
	return nil
}
func (*probeSink) CloseBackgroundTask(string, bgtask.Status) error { return nil }
func (*probeSink) RenameBackgroundTask(string, string) error       { return nil }
func (*probeSink) LookupBackgroundTask(string) (string, bgtask.Status, bool, error) {
	return "", 0, false, nil
}
func (*probeSink) LookupChildIdentity(bgtask.RowIdentity) (ChildIdentity, bool, error) {
	return ChildIdentity{}, false, nil
}
func (*probeSink) ReviveBackgroundTask(string) error { return nil }
func (*probeSink) LookupBackgroundTaskGroupLabel(string) (string, bool, error) {
	return "", false, nil
}
func (*probeSink) RelabelBackgroundTaskGroup(string, string) error { return nil }
func (*probeSink) ListBackgroundTaskGroupRowKeys(string) ([]string, error) {
	return nil, nil
}

type probeTranscriptScope struct{}

func (*probeTranscriptScope) OpenSpan(string, string)               {}
func (*probeTranscriptScope) CloseSpan(string)                      {}
func (*probeTranscriptScope) ResetSpans()                           {}
func (*probeTranscriptScope) SetSpanType(string, string)            {}
func (*probeTranscriptScope) GetSpanType(string) string             { return "" }
func (*probeTranscriptScope) ReserveSpanColor(string, string) int32 { return 0 }
func (*probeTranscriptScope) CaptureTranscript(MessageContent, SpanInfo) (CapturedTranscript, error) {
	return CapturedTranscript{}, nil
}

type probeSessionObservationWriter struct{}

func (probeSessionObservationWriter) PersistSettingsRefresh(optionmap.Map)           {}
func (probeSessionObservationWriter) PublishSessionInfo(map[string]interface{}) bool { return false }
func (probeSessionObservationWriter) Retire()                                        {}

type probePlanWriter struct{}

func (probePlanWriter) UpdatePlan([]byte, leapmuxv1.ContentCompression, string) error { return nil }

type probeTodoSnapshot struct{}

func (probeTodoSnapshot) Persist() (bool, error) { return false, nil }

type probeGoalWriter struct{}

func (probeGoalWriter) UpsertGoal(GoalUpdate) error { return nil }
func (probeGoalWriter) ClearGoal() error            { return nil }
