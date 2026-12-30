package automationfile

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/automation"
)

// identity is how a person finds an event of an Automation: by its kind and its title. Check refuses two events with one
// identity.
type identity struct{ kind, title string }

func identityOf(event *leapmuxv1.AutomationEvent) identity {
	return identity{kindOf(event), automation.EventTitle(event)}
}

func kindOf(event *leapmuxv1.AutomationEvent) string {
	switch event.GetKind().(type) {
	case *leapmuxv1.AutomationEvent_Time:
		return "time"
	case *leapmuxv1.AutomationEvent_Check:
		return "check"
	case *leapmuxv1.AutomationEvent_Webhook:
		return "webhook"
	}
	return ""
}

// KeepEventIDs gives each event of a new version of an Automation the ID that it has in the present version, because the
// state of an event belongs to its ID. The three cases:
//
//   - The new version states the ID of a present event of the same kind, as the form does. The event keeps it, also with
//     another title.
//   - Otherwise, a present event has the same kind and the same title, as with a file, which has no IDs. The event gets the
//     ID of this one.
//   - Otherwise, the event is new. Its ID is empty afterwards, and the save creates one.
func KeepEventIDs(next, present *leapmuxv1.AutomationSpec) {
	kinds, ids := map[string]string{}, map[identity]string{}
	for _, event := range present.GetEvents() {
		kinds[event.GetEventId()] = kindOf(event)
		ids[identityOf(event)] = event.GetEventId()
	}
	taken := map[string]bool{"": true}
	for _, event := range next.GetEvents() {
		if id := event.GetEventId(); taken[id] || kinds[id] != kindOf(event) {
			event.EventId = ""
		} else {
			taken[id] = true
		}
	}
	for _, event := range next.GetEvents() {
		if id := ids[identityOf(event)]; event.GetEventId() == "" && !taken[id] {
			event.EventId, taken[id] = id, true
		}
	}
}

// UseTrackedBase replaces a local base branch with the branch that it tracks, such as main with origin/main. LeapMux
// fetches the base before a run, and a fetch does not move the local branch.
//
// The function tracked returns the branch that a local one tracks, or "" for each other name. UseTrackedBase returns the
// name that it replaced, so that the output can say so, or "".
func UseTrackedBase(launch *leapmuxv1.AgentLaunch, tracked func(branch string) (string, error)) (replaced string, err error) {
	var base *string
	switch mode := launch.GetGitSetup().GetMode().(type) {
	case *leapmuxv1.GitSetup_CreateWorktree:
		base = &mode.CreateWorktree.BaseBranch
	case *leapmuxv1.GitSetup_CreateBranch:
		base = &mode.CreateBranch.BaseBranch
	}
	if base == nil || *base == "" {
		return "", nil
	}
	upstream, err := tracked(*base)
	if err != nil || upstream == "" {
		return "", err
	}
	replaced, *base = *base, upstream
	return replaced, nil
}
