package devin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Devin implements no `session/fork`. It forks a session from one of its steps, and only
// the process that holds the session open can do so. A session has one holder at a time:
// the store keeps a lock for it. So the fork of a tab runs in the process of that tab, and
// the process of the new tab makes the fork only when no other process holds the session.

// readInitializeResponse records whether the agent offers the steps of a session
// (Hooks.InitializeResponse).
func (a *Agent) readInitializeResponse(response []byte) {
	var initialize struct {
		AgentCapabilities struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(response, &initialize) != nil {
		return
	}
	a.stateMu.Lock()
	a.forksSessions = providerkit.RawBool(initialize.AgentCapabilities.Meta[devinMetaRevert])
	a.stateMu.Unlock()
}

// SupportsNativeFork reports whether the running agent can fork its session.
func (a *Agent) SupportsNativeFork() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.forksSessions
}

// ForkHeldSession forks the session that this process holds, for the process of another
// tab (agent.SessionForker).
func (a *Agent) ForkHeldSession(_ context.Context, sessionID string) (forkedID string, held bool, err error) {
	err = a.WithSessionID(func(current string) error {
		if sessionID == "" || sessionID != current || a.IsStopped() {
			return nil
		}
		held = true
		var forkErr error
		forkedID, forkErr = a.forkOpenSession(sessionID, a.APITimeout())
		return forkErr
	})
	return forkedID, held, err
}

// forkSession makes the fork that a new tab starts from (Hooks.ForkSession).
func (a *Agent) forkSession(opts agent.Options) (string, error) {
	if !a.SupportsNativeFork() {
		return "", errors.New("this version of the Devin CLI cannot fork a session")
	}
	sourceID := opts.Session.ForkID()
	if opts.ForkHeldSession != nil {
		forkedID, held, err := opts.ForkHeldSession(a.Context(), sourceID)
		if held {
			return forkedID, err
		}
	}
	timeout := opts.EffectiveStartupTimeout()
	workingDir := opts.Session.ForkSourceWorkingDir()
	if workingDir == "" {
		workingDir = opts.WorkingDir
	}
	if err := a.sessionRequest(acp.MethodSessionLoad, map[string]any{"sessionId": sourceID, "cwd": workingDir, "mcpServers": []any{}}, timeout); err != nil {
		return "", fmt.Errorf("open the source session: %w", err)
	}
	forkedID, err := a.forkOpenSession(sourceID, timeout)
	// The source must not stay locked by the process of the fork.
	closeErr := a.sessionRequest(acp.MethodSessionClose, map[string]any{"sessionId": sourceID, "_meta": devinForcedClose()}, timeout)
	if err == nil && closeErr != nil {
		err = fmt.Errorf("release the source session: %w", closeErr)
	}
	return forkedID, err
}

// devinForcedClose is the `_meta` of a close that also ends the background commands of the
// session and releases its lock. A plain close does neither.
func devinForcedClose() map[string]any {
	return map[string]any{devinMetaForce: true}
}

func (a *Agent) sessionRequest(method string, fields map[string]any, timeout time.Duration) error {
	params, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	_, err = a.SendRequest(method, params, timeout)
	return err
}

// forkOpenSession forks a session that this process holds, behind its last step. It
// returns "" for a session that holds no step yet.
//
// The request states the node behind the step. Devin also takes the id of a step, and then
// forks before it, so that form loses the last turn.
func (a *Agent) forkOpenSession(sessionID string, timeout time.Duration) (string, error) {
	params, err := json.Marshal(map[string]string{"sessionId": sessionID})
	if err != nil {
		return "", err
	}
	raw, err := a.SendRequest(devinListStepsMethod, params, timeout)
	if err != nil {
		return "", fmt.Errorf("list the steps of the session: %w", err)
	}
	var listed struct {
		Steps []struct {
			ForkTargetNodeID *int64 `json:"forkTargetNodeId"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return "", fmt.Errorf("read the steps of the session: %w", err)
	}
	if len(listed.Steps) == 0 {
		return "", nil
	}
	target := listed.Steps[len(listed.Steps)-1].ForkTargetNodeID
	if target == nil {
		return "", errors.New("the last step of the session states no fork target")
	}
	params, err = json.Marshal(map[string]any{"sessionId": sessionID, "targetNodeId": *target})
	if err != nil {
		return "", err
	}
	raw, err = a.SendRequest(devinForkFromStepMethod, params, timeout)
	if err != nil {
		return "", fmt.Errorf("fork the session: %w", err)
	}
	var forked struct {
		SessionID string `json:"forkedSessionId"`
	}
	if err := json.Unmarshal(raw, &forked); err != nil || forked.SessionID == "" {
		return "", errors.New("the fork reply states no session")
	}
	return forked.SessionID, nil
}
