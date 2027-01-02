package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/internal/util/userid"

	"log/slog"
	"math"

	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"

	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/validate"
)

func (svc *Service) prepareTerminalCreation(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenTerminalRequest, sender channel.ResponseWriter, op *creationOperation, runID string) {
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if op != nil && op.record != nil {
		svc.restoreTerminalCreation(op, sender)
		return
	}
	if err := svc.refuseOpenerOfEndedRun(ctx, caller); err != nil {
		sendOpenerRefused(sender, err)
		return
	}
	cols := r.GetCols()
	if cols == 0 {
		cols = 80
	}
	rows := r.GetRows()
	if rows == 0 {
		rows = 25
	}
	if err := validateTerminalDimensions(cols, rows); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}

	// Resolve the default shell here (not inside terminal.Start) so
	// the startup-panel label reflects the actual binary, e.g.
	// "Starting zsh…" rather than a generic "Starting terminal…"
	// fallback when the client passes shell="".
	shell := r.GetShell()
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	shellStartDir := expandTilde(r.GetShellStartDir())
	isQuake := r.GetQuake() != nil
	if r.GetScratch() && (isQuake || r.GetWorkingDir() != "" || r.GetShellStartDir() != "" || r.GetGitSetup() != nil || r.GetCheckoutPinId() != "") {
		sendInvalidArgument(sender, "a scratch terminal cannot use a directory, a checkout pin or a Git setup, and it cannot be a Quake terminal")
		return
	}
	if isQuake && r.GetCheckoutPinId() != "" {
		sendInvalidArgument(sender, "a Quake terminal cannot use a checkout pin")
		return
	}
	pin, err := svc.verifyCheckoutPin(ctx, caller.UserID, r.GetCheckoutPinId(), r.GetWorkingDir())
	if err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	workingDir := r.GetWorkingDir()
	switch {
	case isQuake && r.GetGitSetup().GetUseWorktree() == nil:
		workingDir, err = normalizeWorkingDir(workingDir, svc.HomeDir, svc.HomeDir)
	case pin != nil && r.GetGitSetup().GetUseWorktree() == nil:
		workingDir = pin.Path
	default:
		workingDir, err = svc.openGitWorkingDir(workingDir, r.GetGitSetup(), caller)
	}
	if err != nil {
		sendValidationError(sender, err)
		return
	}

	// Validate git-mode options on the sync path so bad input fails
	// the RPC with InvalidArgument before we create any DB row. The
	// selection can enroll a worktree before runTerminalStartup changes Git state.
	source := &directoryGuards{}
	defer func() { source.close() }()
	destination := &directoryGuards{}
	defer func() { destination.close() }()
	plan, gmErr := svc.validateLaunchGitMode(ctx, workingDir, r.GetGitSetup(), source, destination)
	if gmErr != nil {
		sendGitCreationValidationError(sender, gmErr)
		return
	}

	// A QUAKE terminal is opened AT a directory; it never CREATES one.
	//
	// This is not a restriction on worktrees. A tab that lives in a
	// worktree already carries that worktree's path as its working
	// dir, so its panel opens there like any other -- the client
	// simply sends that path. What is refused is asking this one call
	// to do both: create or switch a worktree AND be the quake shell
	// of the result.
	//
	// Refused HERE, at the only write point of is_quake, because every
	// later consumer -- the adopt lookup, the unique index, the
	// reconciler's liveness question, closeQuakeTerminalIfUnused --
	// reads working_dir and assumes it is the address the CLIENT asked
	// for. A worktree created mid-startup stores plan.PlannedWorkingDir
	// instead, so the panel would key on the pre-worktree path, never
	// adopt the shell it just started, and leak a fresh one per toggle.
	if isQuake && plan.Mode != gitModeUseCurrent {
		sendInvalidArgument(sender, "a quake terminal opens at a directory and cannot create or switch a worktree; open it with the worktree path as working_dir")
		return
	}
	// The RAW field, before normalizeWorkingDir above resolved it. That
	// call turns an empty path into the worker's home directory, which
	// for a quake terminal is not a default but a different shell: the
	// directory IS the address, so an unset field would silently claim
	// the singleton row of $HOME and hold it against the real one.
	// ListTerminals drops an empty quake directory for the same reason.
	if isQuake && strings.TrimSpace(r.GetWorkingDir()) == "" {
		sendInvalidArgument(sender, "a quake terminal needs a working_dir: it is the address of the shell, not a default")
		return
	}

	// A QUAKE terminal is at most one per directory, so a second
	// OpenTerminal that specifies the same directory hands back the first
	// one. This is what lets two devices -- or two agent tabs that
	// work in one directory, or one device toggling the panel twice
	// -- share a single shell instead of racing to spawn two.
	// Answered before the id is minted, so the duplicate call
	// creates no row, no startup entry and no goroutine.
	if isQuake && svc.adoptExistingQuakeTerminal(sender, workingDir) {
		return
	}
	if runID == "" {
		if err := terminal.CheckInitialCommand(shell, r.GetInitialCommand()); err != nil {
			sendInvalidArgument(sender, err.Error())
			return
		}
	}
	callerRun, err := svc.runOfCaller(ctx, caller)
	if err != nil {
		slog.Error("failed to resolve automation run of caller", "error", err)
		sendInternalError(sender, "failed to verify the caller")
		return
	}
	statedRun, err := encodeCallingRun(callerRun)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}

	terminalID := id.Generate()
	if op != nil {
		terminalID = r.GetCreation().GetTabId()
	}

	// Register the startup in the registry BEFORE the row becomes
	// visible, with a cancel ctx so CloseTab during phase 0 aborts
	// executeGitMode. A reader that finds the row of a terminal with no
	// entry and no PTY takes it for a dead shell. A second quake open
	// finds the row by its directory, and quakeShellIsLive then answers
	// from the registry: with no entry it closes the row of a shell that
	// is about to start. OpenAgent registers first for the same reason.
	//
	// From here, every return that does not hand the claim to
	// runTerminalStartup must release it with abandon. A claim that
	// nobody releases reports STARTING for ever and holds Shutdown's
	// drainForShutdown until the shutdown deadline.
	var startupCtx context.Context
	var startupHandle *startupEntry
	if op == nil {
		startupCtx, startupHandle = svc.beginTerminalStartup(terminalID, shell)
	} else {
		var claimErr error
		startupCtx, startupHandle, claimErr = op.acquireStartupAdmission(&svc.TerminalStartup.startupCore, terminalStartingLabel(shell))
		if claimErr != nil {
			svc.sendStartupRefused(sender, claimErr.Error())
			return
		}
	}
	if startupHandle == nil {
		// The registry claim authorizes startup and coordinates shutdown.
		// Report refused admission before starting the process.
		svc.sendStartupRefused(sender, "a startup for this terminal is already in progress")
		return
	}

	startupHandle.launchDirectories = source
	source = nil
	startupHandle.destinationGuards = destination
	plan.destinationGuards = destination
	destination = nil
	plan.sourceGuards = startupHandle.launchDirectories

	// Only a tab with a creation can be a scratch terminal, because a Quake terminal
	// was refused above. So op exists here.
	var scratch *scratchAllocation
	scratchID := ""
	switch {
	case r.GetScratch():
		scratch, err = svc.createScratchFolder(ctx, caller.UserID)
		if err != nil {
			sendCreationRefused(sender, err.Error())
			return
		}
		op.scratch = scratch
		defer scratch.finish(op)
		scratchID = scratch.row.ScratchID
		plan.WorkingDir = scratch.path
		plan.PlannedWorkingDir = scratch.path
	default:
		if err := plan.sourceGuards.guardSource(ctx, plan); err != nil {
			if op == nil {
				svc.TerminalStartup.abandon(startupHandle)
			}
			sendCreationRefused(sender, err.Error())
			return
		}
		if !isQuake {
			scratchID = svc.retainedScratchID(ctx, caller.UserID, plan.PlannedWorkingDir)
			if scratchID != "" {
				if _, selected, _, inScratch := svc.scratchFolderOf(plan.PlannedWorkingDir); inScratch {
					guards, guardErr := svc.guardScratchFolder(ctx, caller.UserID, scratchID, selected)
					if guardErr != nil {
						sendCreationRefused(sender, guardErr.Error())
						return
					}
					startupHandle.launchDirectories.close()
					startupHandle.launchDirectories = guards
					plan.sourceGuards = guards
				}
			}
		}
	}
	// Persist the initial terminal record using the planned working
	// dir, so tab sync and post-refresh reads see the eventual path
	// even before git-mode execution creates the worktree.
	//
	// A client-set title is CLEANED, never refused, with the rule that
	// validate.CleanName documents. RenameTerminal, RenameAgent
	// and OpenAgent apply the same rule, so every writer of a `title`
	// column enforces one rule and none of them fails the RPC over a
	// title the user can neither see nor correct.
	terminalTitle := validate.CleanName(r.GetTitle())
	if terminalTitle == "" {
		terminalTitle = pickTerminalTitle()
	}
	// The initial command travels in the runtime, so a creation that a later
	// request or a Worker restart resumes runs it in the shell that the
	// resumed startup spawns. adoptExistingQuakeTerminal answered before this
	// line for a quake terminal that already runs, so that terminal never
	// receives the command.
	runtime := &terminalCreationRuntime{
		Startup: creationStartupIntent{Plan: plan},
		Options: terminalCreationOptions{
			ID:             terminalID,
			Shell:          shell,
			WorkingDir:     plan.PlannedWorkingDir,
			ShellStartDir:  shellStartDir,
			Cols:           uint16(cols),
			Rows:           uint16(rows),
			InitialCommand: r.GetInitialCommand(), RunID: runID,
		},
		Title:     terminalTitle,
		ScratchID: scratchID,
	}
	if isQuake {
		var ok bool
		startupCtx, startupHandle, ok = svc.registerQuakeTerminal(sender, QuakeTerminal{
			OwnerID:       caller.UserID,
			ID:            terminalID,
			WorkingDir:    plan.PlannedWorkingDir,
			ShellStartDir: shellStartDir,
			Shell:         shell,
			Title:         terminalTitle,
			Cols:          int64(cols),
			Rows:          int64(rows),
		}, startupCtx, startupHandle)
		if !ok {
			return
		}
	} else {
		releaseWorktree, admissionErr := svc.worktreeLifecycle.admit(plan.PlannedWorkingDir)
		if admissionErr != nil {
			if op == nil {
				svc.TerminalStartup.abandon(startupHandle)
			}
			sendCreationRefused(sender, admissionErr.Error())
			return
		}
		if scratch != nil {
			if err := scratch.verify(); err != nil {
				releaseWorktree()
				sendCreationRefused(sender, err.Error())
				return
			}
		}

		if err := errors.Join(plan.sourceGuards.verify(), plan.destinationGuards.verify()); err != nil {
			releaseWorktree()
			if op == nil {
				svc.TerminalStartup.abandon(startupHandle)
			}
			sendCreationRefused(sender, err.Error())
			return
		}
		params := db.UpsertTerminalParams{
			ID:             terminalID,
			WorkingDir:     plan.PlannedWorkingDir,
			ShellStartDir:  shellStartDir,
			Shell:          shell,
			Title:          terminalTitle,
			Cols:           int64(cols),
			Rows:           int64(rows),
			Screen:         []byte{},
			ScratchID:      scratchID,
			OpenedByAgents: caller.Agents,
			OpenedByRun:    statedRun,
		}
		var persistErr error
		if op == nil {
			persistErr = svc.Queries.UpsertTerminal(bgCtx(), params)
		} else {
			if err := pin.verify(ctx); err != nil {
				releaseWorktree()
				sendCreationRefused(sender, err.Error())
				return
			}
			plan.PinnedSource = pin
			intent, intentErr := svc.prepareCreationStartup(ctx, plan)
			if intentErr != nil {
				releaseWorktree()
				sendCreationRefused(sender, intentErr.Error())
				return
			}
			runtime.Startup = intent
			persistErr = op.persist(runtime, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
				return q.CreateTerminal(ctx, db.CreateTerminalParams(params))
			})
		}
		releaseWorktree()
		if persistErr != nil {
			if op == nil {
				svc.TerminalStartup.abandon(startupHandle)
			}
			if _, ended := errors.AsType[*rpcStatusError](persistErr); ended {
				sendCreationRefused(sender, persistErr.Error())
				return
			}
			slog.Error("failed to persist terminal record", "terminal_id", terminalID, "error", persistErr)
			sendInternalError(sender, "failed to persist terminal")
			return
		}
		if scratch != nil {
			startupHandle.launchDirectories.close()
			startupHandle.launchDirectories = scratch.takeLaunchGuards()
			runtime.Startup.Plan.sourceGuards = startupHandle.launchDirectories
		}
	}
	// Same window as the agent path: the row is durable and reapable, but
	// its cleanup is only registered once spawnControlIPC runs. See
	// cleanupRegistry.claim.
	svc.terminalCleanups.claim(terminalID)

	// Broadcast STARTING with the provider label. Phase 0 will
	// overwrite the message with a mode-specific label (e.g.
	// `Creating worktree "feature/x"…`) before mutation begins. The
	// git status is nil here because the post-mutation working dir
	// isn't known yet; phase 1 re-broadcasts with the real value.
	svc.announceTerminalStarting(terminalID, shell)

	if isQuake {
		caller.Run = callerRun
	}
	svc.finishTerminalCreation(op, caller, sender, runtime, startupCtx, startupHandle, isQuake)
}

// terminalCreationOptions holds the durable terminal launch parameters stored
// in tab_creations.runtime_payload. Process-local fields on terminal.Options
// are attached only when startup launches the shell.
type terminalCreationOptions struct {
	ID             string
	Shell          string
	WorkingDir     string
	ShellStartDir  string
	Cols           uint16
	Rows           uint16
	InitialCommand string
	// Only a terminal that is the main tab of an Automation runs a single command.
	RunID string `json:",omitempty"`
}

func (o terminalCreationOptions) terminalOptions(title string) terminal.Options {
	return terminal.Options{
		ID:             o.ID,
		Shell:          o.Shell,
		WorkingDir:     o.WorkingDir,
		ShellStartDir:  o.ShellStartDir,
		Title:          title,
		Cols:           o.Cols,
		Rows:           o.Rows,
		InitialCommand: o.InitialCommand, ExitAfterCommand: o.RunID != "",
	}
}

type terminalCreationRuntime struct {
	Startup creationStartupIntent
	Options terminalCreationOptions
	Title   string
	// ScratchID identifies the scratch folder of the terminal. Empty for every other
	// folder.
	ScratchID string `json:",omitempty"`
}

func (r *terminalCreationRuntime) response(publication *leapmuxv1.PublishedTab) *leapmuxv1.OpenTerminalResponse {
	return &leapmuxv1.OpenTerminalResponse{
		TerminalId:  r.Options.ID,
		Title:       r.Title,
		Publication: publication,
		ScratchId:   r.ScratchID,
		WorkingDir:  r.Options.WorkingDir,
	}
}

func (svc *Service) handleOpenTerminal(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenTerminalRequest, sender channel.ResponseWriter) {
	svc.openTerminal(ctx, caller, r, sender, "")
}

func (svc *Service) openTerminal(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenTerminalRequest, sender channel.ResponseWriter, runID string) {
	if r.GetQuake() != nil {
		svc.prepareTerminalCreation(ctx, caller, r, sender, nil, runID)
		return
	}
	svc.coordinateCreation(ctx, caller, r, r.GetCreation(), leapmuxv1.TabType_TAB_TYPE_TERMINAL, sender, func(op *creationOperation, writer channel.ResponseWriter) {
		svc.prepareTerminalCreation(op.coordinator.ctx, caller, op.request.(*leapmuxv1.OpenTerminalRequest), writer, op, runID)
	})
}

func (svc *Service) restoreTerminalCreation(op *creationOperation, sender channel.ResponseWriter) {
	var runtime terminalCreationRuntime
	if err := json.Unmarshal(op.record.RuntimePayload, &runtime); err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	row, err := svc.Queries.GetTerminal(op.coordinator.ctx, op.key().tabID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.ClosedAt.Valid {
		if closeErr := op.finishClosedResource(); closeErr != nil {
			sendInternalError(sender, closeErr.Error())
		} else {
			sendCreationError(sender, &creationAbortedError{message: "the created resource is closed"})
		}
		return
	}
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	if row.StartupError != "" {
		svc.finishCreationStartup(op, creationStartupOutcome{kind: creationStartupFailed, message: row.StartupError})
		svc.replyCommittedCreation(op, sender)
		return
	}
	if op.record.InitialCommandClaimed && runtime.Options.InitialCommand != "" {
		const message = "the Worker stopped after claiming the initial command and cannot verify whether the initial command ran"
		svc.finishCreationStartup(op, creationStartupOutcome{kind: creationStartupFailed, message: message})
		svc.replyCommittedCreation(op, sender)
		return
	}
	op.runtime = &runtime
	ctx, handle, claimErr := op.acquireStartupAdmission(&svc.TerminalStartup.startupCore, terminalStartingLabel(row.Shell))
	if claimErr != nil {
		sendFailedPrecondition(sender, claimErr.Error())
		return
	}
	if handle == nil {
		sendFailedPrecondition(sender, "a terminal startup already owns this creation")
		return
	}
	if row.ScratchID != "" && handle.launchDirectories == nil {
		handle.launchDirectories, runtime.Startup.guardErr = svc.guardScratchFolder(ctx, op.caller.UserID, row.ScratchID, row.WorkingDir)
	}
	if runtime.Startup.guardErr == nil {
		runtime.Startup.guardErr = handle.restoreDirectories(ctx, &runtime.Startup, agentDirectorySelection{})
	}
	svc.terminalCleanups.claim(row.ID)
	svc.finishTerminalCreation(op, op.caller, sender, &runtime, ctx, handle, false)
}
func (svc *Service) finishTerminalCreation(op *creationOperation, caller channel.Caller, sender channel.ResponseWriter, runtime *terminalCreationRuntime, startupCtx context.Context, handle *startupEntry, isQuake bool) {
	handedOff := false
	defer func() {
		if !handedOff {
			svc.terminalCleanups.retire(runtime.Options.ID)
			if op == nil && handle != nil {
				svc.TerminalStartup.abandon(handle)
			}
		}
	}()
	var publication *leapmuxv1.PublishedTab
	if op != nil {
		var err error
		publication, err = op.publish()
		if err != nil {
			sendCreationError(sender, err)
			return
		}
	}
	if op != nil {
		current, err := op.resolveStartupLifecycle()
		if err != nil {
			sendCreationError(sender, err)
			return
		}
		allowed, err := op.applyStartupLifecycle(current)
		if err != nil {
			sendCreationError(sender, err)
			return
		}
		if !allowed {
			op.releaseStartupAdmission()
			sendProtoResponse(sender, runtime.response(publication))
			return
		}
		if err := svc.refreshCreationTerminalDimensions(op.coordinator.ctx, runtime, handle); err != nil {
			sendInternalError(sender, err.Error())
			return
		}
	}
	spawnInfo := TerminalSpawnInfo{UserID: caller.UserID, WorkerID: svc.WorkerID, TabID: runtime.Options.ID, IsQuake: isQuake, WorkingDir: runtime.Startup.Plan.PlannedWorkingDir, Agents: caller.Agents, Run: caller.Run}
	termOpts := runtime.Options.terminalOptions(runtime.Title)
	if termOpts.InitialCommand != "" {
		termOpts.InitialCommandDir = svc.DataDir
		if op != nil {
			termOpts.ReleaseInitialCommand = op.releaseTerminalInitialCommand
		} else {
			termOpts.ReleaseInitialCommand = func(_ context.Context, expose func() error) error {
				return svc.authorizeTerminalCommandRelease(caller.UserID, expose)
			}
		}
	}
	start := func() {
		go func() {
			exit := svc.makeTerminalExitFn()
			if runID := runtime.Options.RunID; runID != "" {
				// A short command can exit before the startup registry reports success.
				// Read the state after both transitions, whichever happens first.
				defer svc.automations.noteRun(runID)
				onExit := exit
				exit = func(id string, code int) {
					onExit(id, code)
					svc.automations.noteRun(runID)
				}
			}
			svc.runTerminalStartup(startupCtx, termOpts, spawnInfo, runtime.Startup.Plan, svc.makeTerminalOutputFn(runtime.Options.ID), exit, handle)
		}()
	}
	if op == nil {
		start()
	} else if err := op.handoff(handle, start); err != nil {
		sendCreationError(sender, err)
		return
	}
	handedOff = true
	sendProtoResponse(sender, runtime.response(publication))
}

func (op *creationOperation) releaseTerminalInitialCommand(ctx context.Context, expose func() error) error {
	owner, ok := userid.OwnerFilter(op.caller.UserID)
	if !ok {
		return errCreationOwnerMissing
	}
	svc := op.coordinator.svc
	return svc.authorizeTerminalCommandRelease(op.caller.UserID, func() error {
		claimed, err := svc.Queries.ClaimTerminalInitialCommand(ctx, db.ClaimTerminalInitialCommandParams{
			UserID: owner, WorkerID: svc.WorkerID, TabID: op.key().tabID,
			TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), PublishedState: creationPublished,
		})
		if err != nil {
			return fmt.Errorf("record the initial command release: %w", err)
		}
		if claimed != 1 {
			return errors.New("the initial command could not be claimed for this terminal creation")
		}
		return expose()
	})
}

func (svc *Service) authorizeTerminalCommandRelease(owner userid.UserID, release func() error) error {
	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	if !callerIsWorkerOwner(svc, owner) {
		return errors.New("the terminal creation owner no longer owns this Worker")
	}
	return release()
}

func (svc *Service) saveCreationTerminalResize(ctx context.Context, id string, cols, rows uint16) (bool, error) {
	validatedOwner, ownerOK := userid.OwnerFilter(svc.RegisteredBy())
	if !ownerOK {
		return false, errCreationOwnerMissing
	}
	changed, err := svc.Queries.SaveCreationTerminalDimensions(ctx, db.SaveCreationTerminalDimensionsParams{Cols: int64(cols), Rows: int64(rows), TerminalID: id, UserID: validatedOwner, WorkerID: svc.WorkerID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), PendingState: creationPending, PublishedState: creationPublished})
	return changed != 0, err
}

func (svc *Service) refreshCreationTerminalDimensions(ctx context.Context, runtime *terminalCreationRuntime, handle *startupEntry) error {
	return svc.TerminalStartup.withTerminalResize(ctx, runtime.Options.ID, func(current *startupEntry) error {
		if current != handle {
			return terminal.ErrTerminalInstanceChanged
		}
		row, err := svc.Queries.GetTerminal(ctx, runtime.Options.ID)
		if err != nil {
			return err
		}
		if row.Cols <= 0 || row.Rows <= 0 || row.Cols > math.MaxUint16 || row.Rows > math.MaxUint16 {
			return errors.New("the saved terminal dimensions are invalid")
		}
		changed := runtime.Options.Cols != uint16(row.Cols) || runtime.Options.Rows != uint16(row.Rows)
		runtime.Options.Cols = uint16(row.Cols)
		runtime.Options.Rows = uint16(row.Rows)
		if changed && !svc.TerminalStartup.setPendingResize(handle, runtime.Options.Cols, runtime.Options.Rows) {
			return terminal.ErrTerminalInstanceChanged
		}
		return nil
	})
}

const maxQuakeRegisterAttempts = 8

// registerQuakeTerminal registers a new quake terminal in memory, adopting a
// live concurrent winner or reaping a dead one until registration converges.
// On false, this helper has already abandoned the startup handle and answered sender.
func (svc *Service) registerQuakeTerminal(
	sender channel.ResponseWriter,
	candidate QuakeTerminal,
	startupCtx context.Context,
	startupHandle *startupEntry,
) (context.Context, *startupEntry, bool) {
	// Quake terminals live strictly in memory; beginTerminalStartup ran
	// before this call so any concurrent opener that adopts candidate
	// observes a live startup immediately.
	for attempt := range maxQuakeRegisterAttempts {
		if attempt > 0 {
			startupCtx, startupHandle = svc.beginTerminalStartup(candidate.ID, candidate.Shell)
			if startupHandle == nil {
				svc.sendStartupRefused(sender, "a startup for this terminal is already in progress")
				return nil, nil, false
			}
		}
		candidate.CreatedAt = nowMillis()
		releaseAdmission, err := svc.worktreeLifecycle.admit(candidate.WorkingDir)
		if err != nil {
			svc.TerminalStartup.abandon(startupHandle)
			sendFailedPrecondition(sender, err.Error())
			return nil, nil, false
		}
		existing, created := svc.QuakeTerminals.RegisterOrAdopt(candidate)
		releaseAdmission()
		if created {
			return startupCtx, startupHandle, true
		}
		svc.TerminalStartup.abandon(startupHandle)
		if svc.adoptQuakeGeneration(sender, existing) {
			return nil, nil, false
		}
	}
	if svc.adoptExistingQuakeTerminal(sender, candidate.WorkingDir) {
		return nil, nil, false
	}
	sendInternalError(sender, "failed to register quake terminal")
	return nil, nil, false
}
