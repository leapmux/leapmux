package deepseekharness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"google.golang.org/protobuf/proto"
)

// Agent owns one native Web process and one root Session.
type Agent struct {
	resumeOutput *agent.ResumeOutput
	providerkit.Process
	sink               agent.ProviderServices
	rpc                remoteRPC
	workingDir         string
	sideQuestion       bool
	sideQuestionText   func(string)
	opMu               sync.Mutex
	steerMu            sync.Mutex
	writeMu            sync.Mutex
	dispatchMu         sync.Mutex
	conn               *websocket.Conn
	streamCancel       context.CancelFunc
	streamDone         chan struct{}
	ready              chan struct{}
	readyOnce          sync.Once
	sessionID          string
	accountIdentityKey string
	clientID           string
	catalog            modelCatalog
	// selection is the model and effort that the session runs. Its effort is the
	// effort that the agent reports only while effortChosen holds.
	selection modelSelection
	// effortChosen records that someone chose the effort: a level, or `auto`
	// that resolve maps to the model's default. Otherwise the profile's
	// `agent-default-model` or the route default decides, and selection.Effort
	// is only observed, never reported or stored.
	effortChosen bool
	mode         string
	permissions  string
	// autoReview states whether the native permission catalog offers Auto.
	autoReview              bool
	active                  bool
	nativeTurnEpoch         uint64
	streams                 map[string]*sessionStream
	controls                map[string]*nativeControl
	unboundControls         atomic.Int32
	approvalWork            providerkit.CoalescingWork
	children                map[string]*nativeChild
	childCatalog            map[string]nativeChildDescriptor
	childCatalogByName      map[childNameKey]string
	workflows               map[string]nativeWorkflow
	pendingWorkflowChildren map[string]pendingWorkflowChild
	directory               *agentdir.Dir
	imageReceipts           imageHookFiles
	streamFailure           error
	failureStopDone         chan struct{}
	// dispatchMu protects errors until the native turn end supplies its diagnostic.
	pendingErrors   []string
	lastTurnError   string
	exitCleaned     bool
	retryResolution providerkit.RetryResolution
	pendingSteers   []*pendingSteer
	// dispatchMu serializes reply ownership with the Remote event stream.
	replySubmissions map[string]*harnessReplySubmission
	replyTurns       map[string]*harnessReplyTurn
}

// pendingSteer keeps the original input until native history proves its delivery or removal.
// Mu protects its native identity and disposition.
type pendingSteer struct {
	// requestID is the native prompt request, which native history states.
	requestID string
	// itemID is the native inbox item, known once native history or prompt receipt states it.
	itemID string
	// request is the Worker's steer, which removePendingSteer hands back
	// unchanged. Its attachments are copies, so a later change of the caller's
	// slice does not reach the hand-back.
	request   agent.SteerRequest
	delivered bool
	// removed records that native history or session/updateQueue removed the item without delivery.
	removed bool
	// resolved records that the Worker sink accepted the dropped steer report.
	resolved bool
}

// steerTarget identifies the root or continuable child session that owns a pendingSteer.
type steerTarget struct {
	sessionID string
	isChild   bool
	sink      agent.ProviderServices
}

func newPendingSteer(requestID string, steer agent.SteerRequest) *pendingSteer {
	pending := &pendingSteer{requestID: requestID, request: steer}
	pending.request.Attachments = nil
	for _, attachment := range steer.Attachments {
		pending.request.Attachments = append(pending.request.Attachments, proto.CloneOf(attachment))
	}
	return pending
}

var _ agent.Agent = (*Agent)(nil)
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerEchoReporter = (*Agent)(nil)
var _ agent.SteerSurvivor = (*Agent)(nil)
var _ agent.ContextCompactor = (*Agent)(nil)
var _ agent.GoalWriter = (*Agent)(nil)
var _ agent.ChildSteerer = (*Agent)(nil)
var _ agent.ChildInterrupter = (*Agent)(nil)

func newAgent(sink agent.ProviderServices, workingDir string) *Agent {
	return &Agent{
		sink:                    sink,
		workingDir:              workingDir,
		streamDone:              make(chan struct{}),
		ready:                   make(chan struct{}),
		streams:                 map[string]*sessionStream{},
		controls:                map[string]*nativeControl{},
		children:                map[string]*nativeChild{},
		childCatalog:            map[string]nativeChildDescriptor{},
		childCatalogByName:      map[childNameKey]string{},
		workflows:               map[string]nativeWorkflow{},
		pendingWorkflowChildren: map[string]pendingWorkflowChild{},
		mode:                    "act",
		permissions:             "workspace-write",
	}
}

func (a *Agent) SendInput(input agent.Input) (agent.NativeInputReceipt, error) {
	return a.sendInput("", providerkit.JoinMemory(input), input.Attachments, nil, true)
}

func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.NativeInputReceipt, error) {
	content, attachments := providerkit.JoinMemory(input), input.Attachments
	if sessionID == "" {
		return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
	}
	return a.sendInput(sessionID, content, attachments, nil, true)
}

func (a *Agent) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	_, err := a.sendInput("", providerkit.JoinMemory(request.Input()), request.Attachments, &request, request.AttemptID != "")
	return agent.NativeInputReceipt{}, err
}

// SteerRowAtEcho waits for the native event that identifies the consuming turn.
func (*Agent) SteerRowAtEcho() bool { return true }

// SteerSurvivesTurnEnd prevents the queue from resending an input that the native inbox retains.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

func (a *Agent) SupportsSteering() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return !a.StoppedLocked() && a.streamFailure == nil && a.sessionID != ""
}

// sendInput sends one prompt to the native Session. steer is the Worker's
// request when the prompt steers the running turn, and nil when the prompt
// starts a turn. content and attachments are the request's own for a steer.
func (a *Agent) sendInput(expected, content string, attachments []*leapmuxv1.Attachment, steer *agent.SteerRequest, trackReply bool) (agent.NativeInputReceipt, error) {
	var inputReceipt agent.NativeInputReceipt
	delivery := "queue"
	if steer != nil {
		delivery = "steer"
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if delivery == "steer" {
		a.steerMu.Lock()
		defer a.steerMu.Unlock()
	}
	a.Mu.Lock()
	sessionID := a.sessionID
	if a.streamFailure != nil {
		failure := a.streamFailure
		a.Mu.Unlock()
		return inputReceipt, fmt.Errorf("DeepSeek Harness lost its native Remote stream: %w", failure)
	}
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return inputReceipt, fmt.Errorf("DeepSeek Harness is stopped")
	}
	if sessionID == "" || expected != "" && expected != sessionID {
		a.Mu.Unlock()
		return inputReceipt, agent.ErrInputSessionChanged
	}
	if delivery == "queue" && a.active {
		a.Mu.Unlock()
		return inputReceipt, agent.ErrAgentBusy
	}
	if delivery == "steer" && !a.active {
		a.Mu.Unlock()
		return inputReceipt, agent.ErrNoActiveTurn
	}
	a.Mu.Unlock()
	if len(attachments) == 0 {
		handled, err := a.userCommand(sessionID, content)
		if handled || err != nil {
			if err == nil && steer != nil && steer.AttemptID != "" {
				// A local command can finish without submitting a native prompt.
				err = a.reportSteerResolution(a.sink, *steer, agent.SteerOutcomeEchoed, inputReceipt)
				if agent.OutputRetained(err) {
					err = nil
				}
			}
			return inputReceipt, err
		}
	}
	parts, err := a.promptParts(sessionID, content, attachments)
	if err != nil {
		return inputReceipt, err
	}
	requestID := uuid.NewString()
	var submission *harnessReplySubmission
	if trackReply {
		inputReceipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: requestID}
		submission = a.registerReplySubmission(a.sink, inputReceipt, steer)
	}
	var startEpoch uint64
	if delivery == "queue" {
		a.Mu.Lock()
		if a.streamFailure != nil {
			failure := a.streamFailure
			a.Mu.Unlock()
			if submission != nil {
				a.takeReplySubmissionEchoed(submission)
			}
			return agent.NativeInputReceipt{}, fmt.Errorf("DeepSeek Harness lost its native Remote stream: %w", failure)
		}
		if a.StoppedLocked() {
			a.Mu.Unlock()
			if submission != nil {
				a.takeReplySubmissionEchoed(submission)
			}
			return agent.NativeInputReceipt{}, fmt.Errorf("DeepSeek Harness is stopped")
		}
		if a.active {
			a.Mu.Unlock()
			if submission != nil {
				a.takeReplySubmissionEchoed(submission)
			}
			return agent.NativeInputReceipt{}, agent.ErrAgentBusy
		}
		a.active = true
		startEpoch = a.nativeTurnEpoch
		seq := a.NextTurnSeq()
		a.Mu.Unlock()
		a.sink.SetTurnState(agent.TurnState{Active: true, Steerable: true}, seq)
	}
	var receipt struct {
		Accepted bool `json:"accepted"`
	}
	var pending *pendingSteer
	if steer != nil {
		pending = newPendingSteer(requestID, *steer)
		a.Mu.Lock()
		a.pendingSteers = append(a.pendingSteers, pending)
		a.Mu.Unlock()
	}
	err = a.rpc.request(a.Context(), "session/prompt", map[string]any{"requestId": requestID, "sessionId": sessionID, "mode": delivery, "content": parts}, &receipt)
	refused := false
	if err == nil && !receipt.Accepted {
		refused = true
		err = fmt.Errorf("DeepSeek Harness did not accept the prompt")
	}
	if err == nil {
		return inputReceipt, nil
	}
	if submission != nil {
		if a.takeReplySubmissionEchoed(submission) {
			if pending != nil {
				a.forgetPendingSteer(steerTarget{sessionID: sessionID}, pending)
			}
			return inputReceipt, nil
		}
		inputReceipt = agent.NativeInputReceipt{}
	}
	if pending != nil {
		a.Mu.Lock()
		delivered := pending.delivered
		a.pendingSteers = slices.DeleteFunc(a.pendingSteers, func(candidate *pendingSteer) bool { return candidate == pending })
		a.Mu.Unlock()
		if delivered {
			return inputReceipt, nil
		}
	}
	if delivery == "queue" {
		a.clearOptimisticTurnState(startEpoch)
	}
	if refused || isDefinitePromptRefusal(err) {
		return inputReceipt, err
	}
	return inputReceipt, fmt.Errorf("%w: DeepSeek Harness did not confirm the prompt: %w", agent.ErrDeliveryUncertain, err)
}

func isDefinitePromptRefusal(err error) bool {
	if _, ok := errors.AsType[*remoteFailure](err); ok {
		return true
	}
	var status *providerkit.HTTPStatusError
	return errors.As(err, &status) && status.StatusCode >= http.StatusBadRequest && status.StatusCode < http.StatusInternalServerError && status.StatusCode != http.StatusRequestTimeout
}

func (a *Agent) PublishTurnActive() agent.TurnState {
	a.Mu.Lock()
	state := agent.TurnState{Active: a.active, Steerable: a.active}
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.sink.SetTurnState(state, seq)
	return state
}

func (a *Agent) setTurnState(active bool) {
	a.Mu.Lock()
	if active {
		a.nativeTurnEpoch++
	}
	a.active = active
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.sink.SetTurnState(agent.TurnState{Active: active, Steerable: active}, seq)
}

// clearOptimisticTurnState clears the turn state that sendInput set optimistically
// when no native turn start arrived while the prompt request was in flight.
func (a *Agent) clearOptimisticTurnState(startEpoch uint64) {
	a.Mu.Lock()
	if !a.active || a.nativeTurnEpoch != startEpoch {
		a.Mu.Unlock()
		return
	}
	a.active = false
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.sink.SetTurnState(agent.TurnState{}, seq)
}

func (a *Agent) Interrupt(stop agent.StopContext) error {
	// A compaction command holds opMu until it ends. Its cancel must run before that reply.
	a.steerMu.Lock()
	defer a.steerMu.Unlock()
	a.Mu.Lock()
	sessionID, active := a.sessionID, a.active
	steers := slices.Clone(a.pendingSteers)
	a.Mu.Unlock()
	if active {
		if err := a.rpc.request(a.Context(), "session/cancel", map[string]string{"sessionId": sessionID}, nil); err != nil {
			return err
		}
	}
	var failures error
	rootTarget := steerTarget{sessionID: sessionID, sink: a.sink}
	for _, steer := range steers {
		failures = errors.Join(failures, a.removePendingSteer(rootTarget, steer))
	}
	if !active {
		a.dispatchMu.Lock()
		a.Mu.Lock()
		stillIdle := !a.active && !a.StoppedLocked()
		var rootStreams []*sessionStream
		if stillIdle {
			for _, stream := range a.streams {
				if stream.childAgentID == "" {
					rootStreams = append(rootStreams, stream)
				}
			}
		}
		a.Mu.Unlock()
		if stillIdle {
			for _, stream := range rootStreams {
				failures = errors.Join(failures, a.finishPendingTools(stream, agent.MessageCompletionInterrupted))
			}
			providerkit.ResetSpansAndProgress(a.sink)
		}
		a.dispatchMu.Unlock()
	}
	return failures
}

func (a *Agent) removePendingSteer(target steerTarget, steer *pendingSteer) error {
	a.Mu.Lock()
	id, delivered, removed, resolved := steer.itemID, steer.delivered, steer.removed, steer.resolved
	a.Mu.Unlock()
	if delivered || resolved || id == "" {
		return nil
	}
	if !removed {
		var receipt struct {
			Accepted bool `json:"accepted"`
		}
		err := a.rpc.request(a.Context(), "session/updateQueue", map[string]any{"sessionId": target.sessionID, "itemId": id, "action": map[string]string{"kind": "remove"}}, &receipt)
		if native, ok := errors.AsType[*remoteFailure](err); ok {
			switch native.Code {
			case "session/queue-item-not-found":
				a.forgetPendingSteer(target, steer)
				return nil
			case "session/agent-busy":
				if target.isChild {
					// DeepSeek Harness returns session/agent-busy when a continuable
					// subagent is cold or evicted and cannot accept session/updateQueue.
					return nil
				}
			}
		}
		if err != nil {
			return err
		}
		if !receipt.Accepted {
			return fmt.Errorf("DeepSeek Harness did not remove the pending steer")
		}
		a.Mu.Lock()
		steer.removed = true
		a.Mu.Unlock()
	}
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	return a.settleDroppedSteerLocked(target, steer)
}

// settleDroppedSteerLocked reports a removed steer to its sink once and deletes
// it from pending tracking. The caller holds dispatchMu.
func (a *Agent) settleDroppedSteerLocked(target steerTarget, steer *pendingSteer) error {
	a.Mu.Lock()
	if steer.delivered || steer.resolved {
		a.Mu.Unlock()
		return nil
	}
	steer.removed = true
	a.Mu.Unlock()

	if steer.request.AttemptID != "" {
		if target.sink != nil {
			err := a.reportSteerResolution(target.sink, steer.request, agent.SteerOutcomeDropped, agent.NativeInputReceipt{})
			if !agent.OutputRetained(err) {
				return err
			}
		}
		delete(a.replySubmissions, steer.requestID)
	} else if target.sink != nil {
		if err := target.sink.RequeueDroppedInput(steer.request); err != nil {
			return err
		}
	}
	a.Mu.Lock()
	steer.resolved = true
	a.forgetPendingSteerLocked(target, steer)
	a.Mu.Unlock()
	return nil
}

func (a *Agent) forgetPendingSteer(target steerTarget, steer *pendingSteer) {
	a.Mu.Lock()
	a.forgetPendingSteerLocked(target, steer)
	a.Mu.Unlock()
}

// forgetPendingSteerLocked deletes steer from its owning slice. The caller holds Mu.
func (a *Agent) forgetPendingSteerLocked(target steerTarget, steer *pendingSteer) {
	steers := a.pendingSteersPtrLocked(target)
	if steers == nil {
		return
	}
	*steers = slices.DeleteFunc(*steers, func(candidate *pendingSteer) bool { return candidate == steer })
}

// pendingSteersPtrLocked returns the slice that stores pending steers for target.
// The caller holds Mu.
func (a *Agent) pendingSteersPtrLocked(target steerTarget) *[]*pendingSteer {
	if !target.isChild {
		return &a.pendingSteers
	}
	child := a.children[target.sessionID]
	if child == nil {
		return nil
	}
	return &child.pendingSteers
}

func (a *Agent) markPendingSteerDelivered(stream *sessionStream, rpcID string) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	steers := a.pendingSteersPtrLocked(steerTarget{sessionID: stream.sessionID, isChild: stream.childAgentID != ""})
	if steers == nil {
		return
	}
	*steers = slices.DeleteFunc(*steers, func(steer *pendingSteer) bool {
		if steer.requestID != rpcID {
			return false
		}
		steer.delivered = true
		return true
	})
}

func (a *Agent) clearPendingSteers() {
	a.Mu.Lock()
	a.pendingSteers = nil
	for _, child := range a.children {
		if child != nil {
			child.pendingSteers = nil
		}
	}
	a.Mu.Unlock()
}

// The Web API has no synchronous Session disposal operation. The Worker
// replaces the process so reset stops its descendants and retains no old Agent.
func (a *Agent) ClearContext(string) (string, error) { return "", agent.ErrContextClearUnsupported }

func (a *Agent) CompactContext() error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.Mu.Lock()
	sessionID := a.sessionID
	active := a.active
	a.Mu.Unlock()
	if active {
		return agent.ErrAgentBusy
	}
	return a.compact(sessionID, "/compact")
}

func (a *Agent) SendRawInput(input agent.RawInput) error { return a.answerControl(input) }

// HandleOutput accepts one native mux frame for provider tests.
func (a *Agent) HandleOutput(raw []byte) {
	if err := a.handleFrame(raw); err != nil {
		a.reportStreamFailure(err)
	}
}

func (a *Agent) Stop() {
	a.NoteIntentionalStop()
	a.Process.Stop()
	a.stopConnection()
	a.finishAfterExit()
}

func (a *Agent) Wait() error {
	err := a.Process.Wait()
	a.stopConnection()
	a.Mu.Lock()
	failure, stopDone := a.streamFailure, a.failureStopDone
	a.Mu.Unlock()
	if stopDone != nil {
		<-stopDone
	}
	a.finishAfterExit()
	return errors.Join(err, failure, a.directory.Close())
}

// finishAfterExit closes remaining pending tools, resets spans and progress,
// closes open workflows, retires unfinished replies, and clears an active turn
// after the connection stops.
func (a *Agent) finishAfterExit() {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	if a.exitCleaned {
		return
	}
	a.exitCleaned = true
	a.Mu.Lock()
	streams := a.sortedStreamsLocked()
	active := a.active
	type activeChild struct {
		agentID string
		seq     uint64
	}
	childKeys := make([]string, 0, len(a.children))
	for id := range a.children {
		childKeys = append(childKeys, id)
	}
	slices.Sort(childKeys)
	var activeChildren []activeChild
	for _, id := range childKeys {
		child := a.children[id]
		if child != nil && child.active {
			child.active = false
			if child.descriptor.Mode == "continuable" && child.agentID != "" {
				activeChildren = append(activeChildren, activeChild{agentID: child.agentID, seq: a.NextTurnSeq()})
			}
		}
	}
	a.Mu.Unlock()
	completion := a.ProcessExitCompletion()
	_ = a.closeStreamsAndWorkflows(streams, completion, false)
	a.retireUnfinishedReplies()
	if a.sink != nil {
		for _, child := range activeChildren {
			providerkit.PublishTurnStateTo(a.sink.ChildSink(child.agentID), agent.TurnState{}, child.seq)
		}
	}
	if active {
		a.setTurnState(false)
	}
}

// sortedStreamsLocked returns all tracked session streams in deterministic key order.
// The caller holds Mu.
func (a *Agent) sortedStreamsLocked() []*sessionStream {
	streamIDs := make([]string, 0, len(a.streams))
	for id := range a.streams {
		streamIDs = append(streamIDs, id)
	}
	slices.Sort(streamIDs)
	streams := make([]*sessionStream, 0, len(streamIDs))
	for _, id := range streamIDs {
		streams = append(streams, a.streams[id])
	}
	return streams
}

// closeStreamsAndWorkflows finishes pending tools and resets spans and progress
// for every stream, optionally settles child turn state, and closes open workflows.
// The caller holds dispatchMu.
func (a *Agent) closeStreamsAndWorkflows(streams []*sessionStream, completion agent.MessageCompletion, closeChildren bool) error {
	var cleanupError error
	resetRoot := false
	for _, stream := range streams {
		cleanupError = errors.Join(cleanupError, a.finishPendingTools(stream, completion))
		providerkit.ResetSpansAndProgress(a.streamSink(stream))
		if stream.childAgentID == "" {
			resetRoot = true
		} else if closeChildren {
			cleanupError = errors.Join(cleanupError, a.childTurnState(stream.sessionID, false, completion))
		}
	}
	if !resetRoot {
		providerkit.ResetSpansAndProgress(a.sink)
	}
	a.closeOpenWorkflows(agent.IncompleteTaskStatus(completion))
	return cleanupError
}

func (a *Agent) ProcessExitCompletion() agent.MessageCompletion {
	a.Mu.Lock()
	failed := a.streamFailure != nil
	a.Mu.Unlock()
	if failed {
		return agent.MessageCompletionError
	}
	return a.Process.ProcessExitCompletion()
}

func (a *Agent) stopConnection() {
	if a.streamCancel != nil {
		a.streamCancel()
	}
	if a.conn != nil {
		_ = a.conn.CloseNow()
	}
	if a.rpc.endpoint != nil {
		a.rpc.endpoint.Close()
	}
	if a.streamDone != nil && a.conn != nil {
		<-a.streamDone
	}
}

func (a *Agent) session() string { a.Mu.Lock(); defer a.Mu.Unlock(); return a.sessionID }

func encodeJSON(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode the DeepSeek Harness payload: %w", err)
	}
	return raw, nil
}
