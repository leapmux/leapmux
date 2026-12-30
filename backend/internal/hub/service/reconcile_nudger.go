package service

import (
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
)

// ReconcileNudger tells a worker to reconcile tab deletion and workspace
// archive state now, over the Connect stream it already holds. It implements
// layout.ReconcileNudger.
//
// Why this exists: a layout command closes a tab at the Hub, and the worker learns
// of it either through the E2EE close RPC or -- when that never arrives -- through
// its reconciler, which otherwise runs hourly and is triggered only by the worker's
// own reconnect handshake. Without the nudge, a close whose RPC failed against a
// still-connected worker converges up to an hour later, with the agent subprocess
// still running the whole time.
type ReconcileNudger struct {
	workers *workermgr.Manager
	logger  *slog.Logger
}

// NewReconcileNudger returns a nudger bound to the worker-connection manager.
func NewReconcileNudger(workers *workermgr.Manager, logger *slog.Logger) *ReconcileNudger {
	if logger == nil {
		logger = slog.Default()
	}
	return &ReconcileNudger{workers: workers, logger: logger}
}

// NudgeReconcile sends an unsolicited ReconcileNudge to workerID, if it is
// connected. Best-effort and non-blocking by contract: an offline worker, a
// closed stream, or a send error all resolve to "not nudged", and the worker's
// own tick or reconnect still converges it.
//
// Uses ConnForTrustedPath, not ConnForUser: workerID never comes from the
// request. The layout engine takes it from the row of a tab that it closed for its
// owner, and WorkspaceService.MoveWorkspace takes it from a tab row that the
// store read for the caller. So there is no user-supplied id to authorize, and
// a swallowed send error leaks no liveness. The signature carries no principal
// for the same reason.
func (n *ReconcileNudger) NudgeReconcile(workerID string) {
	n.send(workerID, "reconcile", &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{
			ReconcileNudge: &leapmuxv1.ReconcileNudge{},
		},
	})
}

// NudgeAccountStore tells workerID to call SyncAccountStore now, if it is connected. A
// worker that misses the nudge asks at its next connection. The caller read workerID from
// the rows of the user.
func (n *ReconcileNudger) NudgeAccountStore(workerID string) {
	n.send(workerID, "account store", &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_AccountStoreNudge{
			AccountStoreNudge: &leapmuxv1.AccountStoreNudge{},
		},
	})
}

// NudgeAutomation reports whether the Worker's active stream accepted the event.
func (n *ReconcileNudger) NudgeAutomation(workerID string, nudge *leapmuxv1.AutomationNudge) bool {
	return n.send(workerID, "automation", &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_AutomationNudge{AutomationNudge: nudge},
	})
}

func (n *ReconcileNudger) send(workerID, kind string, message *leapmuxv1.ConnectResponse) bool {
	if n == nil || n.workers == nil || workerID == "" {
		return false
	}
	conn := n.workers.ConnForTrustedPath(workerID)
	if conn == nil {
		return false
	}
	if err := conn.SendControl(message); err != nil {
		// Debug, not Warn: a racing disconnect is the ordinary case here, and
		// nothing is lost -- the worker converges regardless.
		n.logger.Debug("nudge not delivered", "kind", kind, "worker_id", workerID, "error", err)
		return false
	}
	return true
}
