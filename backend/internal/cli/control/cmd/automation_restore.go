package cmd

import (
	"io"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// automationRestored is the result of `automation restore`.
type automationRestored struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	WorkerID string `json:"worker_id"`
	Worker   string `json:"worker,omitempty"`
	// Version is the number of the version that the Automation has now.
	Version uint32 `json:"version"`
	// WasDeleted says that the Automation has a new workspace, and that its old runs are gone.
	WasDeleted bool `json:"was_deleted,omitempty"`
	// State is "active" or "paused". It belongs to the version.
	State    string `json:"state"`
	Revision uint64 `json:"revision"`
	// TakenBack has the changes by agents that the restore took back, as earlier_versions of `automation get`.
	TakenBack []automationVersion `json:"taken_back"`
	Next      []automationStart   `json:"next,omitempty"`

	machine string
	paused  string
	byAgent bool
}

func (r automationRestored) QuietLines() []string { return []string{r.ID} }

func (r automationRestored) RenderText(w io.Writer) error {
	p := &textPage{}
	ref := cli.ShortID(r.ID)
	p.line(0, "Restored version %d of %s (%s) on %s.", r.Version, r.Name, ref, r.machine)
	if r.WasDeleted {
		p.line(0, "It has a new workspace. Its old runs do not come back.")
	}
	if !r.byAgent {
		p.line(0, "Its entry in Needs Attention and its earlier versions are gone.")
	}
	addStarts(p, r.Next, r.paused, ref)
	if len(r.TakenBack) > 0 {
		p.heading("This took back:")
		addVersions(p, r.TakenBack, "")
	}
	return p.writeTo(w)
}

func runAutomationRestore(inv *cli.Invocation) (any, error) {
	version, err := inv.Command.Flags().GetUint32("version")
	if err != nil {
		return nil, err
	}
	if inv.Changed("version") && version == 0 {
		return nil, cli.Usagef("--version must be 1 or more")
	}
	var result automationRestored
	err = withAutomations(inv, func(a *automationCall) error {
		all, err := a.machines()
		if err != nil {
			return err
		}
		// The user knows only the name of a deleted one, from its entry in Needs Attention.
		found, err := all.find(inv.Arg("automation"), true)
		if err != nil {
			return err
		}
		before, err := a.read(found)
		if err != nil {
			return err
		}
		resp := &leapmuxv1.RestoreAutomationResponse{}
		request := &leapmuxv1.RestoreAutomationRequest{AutomationId: found.GetAutomationId(), Version: version, ExpectedRevision: before.GetAutomation().GetRevision()}
		if err := a.callSlow(found.machine.id, leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure, request, resp); err != nil {
			return err
		}
		if err := faultsOfMachine(resp.GetFaults(), nil); err != nil {
			return err
		}
		level := resp.GetAutomation()
		result = automationRestored{
			ID: level.GetAutomationId(), Name: level.GetName(), WorkerID: found.machine.id, Worker: found.machine.name, Version: max(version, 1),
			WasDeleted: isDeletedAutomation(before.GetAutomation()), State: automationState(level), Revision: level.GetRevision(),
			machine: found.machine.label(), byAgent: isAgentTab(),
		}
		result.Next, result.paused = startsOf(level)
		result.TakenBack = slices.DeleteFunc(automationVersionsOf(before.GetEarlierVersions()), func(v automationVersion) bool { return v.Number < result.Version })
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
