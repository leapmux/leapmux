package cmd

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	// unavailableTitle stands for the title of a workspace when no reachable machine gave the titles.
	unavailableTitle = "(title unavailable)"
	// noTitle stands for the title of a workspace that has none, when a machine with every title answered.
	noTitle = "(no title)"
)

const (
	// nextTitleMachineDelay is how long a command waits for one machine before it also asks the
	// next one.
	nextTitleMachineDelay = time.Second
	// titleMachineLimit is how long a command looks for a machine that gives the titles.
	titleMachineLimit         = 5 * time.Second
	nextTitleMachineTimerTag  = "next-title-machine"
	titleMachineLimitTimerTag = "title-machine-limit"
)

// titleMachine is the machine that gives and sets the workspace titles for a command. The Hub
// has no titles, and each machine of the user has all of them, so a command needs only one.
type titleMachine struct {
	channel *persistentWorkerChannel
	level   *leapmuxv1.AccountStoreLevel
	// titles holds the known titles by the workspace ID.
	titles map[string]string
}

// readTitles asks the machine of channel for every title.
func readTitles(ctx context.Context, channel *persistentWorkerChannel, refresh bool) (*titleMachine, error) {
	reply := &leapmuxv1.ListWorkspaceInfoResponse{}
	if err := channel.Call(ctx, leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, &leapmuxv1.ListWorkspaceInfoRequest{Refresh: refresh}, reply); err != nil {
		return nil, err
	}
	titles := make(map[string]string, len(reply.GetWorkspaces()))
	for _, workspace := range reply.GetWorkspaces() {
		titles[workspace.GetWorkspaceId()] = workspace.GetInfo().GetTitle()
	}
	return &titleMachine{channel: channel, level: reply.GetLevel(), titles: titles}, nil
}

// setTitle gives a workspace a title, and returns the title that the workspace has then. The last
// writer wins, but the first title of a new workspace replaces no other one.
func (m *titleMachine) setTitle(ctx context.Context, workspaceID, title string, newWorkspace bool) (string, error) {
	reply := &leapmuxv1.SetWorkspaceTitleResponse{}
	// The channel sends the call again after a lost connection. The same change ID then changes
	// nothing a second time.
	err := m.channel.Call(ctx, leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure,
		&leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: workspaceID, Title: title, ChangeId: id.Generate(), NewWorkspace: newWorkspace}, reply)
	return reply.GetWorkspace().GetInfo().GetTitle(), err
}

// errTitleMachineWaits is a machine that waits for its first copy, so it knows no titles yet.
var errTitleMachineWaits = errors.New("the machine waits for its first copy of the titles")

// findTitleMachine returns the first machine that gives the titles. A process in a tab asks its
// own Worker. Any other command asks the online machines, and the preferred one first. The caller
// closes the channel of the machine.
func findTitleMachine(ctx context.Context, clock quartz.Clock, c control.Peer, listWorkers func(context.Context) ([]*leapmuxv1.Worker, error), preferred string) (*titleMachine, error) {
	ctx, cancel := withClockTimeout(ctx, clock, titleMachineLimit, titleMachineLimitTimerTag)
	defer cancel()
	ask := func(ctx context.Context, workerID string, refresh bool) (*titleMachine, error) {
		channel := newPersistentWorkerChannel(c, workerID)
		machine, err := readTitles(ctx, channel, refresh)
		if err != nil {
			channel.Close()
		}
		return machine, err
	}
	if _, inTab := c.(*control.WorkerIPCClient); inTab {
		// An empty Worker ID selects the Worker of the tab.
		return ask(ctx, "", false)
	}
	workers, err := listWorkers(ctx)
	if err != nil {
		return nil, err
	}
	var online []string
	for _, worker := range workers {
		if worker.GetOnline() {
			online = append(online, worker.GetId())
		}
	}
	if len(online) == 0 {
		return nil, cli.Newf(cli.CodeWorkerOffline, "no machine is online, and only your machines have the titles of your workspaces").
			WithHint("start LeapMux on one of your machines, and check it with \"leapmux worker list\"")
	}
	slices.SortStableFunc(online, func(a, b string) int {
		if a == preferred {
			return -1
		}
		if b == preferred {
			return 1
		}
		return 0
	})
	machine, failures := firstMachine(ctx, clock, online, func(ctx context.Context, workerID string) (*titleMachine, error) {
		machine, err := ask(ctx, workerID, true)
		if err == nil && machine.level.GetStatus() != leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY {
			machine.channel.Close()
			return nil, errTitleMachineWaits
		}
		return machine, err
	}, func(late *titleMachine) { late.channel.Close() })
	if len(failures) > 0 {
		return nil, noTitleMachineError(failures)
	}
	return machine, nil
}

// firstMachine asks the machines in their order until one answers. A machine that fails gives the
// turn to the next one at once, and a slow one gives it after nextTitleMachineDelay. It returns the
// failures when no machine answers. discard gets each answer that comes after the first one.
func firstMachine[M any](ctx context.Context, clock quartz.Clock, workerIDs []string, ask func(ctx context.Context, workerID string) (M, error), discard func(M)) (M, []error) {
	type answer struct {
		machine M
		err     error
	}
	ctx, cancel := context.WithCancel(ctx)
	answers := make(chan answer, len(workerIDs))
	asked, waiting := 0, 0
	defer func() {
		cancel()
		if waiting == 0 {
			return
		}
		go func(waiting int) {
			for range waiting {
				if late := <-answers; late.err == nil {
					discard(late.machine)
				}
			}
		}(waiting)
	}()
	askNext := func() {
		if asked == len(workerIDs) {
			return
		}
		workerID := workerIDs[asked]
		asked++
		waiting++
		go func() {
			machine, err := ask(ctx, workerID)
			answers <- answer{machine: machine, err: err}
		}()
	}
	timer := clock.NewTicker(nextTitleMachineDelay, nextTitleMachineTimerTag)
	defer timer.Stop(nextTitleMachineTimerTag)
	askNext()
	var none M
	var failures []error
	for waiting > 0 {
		select {
		case got := <-answers:
			waiting--
			if got.err == nil {
				return got.machine, nil
			}
			failures = append(failures, got.err)
			askNext()
		case <-timer.C:
			askNext()
		case <-ctx.Done():
			return none, append(failures, ctx.Err())
		}
	}
	return none, failures
}

func noTitleMachineError(failures []error) error {
	slog.Debug("no machine gives the workspace titles", "error", errors.Join(failures...))
	first, code := cli.FromError(failures[0]), cli.CodeWorkerOffline
	if first.Code == cli.CodePermissionDenied {
		code = first.Code
	}
	return cli.Newf(code, "none of your online machines can give or save the title of a workspace now: %s", first.Message)
}

// titleMachineCache holds the machine that gave the titles to this command.
type titleMachineCache struct {
	mu      sync.Mutex
	looked  bool
	machine *titleMachine
	err     error
}

// titleMachine returns the machine that gives and sets the titles for this command, and looks for
// it only once. preferred is the Worker that the command uses, or "" for the one that it selected.
func (s *session) titleMachine(ctx context.Context, preferred string) (*titleMachine, error) {
	cache := &s.ensureLocatedCache().titleMachine
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.looked {
		return cache.machine, cache.err
	}
	if preferred == "" {
		preferred = s.selectedWorkerID(ctx)
	}
	machine, err := findTitleMachine(ctx, quartz.NewReal(), s.c, s.listAllWorkersCached, preferred)
	if err != nil && ctx.Err() != nil {
		// The deadline of the caller ended the search, so it says nothing about the machines.
		return nil, err
	}
	cache.looked, cache.machine, cache.err = true, machine, err
	if machine != nil {
		s.addCleanup(machine.channel.Close)
	}
	return machine, err
}

// selectedWorkerID returns the Worker that the options of the command select by its ID or by SSH,
// or "". It opens no channel to find the Worker with a name.
func (s *session) selectedWorkerID(ctx context.Context) string {
	if s.sshWorkerID != "" {
		return s.sshWorkerID
	}
	intent, err := s.effectiveTargetIntent()
	if err != nil || intent.isSSH() || intent.value == "" {
		return ""
	}
	workers, err := s.listAllWorkersCached(ctx)
	if err != nil {
		return ""
	}
	matches := filterWorkersByIDPrefix(workers, strings.TrimPrefix(intent.value, "id:"))
	if len(matches) != 1 {
		return ""
	}
	return matches[0].GetId()
}

// workspaceTitles returns the titles that a machine gives. No title is known when no machine gives
// them, and a command then shows unavailableTitle.
func (s *session) workspaceTitles(ctx context.Context) resolve.WorkspaceTitles {
	machine, err := s.titleMachine(ctx, "")
	if err != nil {
		slog.Debug("cannot read the workspace titles", "error", err)
		return resolve.WorkspaceTitles{}
	}
	return machine.workspaceTitles()
}

// workspaceTitles returns what the machine gave. A machine that waits for a copy can lack a title,
// so only a ready one has all of them.
func (m *titleMachine) workspaceTitles() resolve.WorkspaceTitles {
	return resolve.WorkspaceTitles{
		ByID:     m.titles,
		Complete: m.level.GetStatus() == leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY,
	}
}

// currentWorkspaceTitles reads the titles anew, for a stream that runs longer than a title stays.
func currentWorkspaceTitles(ctx context.Context, c control.Peer) resolve.WorkspaceTitles {
	machine, err := findTitleMachine(ctx, quartz.NewReal(), c, func(ctx context.Context) ([]*leapmuxv1.Worker, error) { return listAllWorkers(ctx, c) }, "")
	if err != nil {
		slog.Debug("cannot read the workspace titles for the events", "error", err)
		return resolve.WorkspaceTitles{}
	}
	machine.channel.Close()
	return machine.workspaceTitles()
}

// titleSource reads the titles for a stream each time that they change. It keeps the machine that
// gave them until that machine fails.
type titleSource struct {
	peer control.Peer
	// ownWorkerID is the Worker of the tab that runs the command, or "".
	ownWorkerID string
	machineID   string
	channel     *persistentWorkerChannel
}

func newTitleSource(peer control.Peer) *titleSource {
	source := &titleSource{peer: peer}
	if _, inTab := peer.(*control.WorkerIPCClient); inTab {
		source.ownWorkerID = strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	}
	return source
}

func (t *titleSource) read(ctx context.Context, workerID string) (streamTitles, error) {
	if t.channel != nil && (workerID == "" || workerID == t.machineID || t.ownWorkerID != "") {
		// The Worker said that it has a new title, so it need not ask the Hub.
		callCtx, cancel := rpcDeadline(ctx)
		machine, err := readTitles(callCtx, t.channel, workerID == "" && t.ownWorkerID == "")
		cancel()
		if err == nil && machine.level.GetStatus() == leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY {
			return streamTitles{byID: machine.titles, position: machine.level.GetWorkspacePosition()}, nil
		}
	}
	t.close()
	machine, err := findTitleMachine(ctx, quartz.NewReal(), t.peer, func(ctx context.Context) ([]*leapmuxv1.Worker, error) { return listAllWorkers(ctx, t.peer) }, workerID)
	if err != nil {
		return streamTitles{}, err
	}
	t.machineID, t.channel = machine.channel.workerID, machine.channel
	return streamTitles{byID: machine.titles, position: machine.level.GetWorkspacePosition()}, nil
}

func (t *titleSource) close() {
	if t.channel != nil {
		t.channel.Close()
		t.channel = nil
	}
}

// shownTitle returns the title of a workspace, or the text for one that has no title or whose title
// nobody knows now.
func shownTitle(titles resolve.WorkspaceTitles, workspaceID string) string {
	title, known := titles.Title(workspaceID)
	switch {
	case !known:
		return unavailableTitle
	case title == "":
		return noTitle
	default:
		return title
	}
}

// falseWhenUnknown is the field title_available of a result. Only a title that nobody knows sets it.
func falseWhenUnknown(titles resolve.WorkspaceTitles, workspaceID string) *bool {
	if _, known := titles.Title(workspaceID); known {
		return nil
	}
	return new(bool)
}

// cleanWorkspaceTitle applies the rules for a name before the command changes anything.
func cleanWorkspaceTitle(title string) (string, error) {
	title, err := validate.SanitizeName(title)
	if err != nil {
		return "", cli.Wrap(cli.CodeUsage, err, "the title of the workspace")
	}
	return title, nil
}

// newWorkspace is a workspace that a command created.
type newWorkspace struct {
	id string
	// title is the title that the machine saved, or "" when titleErr is set.
	title    string
	titleErr error
}

// shownTitle returns the title for a result of the command.
func (w newWorkspace) shownTitle() string {
	if w.titleErr != nil {
		return unavailableTitle
	}
	return w.title
}

// createWorkspace creates a workspace with a title. It finds the machine that saves the title
// first, so without a machine nothing exists. titleErr is set when only the title failed.
func (s *session) createWorkspace(title, sectionID, preferredWorkerID string) (newWorkspace, error) {
	hub, err := workspaceOwnerClient(s.c)
	if err != nil {
		return newWorkspace{}, err
	}
	title, err = cleanWorkspaceTitle(title)
	if err != nil {
		return newWorkspace{}, err
	}
	machine, err := s.titleMachine(s.ctx, preferredWorkerID)
	if err != nil {
		return newWorkspace{}, err
	}
	workspace, err := hub.CreateWorkspace(s.ctx, sectionID)
	if err != nil {
		return newWorkspace{}, err
	}
	created := newWorkspace{id: workspace.GetId()}
	if created.title, err = machine.setTitle(s.ctx, created.id, title, true); err != nil {
		failure := cli.FromError(err)
		created.titleErr = cli.Newf(failure.Code, "workspace %s exists now, but its title is not saved: %s", created.id, failure.Message).
			WithHint("set the title: leapmux workspace rename %s <title>", created.id)
	}
	return created, nil
}

// renameWorkspace gives an existing workspace another title, and returns the title that it has
// then. A machine does not know which workspaces are archived, so the Hub answers that first.
func (s *session) renameWorkspace(workspaceID, title, preferredWorkerID string) (string, error) {
	if _, err := workspaceOwnerClient(s.c); err != nil {
		return "", err
	}
	title, err := cleanWorkspaceTitle(title)
	if err != nil {
		return "", err
	}
	var current leapmuxv1.GetWorkspaceResponse
	if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: workspaceID}, &current); err != nil {
		return "", err
	}
	if isArchivedWorkspace(current.GetWorkspace()) {
		return "", cli.Newf(cli.CodeConflict, "cannot rename an archived workspace").
			WithHint("restore it first: leapmux workspace unarchive %s", workspaceID)
	}
	machine, err := s.titleMachine(s.ctx, preferredWorkerID)
	if err != nil {
		return "", err
	}
	return machine.setTitle(s.ctx, workspaceID, title, false)
}

// reportMissingTitle says on stderr that the new workspace has no title, for a command that
// continues without one.
func reportMissingTitle(p *cli.Printer, created newWorkspace) {
	if created.titleErr == nil {
		return
	}
	failure := cli.FromError(created.titleErr)
	_ = p.Notice("%s", failure.Message)
	for _, hint := range failure.Hints {
		_ = p.Notice("%s", hint)
	}
}

// workspaceOwnerClient returns the client of a command that creates or renames a workspace. The Hub
// and each Worker refuse a process in a tab, so the command ends here with the way out.
func workspaceOwnerClient(c control.Peer) (*control.HubClient, error) {
	if hub, ok := c.(*control.HubClient); ok {
		return hub, nil
	}
	return nil, cli.Newf(cli.CodePermissionDenied, "a process in a LeapMux tab cannot create or rename a workspace").
		WithHint("run the command outside a LeapMux tab, or pass --hub <url> to use your own sign-in")
}
