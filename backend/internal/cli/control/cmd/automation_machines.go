package cmd

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// An Automation stands only on the machine that runs it. So a command asks every online machine for the ones that it has,
// and it finds an Automation, a run, or a change that waits in their answers.

const (
	// automationCommandLimit ends a command that waits for a machine without an answer. A deletion waits for each program
	// of the runs, and a test runs up to 21 commands.
	automationCommandLimit = 30 * time.Minute
	// automationSlowLimit is how long one call can wait for commands and programs on a machine.
	automationSlowLimit = 10 * time.Minute
)

// automationCall is one command about Automations.
type automationCall struct {
	inv *cli.Invocation
	s   *session

	mu       sync.Mutex
	channels map[string]*persistentWorkerChannel
}

// withAutomations runs body with a connection.
func withAutomations(inv *cli.Invocation, body func(a *automationCall) error) error {
	s, err := openSessionWith(inv, func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, automationCommandLimit)
	})
	if err != nil {
		return err
	}
	defer s.Close()
	a := &automationCall{inv: inv, s: s, channels: map[string]*persistentWorkerChannel{}}
	defer a.close()
	return body(a)
}

func (a *automationCall) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, channel := range a.channels {
		channel.Close()
	}
}

func (a *automationCall) channel(workerID string) *persistentWorkerChannel {
	a.mu.Lock()
	defer a.mu.Unlock()
	channel := a.channels[workerID]
	if channel == nil {
		channel = newPersistentWorkerChannel(a.s.c, workerID)
		a.channels[workerID] = channel
	}
	return channel
}

// call makes one call at a machine. The channel sends it again after a lost connection. That changes nothing twice: a new
// Automation, a run, and a message have an ID, a save and a restore have the revision that they change, and each other change
// is the same the second time.
func (a *automationCall) call(workerID, procedure string, in, out proto.Message) error {
	return a.channel(workerID).Call(a.s.ctx, procedure, in, out)
}

// callSlow is call for one that waits for a command or for a program at the machine.
func (a *automationCall) callSlow(workerID, procedure string, in, out proto.Message) error {
	return a.channel(workerID).CallFor(a.s.ctx, automationSlowLimit, procedure, in, out)
}

// ownWorkerID returns the Worker of the tab that runs the command, or "" outside a tab.
func (a *automationCall) ownWorkerID() string {
	if _, inTab := a.s.c.(*control.WorkerIPCClient); !inTab {
		return ""
	}
	return strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
}

// automationMachine is a machine that answered.
type automationMachine struct {
	id, name    string
	automations []*leapmuxv1.Automation
}

// label is the name of the machine, or the start of its ID.
func (m *automationMachine) label() string { return cmp.Or(m.name, cli.ShortID(m.id)) }

// automationMachines has the machines that a command asked.
type automationMachines struct {
	online []*automationMachine
	// missing has the machines without an answer. Nobody knows their names, because only the machine itself has its name.
	missing []workerWarning
}

// askMachines makes the same calls at several machines at the same time. The answers have the order of workerIDs.
func askMachines[T any](workerIDs []string, ask func(workerID string) (T, error)) []workerAnswer[T] {
	answers := make([]workerAnswer[T], len(workerIDs))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, workerID := range workerIDs {
		g.Go(func() error {
			answers[i].workerID = workerID
			answers[i].value, answers[i].err = ask(workerID)
			return nil
		})
	}
	_ = g.Wait()
	return answers
}

// askMachine asks one machine for its name and its Automations.
func (a *automationCall) askMachine(workerID string) (*automationMachine, error) {
	machine := &automationMachine{id: workerID}
	var g errgroup.Group
	g.Go(func() error {
		info := &leapmuxv1.GetWorkerSystemInfoResponse{}
		// Without its name, the machine has its ID in the output.
		if a.call(workerID, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, info) == nil {
			machine.name = info.GetName()
		}
		return nil
	})
	resp := &leapmuxv1.ListAutomationsResponse{}
	err := a.call(workerID, leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, &leapmuxv1.ListAutomationsRequest{}, resp)
	_ = g.Wait()
	machine.automations = resp.GetAutomations()
	return machine, err
}

// machines asks the machine of --worker, or every online one, for its Automations.
func (a *automationCall) machines() (*automationMachines, error) {
	plan, err := planWorkers(a.s)
	if own := a.ownWorkerID(); err != nil && own != "" {
		// The Worker of the tab still answers for its own Automations.
		_ = a.inv.Printer.Notice("LeapMux asked only this machine, because it could not list your other ones: %s", cli.FromError(err).Message)
		plan, err = workerPlan{workerIDs: []string{own}}, nil
	}
	if err != nil {
		return nil, err
	}
	answers := askMachines(plan.workerIDs, a.askMachine)
	all := &automationMachines{}
	if all.online, all.missing, err = collectAnswers(plan, answers); err != nil {
		return nil, err
	}
	if len(all.online) == 0 {
		return nil, cli.Newf(cli.CodeWorkerOffline, "None of your machines answers, and only they have your Automations.%s", all.missingText()).
			WithHint(`list your machines with "leapmux worker list"`)
	}
	return all, nil
}

// missingText says which machines did not answer, as a sentence with a space before it, or "".
func (m *automationMachines) missingText() string {
	if len(m.missing) == 0 {
		return ""
	}
	names := make([]string, len(m.missing))
	for i, machine := range m.missing {
		names[i] = cli.ShortID(machine.WorkerID) + " (" + machine.Reason + ")"
	}
	return " No answer came from " + strings.Join(names, ", ") + "."
}

func (m *automationMachines) machine(workerID string) *automationMachine {
	for _, machine := range m.online {
		if machine.id == workerID {
			return machine
		}
	}
	return nil
}

// notFound says that no online machine has something. Another machine can have it, and the error says so then.
func (m *automationMachines) notFound(what string) *cli.Error {
	if len(m.missing) > 0 {
		return cli.Newf(cli.CodeWorkerOffline, "No online machine has %s.%s", what, m.missingText()).
			WithHint(`list your machines with "leapmux worker list"`)
	}
	return cli.Newf(cli.CodeNotFound, "There is no %s.", strings.TrimPrefix(what, "the "))
}

// foundAutomation is an Automation with its machine.
type foundAutomation struct {
	*leapmuxv1.Automation
	machine *automationMachine
	// all has every machine that the command asked.
	all *automationMachines
}

// ref is how a hint selects the Automation.
func (f *foundAutomation) ref() string { return cli.ShortID(f.GetAutomationId()) }

func (f *foundAutomation) isDeleted() bool { return isDeletedAutomation(f.Automation) }

func isDeletedAutomation(automation *leapmuxv1.Automation) bool {
	return automation.GetNews() == leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED
}

const (
	automationTitlePrefix  = "title:"
	automationWorkerPrefix = "name:"
	automationIDPrefix     = "id:"
)

// findAutomation finds the Automation that the user wrote, on every machine that answers.
func (a *automationCall) findAutomation(handle string) (*foundAutomation, error) {
	all, err := a.machines()
	if err != nil {
		return nil, err
	}
	return all.find(handle, false)
}

// find finds an Automation by its ID, by its name, or by a prefix of its ID, in this order. Only an ID finds an Automation that
// an agent deleted, except with deletedByName.
func (m *automationMachines) find(handle string, deletedByName bool) (*foundAutomation, error) {
	handle = strings.TrimSpace(handle)
	name, isName := strings.CutPrefix(handle, automationTitlePrefix)
	id, isID := strings.CutPrefix(handle, automationIDPrefix)
	name, id = strings.TrimSpace(name), strings.TrimSpace(id)
	switch {
	case strings.HasPrefix(handle, automationWorkerPrefix):
		return nil, cli.Usagef(`"name:" selects a Worker`).WithHint(`select an Automation by its name with "title:<name>"`)
	case isName && name == "" || isID && id == "" || handle == "":
		return nil, cli.Usagef("the Automation is empty")
	}
	var known []*foundAutomation
	for _, machine := range m.online {
		for _, automation := range machine.automations {
			known = append(known, &foundAutomation{Automation: automation, machine: machine, all: m})
		}
	}
	matches := func(fits func(f *foundAutomation) bool) []*foundAutomation {
		return slices.DeleteFunc(slices.Clone(known), func(f *foundAutomation) bool { return !fits(f) })
	}
	hasName := func(f *foundAutomation) bool { return deletedByName || !f.isDeleted() }
	var ways []func(f *foundAutomation) bool
	if !isName {
		ways = append(ways, func(f *foundAutomation) bool { return f.GetAutomationId() == id })
	}
	if !isID {
		ways = append(ways,
			func(f *foundAutomation) bool { return hasName(f) && f.GetName() == name },
			func(f *foundAutomation) bool { return hasName(f) && strings.EqualFold(f.GetName(), name) })
	}
	if !isName && len(id) >= resolve.MinPrefixLength {
		ways = append(ways, func(f *foundAutomation) bool { return strings.HasPrefix(f.GetAutomationId(), id) })
	}
	for _, fits := range ways {
		switch found := matches(fits); len(found) {
		case 0:
		case 1:
			return found[0], nil
		default:
			e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d Automations", handle, len(found)).WithHint("give more characters of the id")
			for _, f := range found {
				title := f.GetName() + " on " + f.machine.label()
				if f.isDeleted() {
					title += ", deleted by an agent"
				}
				e.Candidates = append(e.Candidates, cli.Candidate{ID: f.GetAutomationId(), Kind: "automation", Title: title})
			}
			return nil, e
		}
	}
	return nil, m.notFound("the Automation \"" + handle + "\"").WithHint(`list your Automations with "leapmux automation list"`)
}

// findEvent finds an event of an Automation by its ID, by its title, or by a prefix of its ID.
func (f *foundAutomation) findEvent(handle string) (*leapmuxv1.AutomationEventState, error) {
	handle = strings.TrimSpace(handle)
	if handle == "" {
		return nil, cli.Usagef("--event is empty")
	}
	events := f.GetEvents()
	for _, equal := range []func(title string) bool{
		func(title string) bool { return title == handle },
		func(title string) bool { return strings.EqualFold(title, handle) },
	} {
		// A time and a check can have the same title.
		named := slices.DeleteFunc(slices.Clone(events), func(event *leapmuxv1.AutomationEventState) bool { return !equal(event.GetTitle()) })
		if len(named) == 1 {
			return named[0], nil
		}
		if len(named) > 1 {
			return nil, ambiguousEvent(handle, named)
		}
	}
	event, matches, ok := lookupByIDPrefixMin(events, strings.TrimSpace(strings.TrimPrefix(handle, automationIDPrefix)), resolve.MinPrefixLength, (*leapmuxv1.AutomationEventState).GetEventId)
	switch {
	case ok:
		return event, nil
	case len(matches) > 0:
		return nil, ambiguousEvent(handle, matches)
	}
	return nil, cli.Newf(cli.CodeNotFound, "%s has no event %q.", f.GetName(), handle).WithHint("list its events: leapmux automation get %s", f.ref())
}

func ambiguousEvent(handle string, matches []*leapmuxv1.AutomationEventState) error {
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d events", handle, len(matches)).WithHint("give the id of the event")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetEventId(), Kind: "event", Title: match.GetTitle()})
	}
	return e
}
