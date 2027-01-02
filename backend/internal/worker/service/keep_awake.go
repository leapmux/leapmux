package service

import (
	"context"
	"slices"
	"sync"
)

// workRuns is the work check of the sleep lock: an agent works, or somebody uses a
// desktop (computer.Manager.InUse). A person who watches a desktop from another place
// cannot wake the computer.
//
// A Browser tab never counts. Its user often sits at this computer and keeps such tabs
// open all day, so a laptop would never sleep.
func (svc *Service) workRuns(ctx context.Context) bool {
	return svc.Computer != nil && svc.Computer.InUse() || svc.anyAgentWorks(ctx)
}

// anyAgentWorks reports whether the computer must stay awake for an agent that
// writes nothing at this moment.
//
// It reads the same derivation as the thinking indicator and InspectBusyWork,
// with two differences. A side chat that answers counts as no work, although
// InspectBusyWork lists it: an answer takes five minutes at most, and the user
// can ask again. An agent that waits for the user counts as no work either. The
// rule for the agents covers these cases:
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
	return len(h.childrenAwaitingUser(rootAgentID)) > 0
}

// childrenAwaitingUser lists the subagents of this root that wait for an answer.
func (h *OutputHandler) childrenAwaitingUser(rootAgentID string) []string {
	children, ok := h.treeChildren.Load(rootAgentID)
	if !ok {
		return nil
	}
	var waiting []string
	children.(*sync.Map).Range(func(childID, entry any) bool {
		if entry.(*agentActivity).awaitsUser() {
			waiting = append(waiting, childID.(string))
		}
		return true
	})
	slices.Sort(waiting)
	return waiting
}

// agentsAwaitingUser lists the agent rootAgentID and its subagents that wait for an answer.
func (h *OutputHandler) agentsAwaitingUser(rootAgentID string) []string {
	waiting := h.childrenAwaitingUser(rootAgentID)
	if root, ok := h.activity.Load(rootAgentID); ok && root.(*agentActivity).awaitsUser() {
		waiting = append([]string{rootAgentID}, waiting...)
	}
	return waiting
}

// awaitsUser reports whether the agent of this entry has an open prompt.
func (st *agentActivity) awaitsUser() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.pendingControl) > 0
}
