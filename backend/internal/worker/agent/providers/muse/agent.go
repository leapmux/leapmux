package muse

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent owns one native host and the root and child sessions that the host serves.
type Agent struct {
	*connection
	sink                     agent.ProviderServices
	opts                     agent.Options
	sendMu                   sync.Mutex
	dispatcher               *outputDispatcher
	stateMu                  sync.Mutex
	controlMu                sync.Mutex
	controlQueue             []*controlRecord
	controlDraining          bool
	approvalWork             providerkit.CoalescingWork
	viewWork                 providerkit.CoalescingWork
	logRecoveryWork          providerkit.CoalescingWork
	subscriptionWork         providerkit.CoalescingWork
	sessionID                string
	settings                 optionmap.Map
	effortChoice             string // The effort that someone chose, or "" when nobody chose one (settingsViewLocked). stateMu guards it.
	models                   []*agent.ModelInfo
	sessions                 map[string]*sessionState
	steerLedger              providerkit.IdentifiedSteerLedger
	inFlightSteers           map[museSteerKey]*museInFlightSteer // stateMu protects in-flight steer echo tracking.
	uncertainInput           *museUncertainInput                 // sendMu protects the pending native command identity.
	uncertainChildCommands   map[string]museUncertainInput       // sendMu protects child input retries.
	uncertainChildInterrupts map[string]museUncertainInput       // A stop cannot discard an unresolved input.
}

type museSteerKey struct {
	sessionID string
	commandID string
}

type museInFlightSteer struct {
	ticket providerkit.SteerTicket
	echoed bool
}

type museUncertainInput struct {
	pdfContent string
	sessionID  string
	digest     string
	commandID  string
}

// A native completion can precede transcript projection. The observed state
// retains its turn ownership until the immutable finalization is captured.
type turnCompletionState uint8

const (
	turnCompletionUnobserved turnCompletionState = iota
	turnCompletionObserved
	turnCompletionCaptured
)

type sessionState struct {
	subscriptionLock     chan struct{}
	controls             map[string]controlState
	sink                 agent.ProviderServices
	turnID               string
	items                map[string]*itemState
	itemIndex            *nativeItemIndex
	completed            map[string]turnCompletionState
	log                  *nativeLog
	toolUses             int32
	generation           providerkit.GenerationBuffer
	retry                providerkit.RetryResolution
	retryItems           map[string]bool
	retryNotices         []agent.CapturedTranscript
	compactionLive       map[string]bool
	childKey             string
	childID              string
	parentSessionID      string
	subagentID           string
	retired              bool
	finalizations        []*turnFinalization
	nextItemOrder        uint64
	viewRecovery         *viewRecovery
	viewOverlap          map[[32]byte]struct{}
	childViewRequested   bool
	childViewPrefix      childViewPrefixState
	acceptedViewCursor   *string
	projection           *childProjection
	openingPrompt        *childOpeningPrompt
	childInputCommands   map[string]*museChildInputCommand
	nativeTurn           childNativeTurnState
	nativeHead           *childNativeHead
	settledChildControls map[string]*childControlSettlement
	contextUsage         *nativeContextUsage
	tokenUsage           *nativeTokenUsage
}

// acquireSessionSubscription serializes registration and cleanup for one session.
// The channel wait also ends when the owning native process stops.
func (a *Agent) acquireSessionSubscription(state *sessionState) (func(), error) {
	return a.acquireSessionSubscriptionContext(a.Context(), state)
}

func (a *Agent) acquireSessionSubscriptionContext(ctx context.Context, state *sessionState) (func(), error) {
	if state == nil {
		return nil, agent.ErrChildRouteNotReady
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.stateMu.Lock()
	if state.subscriptionLock == nil {
		state.subscriptionLock = make(chan struct{}, 1)
	}
	slot := state.subscriptionLock
	a.stateMu.Unlock()
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-a.Context().Done():
		return nil, a.Context().Err()
	}
	if err := ctx.Err(); err != nil {
		<-slot
		return nil, err
	}
	if err := a.Context().Err(); err != nil {
		<-slot
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { <-slot }) }, nil
}

type itemState struct {
	params        itemParams
	raw           []byte
	nativeItemRaw json.RawMessage
	registry      *registryPublication
	opened        bool
	forceClosed   bool
	// retainedRevision includes writes that the shared queue owns for retry.
	retainedRevision     int64
	retainedWriteReceipt *agent.TranscriptWriteReceipt
	retainedPublication  *nativeToolPublication
	deltas               map[string]string
	cursors              map[string]bool
	order                uint64
	generationScopes     []string
	lastGenerationField  string
	generationPart       uint64
}

// nativeObject returns the unchanged item object from its stored native source.
// A metadata-only item retains that object until a genuine frame arrives.
func (item *itemState) nativeObject() json.RawMessage {
	if len(item.nativeItemRaw) > 0 {
		return item.nativeItemRaw
	}
	var frame struct {
		Params struct {
			Item json.RawMessage `json:"item"`
		} `json:"params"`
	}
	if json.Unmarshal(item.raw, &frame) != nil {
		return nil
	}
	return frame.Params.Item
}

type inputPart struct {
	Type       string  `json:"type"`
	Text       *string `json:"text,omitempty"`
	Base64Data string  `json:"base64Data,omitempty"`
	MediaType  string  `json:"mediaType,omitempty"`
}

var (
	_ agent.Agent            = (*Agent)(nil)
	_ agent.InputSteerer     = (*Agent)(nil)
	_ agent.ContextCompactor = (*Agent)(nil)
)

func inputParts(text string, attachments []*leapmuxv1.Attachment) ([]inputPart, error) {
	parts := []inputPart{{Type: "text", Text: &text}}
	for _, attachment := range agent.ClassifyAttachments(attachments) {
		if err := (museProvider{}).ValidateAttachment(attachment); err != nil {
			return nil, err
		}
		switch attachment.Kind {
		case contracts.AttachmentMediaKindText:
			attachmentText := providerkit.BuildInlineTextAttachmentBlock(attachment)
			parts = append(parts, inputPart{Type: "text", Text: &attachmentText})
		case contracts.AttachmentMediaKindPdf, contracts.AttachmentMediaKindBinary, contracts.AttachmentMediaKindAudio:
			return nil, fmt.Errorf("the Muse MSP input does not accept %s attachments", attachment.Kind)
		case contracts.AttachmentMediaKindImage:
			parts = append(parts, inputPart{Type: "image", MediaType: attachment.MIMEType, Base64Data: base64.StdEncoding.EncodeToString(attachment.Data)})
		}
	}
	return parts, nil
}

func (a *Agent) PublishTurnActive() agent.TurnState {
	a.stateMu.Lock()
	state := a.sessions[a.sessionID]
	active := state != nil && state.turnID != ""
	a.Mu.Lock()
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	a.stateMu.Unlock()
	return providerkit.PublishTurnStateTo(a.sink, agent.TurnState{Active: active, Steerable: active}, seq)
}

func (a *Agent) SendInput(text string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(nil, text, attachments, nil)
}

func (a *Agent) SendInputForSession(id, text string, attachments []*leapmuxv1.Attachment) (agent.NativeInputReceipt, error) {
	return a.sendInput(&id, text, attachments, nil)
}

func (a *Agent) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	return a.sendInput(nil, request.Content, request.Attachments, &request)
}
func (a *Agent) SupportsSteering() bool { return true }

func (*Agent) SteerRowAtEcho() bool { return true }

// SteerSurvivesTurnEnd keeps an admitted input pending until Muse reports the turn that reads it.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// A PDF retry must use the same command and the same prompt. The path is random,
// so the digest covers the ordered original input before it gains any paths.
// Root sends have no Worker input ID. Only a child can distinguish two otherwise identical inputs.
func musePDFIdentity(target []string, text string, attachments []*leapmuxv1.Attachment) (string, error) {
	encoded, err := json.Marshal(struct {
		Target      []string
		Text        string
		Attachments []*leapmuxv1.Attachment
	}{target, text, attachments})
	if err != nil {
		return "", fmt.Errorf("encode Muse PDF input: %w", err)
	}
	return fmt.Sprintf("pdf:%x", sha256.Sum256(encoded)), nil
}

// The caller holds sendMu. Reusing a prior prompt writes no new files, even if
// the user deleted a previous upload.
func (a *Agent) planMuseInput(prior *museUncertainInput, target []string, text string, attachments []*leapmuxv1.Attachment) (providerkit.PDFInput, string, error) {
	plan, err := providerkit.PlanPDFInput(a.opts.WorkingDir, text, attachments)
	if err != nil || !plan.HasPDFs() {
		return plan, "", err
	}
	digest, err := musePDFIdentity(target, text, attachments)
	if err != nil {
		return providerkit.PDFInput{}, "", err
	}
	if prior != nil && prior.digest == digest {
		plan = providerkit.PDFInput{Content: prior.pdfContent, Attachments: plan.Attachments}
	}
	return plan, digest, nil
}

func (a *Agent) sendInput(expected *string, text string, attachments []*leapmuxv1.Attachment, steerRequest *agent.SteerRequest) (agent.NativeInputReceipt, error) {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	a.stateMu.Lock()
	id := a.sessionID
	state := a.sessions[id]
	turn := ""
	if state != nil {
		turn = state.turnID
	}
	a.stateMu.Unlock()
	if err := providerkit.CheckInputSession(expected, id); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if a.IsStopped() {
		return agent.NativeInputReceipt{}, fmt.Errorf("the Muse agent is stopped")
	}
	steer := steerRequest != nil
	if steer && turn == "" {
		return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
	}
	if !steer && turn != "" {
		return agent.NativeInputReceipt{}, agent.ErrAgentBusy
	}
	method := methodTurnStart
	if steer {
		method = methodTurnSteer
	}
	plan, digest, err := a.planMuseInput(a.uncertainInput, []string{method, id, turn}, text, attachments)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	parts, err := inputParts(plan.Content, plan.Attachments)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	params := map[string]any{"sessionId": id, "input": parts}
	if steer {
		params["expectedTurnId"] = turn
	}
	var pdfContent string
	if digest == "" {
		encoded, err := json.Marshal(params)
		if err != nil {
			return agent.NativeInputReceipt{}, fmt.Errorf("encode the Muse input: %w", err)
		}
		digest = fmt.Sprintf("%x", sha256.Sum256(encoded))
	} else {
		pdfContent = plan.Content
	}
	payload, commandID, err := commandParams(params)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if prior := a.uncertainInput; !steer && prior != nil && prior.sessionID == id && prior.digest == digest {
		commandID = prior.commandID
	}
	if err := plan.Write(); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if plan.HasPDFs() {
		a.stateMu.Lock()
		current := a.sessionID == id && a.currentSessionState(id, state)
		moved := state != nil && state.turnID != turn
		a.stateMu.Unlock()
		if !current {
			return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
		}
		if moved {
			if steer {
				return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
			}
			return agent.NativeInputReceipt{}, agent.ErrAgentBusy
		}
	}
	var steerTicket providerkit.SteerTicket
	var steerKey museSteerKey
	// A control response already has a transcript row, so it supplies no dispatch attempt.
	if steer && steerRequest.AttemptID != "" {
		a.stateMu.Lock()
		if !a.currentSessionState(id, state) || state.turnID != turn {
			a.stateMu.Unlock()
			return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
		}
		steerTicket = a.steerLedger.Add(agent.SteerResolution{
			InputID: steerRequest.InputID, AttemptID: steerRequest.AttemptID,
			Receipt: agent.NativeInputReceipt{SessionID: id, InputID: commandID},
		})
		steerKey = museSteerKey{sessionID: id, commandID: commandID}
		if a.inFlightSteers == nil {
			a.inFlightSteers = make(map[museSteerKey]*museInFlightSteer)
		}
		a.inFlightSteers[steerKey] = &museInFlightSteer{ticket: steerTicket}
		a.stateMu.Unlock()
	}
	a.uncertainInput = nil
	rawResult, err := a.commandWithID(method, payload, commandID, a.APITimeout(), func(raw json.RawMessage, err error) {
		if err != nil {
			return
		}
		var reply turnResult
		if json.Unmarshal(raw, &reply) != nil || reply.TurnID == "" {
			return
		}
		if !steer && (reply.Disposition == museDispositionStarted || reply.StartedNewTurn) {
			a.startTurn(id, reply.TurnID)
		}
	})
	var receipt agent.NativeInputReceipt
	if err == nil && !steer {
		var reply turnResult
		if json.Unmarshal(rawResult, &reply) != nil || reply.TurnID == "" {
			err = fmt.Errorf("%w: Muse did not identify the turn for the input", agent.ErrDeliveryUncertain)
		} else {
			receipt = agent.NativeInputReceipt{SessionID: id, InputID: commandID, TurnID: reply.TurnID}
		}
	}
	steerEchoed := false
	if steerTicket != 0 {
		a.stateMu.Lock()
		if inFlight := a.inFlightSteers[steerKey]; inFlight != nil {
			steerEchoed = inFlight.echoed
			delete(a.inFlightSteers, steerKey)
		}
		if err != nil && !steerEchoed {
			a.steerLedger.Forget(steerTicket)
		}
		a.stateMu.Unlock()
	}
	if err != nil {
		if steerEchoed {
			return agent.NativeInputReceipt{}, nil
		}
		err = providerkit.ClassifyJSONRPCDeliveryError(method, err)
		if !steer && errors.Is(err, agent.ErrDeliveryUncertain) {
			a.uncertainInput = &museUncertainInput{sessionID: id, digest: digest, commandID: commandID, pdfContent: pdfContent}
		}
		return agent.NativeInputReceipt{}, err
	}
	return receipt, nil
}

func (a *Agent) HandleOutput(raw []byte) { a.handleOutput(providerkit.ParseLine(raw)) }
func (a *Agent) Stop() {
	_ = a.close()
	a.subscriptionWork.CloseAndWait()
	a.logRecoveryWork.CloseAndWait()
	a.viewWork.CloseAndWait()
	a.retireHost(a.ProcessExitCompletion())
}
func (a *Agent) Wait() error {
	err := a.wait()
	a.subscriptionWork.CloseAndWait()
	a.logRecoveryWork.CloseAndWait()
	a.viewWork.CloseAndWait()
	a.retireHost(a.ProcessExitCompletion())
	return err
}
