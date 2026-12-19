package muse

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
)

// The MCP startup of a session states its outcome only in the reply of
// mcpServer/readStartupNotices. Muse sends no event when the startup settles, so
// a startup that still runs is read again after mcpStartupPoll.
const (
	mcpStartupPoll     = 250 * time.Millisecond
	mcpStartupTimerTag = "muse-mcp-startup-notices"
	// mcpNoticeSeverityError marks a notice that states a failure. The vocabulary is
	// open: Muse 1.5.0 also sends warning and optionalServerSkip.
	mcpNoticeSeverityError = "error"
)

// mcpStartupNotice is one notice as the native TUI shows it.
type mcpStartupNotice struct {
	Severity string `json:"severity"`
	Text     string `json:"text"`
}

// reportMCPStartupNotices states the MCP startup notices of the root session id in
// its transcript, once. Muse 1.5.0 starts no MCP server in an untrusted workspace,
// and only these notices say so ("MCP startup withheld 2 servers: workspace is
// untrusted."). That startup settles before session/start replies, so the first
// read states it before the first prompt. A startup that still runs, such as one
// that starts the servers of a trusted workspace, settles in the background.
//
// Start reports the notices of the session that it opens or resumes. A context clear
// does not: the replacement runs on the same host, whose MCP settings and workspace
// trust stay the same, and the transcript already states their notices.
func (a *Agent) reportMCPStartupNotices(id string) {
	deadline := a.Clock().Now().Add(a.opts.EffectiveStartupTimeout())
	if a.readMCPStartupNotices(id, deadline) {
		return
	}
	a.mcpStartupWork.Run(id, func() { a.awaitMCPStartupNotices(id, deadline) })
}

// awaitMCPStartupNotices reads the notices until the startup settles, the session
// stops being the root session, or the agent stops.
func (a *Agent) awaitMCPStartupNotices(id string, deadline time.Time) {
	for {
		timer := a.Clock().NewTimer(mcpStartupPoll, mcpStartupTimerTag)
		select {
		case <-a.Context().Done():
			timer.Stop(mcpStartupTimerTag)
			return
		case <-timer.C:
		}
		if a.readMCPStartupNotices(id, deadline) {
			return
		}
	}
}

// readMCPStartupNotices reads the notices once, and reports whether the report of
// the session is done. It is done when the startup settled and its notices reached
// the transcript, when the read failed, or when id is no longer the root session.
// After deadline it states the notices of an unsettled startup too, because each
// one is final.
func (a *Agent) readMCPStartupNotices(id string, deadline time.Time) bool {
	if !a.isRootSession(id) {
		return true
	}
	raw, err := a.request(methodMCPStartupNotices, map[string]string{"sessionId": id}, a.APITimeout(), nil)
	var notices []mcpStartupNotice
	var settled bool
	if err == nil {
		notices, settled, err = decodeMCPStartupNotices(raw)
	}
	if err != nil {
		slog.Warn("read the Muse MCP startup notices", "session", id, "error", err)
		return true
	}
	if !settled {
		if a.Clock().Now().Before(deadline) {
			return false
		}
		slog.Warn("the Muse MCP startup did not settle within the startup timeout", "session", id)
	}
	a.persistMCPStartupNotices(id, notices)
	return true
}

// decodeMCPStartupNotices reads the reply of mcpServer/readStartupNotices: the
// notices that the startup produced so far, and whether it finished.
func decodeMCPStartupNotices(raw json.RawMessage) ([]mcpStartupNotice, bool, error) {
	var reply struct {
		Notices []mcpStartupNotice `json:"notices"`
		Settled *bool              `json:"settled"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, false, fmt.Errorf("decode the reply: %w", err)
	}
	if reply.Settled == nil {
		return nil, false, fmt.Errorf("the reply states no settled flag")
	}
	return reply.Notices, *reply.Settled, nil
}

func (a *Agent) isRootSession(id string) bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return id == a.sessionID && a.currentSessionState(id, a.sessions[id])
}

// persistMCPStartupNotices writes each notice as one worker notification, the shape
// that every provider's status and error lines take. A startup without a notice
// writes nothing.
func (a *Agent) persistMCPStartupNotices(id string, notices []mcpStartupNotice) {
	a.dispatcher.mu.Lock()
	defer func() {
		a.dispatcher.mu.Unlock()
		a.drainDeferredOutputActions()
	}()
	a.stateMu.Lock()
	state := a.sessions[id]
	current := id == a.sessionID && a.currentSessionState(id, state)
	a.stateMu.Unlock()
	if !current {
		return
	}
	for _, notice := range notices {
		text := strings.TrimSpace(notice.Text)
		if text == "" {
			continue
		}
		if notice.Severity == mcpNoticeSeverityError {
			state.sink.PersistLeapMuxNotification(map[string]any{
				contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
				contracts.NotificationFieldError: text,
			})
			continue
		}
		state.sink.PersistLeapMuxNotification(map[string]any{
			contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
			contracts.NotificationFieldText: text,
		})
	}
}
