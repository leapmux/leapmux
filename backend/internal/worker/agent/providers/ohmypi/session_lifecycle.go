package ohmypi

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// resumeArgs builds the `--resume` argument that reopens a prior omp session, or
// nothing when there is no handle to reopen.
//
// Resume happens at LAUNCH, through omp's own resolver, and not through the
// switch_session command after startup: that command opens an EMPTY session at a
// path that holds no file and answers success, so a handle that identified no
// session would read as a resume.
//
// The value this reads is the handle the worker stored, which is the handle the
// running process reported, not the one OpenAgent validated. So the rule runs
// again here, and the argument is the handle ResolveResumeHandle RETURNS: the
// path rule normalizes as it checks. A handle that fails the rule fails the
// start; see providerkit.ResumeFailedError.
func resumeArgs(resumeSessionID, homeDir string) ([]string, error) {
	if resumeSessionID == "" {
		return nil, nil
	}
	resolved, err := (ompProvider{}).ResolveResumeHandle(resumeSessionID, homeDir)
	if err != nil {
		return nil, providerkit.ResumeFailedError(resumeSessionID,
			fmt.Errorf("the stored Oh My Pi session handle is not valid: %w", err))
	}
	return []string{"--resume", resolved}, nil
}

// sessionIdentityLocked returns the immutable session identity for transcript
// rows, reply correlation, and control validation. It prefers omp's sessionId
// (which stays constant when omp moves its JSONL file) and falls back to
// sessionFile only when omp reports no sessionId. The caller holds a.Mu.
func (a *Agent) sessionIdentityLocked() string {
	if a.sessionID != "" {
		return a.sessionID
	}
	return a.sessionFile
}

type sessionIdentityUpdate struct {
	sessionChanged bool
	handleChanged  bool
	sessionID      string
	resumeHandle   string
}

func (u sessionIdentityUpdate) publish(sink agent.SessionServices) {
	if sink == nil {
		return
	}
	if u.sessionChanged && u.sessionID != "" {
		sink.UpdateSessionID(u.sessionID)
	}
	if u.handleChanged && u.resumeHandle != "" {
		sink.UpdateSessionHandle(u.resumeHandle)
	}
}

// sessionState takes the fields of a get_state response that the worker reads.
//
// The response is large -- it carries the system prompt and every tool's schema,
// about 100 KB. The worker reads it at startup, after context replacement,
// and when a model change, local command, or failed settings write requires a refresh.
type sessionState struct {
	Model *struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
	} `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
	// ConfiguredThinkingLevel is the level that omp is configured to: "auto" while
	// it runs its own auto, else the level that it runs.
	ConfiguredThinkingLevel string `json:"configuredThinkingLevel"`
	FastModeEnabled         *bool  `json:"fastModeEnabled"`
	PlanModeEnabled         *bool  `json:"planModeEnabled"`
	SessionID               string `json:"sessionId"`
	SessionFile             string `json:"sessionFile"`
}

// applyState records the native model, thinking level, fast-mode state, and session identity.
//
// A chosen effort follows the level that omp is configured to, so a chosen Auto reads
// as Auto while omp runs its own auto, and a chosen level reads as omp's clamp of it.
// An effort that nobody chose stays unset: the configured level, omp's own auto
// included, is observed only (configuredThinking). omp states no level for a model
// that does not reason, which runs "off". A state that states no configured level
// cannot tell omp's auto apart from a level, so a held or configured Auto stays.
func (a *Agent) applyState(raw json.RawMessage) sessionIdentityUpdate {
	if len(raw) == 0 {
		return sessionIdentityUpdate{}
	}
	var state sessionState
	if err := json.Unmarshal(raw, &state); err != nil {
		slog.Warn("omp get_state decode failed", "agent_id", a.AgentID(), "error", err)
		return sessionIdentityUpdate{}
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	hasModel := state.Model != nil && state.Model.ID != ""
	if state.FastModeEnabled != nil {
		a.fastMode = *state.FastModeEnabled
	}
	if state.PlanModeEnabled != nil {
		a.planMode = *state.PlanModeEnabled
	}
	if hasModel {
		a.applyReportedModelLocked(joinModelID(state.Model.Provider, state.Model.ID))
	}
	level := state.ThinkingLevel
	if level == "" && hasModel {
		level = thinkingOff
	}
	if level != "" {
		a.effectiveThinking = level
		configured := state.ConfiguredThinkingLevel
		if configured == "" {
			configured = a.configuredWithoutReportLocked(level)
		}
		a.configuredThinking = configured
		if a.thinkingLevel != "" {
			a.thinkingLevel = configured
		}
	}
	return a.applySessionIdentityLocked(state.SessionID, state.SessionFile)
}

// configuredWithoutReportLocked returns the level that omp is configured to, from a
// report that states only the level that runs (level). Such a report cannot tell omp's
// own auto apart from a level, so a selected Auto, or omp's auto that its configuration
// selected for an unset effort, stays auto. The caller holds a.Mu.
func (a *Agent) configuredWithoutReportLocked(level string) string {
	if a.thinkingLevel == agent.EffortAuto || (a.thinkingLevel == "" && a.configuredThinking == agent.EffortAuto) {
		return agent.EffortAuto
	}
	return level
}

// applySessionIdentityLocked records the session id and file. The caller holds
// a.Mu.
//
// The id and the file identify ONE session, so a new id replaces both: keeping the
// previous file beside a new id would persist a resume handle for the session omp
// just replaced.
func (a *Agent) applySessionIdentityLocked(sessionID, sessionFile string) sessionIdentityUpdate {
	prevIdentity := a.sessionIdentityLocked()
	prevFile := a.sessionFile
	sessionReplaced := sessionID != "" && sessionID != a.sessionID
	switch {
	case sessionReplaced:
		a.sessionID = sessionID
		a.sessionFile = sessionFile
	case sessionFile != "":
		a.sessionFile = sessionFile
	}
	newIdentity := a.sessionIdentityLocked()
	return sessionIdentityUpdate{
		sessionChanged: newIdentity != prevIdentity,
		handleChanged:  sessionReplaced || a.sessionFile != prevFile,
		sessionID:      newIdentity,
		resumeHandle:   a.sessionFile,
	}
}

// ClearContext starts a fresh omp session on the running process.
//
// omp's new_session answers with a cancellation flag alone, so a get_state
// follows it for the new session's file. new_session also clears omp's own
// subagent registry, so the subagents the replaced session ran end here too.
func (a *Agent) ClearContext(string) (string, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	raw, err := a.sendCommand(CommandNewSession, nil, a.APITimeout())
	if err != nil {
		return "", err
	}
	var response struct {
		Cancelled *bool `json:"cancelled"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", fmt.Errorf("read the omp new_session response: %w", err)
	}
	if response.Cancelled == nil {
		return "", fmt.Errorf("the omp new_session response has no cancellation status")
	}
	if *response.Cancelled {
		return "", agent.ErrContextClearCancelled
	}
	a.finishOpenCompactions()
	a.steers.DropAll()
	a.steers.Settle(a.sink)
	a.retireOpenReplies(agent.SteerOutcomeDropped)
	stateRaw, err := a.sendCommand(CommandGetState, nil, a.APITimeout())
	if err != nil {
		return "", fmt.Errorf("read the new omp session: %w", err)
	}

	root := a.rootConversation()
	a.flushGeneration(root, agent.MessageCompletionInterrupted)
	a.persistIncompleteTools(root, agent.MessageCompletionInterrupted)
	a.closeSubagents(subagentStatusForCompletion(agent.MessageCompletionInterrupted))
	a.closeAllShells()
	a.Mu.Lock()
	prevModel, prevEffort := a.model, a.thinkingLevel
	prevFastMode, prevPlanMode := a.fastMode, a.planMode
	a.Mu.Unlock()
	a.applyState(stateRaw)
	a.Mu.Lock()
	a.turn.clear()
	root.closedSpans.Reset()
	a.usage.reset()
	sessionID, sessionFile := a.sessionIdentityLocked(), a.sessionFile
	settingsChanged := a.model != prevModel || a.thinkingLevel != prevEffort || a.fastMode != prevFastMode || a.planMode != prevPlanMode
	settings := a.currentSettingsLocked()
	a.Mu.Unlock()
	a.PublishTurnActive()
	providerkit.ResetSpansAndProgress(a.sink)
	if settingsChanged {
		a.sink.PersistSettingsRefresh(settings)
	}
	// A goal belongs to the session it was set in, and the new session has none.
	a.sink.ClearGoal(false)
	if sessionID == "" {
		return "", fmt.Errorf("the new omp session has no handle")
	}
	a.sink.UpdateSessionID(sessionID)
	if sessionFile != "" {
		a.sink.UpdateSessionHandle(sessionFile)
	}
	return sessionID, nil
}
