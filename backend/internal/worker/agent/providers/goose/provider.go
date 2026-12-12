package goose

import (
	"context"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// gooseProvider is the wire-format plugin for Goose. The embedded Provider
// answers shared ACP questions; Goose handles its own session store and tools.
type gooseProvider struct {
	acp.Provider
}

// ValidateAttachment accepts PDFs for delivery by path and refuses unsupported native blobs.
func (gooseProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	if attachment.Kind == contracts.AttachmentMediaKindPdf {
		return providerkit.ValidatePDFFile(attachment)
	}
	if err := (agent.ProviderDefaults{}).ValidateAttachment(attachment); err != nil {
		return err
	}
	if attachment.Kind == contracts.AttachmentMediaKindBinary {
		return fmt.Errorf("goose does not support %s attachments: %s", attachment.Kind, attachment.Filename)
	}
	return nil
}

// ListStoredSessions reads Goose's own session store; see sessions.go.
func (gooseProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return gooseStoredSessions(ctx, q)
}
