package grok

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// grokInterjectMethod steers a running turn. Grok does not advertise it in its
// initialize response, so the provider states it.
const grokInterjectMethod = "_x.ai/interject"

// grokCompactCommand is the prompt that compacts the conversation. It runs as a
// turn of its own, which the queue expects of a compaction.
const grokCompactCommand = "/compact"

// Agent manages a single Grok Build process.
type Agent struct {
	acp.Base

	// stateMu guards every field below. The reader goroutine writes most of
	// them and the worker's goroutines read them, and none is held across a
	// call into the base or the sink.
	stateMu  sync.Mutex
	approval approvalState
	turns    turnState
	children childState
	controls controlIndex
	// goal is the last goal that goal_updated reported for the main session,
	// or nil when no goal exists. An auto-pause notice adds its reason to it.
	goal *grokGoalUpdate
	// trust follows the repository trust of the current session (trust.go).
	trust trustState
	// runTrust is set for an agent of a run, which rejects a folder trust request
	// instead of asking the user. configure sets it before the process starts.
	runTrust *agent.RunTrust
	// retryResolution folds the native retry rows of one turn and resolves
	// them at the first genuine model output after the retry.
	retryResolution providerkit.RetryResolution
}

// This assertion makes a missing Agent method a compile error.
var _ agent.Agent = (*Agent)(nil)

// Agent steers. Manager.SupportsSteering answers false, with no build error, for a
// provider that stops satisfying InputSteerer, so this assertion makes that
// regression a compile error.
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerPreparer = (*Agent)(nil)

// Agent compacts through Grok's own `/compact` turn.
var _ agent.ContextCompactor = (*Agent)(nil)

// SteerInput sends text into the running turn and returns its native receipt
// when the request supplies a queue input ID. Grok delivers the input at the
// next safe point, after the running tool call, and echoes it on
// `_x.ai/session/interjection`.
//
// Grok Build 2.0 states no point at which the model reads an interjection, so
// LeapMux cannot prove which reply answers the steer: its reply is unproved as
// soon as Grok queues it (retireUnprovedGrokSteer).
//
// A steer that reaches an idle session is not lost: Grok runs it as a turn of
// its own, which the queue notification then reports as an agent turn.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	content, attachments := providerkit.JoinInertMemory(request.Input(), memory.AnyReference), request.Attachments
	if !a.PromptActive() {
		return agent.InputDelivery{}, agent.ErrNoActiveTurn
	}
	text, images, err := grokSteerContent(content, agent.ClassifyAttachments(attachments))
	if err != nil {
		return agent.InputDelivery{}, err
	}
	var receipt agent.NativeInputReceipt
	err = a.WithSessionID(func(sessionID string) error {
		nativeID := uuid.NewString()
		params := map[string]any{
			"sessionId":      sessionID,
			"text":           text,
			"interjectionId": nativeID,
		}
		// The structured blocks carry an image, which the text cannot. Grok reads
		// the first text block in place of `text`, so that block repeats it.
		if len(images) > 0 {
			params["content"] = acp.BuildPromptBlocks(text, images)
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("marshal the Grok steer: %w", err)
		}
		if _, err := a.SendRequest(grokInterjectMethod, raw, a.APITimeout()); err != nil {
			if providerkit.HasJSONRPCErrorCode(err, -32602) {
				return agent.ErrNoActiveTurn
			}
			return providerkit.ClassifyJSONRPCDeliveryError(grokInterjectMethod, err)
		}
		if request.InputID != "" {
			receipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: nativeID}
			a.retireUnprovedGrokSteer(a.Sink(), receipt)
		}
		return nil
	})
	if err != nil {
		return agent.InputDelivery{}, err
	}
	return agent.InputAdmitted.WithReceipt(receipt, nil)
}

// retireUnprovedGrokSteer states that LeapMux cannot prove which reply answers
// the steer of receipt, a steer of the main session or a message to a
// subagent. Grok Build 2.0 acknowledges each one when it queues it, and no
// update marks the point at which the model reads it.
func (a *Agent) retireUnprovedGrokSteer(sink agent.ProviderServices, receipt agent.NativeInputReceipt) {
	if err := sink.RetireNativeInputTurn(receipt, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED); agent.OutputFailed(err) {
		slog.Warn("retire the unproved Grok steer", "agent_id", a.AgentID(), "error", err)
	}
}

// grokSteerContent prepares the text and images that Grok's interjection reads.
// Grok reads nothing else
// (`split_content` in extensions/content.rs keeps the first text block and the
// images), and it answers `queued` whatever else the steer holds. So:
//
//   - A text attachment is inlined into the text, where the model reads it.
//   - An image becomes an image block.
//   - Any other attachment (a PDF, a binary file) refuses the whole steer
//     with ErrSteeringUnsupported, so the queue keeps the input and sends it as
//     the next turn. A session/prompt carries the file as a resource, which
//     Grok reads. A steer that dropped the file would let the model answer
//     without it, and nothing would tell the reader.
//   - A steer with no text is refused the same way. Grok Build 2.0 refuses an
//     interjection without text ("empty interjection"), even one that carries
//     an image.
func grokSteerContent(content string, attachments []agent.ClassifiedAttachment) (string, []agent.ClassifiedAttachment, error) {
	parts := make([]string, 0, len(attachments)+1)
	if content != "" {
		parts = append(parts, content)
	}
	var images []agent.ClassifiedAttachment
	for _, attachment := range attachments {
		switch attachment.Kind {
		case contracts.AttachmentMediaKindText:
			parts = append(parts, providerkit.BuildInlineTextAttachmentBlock(attachment))
		case contracts.AttachmentMediaKindImage:
			images = append(images, attachment)
		default:
			return "", nil, fmt.Errorf("%w: a steer to Grok Build carries text and images only, so %q goes in the next turn",
				agent.ErrSteeringUnsupported, attachment.Filename)
		}
	}
	text := strings.Join(parts, "\n\n")
	if strings.TrimSpace(text) == "" {
		return "", nil, fmt.Errorf("%w: a steer to Grok Build needs text, so this input goes in the next turn", agent.ErrSteeringUnsupported)
	}
	return text, images, nil
}

// CompactContext asks Grok to compact the conversation. Grok's own `/compact`
// makes the summary turn, and reports its size on an `auto_compact_completed`
// notification.
func (a *Agent) CompactContext() error {
	_, err := a.SendInput(agent.Input{Text: grokCompactCommand})
	return err
}
