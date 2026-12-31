package opencode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// openCodeInputIDPrefix identifies user records whose rows the Worker owns.
const openCodeInputIDPrefix = "msg_leapmux_"

type openCodeSessionServices struct {
	sink agent.ProviderServices
	// A zero sequence refuses publication from a retired session.
	claimTurnSequence func() uint64
	// requestRecovery schedules stream restoration without waiting for it.
	requestRecovery func()
	commands        *openCodeCommands
	commandSink     agent.ProviderServices
}

// openCodeSessionRuntime owns admission and activity for one native session.
// operations orders input against settings changes. Native events take mu only.
type openCodeSessionRuntime struct {
	operations sync.Mutex
	mu         sync.Mutex
	ctx        context.Context
	rpc        openCodeRPC
	openCodeSessionServices
	id              string
	parentID        string
	location        openCodeLocation
	selectedAgentID string
	selectedModel   *openCodeModelRef
	// permissions is the permission list of the session, as OpenCode last stated it.
	permissions []openCodePermissionRule
	// effortSelection is the effort that someone chose for this session: a
	// variant option, agent.EffortAuto, or "" when nobody chose one. It stays
	// apart from the variant that the session runs, because OpenCode reports only
	// what runs: a session can run a variant that its agent's configuration gives
	// it, and it runs no variant for Auto and for an effort that nobody chose
	// alike. Only LeapMux's own requests change it, because a native observation
	// cannot tell those states apart.
	effortSelection string
	catalog         openCodeCatalog
	active          bool
	compacting      bool
	activityVersion uint64
	settingsVersion uint64
	admissions      map[string]*openCodeInputAdmission
	replyInputs     map[string]agent.NativeInputReceipt
	steers          map[string]agent.SteerResolution
}

type openCodeInputOptions struct {
	expected   *string
	queueSteer *agent.SteerRequest
}

func newOpenCodeSessionRuntime(ctx context.Context, rpc openCodeRPC, info openCodeSessionInfo, catalog openCodeCatalog, services openCodeSessionServices) (*openCodeSessionRuntime, error) {
	if ctx == nil || rpc.endpoint == nil {
		return nil, errors.New("an OpenCode session requires context and transport")
	}
	if services.sink == nil || services.claimTurnSequence == nil || services.requestRecovery == nil {
		return nil, errors.New("OpenCode session services require output, turn sequencing, and recovery notification")
	}
	if err := openCodeRouteID(info.ID); err != nil {
		return nil, err
	}
	if services.commands == nil {
		services.commands = &openCodeCommands{}
		services.commandSink = services.sink
	}
	services.sink = agent.NewOrderedProviderServices(agent.OutputQueueFor(services.sink), services.sink)
	return &openCodeSessionRuntime{
		ctx: ctx, rpc: rpc, openCodeSessionServices: services,
		id: info.ID, parentID: info.ParentID, location: info.Location,
		selectedAgentID: info.Agent, selectedModel: copyOpenCodeModelRef(info.Model), permissions: info.Permissions, catalog: catalog,
	}, nil
}

func (s *openCodeSessionRuntime) SupportsSteering() bool { return true }
func (s *openCodeSessionRuntime) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return s.submitInput(input, openCodeInputOptions{})
}
func (s *openCodeSessionRuntime) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return s.submitInput(input, openCodeInputOptions{expected: &sessionID})
}
func (s *openCodeSessionRuntime) steerQueuedInput(expected *string, request agent.SteerRequest) (agent.InputDelivery, error) {
	return s.submitInput(request.Input(), openCodeInputOptions{expected: expected, queueSteer: &request})
}

func (s *openCodeSessionRuntime) turnStateLocked() agent.TurnState {
	return agent.TurnState{Active: s.active || s.compacting, Steerable: s.active && !s.compacting}
}
func (s *openCodeSessionRuntime) PublishTurnActive() agent.TurnState {
	s.mu.Lock()
	state, seq := s.turnStateLocked(), s.claimTurnSequence()
	s.mu.Unlock()
	return s.publishState(state, seq)
}

func (s *openCodeSessionRuntime) publishState(state agent.TurnState, seq uint64) agent.TurnState {
	if seq == 0 {
		return agent.TurnState{}
	}
	return providerkit.PublishTurnStateTo(s.sink, state, seq)
}

// setNativeActivity records every native observation, including one equal to
// optimistic input activity. Its version prevents an older HTTP refusal rollback.
func (s *openCodeSessionRuntime) setNativeActivity(active, compacting bool) {
	s.mu.Lock()
	previous := s.turnStateLocked()
	s.active, s.compacting = active, compacting
	s.activityVersion++
	state, seq := s.turnStateLocked(), s.claimTurnSequence()
	s.mu.Unlock()
	if state != previous {
		s.publishState(state, seq)
	}
}

// checkInputActivityLocked requires s.mu.
func (s *openCodeSessionRuntime) checkInputActivityLocked(steer bool) error {
	state := s.turnStateLocked()
	if steer && !state.Steerable {
		return agent.ErrNoActiveTurn
	}
	if !steer && state.Active {
		return agent.ErrAgentBusy
	}
	return nil
}

func (s *openCodeSessionRuntime) submitInput(input agent.Input, options openCodeInputOptions) (_ agent.InputDelivery, sendErr error) {
	var recoverAfter bool
	defer func() {
		if recoverAfter {
			s.requestRecovery()
		}
	}()
	s.operations.Lock()
	defer s.operations.Unlock()
	if err := s.ctx.Err(); err != nil {
		return agent.InputDelivery{}, err
	}
	isSteer := options.queueSteer != nil
	trackSteer := options.queueSteer != nil && options.queueSteer.AttemptID != ""
	trackReply := options.queueSteer == nil || trackSteer
	if result := s.trySubmitCommand(input, options); result != nil {
		recoverAfter = result.recoverAfter
		return result.delivery, result.err
	}
	content := providerkit.JoinMemory(input)
	attachments := input.Attachments
	s.mu.Lock()
	if err := providerkit.CheckInputSession(options.expected, s.id); err != nil {
		s.mu.Unlock()
		return agent.InputDelivery{}, err
	}
	if err := s.checkInputActivityLocked(isSteer); err != nil {
		s.mu.Unlock()
		return agent.InputDelivery{}, err
	}
	model, err := s.catalog.effectiveModel(s.selectedModel, s.selectedAgentID)
	if err != nil {
		s.mu.Unlock()
		return agent.InputDelivery{}, err
	}
	nativeModel := s.catalog.findModel(openCodeModelKey(model))
	sessionID := s.id
	s.mu.Unlock()
	request, err := buildOpenCodePrompt(content, attachments, nativeModel)
	if err != nil {
		return agent.InputDelivery{}, err
	}
	if trackSteer && options.queueSteer.InputID == "" {
		return agent.InputDelivery{}, errors.New("an OpenCode steer requires a queue input")
	}
	request.ID = openCodeInputIDPrefix + id.Generate()
	// Native queued input waits behind pending steer reminders and can miss the next model step.
	// The Worker decides when ordinary input dispatches; both native submissions use steer.
	request.Delivery = "steer"
	s.mu.Lock()
	// Activity can change while the attachment builder validates local data.
	if err := s.checkInputActivityLocked(isSteer); err != nil {
		s.mu.Unlock()
		return agent.InputDelivery{}, err
	}
	previous := s.turnStateLocked()
	seq := s.claimTurnSequence()
	if seq == 0 {
		s.mu.Unlock()
		return agent.InputDelivery{}, agent.ErrInputSessionChanged
	}
	s.active = true
	s.activityVersion++
	version := s.activityVersion
	admission := &openCodeInputAdmission{}
	if s.admissions == nil {
		s.admissions = make(map[string]*openCodeInputAdmission)
	}
	s.admissions[request.ID] = admission
	var receipt agent.NativeInputReceipt
	if trackReply {
		receipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: request.ID}
		if s.replyInputs == nil {
			s.replyInputs = make(map[string]agent.NativeInputReceipt)
		}
		s.replyInputs[request.ID] = receipt
	}
	if trackSteer {
		if s.steers == nil {
			s.steers = make(map[string]agent.SteerResolution)
		}
		s.steers[request.ID] = agent.SteerResolution{InputID: options.queueSteer.InputID, AttemptID: options.queueSteer.AttemptID}
	}
	state := s.turnStateLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.admissions, request.ID)
		if sendErr != nil {
			delete(s.replyInputs, request.ID)
			delete(s.steers, request.ID)
		}
		s.mu.Unlock()
	}()
	s.publishState(state, seq)
	_, err = s.rpc.prompt(s.ctx, sessionID, request)
	if openCodeDeliveryUncertain(err) {
		recoverAfter = true
	}
	s.mu.Lock()
	admitted := admission.admitted
	s.mu.Unlock()
	delivery := agent.InputDelivery{Disposition: agent.InputStartedTurn, Receipt: receipt}
	if isSteer {
		delivery = agent.InputDelivery{Disposition: agent.InputPendingEcho}
	}
	if err == nil || admitted {
		return delivery, nil
	}
	if !openCodeDeliveryUncertain(err) {
		s.mu.Lock()
		if s.activityVersion == version {
			s.active, s.compacting = previous.Active, !previous.Steerable && previous.Active
			s.activityVersion++
		}
		state, seq := s.turnStateLocked(), s.claimTurnSequence()
		s.mu.Unlock()
		s.publishState(state, seq)
		return agent.InputDelivery{}, err
	}
	confirmed, reconcileErr := s.reconcileInput(request.ID, version)
	s.mu.Lock()
	admission.admitted = admission.admitted || confirmed
	confirmed = admission.admitted
	s.mu.Unlock()
	if confirmed {
		return delivery, nil
	}
	return agent.InputDelivery{}, fmt.Errorf("%w: OpenCode did not confirm input delivery: %w", agent.ErrDeliveryUncertain, errors.Join(err, reconcileErr))
}

// reconcileInput separates native activity from an uncertain HTTP outcome.
// An absent input does not prove rejection: an interrupted handler can still
// finish admission. Only its native ID can confirm delivery; this method never
// resubmits it. Native events can announce a later admission normally.
func (s *openCodeSessionRuntime) reconcileInput(inputID string, version uint64) (bool, error) {
	var confirmed bool
	var active map[string]bool
	var admissionErr, activityErr error
	var reads sync.WaitGroup
	reads.Go(func() { confirmed, admissionErr = s.inputAdmitted(inputID, contracts.OpenCodeNativeMessageTypeUser) })
	reads.Go(func() { active, activityErr = s.rpc.activeSessions(s.ctx) })
	reads.Wait()
	s.mu.Lock()
	if admission := s.admissions[inputID]; admission != nil {
		admission.admitted = admission.admitted || confirmed
		confirmed = admission.admitted
	}
	if activityErr != nil {
		s.mu.Unlock()
		return confirmed, errors.Join(admissionErr, activityErr)
	}
	if s.activityVersion == version {
		s.active, s.compacting = active[s.id], false
		s.activityVersion++
	}
	state, seq := s.turnStateLocked(), s.claimTurnSequence()
	s.mu.Unlock()
	s.publishState(state, seq)
	return confirmed, admissionErr
}

// inputAdmitted checks both queued and delivered native records. An error from
// one reader cannot invalidate an input ID confirmed by the other reader.
func (s *openCodeSessionRuntime) inputAdmitted(inputID, kind string) (bool, error) {
	pending, pendingErr := s.rpc.pendingInbox(s.ctx, s.id)
	for _, item := range pending {
		if item.ID == inputID && item.Type == kind {
			return true, pendingErr
		}
	}
	confirmed := false
	historyErr := s.rpc.visitMessages(s.ctx, s.id, func(message openCodeStoredMessage) error {
		if message.ID == inputID && message.Type == kind {
			confirmed = true
		}
		return nil
	})
	return confirmed, errors.Join(pendingErr, historyErr)
}

type openCodeInputAdmission struct{ admitted bool }

func (s *openCodeSessionRuntime) finishPendingSteers() {
	s.mu.Lock()
	pending := s.steers
	s.steers = nil
	s.mu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		resolution := pending[key]
		resolution.Outcome = agent.SteerOutcomeUncertain
		if err := agent.RetainSteerResolution(s.sink, resolution); agent.OutputFailed(err) {
			slog.Warn("could not retire an OpenCode steer", "session_id", s.id, "error", err)
		}
	}
}

func copyOpenCodeModelRef(model *openCodeModelRef) *openCodeModelRef {
	if model == nil {
		return nil
	}
	copied := *model
	return &copied
}

// setEffortSelection sets the effort that LeapMux chose (effortSelection).
func (s *openCodeSessionRuntime) setEffortSelection(selection string) {
	s.mu.Lock()
	s.effortSelection = selection
	s.mu.Unlock()
}

func (s *openCodeSessionRuntime) observeSessionInfo(info openCodeSessionInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info.ID != s.id {
		return fmt.Errorf("the OpenCode session update belongs to %q instead of %q", info.ID, s.id)
	}
	if info.ParentID != s.parentID {
		return fmt.Errorf("the OpenCode session update changes parent ownership from %q to %q", s.parentID, info.ParentID)
	}
	s.selectedAgentID = info.Agent
	s.selectedModel = copyOpenCodeModelRef(info.Model)
	s.permissions = info.Permissions
	s.location = info.Location
	s.settingsVersion++
	return nil
}

func (s *openCodeSessionRuntime) observePermissions(rules []openCodePermissionRule) {
	s.mu.Lock()
	s.permissions = rules
	s.mu.Unlock()
}
