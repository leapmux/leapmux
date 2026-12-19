package devin

import (
	"context"
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinProvider is the wire-format plugin for the Devin CLI. It is an ACP provider, and it adds what
// only Devin knows: its session store, its prompts and its native notifications.
type devinProvider struct {
	acp.Provider
}

// SupportsFork reports that Devin can fork a stored session (see fork.go).
func (devinProvider) SupportsFork() bool { return true }

// ListStoredSessions reads the session store of Devin. See sessions.go.
func (devinProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return devinStoredSessions(ctx, q)
}

// PlanModePermissionMode gives the two modes of a plan. Devin leaves the Plan mode for the Code mode
// when the reader approves a plan.
func (devinProvider) PlanModePermissionMode(kind agent.PlanModeControlKind) string {
	switch kind {
	case agent.PlanModeControlEnter:
		return contracts.DevinModePlan
	case agent.PlanModeControlExit:
		return contracts.DevinModeAcceptEdits
	default:
		return ""
	}
}

// Classify identifies the native lines that the Worker stores as notices: a retry of a model request,
// and the end of a compaction.
func (devinProvider) Classify(content json.RawMessage) agent.NotificationClassification {
	var line struct {
		Method string `json:"method"`
		Params struct {
			Status string `json:"status"`
		} `json:"params"`
	}
	if json.Unmarshal(content, &line) != nil {
		return agent.NotificationClassification{}
	}
	switch {
	case line.Method == contracts.DevinMethodConnectionRetry:
		return agent.APIRetryNotification()
	case line.Method == contracts.DevinMethodCompaction && line.Params.Status == contracts.DevinCompactionStatusCompleted:
		return agent.CompactionBoundaryNotification()
	case line.Method == contracts.DevinMethodCompaction && line.Params.Status == contracts.DevinCompactionStatusFailed:
		return agent.IncompleteCompactionBoundaryNotification()
	default:
		return agent.NotificationClassification{}
	}
}

// ResolveControlResponse turns the neutral answer of a plan into one of its options. The answer of the
// agent's own question is already Devin's reply, and the shared resolution would read it as the neutral
// answer to the form of a Model Context Protocol server, because both use one method.
func (p devinProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	switch {
	case isDevinPlanApproval(ctx.RequestPayload):
		return resolveDevinPlanApproval(ctx)
	case isDevinQuestion(ctx.RequestPayload):
		return agent.DefaultControlResponseResolution(ctx)
	default:
		return p.Provider.ResolveControlResponse(ctx)
	}
}

// ValidateAttachment refuses a file that Devin would turn into a placeholder. The Worker saves a PDF file with
// the project and gives Devin its path.
func (devinProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	return providerkit.ValidateTextImageAndPDFAttachment("Devin", attachment)
}

// ChildCapabilities permits the stop of a subagent. Devin has no request that sends a message to one.
func (devinProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsInterrupt: true}
}
