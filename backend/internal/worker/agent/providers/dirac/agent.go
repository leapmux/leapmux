package dirac

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// diracSteerMethod is the extension notification that carries steering text
// into a running turn. Dirac advertises it as `_meta["dev.dirac/whisper"]` on
// the initialize response, and answers with `dev.dirac/steering_status`.
const diracSteerMethod = "dev.dirac/whisper"

// Agent manages one Dirac ACP process.
type Agent struct {
	acp.Base
	profileMu             sync.RWMutex
	root                  string
	profileObserved       bool
	openCheckpointArchive func(string) (sessionstore.ArchiveRoot, error)
	resumedSession        string
	clock                 quartz.Clock
	childMu               sync.Mutex
	childStop             chan struct{}
	archiveWG             sync.WaitGroup
	taskletWatch          *diracTaskletWatch
	// claimedMu guards claimedCards, the tool calls whose cards the notice
	// observer consumed (see observeDiracNotice).
	claimedMu    sync.Mutex
	claimedCards map[string]struct{}
	steers       diracSteerState
}

func (a *Agent) archiveProfile() (root string, observed bool) {
	a.profileMu.RLock()
	defer a.profileMu.RUnlock()
	return a.root, a.profileObserved
}

func (a *Agent) checkpointProfile() string {
	root, observed := a.archiveProfile()
	if observed {
		return root
	}
	return ""
}

// This assertion makes a missing Agent method a compile error.
var _ agent.Agent = (*Agent)(nil)

// Agent steers through `dev.dirac/whisper`. Manager.SupportsSteering answers
// false, with no build error, for a provider that stops satisfying
// InputSteerer, so this assertion makes that regression a compile error.
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SteerPreparer = (*Agent)(nil)

// SteerInput sends text into the running turn as a `dev.dirac/whisper`
// notification. Dirac queues it and answers `dev.dirac/steering_status` with
// `queued` or `sent`. A steer that reaches an idle session is refused, because
// the whisper carries no turn to land in and Dirac buffers only the whispers
// that arrive while a session has a pending prompt.
//
// The whisper carries text alone. The Worker saves images and PDFs under
// .leapmux/uploads and puts their paths in the whisper.
// The queue keeps an input with any other attachment for the next turn.
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	wd := a.WorkingDir()
	plan, err := providerkit.PlanPDFInput(wd, request.Content, request.Attachments)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := plan.ValidateRemaining(diracProvider{}.ValidateAttachment); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	images, others, err := providerkit.PlanSteerImages(wd, agent.ClassifyAttachments(plan.Attachments))
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := providerkit.TextOnlySteer("Dirac", others); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	content := images.Text(plan.Content)
	if content == "" {
		return agent.NativeInputReceipt{}, nil
	}
	prepare := func() error {
		if err := images.Write(); err != nil {
			return err
		}
		return plan.Write()
	}
	var tracked *diracPendingSteer
	err = a.WithActivePromptSession(prepare, func(sessionID string) error {
		params, err := json.Marshal(map[string]any{
			"sessionId": sessionID,
			"text":      content,
		})
		if err != nil {
			return fmt.Errorf("marshal the Dirac whisper: %w", err)
		}
		tracked = a.registerDiracSteer(sessionID, request)
		if err := a.SendNotification(diracSteerMethod, params); err != nil {
			a.cancelDiracSteer(tracked)
			return providerkit.ClassifyJSONRPCDeliveryError(diracSteerMethod, err)
		}
		return nil
	})
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	// The turn can end while the whisper writes; a whisper into an ended turn
	// reaches nothing. If Dirac already popped and settled tracked (echoed or
	// dropped), do not return ErrNoActiveTurn and cause a duplicate dispatch.
	if !a.PromptActive() {
		if tracked == nil || a.cancelDiracSteer(tracked) {
			return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
		}
	}
	return agent.NativeInputReceipt{}, nil
}
