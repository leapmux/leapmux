package junie

import (
	"context"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// junieProvider supplies Junie's native extensions to the ACP provider.
// It owns native session discovery and attachment validation.
// It preserves native metadata for output file paths.
type junieProvider struct {
	acp.Provider
}

// SupportsFork reports that Junie advertises ACP sessionCapabilities.fork.
func (junieProvider) SupportsFork() bool { return true }

// ListStoredSessions reads Junie's own session index; see sessions.go.
func (junieProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return junieStoredSessions(ctx, q)
}

// ValidateAttachment rejects resources that Junie's model input cannot read.
func (junieProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	if attachment.Kind == contracts.AttachmentMediaKindPdf {
		return providerkit.ValidatePDFFile(attachment)
	}
	return providerkit.ValidateTextAndImageAttachment("Junie", attachment)
}
