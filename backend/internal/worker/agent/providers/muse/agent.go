package muse

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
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
	resumeOutput *agent.ResumeOutput
	resumeFrames *providerkit.ResumeFrames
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
	mcpStartupWork           providerkit.CoalescingWork
	skillsWork               providerkit.CoalescingWork
	liveCommands             []agent.CommandEntry
	liveCommandsReady        bool
	skillsAttempted          bool
	liveCommandsRev          uint64
	seenSkills               map[string]struct{}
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
	// profiles are the built-in profiles that the host offers (museProfileCatalog), and
	// profileID is the profile that the root session committed. stateMu guards both.
	profiles           museProfileCatalog
	profileID          string
	accountIdentityKey string
	// quotaWindow and quotaWeekly retain the last seen 5h and 7d quota windows
	// so partial single-window usage updates never erase the sibling window or
	// treat an omitted window as recovered. stateMu guards both.
	quotaWindow *nativeQuotaWindow
	quotaWeekly *nativeQuotaWindow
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
	// payload is what the first delivery sent, and memory is its block. Muse refuses another
	// payload under the same command ID, so a retry repeats the bytes.
	payload map[string]any
	memory  string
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
	subscriptionLock      chan struct{}
	controls              map[string]controlState
	sink                  agent.ProviderServices
	turnID                string
	items                 map[string]*itemState
	itemIndex             *nativeItemIndex
	completed             map[string]turnCompletionState
	log                   *nativeLog
	toolUses              int32
	generation            providerkit.GenerationBuffer
	retry                 providerkit.RetryResolution
	retryItems            map[string]bool
	retryNotices          []agent.CapturedTranscript
	compactionLive        map[string]bool
	childKey              string
	childID               string
	parentSessionID       string
	subagentID            string
	retired               bool
	finalizations         []*turnFinalization
	nextItemOrder         uint64
	viewRecovery          *viewRecovery
	viewOverlap           map[[32]byte]struct{}
	childViewRequested    bool
	childViewPrefix       childViewPrefixState
	acceptedViewCursor    *string
	projection            *childProjection
	openingPrompt         *childOpeningPrompt
	childInputCommands    map[string]*museChildInputCommand
	nativeTurn            childNativeTurnState
	nativeHead            *childNativeHead
	settledChildControls  map[string]*childControlSettlement
	contextUsage          *nativeContextUsage
	tokenUsage            *nativeTokenUsage
	lastCumulativeCostUSD float64
	hasCumulativeCostUSD  bool
	// interruptedTurnID is the current turn after Muse admits its interrupt. Muse 1.5.0
	// commits the text that the interrupt cuts as a completed item, and that frame equals
	// the frame of a whole text. Only the cancelled turn end states the cut.
	interruptedTurnID string
	// judgeReviews holds the approvals that the model of the :auto-review profile
	// reviews, by approval ID, until each approval resolves (judge_review.go).
	judgeReviews map[string]*judgeReview
	// childApprovals holds the session that owns each approval that this session raises
	// for a child, by approval ID, until the approval resolves (approvalOwnerLocked).
	childApprovals map[string]string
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
	// heldForTurnEnd marks a text item that completed after Muse admitted the interrupt
	// of its turn. The turn end persists it with the outcome of the turn.
	heldForTurnEnd bool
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
	Name       string  `json:"name,omitempty"`
	Path       string  `json:"path,omitempty"`
}

var (
	_ agent.Agent              = (*Agent)(nil)
	_ agent.InputSteerer       = (*Agent)(nil)
	_ agent.ContextCompactor   = (*Agent)(nil)
	_ agent.LiveQuotaRefresher = (*Agent)(nil)
)

func inputParts(text string, classified []agent.ClassifiedAttachment) ([]inputPart, error) {
	parts := []inputPart{{Type: "text", Text: &text}}
	for _, attachment := range classified {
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

func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInput(nil, input, nil))
}

func (a *Agent) SendInputForSession(id string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInput(&id, input, nil))
}

func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputPendingEcho.WithReceipt(a.sendInput(nil, request.Input(), &request))
}
func (a *Agent) SupportsSteering() bool { return true }

func (*Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

// SteerSurvivesTurnEnd keeps an admitted input pending until Muse reports the turn that reads it.
func (*Agent) SteerSurvivesTurnEnd() bool { return true }

// museInputIdentity hashes the ordered pre-expansion input into a stable retry
// identity without allocating a base64 copy of attachment bytes. PDF paths are
// random per dispatch, so hashing original inputs lets retries reuse the same
// command UUID and saved PDF paths.
func museInputIdentity(target []string, text string, attachments []*leapmuxv1.Attachment) string {
	h := sha256.New()
	var lenBuf [8]byte
	writeLen := func(n int) {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(n))
		_, _ = h.Write(lenBuf[:])
	}
	writeStr := func(s string) {
		writeLen(len(s))
		_, _ = h.Write([]byte(s))
	}
	writeLen(len(target))
	for _, part := range target {
		writeStr(part)
	}
	writeStr(text)
	writeLen(len(attachments))
	for _, att := range attachments {
		if att == nil {
			_, _ = h.Write([]byte{0})
			continue
		}
		_, _ = h.Write([]byte{1})
		writeStr(att.Filename)
		writeStr(att.MimeType)
		writeLen(len(att.Data))
		_, _ = h.Write(att.Data)
	}
	return fmt.Sprintf("in:%x", h.Sum(nil))
}

// planMuseInput prepares PDF paths and reuses a prior uncertain PDF prompt when
// the pre-expansion input matches, writing no new files on retry.
func (a *Agent) planMuseInput(prior *museUncertainInput, target []string, text string, attachments []*leapmuxv1.Attachment) (providerkit.PDFInput, string, bool, error) {
	var digest string
	if prior != nil {
		digest = museInputIdentity(target, text, attachments)
		if prior.digest == digest && prior.pdfContent != "" {
			var residual []agent.ClassifiedAttachment
			for _, att := range agent.ClassifyAttachments(attachments) {
				if att.Kind != contracts.AttachmentMediaKindPdf {
					residual = append(residual, att)
				}
			}
			return providerkit.PDFInput{Content: prior.pdfContent, Attachments: residual}, digest, true, nil
		}
	}
	plan, err := providerkit.PlanPDFInput(a.opts.WorkingDir, text, attachments)
	if err != nil {
		return providerkit.PDFInput{}, "", false, err
	}
	return plan, digest, plan.HasPDFs(), nil
}

func (a *Agent) sendInput(expected *string, message agent.Input, steerRequest *agent.SteerRequest) (agent.NativeInputReceipt, error) {
	// The identity of a retry has the text of the user only. The Worker gives the retry the present
	// block, which can be another one.
	text, attachments := message.Text, message.Attachments
	steer := steerRequest != nil
	var priorCopy *museUncertainInput
	if !steer {
		a.sendMu.Lock()
		if a.uncertainInput != nil {
			cp := *a.uncertainInput
			priorCopy = &cp
		}
		a.sendMu.Unlock()
	}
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
	if _, _, isSlash := agent.LeadingSlashCommand(text); isSlash {
		a.ensureSkillsLoaded()
	}
	target := []string{method, id, turn}
	var parts []inputPart
	var plan providerkit.PDFInput
	var digest string
	var hasPDFContent bool
	if handledSkill, skillParts, skillErr := a.tryBuildSkillInputParts(message, steer); handledSkill {
		if skillErr != nil {
			return agent.NativeInputReceipt{}, skillErr
		}
		parts = skillParts
	} else {
		var err error
		plan, digest, hasPDFContent, err = a.planMuseInput(priorCopy, target, text, attachments)
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
		parts, err = inputParts(providerkit.JoinMemory(agent.Input{Text: plan.Content, Memory: message.Memory}), plan.Attachments)
		if err != nil {
			return agent.NativeInputReceipt{}, err
		}
	}
	params := map[string]any{"sessionId": id, "input": parts}
	if steer {
		params["expectedTurnId"] = turn
	} else {
		if message.Memory != "" {
			// Muse shows this text and takes the title of a session from it. A steer has no such field.
			params["displayText"] = text
		}
		if a.opts.WorkingDir != "" {
			// MSP replaces roots on turn/start. Resume and fork cannot take them.
			params["workspaceRoots"] = a.workspaceRoots()
		}
	}
	var pdfContent string
	if hasPDFContent {
		pdfContent = plan.Content
	}
	payload, commandID, err := commandParams(params)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := plan.Write(); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	if a.IsStopped() {
		return agent.NativeInputReceipt{}, fmt.Errorf("the Muse agent is stopped")
	}
	var steerTicket providerkit.SteerTicket
	var steerKey museSteerKey
	a.stateMu.Lock()
	current := a.sessionID == id && (state == nil && a.sessions[id] == nil || state != nil && a.currentSessionState(id, state))
	moved := state != nil && state.turnID != turn
	if steer {
		if !current || moved {
			a.stateMu.Unlock()
			return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
		}
		// A control response already has a transcript row, so it supplies no dispatch attempt.
		if steerRequest.AttemptID != "" {
			steerTicket = a.steerLedger.Add(agent.SteerResolution{
				InputID: steerRequest.InputID, AttemptID: steerRequest.AttemptID,
				Receipt: agent.NativeInputReceipt{SessionID: id, InputID: commandID},
			})
			steerKey = museSteerKey{sessionID: id, commandID: commandID}
			if a.inFlightSteers == nil {
				a.inFlightSteers = make(map[museSteerKey]*museInFlightSteer)
			}
			a.inFlightSteers[steerKey] = &museInFlightSteer{ticket: steerTicket}
		}
		a.stateMu.Unlock()
	} else {
		a.stateMu.Unlock()
		if !current {
			return agent.NativeInputReceipt{}, agent.ErrInputSessionChanged
		}
		if moved {
			return agent.NativeInputReceipt{}, agent.ErrAgentBusy
		}
	}
	sentMemory := message.Memory
	if !steer {
		if prior := a.uncertainInput; prior != nil && prior.sessionID == id {
			if digest == "" {
				digest = museInputIdentity(target, text, attachments)
			}
			if prior.digest == digest {
				commandID = prior.commandID
				if prior.payload != nil {
					payload, sentMemory = prior.payload, prior.memory
				}
			}
		}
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
			receipt = agent.NativeInputReceipt{SessionID: id, InputID: commandID, TurnID: reply.TurnID, WithoutMemory: sentMemory != message.Memory}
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
			if digest == "" {
				digest = museInputIdentity(target, text, attachments)
			}
			a.uncertainInput = &museUncertainInput{sessionID: id, digest: digest, commandID: commandID, pdfContent: pdfContent, payload: payload, memory: sentMemory}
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
	a.mcpStartupWork.CloseAndWait()
	a.skillsWork.CloseAndWait()
	a.retireHost(a.ProcessExitCompletion())
}
func (a *Agent) Wait() error {
	err := a.wait()
	a.subscriptionWork.CloseAndWait()
	a.logRecoveryWork.CloseAndWait()
	a.viewWork.CloseAndWait()
	a.mcpStartupWork.CloseAndWait()
	a.skillsWork.CloseAndWait()
	a.retireHost(a.ProcessExitCompletion())
	return err
}
