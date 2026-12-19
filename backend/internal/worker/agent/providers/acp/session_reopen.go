package acp

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	// ErrSessionBusy refuses to reopen a session that runs a turn or holds
	// open registry rows: session/close would end that work.
	ErrSessionBusy = errors.New("the session runs a turn or background work")
	// ErrAgentStopped refuses to reopen the session of an agent that stops,
	// and replaces the failure of a request that the stop ended.
	ErrAgentStopped = errors.New("agent is stopped")
	// ErrSessionNotResumed is the failure of a session/resume that followed a
	// session/close that succeeded. The agent then holds no open session
	// under that id, so the next prompt fails until the agent restarts.
	ErrSessionNotResumed = errors.New("resume the closed session")
)

// ReopenSession closes the current session and resumes it under the same id on
// the running ACP process, so the agent reads the configuration of the session
// again and the conversation continues. Grok Build loads the MCP servers of a
// repository that the reader trusted only in a session that opens after the
// trust.
//
// session/close ends the work that the session left running, so ReopenSession
// refuses with ErrSessionBusy while a turn runs or a registry row of the
// session is open: a subagent, a background command or a workflow run. The
// caller tries again when that work ends.
//
// It needs an agent that advertised session/close and resumes a session
// through session/resume. A failed session/close leaves the session open as it
// was. A failed session/resume returns ErrSessionNotResumed. A stop of the
// agent returns ErrAgentStopped, also when it ends a request of the reopen.
func (b *Base) ReopenSession(expected string) error {
	if b.inputAdmissionClosed() {
		return ErrAgentStopped
	}
	b.Mu.Lock()
	closes := b.closesSessions
	b.Mu.Unlock()
	if !closes {
		return errors.New("the agent did not advertise session/close")
	}
	// ClearContext releases sessionMu before refreshing the catalog. Share
	// its dispatch pause until both the response and the updates are applied.
	resume := b.childDispatch.pause()
	defer func() { resume(); b.FlushRegistryObservations() }()
	b.sessionMu.Lock()
	sessionID := b.CurrentSessionID()
	if sessionID != expected || b.inputAdmissionClosed() {
		b.sessionMu.Unlock()
		return ErrAgentStopped
	}
	if sessionID == "" {
		b.sessionMu.Unlock()
		return errors.New("the agent has no session to reopen")
	}
	if b.PromptActive() || b.openRows.any() {
		b.sessionMu.Unlock()
		return ErrSessionBusy
	}
	fields := map[string]any{"sessionId": sessionID}
	if len(b.hooks.CloseSessionMeta) > 0 {
		fields["_meta"] = b.hooks.CloseSessionMeta
	}
	closeParams, err := json.Marshal(fields)
	if err != nil {
		b.sessionMu.Unlock()
		return fmt.Errorf("marshal session/close: %w", err)
	}
	// The resumed session reports its state before its response, as a session
	// that opens does. Buffer those updates until the refresh below has read
	// the response.
	b.beginSessionUpdates()
	if _, err := b.SendRequest(MethodSessionClose, closeParams, b.APITimeout()); err != nil {
		b.sessionMu.Unlock()
		b.finishSessionUpdates()
		if b.inputAdmissionClosed() {
			return fmt.Errorf("%w: close the session: %w", ErrAgentStopped, err)
		}
		return fmt.Errorf("close the session: %w", err)
	}
	resp, err := b.SendRequest(MethodSessionResume, b.ResumeSessionParams(sessionID), b.APITimeout())
	b.Mu.Lock()
	b.sessionClosed = err != nil
	b.Mu.Unlock()
	b.sessionMu.Unlock()
	if err != nil {
		b.finishSessionUpdates()
		if b.inputAdmissionClosed() {
			return fmt.Errorf("%w: resume the session: %w", ErrAgentStopped, err)
		}
		return fmt.Errorf("%w: %w", ErrSessionNotResumed, err)
	}
	if b.refreshFromSession != nil {
		b.refreshFromSession(resp)
	}
	b.finishSessionUpdates()
	return nil
}
