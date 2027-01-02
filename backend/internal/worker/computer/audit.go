package computer

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// auditEntry is one line of the audit log. detail must hold no text that a user or an
// agent entered. The activity list shows it to the user, so it is a phrase without names of
// the code. The entry of an action is the exception: it has the form of the command.
type auditEntry struct {
	actor Actor
	event leapmuxv1.ComputerAuditEventKind
	// tabID is empty for an event that concerns no tab, such as a change of the policy.
	tabID      string
	app        string
	detail     string
	generation uint64
	// at is when the event happened. queueAuditLocked sets it, because a write can wait.
	at time.Time
}

// recordAudit writes an entry to the audit log, and tells the viewers about it. It waits for
// the database, so a request finds its entry in the log after it. The caller must not hold
// m.mu.
func (m *Manager) recordAudit(ctx context.Context, entry auditEntry) {
	m.mu.Lock()
	m.queueAuditLocked(entry)
	m.mu.Unlock()
	m.writeAudit(ctx)
}

// recordAuditLater does the same on another goroutine. A pause and an interruption use it,
// because the goroutine that reads the companion reports them. The companion ends when
// nobody reads it for some seconds, and then each virtual desktop ends with it. The caller
// must not hold m.mu.
func (m *Manager) recordAuditLater(entry auditEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queueAuditLocked(entry)
	m.goLocked(func() { m.writeAudit(m.ctx) })
}

// queueAuditLocked adds an entry after the ones that happened before it, such as the input
// of a viewer before the action of the next controller.
func (m *Manager) queueAuditLocked(entry auditEntry) {
	entry.at = m.clock.Now()
	m.waitingAudit = append(m.waitingAudit, entry)
}

func (m *Manager) writeAudit(ctx context.Context) {
	m.storeAudit(ctx)
	m.announceAudit()
}

// storeAudit writes each waiting entry. It returns after the write of an entry that another
// goroutine took before.
func (m *Manager) storeAudit(ctx context.Context) {
	m.auditMu.Lock()
	defer m.auditMu.Unlock()
	m.mu.Lock()
	entries := m.waitingAudit
	m.waitingAudit = nil
	m.mu.Unlock()
	for _, entry := range entries {
		m.insertAudit(ctx, entry)
	}
}

func (m *Manager) insertAudit(ctx context.Context, entry auditEntry) {
	slog.Info("computer audit",
		"actor_kind", entry.actor.Kind.String(),
		"event_kind", entry.event.String(),
		"tab_id", entry.tabID,
		"surface_app", entry.app,
		"session_generation", entry.generation,
	)
	if m.cfg.Queries == nil {
		return
	}
	// The event happened, so its entry must not depend on the request that caused it.
	insertCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	seq, err := m.cfg.Queries.InsertComputerAuditLog(insertCtx, db.InsertComputerAuditLogParams{
		OccurredUnixMs:    entry.at.UnixMilli(),
		TabID:             entry.tabID,
		ActorKind:         entry.actor.Kind,
		ActorID:           entry.actor.ID,
		EventKind:         entry.event,
		SurfaceApp:        entry.app,
		Detail:            entry.detail,
		SessionGeneration: int64(entry.generation),
	})
	if err != nil {
		slog.Warn("computer: insert computer_audit_log failed", "error", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auditSeq = max(m.auditSeq, seq)
}

// controlDetail states who has control now.
func controlDetail(controller leapmuxv1.ComputerController) string {
	switch controller {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT:
		return "The agent has control"
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		return "A user has control"
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL:
		return "The local user has control"
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY, leapmuxv1.ComputerController_COMPUTER_CONTROLLER_UNSPECIFIED:
		return "Nobody has control"
	}
	return "Nobody has control"
}

// openDetail states what a new session shows, and its agent.
func openDetail(options SessionOptions) string {
	detail := "Opened the physical desktop"
	if options.Mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL {
		detail = "Opened a virtual desktop"
	}
	if options.BoundAgentID != "" {
		detail += " for " + options.BoundAgentID
	}
	return detail
}

// policyWord is the word of the command line for a mode, such as "observe".
func policyWord(mode leapmuxv1.ComputerPolicyMode) string {
	return strings.ToLower(strings.TrimPrefix(mode.String(), "COMPUTER_POLICY_MODE_"))
}

// viewerInput counts the events that one viewer sent while it had control. The audit log
// gets one entry for all of them, at the end of the control, because a pointer move sends
// many batches in each second.
type viewerInput struct {
	actorID    string
	generation uint64
	events     int
}

// countInput adds the events of a batch that ran, or that can have run. Private Entry gets
// one entry at its first event and no number, because the number of the events and the
// times of the entries tell the length of a secret.
func (m *Manager) countInput(ctx context.Context, sender viewerInputSender, actorID string, events int, private bool) {
	if events == 0 {
		return
	}
	if private {
		if m.claimPrivateInputEntry(sender) {
			m.recordAudit(ctx, inputEntry(sender.tabID, actorID, "viewer input in Private Entry", sender.generation))
		}
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sender.tabID]
	if s == nil || s.generation != sender.generation || s.privateEntry || s.controllingViewerID != sender.viewerID {
		// The viewer lost control during its last event, so the entry of its control exists.
		m.queueAuditLocked(inputEntry(sender.tabID, actorID, inputDetail(events), sender.generation))
		return
	}
	s.viewerInput = viewerInput{actorID: actorID, generation: s.generation, events: s.viewerInput.events + events}
}

// claimPrivateInputEntry reports whether the present Private Entry has no entry for its
// input yet. Only one batch gets true.
func (m *Manager) claimPrivateInputEntry(sender viewerInputSender) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[sender.tabID]
	if s == nil || s.generation != sender.generation || !s.privateEntry || s.privateInputLogged {
		return false
	}
	s.privateInputLogged = true
	return true
}

// finishInputLocked ends the count for the present controller. The next entry of the log
// and the next tick of the Manager write the count first.
func (m *Manager) finishInputLocked(s *computerSession) {
	if input := s.viewerInput; input.events > 0 {
		m.queueAuditLocked(inputEntry(s.tabID, input.actorID, inputDetail(input.events), input.generation))
	}
	s.viewerInput = viewerInput{}
}

func inputDetail(events int) string {
	if events == 1 {
		return "viewer input (1 event)"
	}
	return fmt.Sprintf("viewer input (%d events)", events)
}

func inputEntry(tabID, actorID, detail string, generation uint64) auditEntry {
	return auditEntry{
		actor: Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: actorID},
		event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION,
		tabID: tabID, detail: detail, generation: generation,
	}
}

// announceAudit sends the state to every viewer when the audit log has a new entry. A
// viewer then reads the log.
func (m *Manager) announceAudit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.auditSeq == m.announcedAuditSeq {
		return
	}
	complete := true
	for _, s := range m.sessions {
		for _, w := range s.watchers {
			if !w.hasPlaceForStateless() {
				complete = false // The next tick tries again. A long batch must not end the stream.
				continue
			}
			m.sendStateLocked(s, w)
		}
	}
	if complete {
		m.announcedAuditSeq = m.auditSeq
	}
}

// newestAuditSeq returns the sequence of the newest entry that an earlier process
// wrote, or 0.
func (m *Manager) newestAuditSeq(ctx context.Context) int64 {
	if m.cfg.Queries == nil {
		return 0
	}
	rows, err := m.cfg.Queries.ListComputerAuditLog(ctx, db.ListComputerAuditLogParams{PageSize: 1})
	if err != nil {
		slog.Warn("computer: read the newest entry of the audit log", "error", err)
		return 0
	}
	if len(rows) == 0 {
		return 0
	}
	return rows[0].Seq
}

// ListAuditLog returns redacted Computer Use audit entries in reverse sequence order. With
// tabID, it returns the entries of that tab and those that concern no tab.
func (m *Manager) ListAuditLog(ctx context.Context, limit int32, beforeSeq int64, tabID *string) ([]*leapmuxv1.ComputerAuditEntry, error) {
	if m.cfg.Queries == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := m.cfg.Queries.ListComputerAuditLog(ctx, db.ListComputerAuditLogParams{
		BeforeSeq: beforeSeq,
		TabID:     ptrconv.PtrToNullString(tabID),
		PageSize:  int64(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.ComputerAuditEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, &leapmuxv1.ComputerAuditEntry{
			Seq:               r.Seq,
			OccurredUnixMs:    r.OccurredUnixMs,
			ActorKind:         r.ActorKind,
			ActorId:           r.ActorID,
			EventKind:         r.EventKind,
			TabId:             r.TabID,
			SurfaceApp:        r.SurfaceApp,
			Detail:            r.Detail,
			SessionGeneration: uint64(max(r.SessionGeneration, 0)),
		})
	}
	return out, nil
}
