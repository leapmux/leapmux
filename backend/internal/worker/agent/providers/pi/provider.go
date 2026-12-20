package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// piProvider consolidates lifecycle notifications and recognizes the interrupt frame.
// API retries share one slot. Summary retries are transient status until a compaction ends.
// Every compaction end is a boundary. Starts are live state and have no stored row.
// Each extension error stays separate so the transcript preserves partial failures.
type piProvider struct {
	agent.ProviderDefaults
}

// Pi accepts native text and image blocks. A PDF reaches Pi as an uploaded file path.
func (piProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	return providerkit.ValidateTextImageAndPDFAttachment("pi", attachment)
}

// ListStoredSessions reads Pi's native transcripts from sessions.go.
// It returns the session ID that Pi reports at runtime.
// The worker uses that ID to identify duplicate session records.
func (piProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return piStoredSessions(ctx, q)
}

// ResolveResumeHandle accepts a session file path or a session ID.
// Pi's --session flag resolves both forms. A separator or .jsonl suffix identifies a path.
// Other values match the session IDs of the current working directory.
// The shared validator applies each form's rules separately.
// A token validator rejects file paths. A path validator rejects native session IDs.
func (piProvider) ResolveResumeHandle(handle, homeDir string) (string, error) {
	return providerkit.ResolveSessionFileOrIDHandle(handle, homeDir)
}

func (piProvider) Classify(raw json.RawMessage) agent.NotificationClassification {
	var env struct {
		Type         string `json:"type"`
		Aborted      bool   `json:"aborted"`
		ErrorMessage string `json:"errorMessage"`
		Entry        struct {
			Type string `json:"type"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return agent.NotificationClassification{}
	}
	switch env.Type {
	case contracts.PiEventCompactionEnd:
		if env.Aborted || env.ErrorMessage != "" {
			return agent.IncompleteCompactionBoundaryNotification()
		}
		return agent.CompactionBoundaryNotification()
	case contracts.PiEventEntryAppended:
		if env.Entry.Type == contracts.PiEntryTypeCompaction {
			return agent.CompactionBoundaryNotification()
		}
		return agent.NotificationClassification{}
	case contracts.PiEventSummarizationRetryScheduled, contracts.PiEventSummarizationRetryAttemptStart,
		contracts.PiEventSummarizationRetryFinished:
		return agent.StatusNotification()
	case contracts.PiEventAutoRetryStart, contracts.PiEventAutoRetryEnd:
		return agent.APIRetryNotification()
	default:
		return agent.NotificationClassification{}
	}
}

func (piProvider) IsInterrupt(content string) bool {
	var msg struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(content), &msg); err != nil {
		return false
	}
	return msg.Type == "abort"
}

// Pi reads extension_ui_response from stdin. It does not repeat the answer on stdout.
func (piProvider) IsSelfDisplayingControlTool(string) bool { return false }

func (piProvider) PlanModeControl(string) agent.PlanModeControlKind { return agent.PlanModeControlNone }

// Pi has no plan-mode-prompt flow, so it settles no options on approval.
func (piProvider) PlanApprovalOptions(string) map[string]string { return nil }

// SyntheticInterruptNotice returns no notice because Pi records the abort in its own transcript.
func (piProvider) SyntheticInterruptNotice() string { return "" }

// PermissionModeFromRawInput: Pi has no set_permission_mode raw control frame.
func (piProvider) PermissionModeFromRawInput(string) (string, bool) { return "", false }

func (piProvider) ResumeFileIdentity(handle string) (string, bool, error) {
	if !providerkit.SessionFileHandleIsPath(handle) {
		return "", false, nil
	}
	id, err := restartFileIdentity(handle)
	return id, true, err
}

func restartFileIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the selected session is not a regular file")
	}
	lines, _, err := sessionstore.JSONLHead(path, sessionstore.JSONLProbeBytes)
	if err != nil {
		return "", err
	}
	if len(lines) > 0 {
		var header piSessionHeader
		if json.Unmarshal(lines[0], &header) == nil && header.Type == "session" && strings.TrimSpace(header.ID) != "" {
			return header.ID, nil
		}
	}
	return "", errors.New("the selected file has no valid session ID")
}
