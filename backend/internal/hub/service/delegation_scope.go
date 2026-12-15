package service

import (
	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
)

// workerScopePredicate adapts a resolved worker scope to the predicate
// layout.ExecuteInput takes, collapsing an UNBOUNDED scope to nil.
//
// The nil is load-bearing, not a micro-optimisation: layout.Engine composes a
// non-nil predicate before authChecker.CanUseWorker, whereas nil means
// "this credential carries no extra delegation worker bound".
//
// It is now the ONLY narrowing a delegation bearer carries. The workspace axis
// that used to sit beside it is gone: a Worker serves one user and stores no
// workspace id, so pinning a bearer to one workspace narrowed nothing a
// prompt-injectable agent could not already reach through its own tab. What it
// must not reach is another MACHINE of the same user -- which is exactly what
// this predicate answers.
func workerScopePredicate(scope auth.DelegationWorkerScope) func(string) bool {
	if !scope.IsBounded() {
		return nil
	}
	return scope.Allows
}

// submitWorkerBound is the ONE function that answers "may this caller reference
// this worker" for LayoutService.ExecuteLayoutCommands, and it composes BOTH limits.
//
// ExecuteLayoutCommands is one procedure that mutates the layout tables, so
// workspace:write is the honest method scope. What a scope can still narrow is
// any command referencing a MACHINE (tab close, reparent, checkout pin), and
// two separate rules limit it:
//
//   - the delegation limit, which stops a bearer minted by worker A from
//     referencing worker B, and
//   - worker:read, without which an app was never granted the right to reach
//     a machine at all.
//
// A nil result means UNBOUNDED (no extra delegation narrowing beyond
// authChecker.CanUseWorker), which is what layout.Engine reads for an unscoped,
// non-delegation caller.
func submitWorkerBound(user *auth.UserInfo, scope auth.DelegationWorkerScope) func(string) bool {
	// A caller the transport could not attribute reaches no machine. This is
	// the arm where nil would be read as UNBOUNDED, so it is stated before the
	// scope question rather than folded into it.
	if user == nil {
		return denyEveryWorker
	}
	if !user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ) {
		// The scope refuses EVERY worker, so the composition is the constant
		// false rather than an intersection with the delegation limit.
		return denyEveryWorker
	}
	return workerScopePredicate(scope)
}

// denyEveryWorker is the constant refusal submitWorkerBound returns. It is a
// named function rather than a literal at each site so the two refusals are
// visibly the same answer.
func denyEveryWorker(string) bool { return false }

// rejectDelegationBearer refuses an operation outright for a delegation bearer.
// Used for workspace lifecycle mutations (create / rename / delete), which a
// prompt-injectable agent has no business performing on its user's behalf.
func rejectDelegationBearer(user *auth.UserInfo, operation string) error {
	if user == nil || !user.Credential.IsDelegation() {
		return nil
	}
	return connect.NewError(connect.CodePermissionDenied, operation+" is not allowed for delegation tokens")
}
