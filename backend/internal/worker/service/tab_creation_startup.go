package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// creationRuntime is the closed set of resource-specific recovery inputs.
type creationRuntime interface{ startupIntent() *creationStartupIntent }

type payloadCreationRuntime struct{}

func (*payloadCreationRuntime) startupIntent() *creationStartupIntent    { return nil }
func (r *agentCreationRuntime) startupIntent() *creationStartupIntent    { return &r.Startup }
func (r *terminalCreationRuntime) startupIntent() *creationStartupIntent { return &r.Startup }

// creationStartupIntent keeps one validated plan and its durable Git checkpoint.
type creationStartupIntent struct {
	// Restore acquires the holds before publication. Only a published
	// creation can checkpoint a startup failure and wake its input queue.
	guardErr       error
	Plan           gitModePlan
	ExpectedCommit string
	OriginalHead   string
	OriginalBranch string
	Started        bool
	Result         *gitModeResult
}

func (svc *Service) prepareCreationStartup(ctx context.Context, plan gitModePlan) (creationStartupIntent, error) {
	intent := creationStartupIntent{Plan: plan}
	switch plan.Mode {
	case gitModeCreateWorktree, gitModeCreateBranch, gitModeCheckoutBranch:
		info, err := queryGitPathInfo(ctx, plan.WorkingDir)
		if err != nil {
			return intent, err
		}
		intent.Plan.RepoRoot = info.RepoRoot
		intent.Plan.RepoGitDir = info.CommonDir
		intent.OriginalHead = info.HeadSHA
		intent.OriginalBranch = info.BranchName
		reference := "HEAD"
		switch plan.Mode {
		case gitModeCreateWorktree:
			reference = plan.StartPoint
		case gitModeCreateBranch:
			if plan.BaseBranch != "" {
				reference = plan.BaseBranch
			}
		case gitModeCheckoutBranch:
			reference, _, _ = strings.Cut(plan.CheckoutTarget, ":")
		default:
			return intent, errors.New("unsupported Git mutation for creation")
		}
		commit, err := creationCommit(ctx, plan.WorkingDir, reference)
		if err != nil {
			return intent, fmt.Errorf("resolve the creation's Git commit: %w", err)
		}
		intent.ExpectedCommit = strings.TrimSpace(commit)
		if intent.ExpectedCommit == "" {
			return intent, errors.New("the creation's Git commit is empty")
		}
		if plan.Mode == gitModeCreateWorktree {
			intent.Plan.StartPoint = intent.ExpectedCommit
		}
		if plan.Mode == gitModeCreateBranch {
			intent.Plan.BaseBranch = intent.ExpectedCommit
		}
	default:
	}
	return intent, nil
}

func (op *creationOperation) saveRuntime(ctx context.Context) error {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	payload, err := encodeCreationRecoveryInputs(op.runtime, op.caller)
	if err != nil {
		return err
	}
	unlock := op.coordinator.lock(op.key())
	defer unlock()
	changed, err := op.coordinator.svc.Queries.SaveTabCreationRuntime(ctx, db.SaveTabCreationRuntimeParams{RuntimePayload: payload, UserID: validatedOwner, WorkerID: op.dbKey().WorkerID, TabID: op.key().tabID, State: creationPublished})
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("tab startup no longer owns its creation")
	}
	return nil
}

// runCreationPhase0 recovers a checkpoint without repeating a completed mutation.
func (op *creationOperation) runCreationPhase0(ctx context.Context) (gitModeResult, error) {
	intent := op.runtime.startupIntent()
	if intent == nil {
		return gitModeResult{}, errors.New("tab creation has no startup intent")
	}
	if intent.guardErr != nil {
		return gitModeResult{}, intent.guardErr
	}
	if runtime, ok := op.runtime.(*agentCreationRuntime); ok {
		for _, dir := range runtime.Directories.Additional {
			current, err := nativeDirectory(dir.Path)
			if err != nil {
				return gitModeResult{}, err
			}
			if current != dir.Path {
				return gitModeResult{}, errors.New("an additional agent directory changed")
			}
		}
	}
	if intent.Plan.Mode == gitModeCreateWorktree || intent.Plan.Mode == gitModeUseWorktree {
		var extra []launchDirectorySelection
		if runtime, ok := op.runtime.(*agentCreationRuntime); ok {
			extra = runtime.Directories.Additional
		}
		defer intent.Plan.sourceGuards.releasePrimary(extra)
	}
	if intent.Result != nil {
		result := *intent.Result
		result.Rollback = gitModeRollback{}
		if err := op.validateSavedCheckpoint(ctx, intent, result); err != nil {
			return result, err
		}
		return result, nil
	}
	var result gitModeResult
	var err error
	recovered := false
	interrupted := intent.Started
	if interrupted {
		result, recovered, err = op.recoverCreationGit(ctx, intent)
		if err != nil {
			return result, err
		}
	}
	if !recovered {
		intent.Started = true
		if err := op.saveRuntime(ctx); err != nil {
			return gitModeResult{}, err
		}
		result, err = op.coordinator.svc.executeGitMode(ctx, intent.Plan)
		if interrupted {
			result.Rollback = gitModeRollback{}
		}
		if err != nil {
			return result, err
		}
	}
	if intent.Plan.Mode == gitModeCreateWorktree {
		if err := errors.Join(intent.Plan.destinationGuards.verify(), op.coordinator.svc.verifyCreatedGitBeforeLaunch(ctx, result)); err != nil {
			result.Rollback.CreatedWorktree = nil
			return result, err
		}
		if pin := intent.Plan.PinnedSource; pin != nil && !pin.Identity.Git.sameRepository(result.CreatedGitIdentity.CommonDir) {
			result.Rollback.CreatedWorktree = nil
			return result, errPinChanged
		}
		if err := markWorktree(ctx, result.WorkingDir, op.key().tabID); err != nil {
			return result, err
		}
	}
	intent.Result = &result
	if err := op.checkpointPhase0(ctx, result); err != nil {
		intent.Result = nil
		return result, err
	}
	return result, nil
}

// A tab startup checkpoint identifies the worktree it just created. It must
// reject a different destination even when the source pin still resolves.
type createdWorktreeGitIdentity struct {
	pinGitPaths
	RegistrationToken string `json:"registrationToken"`
}

func (saved *createdWorktreeGitIdentity) selection(path string) selectedWorktreeIdentity {
	return selectedWorktreeIdentity{Path: path, GitDir: saved.GitDir, CommonDir: saved.CommonDir, RegistrationToken: saved.RegistrationToken}
}

func (saved *createdWorktreeGitIdentity) matches(current *createdWorktreeGitIdentity) bool {
	return saved != nil && current != nil && id.IsGenerated(saved.RegistrationToken) && *saved == *current
}

func (svc *Service) readCreatedWorktreeGitIdentity(ctx context.Context, workingDir, commonGitDir string) (*createdWorktreeGitIdentity, error) {
	defer svc.lockGitIndex(commonGitDir)()
	info, err := queryGitPathInfo(ctx, workingDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSelectedWorktreeChanged, err)
	}
	return captureCreatedWorktreeGitIdentity(workingDir, info)
}

func captureCreatedWorktreeGitIdentity(workingDir string, info *gitPathInfo) (*createdWorktreeGitIdentity, error) {
	return captureCreatedWorktreeGitIdentityWithMarkers(workingDir, info, openWorktreeMarkers)
}

func captureCreatedWorktreeGitIdentityWithMarkers(workingDir string, info *gitPathInfo, openMarkers func(*markerDirectory) (*markerDirectory, error)) (*createdWorktreeGitIdentity, error) {
	if !info.IsWorktree || workingDir != info.TopLevel {
		return nil, errSelectedWorktreeChanged
	}
	paths := checkoutPaths{Path: workingDir, CommonDir: info.CommonDir, GitDir: info.GitDir}
	token, err := readWorktreeRegistration(paths, openMarkers)
	if err != nil {
		return nil, errors.Join(errSelectedWorktreeChanged, err)
	}
	return &createdWorktreeGitIdentity{GitDir: info.GitDir, CommonDir: info.CommonDir, RegistrationToken: token}, nil
}

func (svc *Service) verifyCreatedGitBeforeLaunch(ctx context.Context, result gitModeResult) error {
	if result.CreatedGitIdentity == nil {
		if result.CreatedDirectory != nil {
			return errSelectedWorktreeChanged
		}
		return nil
	}
	current, err := svc.readCreatedWorktreeGitIdentity(ctx, result.WorkingDir, result.CreatedGitIdentity.CommonDir)
	if err != nil {
		return err
	}
	if !result.CreatedGitIdentity.matches(current) {
		return errSelectedWorktreeChanged
	}
	return nil
}

func (op *creationOperation) checkpointPhase0(ctx context.Context, result gitModeResult) error {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	payload, err := encodeCreationRecoveryInputs(op.runtime, op.caller)
	if err != nil {
		return err
	}
	svc := op.coordinator.svc
	unlock := op.coordinator.lock(op.key())
	defer unlock()
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	live, err := op.resourceLive(ctx, q)
	if err != nil {
		return err
	}
	if !live {
		return errors.New("the tab closed or was archived during Git startup")
	}
	var created []byte
	if identity := result.CreatedGitIdentity; identity != nil {
		created, err = json.Marshal(identity.selection(result.WorkingDir))
		if err != nil {
			return err
		}
	}
	changed, err := q.SaveTabCreationRuntime(ctx, db.SaveTabCreationRuntimeParams{RuntimePayload: payload, CreatedWorktreeIdentity: created, UserID: validatedOwner, WorkerID: svc.WorkerID, TabID: op.key().tabID, State: creationPublished})
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("tab creation was canceled during Git startup")
	}
	if result.WorktreeID != "" {
		if err := q.AddWorktreeTab(ctx, db.AddWorktreeTabParams{WorktreeID: result.WorktreeID, TabType: op.publication.GetTabType(), TabID: op.key().tabID, UserID: worktreeTabUserID(op.publication.GetTabType(), op.key().owner)}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (op *creationOperation) recoverCreationGit(ctx context.Context, intent *creationStartupIntent) (gitModeResult, bool, error) {
	svc := op.coordinator.svc
	plan := intent.Plan
	if plan.Mode == gitModeCreateWorktree {
		if !id.IsGenerated(plan.PlannedRegistrationToken) {
			return gitModeResult{}, false, errSelectedWorktreeChanged
		}
		releaseAdmission := svc.worktreeLifecycle.beginCreation(plan.WorktreePath, plan.WorktreeAncestorPath)
		defer releaseAdmission()
		if err := plan.verifyWorktreeAncestor(); err != nil {
			return gitModeResult{}, false, err
		}
	}
	unlock := svc.lockGitIndex(plan.RepoGitDir)
	defer unlock()
	adoptCurrent := func() (gitModeResult, bool, error) {
		result, err := svc.executeUseCurrent(ctx, plan)
		return result, true, err
	}
	matchesBase := func(directory, head string) bool {
		return intent.ExpectedCommit != "" && head != "" && gitutil.Run(ctx, directory, "merge-base", "--is-ancestor", intent.ExpectedCommit, head) == nil
	}
	switch plan.Mode {
	case gitModeCreateWorktree:
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return gitModeResult{}, false, err
		}
		info, probeErr := queryGitPathInfo(ctx, plan.WorktreePath)
		if probeErr == nil {
			if !info.IsWorktree || info.TopLevel != plan.WorktreePath || info.CommonDir != plan.RepoGitDir || info.BranchName != plan.BranchName || !matchesBase(plan.WorktreePath, info.HeadSHA) {
				return gitModeResult{}, false, errors.New("the interrupted creation's worktree conflicts with current Git state; existing files were kept")
			}
			result, err := svc.recordCreatedWorktree(ctx, plan, info, recoveredRegistration)
			return result, true, err
		}
		if _, statErr := os.Stat(plan.WorktreePath); !errors.Is(statErr, os.ErrNotExist) {
			return gitModeResult{}, false, errors.New("the interrupted creation's path is unavailable or already occupied; existing files were kept")
		}
		branchCommit, branchErr := (gitutil.Repository{GitDir: plan.RepoGitDir}).Output(ctx, "rev-parse", "--verify", "refs/heads/"+plan.BranchName+"^{commit}")
		if branchErr != nil {
			return gitModeResult{}, false, nil
		}
		if strings.TrimSpace(branchCommit) != intent.ExpectedCommit {
			return gitModeResult{}, false, errors.New("the interrupted creation's branch differs from its expected commit; existing files were kept")
		}
		if err := plan.verifyWorktreeAncestor(); err != nil {
			return gitModeResult{}, false, err
		}
		if err := (gitutil.Repository{GitDir: plan.RepoGitDir}).Run(ctx, "worktree", "add", plan.WorktreePath, plan.BranchName); err != nil {
			return gitModeResult{}, false, err
		}
		result, err := svc.enrollCreatedWorktreeLocked(ctx, plan, intent.ExpectedCommit, false)
		return result, true, err
	case gitModeCreateBranch, gitModeCheckoutBranch:
		if err := plan.PinnedSource.verify(ctx); err != nil {
			return gitModeResult{}, false, err
		}
		info, err := queryGitPathInfo(ctx, plan.WorkingDir)
		if err != nil {
			return gitModeResult{}, false, err
		}
		if info.CommonDir != plan.RepoGitDir {
			return gitModeResult{}, false, errors.New("the interrupted checkout belongs to a different git repository")
		}
		target := plan.BranchName
		if info.BranchName == target && matchesBase(plan.WorkingDir, info.HeadSHA) {
			return adoptCurrent()
		}
		if info.BranchName != intent.OriginalBranch || info.HeadSHA != intent.OriginalHead {
			return gitModeResult{}, false, errors.New("the checkout changed after startup was interrupted; existing Git state was kept")
		}
		if plan.Mode == gitModeCreateBranch {
			if _, err := gitutil.Output(ctx, plan.WorkingDir, "rev-parse", "--verify", "refs/heads/"+target); err == nil {
				return gitModeResult{}, false, errors.New("the interrupted creation's branch exists on another checkout; existing Git state was kept")
			}
		}
		return gitModeResult{}, false, nil
	default:
		return gitModeResult{}, false, nil
	}
}

type observedPublicationLifecycle struct {
	state   *leapmuxv1.ResolveTabPublicationResponse
	archive *archiveObservation
}

// readPublicationLifecycle captures archive ordering before each authoritative read.
// It does not change resources or creation state, so completed replay can use it.
func (op *creationOperation) readPublicationLifecycle() (*observedPublicationLifecycle, error) {
	c := op.coordinator
	for {
		observation := c.svc.beginArchiveObservation()
		ctx, cancel := context.WithTimeout(c.ctx, c.svc.creationAttemptTimeout())
		result, err := c.svc.ResolveTabPublication(ctx, op.publication)
		cancel()
		valid := err == nil && result.GetReceipt().GetRejected() != nil
		if err == nil && op.matchesPublication(result.GetReceipt().GetPublished()) {
			switch result.GetPresence() {
			case leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED:
				valid = result.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE || result.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
			case leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_ABSENT, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_REASSIGNED:
				valid = true
			default:
			}
		}
		if valid {
			return &observedPublicationLifecycle{state: result, archive: observation}, nil
		}
		observation.done()
		if err := c.waitRetry(); err != nil {
			return nil, err
		}
	}
}

func (op *creationOperation) resolveStartupLifecycle() (*observedPublicationLifecycle, error) {
	observed, err := op.readPublicationLifecycle()
	if err != nil {
		return nil, err
	}
	if observed.state.GetReceipt().GetRejected() != nil {
		observed.archive.done()
		return nil, op.finishUnavailablePublication("the Hub canceled this tab creation")
	}
	return observed, nil
}

// finishUnavailablePublication ends restoration without removing the worktree
// link. A REMOVE close can still be in transit after its Hub tombstone commits.
func (op *creationOperation) finishUnavailablePublication(message string) error {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	queryKey := op.dbKey()
	queryKey.UserID = validatedOwner
	c := op.coordinator
	unlock := c.lock(op.key())
	defer unlock()
	row, err := c.svc.Queries.GetTabCreation(c.ctx, queryKey)
	if err != nil {
		return err
	}
	if row.State == creationPending || row.State == creationPublished {
		changed, err := c.svc.Queries.RejectTabCreation(c.ctx, db.RejectTabCreationParams{State: creationCanceled, FailureMessage: message, UserID: validatedOwner, WorkerID: c.svc.WorkerID, TabID: op.key().tabID, State_2: row.State})
		if err != nil {
			return err
		}
		if changed != 1 {
			return errors.New("the creation changed before its unavailable outcome was saved")
		}
	}
	return &creationAbortedError{message: message}
}

// applyStartupLifecycle orders flags while creation still owns admission.
// Archive teardown joins the claim only after handoff to a process goroutine.
func (op *creationOperation) applyStartupLifecycle(observed *observedPublicationLifecycle) (bool, error) {
	defer observed.archive.done()
	result := observed.state
	svc := op.coordinator.svc
	if result.GetPresence() != leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED {
		return false, op.finishUnavailablePublication("the Hub no longer hosts this tab on this Worker")
	}
	flag, err := workspaceArchiveFlag(result.GetArchiveState())
	if err != nil {
		return false, err
	}
	tabs, err := archiveTabIDs(op.caller.UserID, []*leapmuxv1.TabIdent{{TabType: op.publication.GetTabType(), TabId: op.key().tabID}})
	if err != nil {
		return false, err
	}
	unlock := svc.lockArchiveTabs(tabs)
	defer unlock()
	if err := observed.archive.accept(tabs.lockKeys()); err != nil {
		return false, err
	}
	_, err = svc.persistArchiveFlags(op.coordinator.ctx, flag, tabs)
	return !flag, err
}

type creationStartupOutcomeKind uint8

const (
	creationStartupIncomplete creationStartupOutcomeKind = iota
	creationStartupSucceeded
	creationStartupFailed
	creationStartupInterrupted
)

type creationStartupOutcome struct {
	kind    creationStartupOutcomeKind
	message string
}

// finishCreationStartup keeps the claim until its outcome is durable. Archive
// locks cannot be taken here because archival holds them while joining this claim.
func (svc *Service) finishCreationStartup(op *creationOperation, outcome creationStartupOutcome) {
	if op == nil || svc.shuttingDown.Load() {
		return
	}
	for {
		unlock := op.coordinator.lock(op.key())
		wakeQueue, err := svc.checkpointCreationOutcome(op, outcome)
		unlock()
		if err == nil {
			if wakeQueue {
				svc.InputQueue.NotifyDependencyReady(op.key().tabID)
			}
			return
		}
		if err := op.coordinator.waitRetry(); err != nil {
			return
		}
	}
}
func (svc *Service) checkpointCreationOutcome(op *creationOperation, outcome creationStartupOutcome) (bool, error) {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return false, errCreationOwnerMissing
	}
	queryKey := op.dbKey()
	queryKey.UserID = validatedOwner
	ctx := op.coordinator.ctx
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	record, err := q.GetTabCreation(ctx, queryKey)
	if err != nil {
		return false, err
	}
	if record.State != creationPublished {
		return false, nil
	}
	closed, archived := false, false
	switch op.publication.GetTabType() {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		resource, readErr := q.GetAgentByID(ctx, record.TabID)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			return false, readErr
		}
		closed = errors.Is(readErr, sql.ErrNoRows) || resource.ClosedAt.Valid
		archived = resource.WorkspaceArchived
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		resource, readErr := q.GetTerminal(ctx, record.TabID)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			return false, readErr
		}
		closed = errors.Is(readErr, sql.ErrNoRows) || resource.ClosedAt.Valid
		archived = resource.WorkspaceArchived
	default:
		return false, errors.New("this tab kind has no startup outcome")
	}
	if closed {
		if _, err := setCreationCancel(ctx, q, record, keepWorktreeChoice, cancelLost, false); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		svc.TriggerTabCreationRecovery()
		return false, nil
	}
	if archived || outcome.kind == creationStartupIncomplete || outcome.kind == creationStartupInterrupted {
		return false, nil
	}
	message := ""
	switch outcome.kind {
	case creationStartupSucceeded:
	case creationStartupFailed:
		message = outcome.message
		if message == "" {
			return false, errors.New("a failed startup has no explanation")
		}
	default:
		return false, errors.New("the startup outcome is invalid")
	}
	switch op.publication.GetTabType() {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		err = q.SetAgentStartupError(ctx, db.SetAgentStartupErrorParams{ID: record.TabID, StartupError: message})
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		err = q.SetTerminalStartupError(ctx, db.SetTerminalStartupErrorParams{ID: record.TabID, StartupError: message})
	default:
		return false, errors.New("this tab kind has no startup outcome")
	}
	if err != nil {
		return false, err
	}
	changed, err := q.CompletePublishedTabCreation(ctx, db.CompletePublishedTabCreationParams{State: creationCommitted, UserID: validatedOwner, WorkerID: record.WorkerID, TabID: record.TabID, State_2: creationPublished})
	if err != nil {
		return false, err
	}
	if changed != 1 {
		return false, errors.New("tab creation changed during its outcome checkpoint")
	}
	var wakeQueue bool
	if op.publication.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT {
		wakeQueue, err = q.HasQueuedAgentInput(ctx, db.HasQueuedAgentInputParams{
			AgentID: record.TabID, State: int64(leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED),
		})
		if err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return wakeQueue, nil
}

// finishClosedResource records loss and lets recovery join the startup after
// its claim exits. The startup goroutine never waits for its own cleanup.
func (op *creationOperation) finishClosedResource() error {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	c := op.coordinator
	unlock := c.lock(op.key())
	key := op.dbKey()
	key.UserID = validatedOwner
	row, err := c.svc.Queries.GetTabCreation(c.ctx, key)
	if err == nil {
		err = op.markLostResourceLocked(c.ctx, row)
	}
	unlock()
	return err
}

func (op *creationOperation) markLostResourceLocked(ctx context.Context, row db.TabCreation) error {
	svc := op.coordinator.svc
	switch row.State {
	case creationPending, creationPublished:
		if _, err := setCreationCancel(ctx, svc.Queries, row, keepWorktreeChoice, cancelLost, false); err != nil {
			return err
		}
	case creationCancelRequested:
	default:
		return nil
	}
	svc.TriggerTabCreationRecovery()
	return nil
}

func (op *creationOperation) resourcePresent(ctx context.Context, q *db.Queries) (bool, error) {
	return tabResourcePresent(ctx, q, op.caller.UserID, op.publication.GetTabType(), op.key().tabID)
}

// tabResourcePresent reports whether the Worker still has the open resource of
// an ordinary tab: its agent, its terminal, or its payload.
func tabResourcePresent(ctx context.Context, q *db.Queries, owner userid.UserID, tabType leapmuxv1.TabType, tabID string) (bool, error) {
	validatedOwner, ownerOK := userid.OwnerFilter(owner)
	if !ownerOK {
		return false, errCreationOwnerMissing
	}
	switch {
	case tabType == leapmuxv1.TabType_TAB_TYPE_AGENT:
		row, err := q.GetAgentByID(ctx, tabID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil && !row.ParentAgentID.Valid && !row.ClosedAt.Valid, err
	case tabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		row, err := q.GetTerminal(ctx, tabID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil && !row.ClosedAt.Valid, err
	case isPayloadTabType(tabType):
		row, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: validatedOwner, TabID: tabID})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err == nil && row.TabType != int64(tabType) {
			return false, errors.New("the stored payload has a different tab type")
		}
		return err == nil, err
	default:
		return false, errors.New("this tab kind has no durable resource")
	}
}

func (op *creationOperation) resourceLive(ctx context.Context, q *db.Queries) (bool, error) {
	switch op.publication.GetTabType() {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		row, err := q.GetAgentByID(ctx, op.key().tabID)
		return err == nil && !row.ClosedAt.Valid && !row.WorkspaceArchived, err
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		row, err := q.GetTerminal(ctx, op.key().tabID)
		return err == nil && !row.ClosedAt.Valid && !row.WorkspaceArchived, err
	default:
		return false, errors.New("this tab kind has no process startup")
	}
}

// creationStartupAdmission belongs to the flight until a process goroutine starts.
type creationStartupAdmission struct {
	registry *startupCore
	entry    *startupEntry
	ctx      context.Context
}

func (op *creationOperation) acquireStartupAdmission(registry *startupCore, message string) (context.Context, *startupEntry, error) {
	if current := op.admission; current != nil && current.registry == registry && registry.ownsCreation(current.entry, op) {
		return current.ctx, current.entry, nil
	}
	op.releaseStartupAdmission()
	ctx, cancel := context.WithCancel(context.Background())
	entry := registry.begin(op.key().tabID, cancel)
	if entry == nil {
		cancel()
		return nil, nil, errors.New("a startup or close already owns this resource")
	}
	if !registry.bindCreation(entry, op) {
		registry.abandon(entry)
		return nil, nil, errors.New("the startup lost its creation admission")
	}
	if message != "" {
		registry.setMessage(op.key().tabID, message)
	}
	op.admission = &creationStartupAdmission{registry: registry, entry: entry, ctx: ctx}
	return ctx, entry, nil
}
func (op *creationOperation) releaseStartupAdmission() {
	admission := op.admission
	op.admission = nil
	if admission != nil && !admission.registry.creationProcessOwns(admission.entry) {
		admission.registry.abandon(admission.entry)
	}
}
func (op *creationOperation) announcePhase0(cb startupCallbacks) {
	intent := op.runtime.startupIntent()
	label := intent.Plan.PhaseLabel()
	if intent.Started || intent.Result != nil {
		label = "Restoring tab startup…"
	}
	announceStartupPhase0(label, cb)
}

// validateSavedCheckpoint is read-only. A completed mutation never grants new
// rollback rights, even if the original path now contains another repository.
func (op *creationOperation) validateSavedCheckpoint(ctx context.Context, intent *creationStartupIntent, result gitModeResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	plan := intent.Plan
	pin := plan.sourcePinForWorkingDir(result.WorkingDir)
	switch {
	case plan.Mode == gitModeCreateWorktree:
		if result.CreatedGitIdentity == nil || result.CreatedDirectory == nil || result.WorktreeID == "" ||
			!id.IsGenerated(plan.PlannedRegistrationToken) || result.CreatedGitIdentity.RegistrationToken != plan.PlannedRegistrationToken ||
			result.WorkingDir != plan.WorktreePath || result.WorkingDir != plan.PlannedWorkingDir || result.CreatedDirectory.Path != result.WorkingDir ||
			result.CreatedGitIdentity.CommonDir != plan.RepoGitDir || result.RepoGitDir != plan.RepoGitDir || plan.RepoGitDir == "" ||
			plan.PinnedSource != nil && !plan.PinnedSource.Identity.Git.sameRepository(result.CreatedGitIdentity.CommonDir) {
			return errSelectedWorktreeChanged
		}
		defer op.coordinator.svc.lockGitIndex(result.CreatedGitIdentity.CommonDir)()
	case pin != nil && pin.Identity.Git != nil:
		defer op.coordinator.svc.lockGitIndex(pin.Identity.Git.CommonDir)()
	}
	if err := pin.verify(ctx); err != nil {
		return err
	}
	if plan.Mode != gitModeCreateWorktree && (result.CreatedDirectory != nil || result.CreatedGitIdentity != nil || plan.PlannedRegistrationToken != "") {
		return errSelectedWorktreeChanged
	}
	if err := plan.destinationGuards.verify(); err != nil {
		return err
	}
	if result.CreatedDirectory != nil {
		if err := result.CreatedDirectory.verify(result.WorkingDir); err != nil {
			return err
		}
	}
	directory, err := os.Stat(result.WorkingDir)
	if err != nil {
		return fmt.Errorf("the saved startup directory is unavailable: %w", err)
	}
	if !directory.IsDir() {
		return errors.New("the saved startup directory was replaced by a file")
	}
	expectedGitDir := intent.Plan.RepoGitDir
	if expectedGitDir == "" {
		expectedGitDir = result.RepoGitDir
	} else if result.RepoGitDir != "" && expectedGitDir != result.RepoGitDir {
		return errors.New("the saved result changed its planned repository identity")
	}
	if expectedGitDir == "" {
		if result.WorktreeID != "" || result.RepoRoot != "" || intent.Plan.RepoRoot != "" {
			return errors.New("the saved Git startup has no common repository identity")
		}
		return nil
	}
	info, err := queryGitPathInfo(ctx, result.WorkingDir)
	if err != nil {
		return fmt.Errorf("read the saved startup repository: %w", err)
	}
	if info.CommonDir != expectedGitDir {
		return errors.New("the saved startup directory belongs to a different repository; existing files were kept")
	}
	if result.CreatedGitIdentity != nil {
		current, err := captureCreatedWorktreeGitIdentity(result.WorkingDir, info)
		if err != nil {
			return err
		}
		if !result.CreatedGitIdentity.matches(current) {
			return errSelectedWorktreeChanged
		}
	}
	if intent.Plan.Mode == gitModeUseWorktree {
		selection := intent.Plan.SelectedWorktree
		if selection == nil || result.WorktreeID == "" || result.WorkingDir != selection.Path {
			return errSelectedWorktreeChanged
		}
		if err := selection.verify(info, false); err != nil {
			return err
		}
	}
	if result.WorktreeID != "" {
		tracked, err := op.coordinator.svc.Queries.GetWorktreeByID(ctx, result.WorktreeID)
		if err != nil {
			return fmt.Errorf("read the saved tracked worktree: %w", err)
		}
		if tracked.DeletedAt.Valid || tracked.RepoGitDir != expectedGitDir || !info.IsWorktree || tracked.WorktreePath != info.TopLevel {
			return errors.New("the saved tracked worktree no longer matches this startup; existing files were kept")
		}
	}
	expectedBranch := ""
	switch intent.Plan.Mode {
	case gitModeCreateWorktree, gitModeCreateBranch, gitModeCheckoutBranch:
		expectedBranch = intent.Plan.BranchName
	default:
	}
	if expectedBranch != "" && info.BranchName != expectedBranch {
		return errors.New("the saved startup branch changed; existing Git state was kept")
	}
	if intent.ExpectedCommit != "" {
		if info.HeadSHA == "" || gitutil.Run(ctx, result.WorkingDir, "merge-base", "--is-ancestor", intent.ExpectedCommit, info.HeadSHA) != nil {
			return errors.New("the saved startup branch no longer contains its expected commit; existing Git state was kept")
		}
	}
	return nil
}
