package ohmypi

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/jsonfield"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// ompProvider is Oh My Pi's stateless plugin for its native protocol.
type ompProvider struct {
	agent.ProviderDefaults
}

// ChildCapabilities exposes the native child steering and cancellation commands.
func (ompProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}
}

// ValidateAttachment accepts text, images and PDFs delivered by path.
func (ompProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	return providerkit.ValidateTextImageAndPDFAttachment("Oh My Pi", attachment)
}

// ResolveResumeHandle accepts a session file path or a session ID.
// providerkit.ResolveSessionFileOrIDHandle also validates Pi's two handle formats.
// The Worker stores the file path because omp can resume a file that does not yet exist.
// sessionHandleLocked and the session picker preserve that native behavior.
func (ompProvider) ResolveResumeHandle(handle, homeDir string) (string, error) {
	return providerkit.ResolveSessionFileOrIDHandle(handle, homeDir)
}

// ListStoredSessions reads omp's own session files; see sessions.go.
func (ompProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return storedSessions(ctx, q)
}

// Classify groups lifecycle notifications instead of adding a row for each update.
// Every compaction end creates a boundary, including a refused compact command.
// A compaction start uses live state and has no stored classification.
// A retry and its completion share one retry notice.
func (ompProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var env struct {
		Type         string `json:"type"`
		Command      string `json:"command"`
		Aborted      bool   `json:"aborted"`
		ErrorMessage string `json:"errorMessage"`
		Success      bool   `json:"success"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return agent.NotificationClassification{}
	}
	switch env.Type {
	case contracts.OhMyPiEventAutoCompactionEnd, contracts.OhMyPiEventManualCompactionEnd:
		if env.Aborted || env.ErrorMessage != "" {
			return agent.IncompleteCompactionBoundaryNotification()
		}
		return agent.CompactionBoundaryNotification()
	case contracts.OhMyPiEventAutoRetryStart, contracts.OhMyPiEventAutoRetryEnd:
		return agent.APIRetryNotification()
	case contracts.OhMyPiEventResponse:
		if env.Command != contracts.OhMyPiCommandCompact {
			return agent.NotificationClassification{}
		}
		if !env.Success {
			return agent.IncompleteCompactionBoundaryNotification()
		}
		return agent.CompactionBoundaryNotification()
	default:
		return agent.NotificationClassification{}
	}
}

// IsInterrupt recognizes omp's `abort` command, the frame Interrupt writes.
func (ompProvider) IsInterrupt(content string) bool {
	var frame struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(content), &frame); err != nil {
		return false
	}
	return frame.Type == CommandAbort
}

// ResolveProviderData restores a matched retained partial result on its native start frame.
// A turn that ends before its tool keeps the start frame and last partial result.
// The resolver checks native call identity before it uses that supplement.
func (ompProvider) ResolveProviderData(content agent.MessageContent) []byte {
	if len(content.Supplemental) == 0 {
		return content.Original
	}
	var extra contracts.OhMyPiIncompleteToolSupplement
	if json.Unmarshal(content.Supplemental, &extra) != nil || extra.ToolCallID == "" || len(extra.PartialResult) == 0 {
		return content.Original
	}
	var original map[string]json.RawMessage
	if json.Unmarshal(content.Original, &original) != nil || original == nil {
		return content.Original
	}
	var frameType, toolCallID, toolName string
	if json.Unmarshal(original["type"], &frameType) != nil || frameType != contracts.OhMyPiEventToolExecutionStart {
		return content.Original
	}
	if json.Unmarshal(original[contracts.OhMyPiFrameFieldToolCallID], &toolCallID) != nil || toolCallID != extra.ToolCallID {
		return content.Original
	}
	if json.Unmarshal(original[contracts.OhMyPiFrameFieldToolName], &toolName) != nil || toolName != extra.ToolName {
		return content.Original
	}
	// Return the same bytes when the resolved frame already contains this partial result.
	if jsonfield.Equal(original[contracts.OhMyPiFrameFieldResult], extra.PartialResult) {
		return content.Original
	}
	original[contracts.OhMyPiFrameFieldResult] = extra.PartialResult
	resolved, err := json.Marshal(original)
	if err != nil {
		return content.Original
	}
	return resolved
}

func (ompProvider) ResumeFileIdentity(handle string) (string, bool, error) {
	if !providerkit.SessionFileHandleIsPath(handle) {
		return "", false, nil
	}
	id, err := restartFileIdentity(handle)
	return id, true, err
}

// ResolveControlResponse translates the neutral decision for a plan approval
// into omp's extension_ui_response and queues refusal feedback as a follow-up.
func (ompProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	payload := readOmpControlPayload(ctx.RequestPayload)
	if !payload.isPlanApproval() {
		return agent.DefaultControlResponseResolution(ctx)
	}
	return resolvePlanApproval(ctx, payload)
}

// PlanApprovalOptions applies a permission mode chosen on the plan-approval
// banner (such as Yolo via the Bypass preset). An empty mode leaves the
// session's current approval mode unchanged.
func (ompProvider) PlanApprovalOptions(permissionMode string) map[string]string {
	if permissionMode == "" {
		return nil
	}
	return map[string]string{agent.OptionIDPermissionMode: permissionMode}
}

// PlanApprovalOptionsPrecedeExit is true: Oh My Pi keeps its approval mode apart
// from Plan mode, and applying Yolo live before answering Approve ensures the
// first tool call after plan exit runs without a prompt.
func (ompProvider) PlanApprovalOptionsPrecedeExit() bool { return true }

// PlanExecutionOptions returns the settings for a fresh Clear Context session
// executing an approved plan: leave Plan mode for Default, plus any chosen
// approval mode.
func (p ompProvider) PlanExecutionOptions(permissionMode string) map[string]string {
	options := map[string]string{contracts.OhMyPiOptionMode: contracts.OhMyPiModeDefault}
	maps.Copy(options, p.PlanApprovalOptions(permissionMode))
	return options
}

func restartFileIdentity(path string) (string, error) {
	return sessionstore.ReadJSONLSessionID(path, ohMyPiHeaderSessionID)
}
