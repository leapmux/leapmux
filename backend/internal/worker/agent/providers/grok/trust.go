package grok

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Grok Build 2.0 records the reader's trust of a repository, but the session
// that asked keeps the configuration it opened with: its project MCP servers
// never start, and a call reads "MCP server does not exist". A session that
// opens after the trust loads them. So when the reader trusts the repository,
// the agent closes the session and resumes it under the same id
// (acp.Base.ReopenSession), and the conversation continues with the trusted
// configuration.
//
// session/close ends the work that the session left running, so the reopen
// waits while a turn, a subagent, a background command or a workflow run of
// the session runs, and the transcript says so, and says so again when the
// configuration loads. The end of a prompt, of a turn of Grok's own, and of
// the last background task each try again (acp.Hooks.BackgroundTasksEnded). A
// reopen that fails states its reason in the transcript.
//
// Grok Build 2.0 asks nothing in a linked worktree of a repository that it trusts:
// its list has the main checkout, and it finds that checkout by itself. So an agent
// of a run (agent.Options.RunTrust) needs no trust from LeapMux in a new worktree.
// A request that still arrives is about a repository that the user never trusted,
// and the agent rejects it at once (rejectTrustForRun).

const (
	// grokTrustWaitText tells the reader that the trusted configuration loads
	// when the work of the session ends.
	grokTrustWaitText = "Grok Build loads the configuration of the trusted working folder, such as its MCP servers, after the running turn and background tasks end."
	// grokTrustLoadedText tells the reader that the configuration that
	// grokTrustWaitText announced loaded.
	grokTrustLoadedText = "Grok Build loaded the configuration of the trusted working folder."
)

// trustState follows the repository trust of the current session. Guarded by
// Agent.stateMu.
type trustState struct {
	// requests maps the wire id of each folder trust request that waits for
	// its answer to the session that asked.
	requests map[string]string
	// reopen identifies the trusted session until its configuration loads.
	reopen string
	// reopening states that a reopen runs now.
	reopening bool
	// again states that work ended while a reopen ran. A reopen that found the
	// session busy then tries once more.
	again bool
	// waitNoted states that the transcript says that the reopen waits for the
	// work of the session. The reopen that ends the wait then says that the
	// configuration loaded.
	waitNoted bool
}

// grokRunConfiguration is what Grok does not load from an untrusted repository, in
// the words of SessionServices.NoteUntrustedFolder.
var grokRunConfiguration = []string{"Grok Build configuration"}

// rejectTrustForRun answers a folder trust request of an agent of a run, and
// reports false for every other agent. Grok keeps the rejection for the rest of
// this process and stores nothing, so an agent that starts later asks again.
//
// The write does not wait, because the reader goroutine calls this.
func (a *Agent) rejectTrustForRun(line *providerkit.ParsedLine) bool {
	if a.runTrust == nil {
		return false
	}
	a.SendResponseDetached(line.ID, map[string]string{contracts.GrokReplyFieldOutcome: contracts.GrokTrustOutcomeReject}, "reject the folder trust of a run")
	a.Sink().NoteUntrustedFolder(grokTrustFolder(providerkit.RawFields(line.Params)), grokRunConfiguration)
	return true
}

// rememberTrustRequest records a folder trust request of sessionID under its
// wire id, so its answer can be read.
func (a *Agent) rememberTrustRequest(wireKey, sessionID string) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.trust.requests == nil {
		a.trust.requests = make(map[string]string)
	}
	a.trust.requests[wireKey] = sessionID
}

// SendRawInput writes one frame to Grok. An answer that trusts the repository
// of the current session then reopens the session (reopenTrustedSession).
func (a *Agent) SendRawInput(input agent.RawInput) error {
	if err := a.Base.SendRawInput(input); err != nil {
		return err
	}
	if a.observeTrustAnswer(input.Data) {
		a.reopenTrustedSession()
	}
	return nil
}

// observeTrustAnswer reads one frame that LeapMux sent Grok, and reports
// whether it trusted the repository of the current session: the answer to a
// remembered folder trust request, with Grok's `trust` outcome.
func (a *Agent) observeTrustAnswer(frame []byte) bool {
	wireID, _, found := agent.ExtractJSONRPCID(frame)
	if !found {
		return false
	}
	identity, valid := agent.NewControlRequestIdentity(wireID)
	if !valid {
		return false
	}
	a.stateMu.Lock()
	sessionID, asked := a.trust.requests[identity.Key]
	delete(a.trust.requests, identity.Key)
	a.stateMu.Unlock()
	if !asked || !a.IsCurrentSession(sessionID) {
		return false
	}
	var answer struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if json.Unmarshal(frame, &answer) != nil {
		return false
	}
	var outcome string
	if json.Unmarshal(answer.Result[contracts.GrokReplyFieldOutcome], &outcome) != nil || outcome != contracts.GrokTrustOutcomeTrust {
		return false
	}
	a.stateMu.Lock()
	a.trust.reopen = sessionID
	a.stateMu.Unlock()
	return true
}

// reopenTrustedSession reopens the session whose repository the reader
// trusted, when no work of the session runs. The reopen waits for two
// requests, and the reader goroutine and the Worker both call this, so it runs
// on a goroutine of its own. A session that works keeps the reopen for the
// next try.
func (a *Agent) reopenTrustedSession() {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	switch {
	case a.trust.reopen == "":
	case a.trust.reopening:
		// The work that just ended can be the work that the running reopen
		// found.
		a.trust.again = true
	default:
		a.trust.reopening = true
		go a.runTrustedReopen(a.trust.reopen)
	}
}

// runTrustedReopen reopens the session once, and once more for each end of
// work that arrived while a reopen found the session busy. Each try tells the
// reader its outcome before it ends, so an end of work that arrives meanwhile
// still tries again.
func (a *Agent) runTrustedReopen(sessionID string) {
	for {
		err := a.ReopenSession(sessionID)
		busy := errors.Is(err, acp.ErrSessionBusy)
		a.stateMu.Lock()
		if a.trust.reopen != sessionID {
			a.stateMu.Unlock()
			return
		}
		line := a.trustReopenLineLocked(err)
		a.stateMu.Unlock()
		a.reportTrustedReopen(err, line)
		a.stateMu.Lock()
		if a.trust.reopen != sessionID {
			a.stateMu.Unlock()
			return
		}
		retry := busy && a.trust.again
		a.trust.again = false
		if !retry {
			a.trust.reopening = false
			if !busy {
				a.trust.reopen = ""
				a.trust.waitNoted = false
			}
		}
		a.stateMu.Unlock()
		if !retry {
			return
		}
	}
}

// trustReopenLineLocked returns the transcript line that states the outcome
// of one reopen, or nil when the reader needs none:
//
//   - The first reopen that finds work running says when the configuration
//     loads, and records that it said so.
//   - A reopen that succeeds after that wait says that the configuration
//     loaded. A reopen that did not wait needs no line.
//   - A failure states its reason and whether the session still runs.
//   - A stop needs no line.
//
// A context clear drops the trust while the reopen runs, because the new
// session reads the trusted configuration as it opens, so a reopen that the
// session no longer wants needs no line either. The caller holds stateMu.
func (a *Agent) trustReopenLineLocked(err error) map[string]any {
	if a.trust.reopen == "" {
		return nil
	}
	switch {
	case err == nil:
		if !a.trust.waitNoted {
			return nil
		}
		return map[string]any{
			contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
			contracts.NotificationFieldText: grokTrustLoadedText,
		}
	case errors.Is(err, acp.ErrSessionBusy):
		if a.trust.waitNoted {
			return nil
		}
		a.trust.waitNoted = true
		return map[string]any{
			contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
			contracts.NotificationFieldText: grokTrustWaitText,
		}
	case errors.Is(err, acp.ErrAgentStopped):
		return nil
	default:
		return map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: grokTrustReopenFailure(err),
		}
	}
}

// reportTrustedReopen logs the outcome of one reopen, and writes line, the
// result of trustReopenLineLocked, to the transcript.
func (a *Agent) reportTrustedReopen(err error, line map[string]any) {
	switch {
	case err == nil:
		slog.Info("grok reopened the session to load the trusted repository", "agent_id", a.AgentID())
	case errors.Is(err, acp.ErrSessionBusy):
		slog.Debug("grok reopens the trusted session when its work ends", "agent_id", a.AgentID())
	case errors.Is(err, acp.ErrAgentStopped):
		slog.Debug("grok stopped before it reopened the trusted session", "agent_id", a.AgentID(), "error", err)
	default:
		slog.Warn("grok could not reopen the session of the trusted repository", "agent_id", a.AgentID(), "error", err)
	}
	if line != nil {
		a.Sink().PersistLeapMuxNotification(line)
	}
}

// grokTrustReopenFailure states why the trusted configuration did not load,
// and whether the session still runs.
func grokTrustReopenFailure(err error) string {
	state := "The session continues with its earlier configuration."
	if errors.Is(err, acp.ErrSessionNotResumed) {
		state = "Restart the agent before sending another message."
	}
	return fmt.Sprintf("Grok Build could not load the configuration of the trusted working folder: %v. %s", err, state)
}
