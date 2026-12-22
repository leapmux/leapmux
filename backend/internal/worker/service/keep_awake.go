package service

import (
	"context"
	"sync"
)

// anyAgentWorks is the work check of the sleep lock. It reports whether the
// computer must stay awake for an agent that writes nothing at this moment.
//
// It reads the same derivation as the thinking indicator and InspectBusyWork,
// with one difference: an agent that waits for the user counts as no work. That
// covers these cases:
//
//   - A turn, a subagent, or a background task runs: work.
//   - The process died, or a new process took over: no work.
//   - A scheduled message or an automatic retry waits for its time: no work,
//     because the input queue holds it and no turn runs.
//   - The agent, or one of its subagents, waits for an answer: no work.
//
// Silent work counts for as long as it runs, so a turn that hangs, or a
// background command that never ends, also keeps the computer awake.
func (svc *Service) anyAgentWorks(ctx context.Context) bool {
	for _, id := range svc.Agents.ListAgentIDs() {
		if ctx.Err() != nil {
			return false
		}
		activity, _ := svc.Output.agentActivityWithRowsCtx(ctx, id, id)
		if activity.Working() && !svc.Output.childAwaitsUser(id) {
			return true
		}
	}
	return false
}

// childAwaitsUser reports whether a subagent of this root waits for an answer.
//
// The activity of the root does not show it: the prompt belongs to the entry of
// the child, and the root stays WORKING because its child runs. The root's turn
// or another child can still work at that time. The entries cannot tell that
// from a root that only waits for the child, so the whole tree then keeps the
// computer awake only through what it writes.
func (h *OutputHandler) childAwaitsUser(rootAgentID string) bool {
	children, ok := h.treeChildren.Load(rootAgentID)
	if !ok {
		return false
	}
	awaits := false
	children.(*sync.Map).Range(func(_, entry any) bool {
		st := entry.(*agentActivity)
		st.mu.Lock()
		awaits = len(st.pendingControl) > 0
		st.mu.Unlock()
		return !awaits
	})
	return awaits
}
