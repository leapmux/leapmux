package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// The start of a run. The decision stores its row, and everything after it reads this row, so a run that did nothing
// before a stop of the Worker goes on in the same way:
//
//  1. Wait until the programs of the older runs in the way are gone.
//  2. Fetch the base of a new branch.
//  3. Open the main tab. The Worker queues an agent instruction or starts a terminal command.

// fetchTimeout is how long the fetch of a base may take.
const fetchTimeout = time.Minute

// runCause is what started a run, or what would have started it.
type runCause struct {
	// eventID is "" for Run Now.
	eventID, title string
	plannedAt      sqltime.SQLiteNullTime
	exitCode       sql.NullInt64
	// text is the output of a check, or the text of Run Now.
	text string
	// notice is an optional initial notice stored on the run (e.g., "23 changed entries in 6 levels").
	notice string
	// causedBy has the Automations whose runs led to this one.
	causedBy stored.IDs
}

// insertRun assigns a main tab ID and records the command or the first agent input.
func (e *AutomationEngine) insertRun(ctx context.Context, q *db.Queries, automationID, runID string, spec *leapmuxv1.AutomationSpec, cause runCause, now time.Time) error {
	params := db.InsertAutomationRunParams{
		ID: runID, AutomationID: automationID, EventID: cause.eventID, Status: runStarting, Title: cause.title,
		PlannedAt: cause.plannedAt, ExitCode: cause.exitCode, CauseText: cause.text, CausedBy: cause.causedBy,
		NotifyWhenDone: spec.GetNotifyWhenDone(), TidiesMemory: spec.GetTidiesMemory(), StartedAt: sqltime.NewSQLiteTime(now),
	}
	if command := spec.GetTerminal(); command != nil {
		params.TerminalID = id.Generate()
		params.TerminalCommand, params.TerminalShell = command.GetCommand(), command.GetShell()
	} else {
		params.AgentID, params.InputID = id.Generate(), id.Generate()
	}
	if err := q.InsertAutomationRun(ctx, params); err != nil {
		return fmt.Errorf("store a new run: %w", err)
	}
	if cause.notice != "" {
		if _, err := q.AddAutomationRunNotice(ctx, db.AddAutomationRunNoticeParams{ID: runID, Sentence: cause.notice}); err != nil {
			return fmt.Errorf("store the notice of a new run: %w", err)
		}
	}
	return nil
}

// newBranch points at the name and at the base of the branch that a launch creates. It returns nil without such a branch.
func newBranch(launch *leapmuxv1.AgentLaunch) (name, base *string) {
	switch mode := launch.GetGitSetup().GetMode().(type) {
	case *leapmuxv1.GitSetup_CreateWorktree:
		return &mode.CreateWorktree.Branch, &mode.CreateWorktree.BaseBranch
	case *leapmuxv1.GitSetup_CreateBranch:
		return &mode.CreateBranch.Name, &mode.CreateBranch.BaseBranch
	}
	return nil, nil
}

// branchOfRun returns the branch prefix with the local date and time of the start, and with the first characters of the ID
// of the run. So two runs of one minute get two names, and a run that goes on after a restart gets the same one.
func branchOfRun(prefix string, run *db.AutomationRun) string {
	return fmt.Sprintf("%s-%s-%s", prefix, run.StartedAt.Local().Format("20060102-1504"), run.ID[:min(len(run.ID), 4)])
}

// nameBranch gives the new branch of the launch its name, and stores the name in the row of the run. A save can change the
// launch between the decision and the opening of the tab, so only the launch of this opening decides.
func (e *AutomationEngine) nameBranch(ctx context.Context, run *db.AutomationRun, launch *leapmuxv1.AgentLaunch) error {
	branch := ""
	if name, _ := newBranch(launch); name != nil {
		branch = branchOfRun(*name, run)
		*name = branch
	}
	if err := e.svc.Queries.SetAutomationRunBranch(ctx, db.SetAutomationRunBranchParams{ID: run.ID, Branch: branch}); err != nil {
		return fmt.Errorf("store the branch of a run: %w", err)
	}
	e.publishRuns(run.AutomationID)
	return nil
}

// registerTidyRunIfEnabled creates the in-memory tidying record for runID when its stored run row has tidies_memory.
func (e *AutomationEngine) registerTidyRunIfEnabled(ctx context.Context, runID string) {
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	if err != nil || !run.TidiesMemory {
		return
	}
	e.tidyRuns.register(run.ID, run.AgentID)
}

// beginRun opens the tab of a run whose row was just stored. The caller holds e.mu, and calls the result without it.
func (e *AutomationEngine) beginRun(automationID, runID string) (then func()) {
	e.registerTidyRunIfEnabled(e.ctx, runID)
	e.startOpening(runID)
	return func() {
		e.noticeRun(leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_STARTED, automationID, runID)
		e.look(runID, false)
	}
}

// startOpening opens the tab of a run in the background, once. The caller holds e.mu.
func (e *AutomationEngine) startOpening(runID string) {
	if _, opens := e.openings[runID]; opens {
		return
	}
	e.openings[runID] = make(chan struct{})
	if !e.start(func() { e.openRun(runID) }) {
		delete(e.openings, runID)
	}
}

// openRun takes a run from its row to an open tab, or ends it with the reason. When the Worker stops, the run keeps its
// state, and the next start goes on.
func (e *AutomationEngine) openRun(runID string) {
	err := e.openRunTab(e.ctx, runID)
	if err != nil && e.ctx.Err() == nil {
		if err = e.endOpening(e.ctx, runID, err); err != nil && e.ctx.Err() == nil {
			slog.Error("end an Automation run that did not start failed", "run_id", runID, "error", err)
		}
	}
	e.mu.Lock()
	close(e.openings[runID])
	delete(e.openings, runID)
	e.mu.Unlock()
	e.look(runID, false)
}

// cannotOpen says that no run of the Automation can open a tab until the user does something. The Automation pauses with
// this reason, and the run is stopped and not failed.
type cannotOpen struct {
	reason leapmuxv1.AutomationPauseReason
	text   string
}

func (c cannotOpen) Error() string { return c.text }

// endOpening ends a run that could not open its tab. The notice of the run has the text for the user also when the
// Automation pauses, because a pause can have an earlier reason.
func (e *AutomationEngine) endOpening(ctx context.Context, runID string, cause error) error {
	blocked, pauses := errors.AsType[cannotOpen](cause)
	if !pauses {
		return e.endRun(ctx, runID, endOf(runEndsNow(runFailed, cause.Error())))
	}
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	if err != nil {
		return fmt.Errorf("read the run: %w", err)
	}
	err = errors.Join(e.addNotice(ctx, &run, blocked.text), e.pause(ctx, run.AutomationID, blocked.reason), e.endRun(ctx, runID, runEnd{status: runStopped}))
	// The answer of the Hub can be older than the return of the workspace. The next pass then ends the pause again.
	e.svc.TriggerAutomationWorkspaces()
	return err
}

// openRunTab goes on with a run that did nothing yet. It opens the tab, or it continues the creation of the tab that
// a stop of the Worker met. Then it reads what the Hub said about the tab. It does nothing for a run that ended.
func (e *AutomationEngine) openRunTab(ctx context.Context, runID string) error {
	svc := e.svc
	ownerID, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return nil // watchRuns comes again once the owner is there.
	}
	run, err := svc.Queries.GetAutomationRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && run.ReleasedAt.Valid {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run: %w", err)
	}
	row, spec, err := svc.automationOf(ctx, run.AutomationID)
	if err != nil {
		if errors.Is(err, errAutomationGone) {
			return nil // It belongs to another owner of this machine.
		}
		return err
	}
	key := db.GetTabCreationParams{UserID: ownerID, WorkerID: svc.WorkerID, TabID: run.TabID}
	creation, err := svc.Queries.GetTabCreation(ctx, key)
	switch {
	case err == nil && (creation.State == creationPending || creation.State == creationPublished):
		err = svc.resumeTabCreation(ctx, creation)
	case errors.Is(err, sql.ErrNoRows):
		if run.TerminalID != "" {
			_, err = svc.Queries.GetTerminalID(ctx, run.TerminalID)
		} else {
			_, err = svc.getAgentByID(ctx, run.AgentID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			err = e.openTabOfRun(ctx, &run, row, spec)
		}
	}
	creation, readErr := svc.Queries.GetTabCreation(ctx, key)
	if readErr == nil && creation.State == creationRejected {
		return refusalOfHub(&creation)
	}
	return err
}

// refusalOfHub returns why the Hub refused the tab of a run.
func refusalOfHub(creation *db.TabCreation) error {
	answer := &leapmuxv1.PublishTabResponse{}
	if err := proto.Unmarshal(creation.PublicationResult, answer); err != nil {
		return fmt.Errorf("decode the refusal of the Hub: %w", err)
	}
	message := answer.GetRejected().GetMessage() // creation.FailureMessage has the same text behind a prefix for a developer.
	switch answer.GetRejected().GetReason() {
	case leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED:
		return cannotOpen{leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED, message}
	case leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE:
		return cannotOpen{leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED, message}
	default:
		return errors.New(message)
	}
}

// openTabOfRun opens the tab of a run as the user. It returns once the Hub has the tab and the program starts, or with
// the reason of a refusal. The launch reads the role now: only the permission mode belongs to the Automation, and a save
// stored it.
func (e *AutomationEngine) openTabOfRun(ctx context.Context, run *db.AutomationRun, row *db.Automation, spec *leapmuxv1.AutomationSpec) error {
	svc := e.svc
	if (run.TerminalID != "") != (spec.GetTerminal() != nil) {
		return errors.New("the run type changed before the tab opened")
	}
	launch := proto.CloneOf(spec.GetLaunch())
	if roleID := launch.GetRoleId(); roleID != "" {
		if _, err := svc.memoryRole(ctx, roleID, svc.roleDirectoryForLaunch(ctx, userid.UserID{}, launch)); err != nil {
			// Only deleted user roles pause immediately with ROLE_DELETED; a missing repository role
			// in .leapmux/conf/roles.yaml fails the run normally so transient branch state can recover.
			if errors.Is(err, errUnknownRole) {
				return cannotOpen{leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_ROLE_DELETED, err.Error()}
			}
			return err
		}
	}
	if err := e.nameBranch(ctx, run, launch); err != nil {
		return err
	}
	// An agent can have changed the Automation since the decision. row and spec are of one version.
	run.Agents = row.Agents
	run.TerminalCommand = spec.GetTerminal().GetCommand()
	run.TerminalShell = spec.GetTerminal().GetShell()
	if err := svc.Queries.SetAutomationRunLaunch(ctx, db.SetAutomationRunLaunchParams{
		ID: run.ID, Agents: run.Agents, TerminalCommand: run.TerminalCommand, TerminalShell: run.TerminalShell,
	}); err != nil {
		return fmt.Errorf("store the launch of a run: %w", err)
	}
	if err := e.awaitStops(ctx, run, launch); err != nil {
		return err
	}
	staleBase := ""
	if _, base := newBranch(launch); base != nil {
		if fetchErr := e.fetchBase(ctx, launch, *base); fetchErr != nil {
			_, staleBase = splitBranchRef(*base)
			if err := e.addNotice(ctx, run, fmt.Sprintf("It started from the last known state of %s, because the fetch failed: %s", staleBase, fetchErr)); err != nil {
				return err
			}
		}
	}
	// The user can have stopped the run during the wait or the fetch. The transaction that stores the tab asks again.
	if now, err := svc.Queries.GetAutomationRun(ctx, run.ID); err != nil || now.ReleasedAt.Valid {
		return err
	}
	// Nobody opened this tab: the instruction has no sender, and no agent counts as an opener.
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	caller.InitiatingWorkerID = svc.WorkerID
	creation := &leapmuxv1.TabCreation{
		TabId: run.TabID, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		Placement: &leapmuxv1.TabPlacement{
			WorkspaceId: row.WorkspaceID, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_FIRST,
			Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
		},
	}
	var answer creationFlight
	if run.TerminalID != "" {
		calling, err := callingRunOf(ctx, svc.Queries, run)
		if err != nil {
			return err
		}
		caller.Run = calling
		svc.openTerminal(ctx, caller, &leapmuxv1.OpenTerminalRequest{
			Target: &leapmuxv1.OpenTerminalRequest_Creation{Creation: creation}, Title: run.Title, Shell: run.TerminalShell, InitialCommand: run.TerminalCommand,
			WorkingDir: launch.GetWorkingDir(), Scratch: launch.GetScratch(), GitSetup: launch.GetGitSetup(),
		}, creationResponse{&answer}, run.ID)
	} else {
		input, err := e.firstInput(ctx, run, spec, staleBase)
		if err != nil {
			return err
		}
		svc.openAgentWithInput(ctx, caller, &leapmuxv1.OpenAgentRequest{
			Launch: launch, Title: run.Title, InitialMessage: &input, InitialMessageId: &run.InputID,
			Creation: creation,
		}, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION, creationResponse{&answer})
	}
	if answer.code != 0 {
		return errors.New(answer.message)
	}
	return nil
}

// awaitStops waits until the programs of each older run in the way are gone. The decision closed some of them, and the
// user can have stopped another one a moment before.
func (e *AutomationEngine) awaitStops(ctx context.Context, run *db.AutomationRun, launch *leapmuxv1.AgentLaunch) error {
	for _, runID := range e.stops.running() {
		older, err := e.svc.Queries.GetAutomationRun(ctx, runID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read a run that stops: %w", err)
		}
		if older.ID != run.ID && older.AutomationID == run.AutomationID && (older.EventID == run.EventID || runsShareFolder(launch)) {
			if err := e.stops.wait(ctx, runID); err != nil {
				return err
			}
		}
	}
	return nil
}

// fetchBase gets the newest state of the base from its remote. It does nothing for a base without a remote, such as the
// present branch. The runs that start together share one fetch: Git lets only one of them move the branch, and the other
// ones would fail.
func (e *AutomationEngine) fetchBase(ctx context.Context, launch *leapmuxv1.AgentLaunch, base string) error {
	dir, err := e.svc.commandFolder(launch)
	if err != nil || base == "" {
		return nil //nolint:nilerr // The opening of the tab says what is wrong with the folder.
	}
	ref := base
	if prefix, _ := splitBranchRef(base); prefix == "" {
		ref = remoteBranchPrefix + base
	}
	if found, err := gitutil.HasRefs(ctx, dir, ref); err != nil || !found[ref] || !strings.HasPrefix(ref, remoteBranchPrefix) {
		return nil //nolint:nilerr // It is a local branch, or the opening of the tab says that it does not exist.
	}
	mappings, err := readFetchMappings(ctx, dir)
	if err != nil {
		return err
	}
	source, err := mappings.source(ref)
	if err != nil {
		return err
	}
	repository, err := queryGitPathInfo(ctx, dir)
	if err != nil {
		return err
	}
	// The fetch serves every run that waits for it, so it does not end with one of them.
	_, err, _ = e.fetches.Do(repository.CommonDir+"\x00"+ref, func() (any, error) {
		return nil, fetchBranch(e.ctx, dir, source)
	})
	return err
}

// neverAsks makes Git and SSH fail where they would ask somebody for a password or about a host. An empty GIT_ASKPASS
// turns off the program of Git, and SSH gets one that always fails, because it would read the terminal of the Worker.
var neverAsks = []string{"GIT_ASKPASS=", "GCM_INTERACTIVE=never", "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS=false"}

func fetchBranch(ctx context.Context, dir string, source trackingSource) error {
	limited, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	_, diagnostic, err := gitutil.CaptureWithEnv(limited, dir, neverAsks, "fetch", source.remote, localBranchPrefix+source.branch)
	switch {
	case err == nil:
		return nil
	case ctx.Err() == nil && limited.Err() != nil:
		return errors.New("it did not end within 60 seconds")
	}
	if text := strings.TrimSpace(string(diagnostic)); text != "" {
		return errors.New(text)
	}
	return err
}
