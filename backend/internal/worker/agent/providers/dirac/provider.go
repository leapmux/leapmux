package dirac

import (
	"context"
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// diracProvider is the wire-format plugin for Dirac. Dirac speaks ACP with
// `dev.dirac/*` extensions, so the embedded Provider answers every protocol
// question; this type adds the one fact only Dirac knows: where its task
// history lives.
type diracProvider struct {
	acp.Provider
}

// Classify identifies a stored notice chunk as a status notification.
func (diracProvider) Classify(content json.RawMessage) agent.NotificationClassification {
	var chunk struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(content, &chunk) == nil && chunk.Content.Text == contracts.DiracNoticeRetryingApiRequest {
		return agent.StatusNotification()
	}
	return agent.NotificationClassification{}
}

func (diracProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	if attachment.Kind == contracts.AttachmentMediaKindPdf {
		return providerkit.ValidatePDFFile(attachment)
	}
	return providerkit.ValidateTextAndImageAttachment("Dirac", attachment)
}

// SupportsFork reports that Dirac advertises ACP sessionCapabilities.fork.
func (diracProvider) SupportsFork() bool { return true }

// ListStoredSessions reads Dirac's own task-history store; see sessions.go.
func (diracProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return diracStoredSessions(ctx, q)
}
