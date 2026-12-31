package copilot

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// copilotFeatureAutoApproval is the runtime's feature flag for Assisted permission
// mode. A session with the flag off refuses `assisted` at session.permissions.setMode
// and answers `{"success":false}`. Copilot 1.0.87 behaves so for session.create and
// for session.resume. A session turns the flag on through the `experiments.flags` map of its
// own configuration or through the runtime configuration file. The
// `experiments.enableExperimentalMode` switch does not turn it on.
const copilotFeatureAutoApproval = "AUTO_APPROVAL"

// copilotSessionConfig is the payload of session.create and session.resume. It preserves
// the configured workspace features when the native SDK opens a session.
//
// Protocol 4 groups the options by concern. The runtime ignores an option at the wrong
// level, so a misplaced field turns a feature off without an error.
type copilotSessionConfig struct {
	SessionID             string `json:"sessionId"`
	ClientName            string `json:"clientName"`
	WorkingDirectory      string `json:"workingDirectory"`
	Model                 string `json:"model,omitempty"`
	EnableConfigDiscovery bool   `json:"enableConfigDiscovery"`
	ContinuePendingWork   *bool  `json:"continuePendingWork,omitempty"`

	SystemMessage *copilotSystemMessage `json:"systemMessage,omitempty"`

	Filesystem  *copilotFilesystemOptions `json:"filesystem,omitempty"`
	Inference   copilotInferenceOptions   `json:"inference"`
	Skills      copilotSkillOptions       `json:"skills"`
	State       copilotStateOptions       `json:"state"`
	Extensions  copilotExtensionOptions   `json:"extensions"`
	Permissions copilotPermissionOptions  `json:"permissions"`
	Interaction copilotInteractionOptions `json:"interaction"`
	Events      copilotEventOptions       `json:"events"`
	Experiments copilotExperimentOptions  `json:"experiments"`
}

// copilotSystemMessage adds a text to the system prompt of the session. The runtime does not store
// it, so a resume states it again.
type copilotSystemMessage struct {
	Mode    string `json:"mode"`
	Content string `json:"content"`
}

type copilotFilesystemOptions struct {
	AdditionalDirectories []string `json:"additionalDirectories"`
}

type copilotInferenceOptions struct {
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	ReasoningSummary string `json:"reasoningSummary"`
}

type copilotSkillOptions struct {
	Enabled bool `json:"enabled"`
}

type copilotStateOptions struct {
	EnableCrossSessionStore bool                  `json:"enableCrossSessionStore"`
	Memory                  *copilotMemoryOptions `json:"memory,omitempty"`
}

// copilotMemoryOptions states whether the session has the own memory of Copilot: its tools
// store_memory and vote_memory, and the facts that it keeps on GitHub.
type copilotMemoryOptions struct {
	Enabled bool `json:"enabled"`
}

type copilotExtensionOptions struct {
	Enabled bool `json:"enabled"`
}

type copilotPermissionOptions struct {
	Request bool `json:"request"`
}

type copilotInteractionOptions struct {
	RequestUserInput    bool `json:"requestUserInput"`
	RequestExitPlanMode bool `json:"requestExitPlanMode"`
	RequestElicitation  bool `json:"requestElicitation"`
}

type copilotEventOptions struct {
	Streaming                      bool `json:"streaming"`
	IncludeSubAgentStreamingEvents bool `json:"includeSubAgentStreamingEvents"`
}

type copilotExperimentOptions struct {
	// Flags turns on the runtime features that LeapMux offers. Both session.create
	// and session.resume read it.
	Flags map[string]bool `json:"flags"`
}

type copilotSessionInfo struct {
	SessionID    string          `json:"sessionId"`
	Mode         string          `json:"mode"`
	ModelState   json.RawMessage `json:"modelState"`
	Capabilities struct {
		UI struct {
			Elicitation bool `json:"elicitation"`
		} `json:"ui"`
	} `json:"capabilities"`
}

func newCopilotSessionConfig(opts agent.Options, sessionID string, resume bool) copilotSessionConfig {
	config := copilotSessionConfig{
		SessionID: sessionID, ClientName: "leapmux", WorkingDirectory: opts.WorkingDir,
		Model: opts.Model(), EnableConfigDiscovery: true,
		Inference:   copilotInferenceOptions{ReasoningEffort: opts.Effort(), ReasoningSummary: "detailed"},
		Skills:      copilotSkillOptions{Enabled: true},
		State:       copilotStateOptions{EnableCrossSessionStore: true},
		Extensions:  copilotExtensionOptions{Enabled: true},
		Permissions: copilotPermissionOptions{Request: true},
		Interaction: copilotInteractionOptions{RequestElicitation: true},
		Events:      copilotEventOptions{Streaming: true, IncludeSubAgentStreamingEvents: true},
		// LeapMux offers Assisted mode and starts a new session in it, so each session,
		// new, resumed or replaced, asks for the flag that the runtime requires for it.
		Experiments: copilotExperimentOptions{Flags: map[string]bool{copilotFeatureAutoApproval: true}},
	}
	if opts.SideQuestion {
		config.EnableConfigDiscovery = false
		config.Skills = copilotSkillOptions{Enabled: false}
		config.State = copilotStateOptions{EnableCrossSessionStore: false, Memory: &copilotMemoryOptions{Enabled: false}}
		config.Extensions = copilotExtensionOptions{Enabled: false}
		config.Interaction = copilotInteractionOptions{}
		config.Events = copilotEventOptions{Streaming: true, IncludeSubAgentStreamingEvents: false}
		config.Experiments = copilotExperimentOptions{}
	}
	if opts.SharedMemory {
		config.State.Memory = &copilotMemoryOptions{Enabled: false}
	}
	if opts.MemoryStartText != "" {
		config.SystemMessage = &copilotSystemMessage{Mode: "append", Content: opts.MemoryStartText}
	}
	if len(opts.AdditionalDirs) > 0 {
		config.Filesystem = &copilotFilesystemOptions{AdditionalDirectories: opts.AdditionalDirs}
	}
	// Explicit event interests retain tool IDs that the SDK's question and plan callbacks omit.
	// The caller registers those interests before it sends input.
	if agent.UsesAccountDefaultModel(config.Model) {
		config.Model = ""
	}
	// EffortAuto runs the model's own default effort. The runtime has no word for it, and
	// the open cannot carry the null reasoningEffort that clears an override, so the open
	// states no effort and the opening path selects Auto after it (switchNativeModel). The
	// runtime accepts the tiers of its catalogue alone, so the sentinel itself must never
	// reach the wire.
	if config.Inference.ReasoningEffort == agent.EffortAuto {
		config.Inference.ReasoningEffort = ""
	}
	if resume {
		// The default interrupts pending work during resume.
		// Request continuation where the runtime supports it.
		// Pending permissions can reappear. Copilot 1.0.83 interrupts suspended questions.
		// Do not suppress session.resume: that event drives pending-work recovery.
		value := true
		config.ContinuePendingWork = &value
	}
	return config
}

// openSession checks the response identity before its caller accepts session state.
// The caller registers the requested identity before this call because startup can produce session events.
func (c *copilotConnection) openSession(opts agent.Options, sessionID string, resume bool, timeout time.Duration) (copilotSessionInfo, error) {
	method := "session.create"
	if resume {
		method = "session.resume"
	}
	config := newCopilotSessionConfig(opts, sessionID, resume)
	return c.sendNativeSessionConfig(method, config, timeout)
}

func (c *copilotConnection) sendNativeSessionConfig(method string, config copilotSessionConfig, timeout time.Duration) (copilotSessionInfo, error) {
	if config.SessionID == "" {
		return copilotSessionInfo{}, fmt.Errorf("the Copilot session ID is empty")
	}
	params, err := json.Marshal(config)
	if err != nil {
		return copilotSessionInfo{}, fmt.Errorf("encode Copilot session configuration: %w", err)
	}
	raw, err := c.SendRequest(method, params, timeout)
	if err != nil {
		return copilotSessionInfo{}, err
	}
	var session copilotSessionInfo
	if err := json.Unmarshal(raw, &session); err != nil {
		return copilotSessionInfo{}, fmt.Errorf("decode Copilot session: %w", err)
	}
	if session.SessionID != config.SessionID {
		return copilotSessionInfo{}, fmt.Errorf("the Copilot response has a different session ID: expected %q, received %q", config.SessionID, session.SessionID)
	}
	if _, err := c.requestSession(config.SessionID, "options.update", map[string]any{
		"inference": map[string]any{"enableReasoningSummaries": true},
	}, timeout); err != nil {
		return copilotSessionInfo{}, fmt.Errorf("enable Copilot reasoning summaries: %w", err)
	}
	return session, nil
}
