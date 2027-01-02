package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
	"google.golang.org/protobuf/proto"
)

type nativeSessionKey struct {
	provider leapmuxv1.AgentProvider
	handle   string
}

// A closed source can be opened in another tab. Exclude resumes while a
// fork reads either the native ID or the file handle. The resume checks
// this reservation inside its transaction, before claiming the handle.
func (svc *Service) holdNativeFork(ctx context.Context, source db.Agent, releaseInput func()) (func(), error) {
	key := nativeSessionKey{source.AgentProvider, storedResumeHandle(source)}
	id := nativeSessionKey{source.AgentProvider, storedSessionID(source)}
	keys := []nativeSessionKey{key}
	if id != key && id.handle != "" {
		keys = append(keys, id)
	}
	svc.nativeForkMu.Lock()
	if svc.nativeForkReaders == nil {
		svc.nativeForkReaders = make(map[nativeSessionKey]int)
	}
	for _, k := range keys {
		svc.nativeForkReaders[k]++
	}
	svc.nativeForkMu.Unlock()
	release := sync.OnceFunc(func() {
		svc.nativeForkMu.Lock()
		for _, k := range keys {
			if svc.nativeForkReaders[k] <= 1 {
				delete(svc.nativeForkReaders, k)
			} else {
				svc.nativeForkReaders[k]--
			}
		}
		svc.nativeForkMu.Unlock()
		releaseInput()
	})
	newer, err := svc.checkForkOwner(ctx, source.ID, key.handle)
	if err != nil || newer {
		release()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("a newer tab owns this conversation. Fork from the newer tab")
	}
	return release, nil
}

// A plain WAL read can miss a resume that checked for readers before
// we registered. An immediate transaction waits for that writer to finish.
func (svc *Service) checkForkOwner(ctx context.Context, sourceID, handle string) (bool, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	newer, err := svc.Queries.WithTx(tx).HasNewerSessionOwner(ctx, db.HasNewerSessionOwnerParams{SourceID: sourceID, Handle: handle})
	if err != nil {
		return false, err
	}
	return newer, tx.Commit()
}

func (svc *Service) holdStoredFork(ctx context.Context, id, handle string, seq int64) (agent.SessionInit, func(), error) {
	release, err := svc.InputQueue.HoldForkSource(ctx, id)
	if err != nil {
		return agent.SessionInit{}, nil, err
	}
	source, err := svc.getAgentByID(ctx, id)
	if err != nil || source.MessageSeqHwm != seq || storedResumeHandle(source) != handle || svc.isAgentBusyForFork(&source) {
		release()
		if err != nil {
			return agent.SessionInit{}, nil, err
		}
		return agent.SessionInit{}, nil, errors.New("the source conversation changed before the native fork. Create a new fork")
	}
	release, err = svc.holdNativeFork(ctx, source, release)
	return agent.ForkSession(handle, source.WorkingDir), release, err
}

type preparedForkSource struct {
	source     db.Agent
	sessionID  string
	workingDir string
	unlock     func()
}

// prepareForkSource acquires the source root's transcript mutation lock
// unconditionally, reads and validates the source agent once under that lock,
// and returns a consistent snapshot for both SQLite cloning and launch runtime
// encoding. Callers must invoke unlock once persistence completes or fails.
func (svc *Service) prepareForkSource(
	ctx context.Context,
	sourceAgentID string,
	agentProvider leapmuxv1.AgentProvider,
	plan gitModePlan,
	sender channel.ResponseWriter,
) (*preparedForkSource, bool) {
	mutation := svc.Output.transcriptMutationMutex(sourceAgentID)
	mutation.Lock()
	unlock := sync.OnceFunc(mutation.Unlock)
	ok := false
	defer func() {
		if !ok {
			unlock()
		}
	}()

	src, err := svc.getAgentByID(ctx, sourceAgentID)
	if errors.Is(err, sql.ErrNoRows) {
		sendNotFoundError(sender, "source agent not found")
		return nil, false
	}
	if err != nil {
		slog.Error("failed to read fork source agent", "source_agent_id", sourceAgentID, "error", err)
		sendInternalError(sender, "failed to read fork source agent")
		return nil, false
	}
	if src.AgentProvider != agentProvider {
		sendInvalidArgument(sender, fmt.Sprintf("fork provider %s does not match source agent provider %s",
			agentlabels.CLIAlias(agentProvider), agentlabels.CLIAlias(src.AgentProvider)))
		return nil, false
	}
	if svc.isAgentBusyForFork(&src) {
		sendCreationRefused(sender, fmt.Sprintf("agent %s is busy; wait for the current turn to finish before forking", src.ID))
		return nil, false
	}
	sourceSessionID := storedResumeHandle(src)
	capabilities := svc.forkCapabilities(&src, svc.sessionTurnEnds(ctx, []db.Agent{src}))
	if capabilities.UnavailableReason != "" {
		sendCreationRefused(sender, capabilities.UnavailableReason)
		return nil, false
	}
	if plan.Mode == gitModeCreateWorktree && !capabilities.NewWorktree ||
		plan.Mode != gitModeCreateWorktree && !capabilities.DifferentDirectory && !pathutil.SamePath(src.WorkingDir, plan.PlannedWorkingDir) {
		sendCreationRefused(sender, "This provider can copy conversation history only in the source directory. Copy settings only to change directories.")
		return nil, false
	}
	ok = true
	return &preparedForkSource{
		source:     src,
		sessionID:  sourceSessionID,
		workingDir: src.WorkingDir,
		unlock:     unlock,
	}, true
}

// agentFromSettings builds a fresh launch from one snapshot of the source row.
// The picker omits private options such as Pi's underlying model provider.
// Keep the original request intact so a publication retry keeps its identity.
func (svc *Service) agentFromSettings(r *leapmuxv1.OpenAgentRequest, sender channel.ResponseWriter) (*leapmuxv1.OpenAgentRequest, sql.NullString) {
	sourceID := strings.TrimSpace(r.GetSettingsSourceAgentId())
	if sourceID == "" {
		sendInvalidArgument(sender, "settings_source_agent_id is required")
		return nil, sql.NullString{}
	}
	if !proto.Equal(r, &leapmuxv1.OpenAgentRequest{Creation: r.Creation, SessionSource: r.SessionSource}) {
		sendInvalidArgument(sender, "cannot combine a settings source with other launch settings or initial input")
		return nil, sql.NullString{}
	}
	source, err := svc.readOpenAgentForLaunch(sourceID)
	if errors.Is(err, errAgentClosedDuringLaunch) || errors.Is(err, errAgentArchivedDuringLaunch) {
		sendCreationRefused(sender, "the source agent is unavailable")
		return nil, sql.NullString{}
	}
	if err != nil {
		slog.Error("failed to read source agent settings", "agent_id", sourceID, "error", err)
		sendInternalError(sender, "failed to read source agent settings")
		return nil, sql.NullString{}
	}
	if source.ParentAgentID.Valid {
		sendCreationRefused(sender, "a subagent transcript has no independent launch settings")
		return nil, sql.NullString{}
	}
	dirs, err := storedAgentDirectories(source)
	if err != nil {
		sendCreationRefused(sender, err.Error())
		return nil, sql.NullString{}
	}
	return &leapmuxv1.OpenAgentRequest{
		Creation: r.Creation,
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider:          source.AgentProvider,
			WorkingDir:             dirs.WorkingDir,
			AdditionalDirs:         dirs.AdditionalDirs,
			Options:                svc.optionValuesForAgent(&source),
			RoleId:                 &source.RoleID,
			WithoutWorkspaceMemory: &source.WithoutWorkspaceMemory,
		},
	}, source.RepositoryRoleInstructions
}

// prepareAgentCreation validates a creation and stores it. firstInput is the kind of the first input,
// which no request can state (see openAgentWithInput).
func (svc *Service) prepareAgentCreation(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenAgentRequest, firstInput leapmuxv1.AgentInputKind, sender channel.ResponseWriter, op *creationOperation) {
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if op.record != nil {
		svc.restoreAgentCreation(op, sender)
		return
	}
	if proto.Size(r) > channelwire.ResolveMaxMessageSize(svc.MaxMessageSize) {
		sendInvalidArgument(sender, "the launch request exceeds the Worker message size limit")
		return
	}
	if err := checkReopening(caller, r); err != nil {
		sendStatusError(sender, err)
		return
	}
	_, copySettings := r.GetSessionSource().(*leapmuxv1.OpenAgentRequest_SettingsSourceAgentId)
	if r.Launch == nil && !copySettings {
		sendInvalidArgument(sender, "launch is required")
		return
	}
	if r.GetRoleAgent() != nil && r.GetLaunch().GetRoleId() == "" {
		sendInvalidArgument(sender, "role_agent requires launch.role_id")
		return
	}
	// A role that the request states must exist. An agent can also get the role of its source, and that
	// one can be gone, because a role without an object gives nothing.
	var (
		role                 *leapmuxv1.MemoryRole
		repoRoleInstructions sql.NullString
	)
	if roleID := r.GetLaunch().GetRoleId(); roleID != "" {
		var err error
		roleDir := svc.roleDirectoryForLaunch(ctx, caller.UserID, r.GetLaunch())
		if role, err = svc.memoryRole(ctx, roleID, roleDir); err != nil {
			sendMemoryError(sender, "read the role of a new agent", err)
			return
		}
		if memory.RepositoryRoleName(roleID) != "" {
			repoRoleInstructions = sql.NullString{String: role.GetInstructions(), Valid: true}
		}
	}
	applyDefaults := !copySettings && r.GetSessionSource() == nil && firstInput != leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION
	var (
		launchDef        *leapmuxv1.LaunchDefault
		fallbackProvider leapmuxv1.AgentProvider
	)
	getHere := svc.lazyRoleWorker(ctx)
	if applyDefaults {
		launchDef = svc.launchDefault(ctx, caller, launchDefaultNewAgent)
		if r.GetLaunch().GetAgentProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			fallbackProvider = resolveDefaultProvider(launchDef, getHere)
		}
	}
	var rolePreset leapmuxv1.PermissionPresetKind
	var roleSetsPermissions bool
	var roleCatalog *cachedProviderCatalog
	clonedRequest := false
	if copySettings {
		r, repoRoleInstructions = svc.agentFromSettings(r, sender)
		if r == nil {
			return
		}
	} else if role != nil {
		// An Automation stores its permissions when saved; a later role change never adds permissions to a run.
		ignoreRolePermissions := firstInput == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION
		choices, err := svc.choicesOfRole(ctx, role, r.GetLaunch(), r.GetRoleAgent(), ignoreRolePermissions, fallbackProvider, getHere)
		if err != nil {
			sendMemoryError(sender, "read the choices of a role", err)
			return
		}
		r = proto.CloneOf(r)
		clonedRequest = true
		roleSetsPermissions = choices.setsPermissions
		roleCatalog = choices.catalog
		r.Launch.AgentProvider, r.Launch.Options, rolePreset = choices.provider, mergeOptions(r.Launch.Options, choices.options), choices.preset
	}
	launch := r.GetLaunch()
	hasInitialInput := r.InitialMessage != nil || len(r.GetInitialAttachments()) > 0
	if !hasInitialInput && strings.TrimSpace(r.GetInitialMessageId()) != "" {
		sendInvalidArgument(sender, "initial_message_id requires initial_message or initial_attachments")
		return
	}
	spawner := agentMessageSender(caller)
	var initialSender *inputqueue.AgentSender
	if hasInitialInput {
		initialSender = spawner
	}

	// Through the PROVIDER, because a resume handle is not one shape.
	// Claude, Codex and the ACP providers issue an opaque token, and
	// the default rule refuses one that argv could read as a flag. Pi
	// issues a session FILE PATH, which the token rule refuses by
	// design -- a Windows path holds a backslash, and a deep path runs
	// past the token byte cap -- so Pi answers for its own shape.
	// The provider resolves this handle once. Its canonical value is
	// the pending claim and the provider's resume argument. The confirmed
	// session column stays empty until the provider reports its identity.
	agentProvider := agent.ProviderOrDefault(cmp.Or(launch.GetAgentProvider(), fallbackProvider))
	if applyDefaults {
		if withDefaults, changed := svc.applyDefaultModelAndEffort(ctx, launchDef, agentProvider, launch.GetOptions(), nil, launch.GetDefaultOptions(), roleCatalog); changed {
			if !clonedRequest {
				r = proto.CloneOf(r)
				launch = r.GetLaunch()
			}
			launch.Options = withDefaults
		}
	}
	if launch.GetDefaultPermissions() && (launch.GetPermissionPreset() != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED || hasPermissionOption(svc.Agents.Registry(), agentProvider, launch.GetOptions())) {
		sendInvalidArgument(sender, "choose either default permissions or an explicit permission setting")
		return
	}
	var preferredPreset leapmuxv1.PermissionPresetKind
	if applyDefaults && !launch.GetDefaultPermissions() &&
		launch.GetPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED &&
		!hasPermissionOption(svc.Agents.Registry(), agentProvider, launch.GetOptions()) && !roleSetsPermissions {
		preferredPreset = defaultPermissionToPreset(launchDef.GetPermission())
	}
	if launch.GetScratch() && (launch.WorkingDir != "" || len(launch.AdditionalDirs) > 0 || launch.CheckoutPinId != "" || launch.GitSetup != nil || r.SessionSource != nil) {
		sendInvalidArgument(sender, "new Scratch folders cannot use a directory, pin, Git setup or existing session")
		return
	}
	var (
		resumeSessionID       string
		selectedFileSessionID string
		forkSourceAgentID     string
	)
	switch src := r.GetSessionSource().(type) {
	case *leapmuxv1.OpenAgentRequest_ForkSource:
		forkSourceAgentID = strings.TrimSpace(src.ForkSource.GetSourceAgentId())
		if forkSourceAgentID == "" {
			sendInvalidArgument(sender, "fork_source.source_agent_id is required")
			return
		}
	case *leapmuxv1.OpenAgentRequest_ResumeSessionId:
		if strings.TrimSpace(src.ResumeSessionId) == "" {
			sendInvalidArgument(sender, "resume_session_id is required")
			return
		}
		var resolveErr error
		resumeSessionID, resolveErr = svc.Agents.Registry().Plugin(agentProvider).
			ResolveResumeHandle(src.ResumeSessionId, svc.HomeDir)
		if resolveErr != nil {
			sendInvalidArgument(sender, resolveErr.Error())
			return
		}
		if resumeSessionID == "" {
			sendInvalidArgument(sender, "resume_session_id is required")
			return
		}
		// A normal open can create a missing file. Only a verified header
		// can identify that selection for a later retry.
		if id, file, err := svc.Agents.Registry().Plugin(agentProvider).ResumeFileIdentity(resumeSessionID); file && err == nil {
			selectedFileSessionID = id
		}
	}

	// A permission preset is the provider's settings change under a standard
	// name, so it joins the requested options before the defaults fill the
	// rest and before the validation below reads them. A preset that the
	// provider does not offer fails the request before any work starts.
	requested, err := svc.Agents.Registry().ApplyPermissionPreset(agentProvider, cmp.Or(launch.GetPermissionPreset(), rolePreset), launch.GetOptions())
	if err != nil {
		if rolePreset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
			err = fmt.Errorf("the role %q: %w", role.GetName(), err)
		}
		sendInvalidArgument(sender, err.Error())
		return
	}
	requested = mergeOptions(nil, requested)

	// A client-set title is CLEANED, never refused, with the rule
	// that validate.CleanName documents. RenameAgent,
	// RenameTerminal and the plan auto-rename apply the same
	// rule, so every writer of a `title` column enforces one rule and
	// none of them fails the RPC over a title the user can neither see
	// nor correct.
	title := validate.CleanName(r.GetTitle())
	// Whether anybody CHOSE this title, recorded rather than guessed
	// later from its text. Plan-mode auto-rename overwrites only an
	// auto-generated one, and it used to decide that with a regex over
	// the rendered string -- which cannot tell a pooled name from a
	// typed `Agent Bob`, so it overwrote both.
	//
	// The client answers it, because only the client knows whether the
	// user kept the `Agent <Name>` its dialog pre-filled. A caller that
	// says nothing keeps the title it sent.
	titleAutoGenerated := r.GetTitleAutoGenerated()
	// Empty title means "you pick one" -- the client sent none, or
	// cleaning removed every character of the one it sent. Default to
	// a random "Agent <Name>" from the shared pool so CLI-spawned
	// agents match the format UI-spawned ones get. Collisions are
	// allowed (cosmetic; the user can rename either tab).
	//
	// The worker picked it, so it is auto-generated whatever the client
	// said -- a request that sends no title cannot have had one chosen.
	if title == "" {
		title = pickAgentTitle()
		titleAutoGenerated = true
	}

	agentID := r.GetCreation().GetTabId()
	agent.TraceStartupPhase(agentID, "handler_begin")

	statedRun, err := svc.encodeStatedRun(ctx, caller)
	if err != nil {
		slog.Error("failed to resolve automation run of caller", "agent_id", agentID, "error", err)
		sendInternalError(sender, "failed to verify the caller")
		return
	}

	pin, err := svc.verifyCheckoutPin(ctx, caller.UserID, launch.GetCheckoutPinId(), launch.GetWorkingDir())
	if err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	roots, err := svc.resolveAgentDirectories(ctx, caller, r, agentProvider, pin)
	if err != nil {
		sendValidationError(sender, err)
		return
	}

	if roots.guards == nil {
		roots.guards = &directoryGuards{}
	}
	defer func() { roots.guards.close() }()
	// Validate git-mode options on the sync path so bad input (invalid
	// branch name, non-existent base branch, worktree path collision,
	// etc.) fails before tab persistence. Selection can enroll a worktree.
	// Branch changes and worktree creation run in runAgentStartup.
	destination := &directoryGuards{}
	defer func() { destination.close() }()
	plan, gmErr := svc.validateLaunchGitMode(ctx, roots.WorkingDir, launch.GetGitSetup(), roots.guards, destination)
	if gmErr != nil {
		sendGitCreationValidationError(sender, gmErr)
		return
	}

	// Resolve the initial option selections: the client's requested values
	// (model/effort/permissionMode/provider options, and the options of its
	// permission preset), filled with provider defaults for any missing
	// well-known and provider-specific ids.
	hasExistingSession := resumeSessionID != "" || forkSourceAgentID != ""
	resolved := resolveLaunchOptions(svc.Agents.Registry(), requested, agentProvider, hasExistingSession)
	options := resolved.Options
	// Reject a spawn whose EXPLICITLY-requested permission mode isn't valid for the provider, so a
	// typo'd --permission-mode fails fast with a clear error instead of reaching the provider and
	// dying at startup (Claude fails startup on a bad set_permission_mode). Model and effort are
	// NOT validated here: every provider discovers its model catalog (and effort tiers) from the
	// running CLI/daemon, seeding only a static fallback, so a value valid in the live catalog but
	// absent from the seed would be wrongly rejected -- the running session validates those.
	if err := svc.Agents.Registry().ValidateLaunchOptions(agentProvider, requested); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	var stagedAttachments []inputqueue.Attachment
	if len(r.GetInitialAttachments()) > 0 {
		var attachErr error
		stagedAttachments, attachErr = svc.normalizeAttachmentsForProvider(agentProvider, r.GetInitialAttachments())
		if attachErr != nil {
			sendInvalidArgument(sender, attachErr.Error())
			return
		}
		if err := inputqueue.ValidateContent(firstInput, r.GetInitialMessage(), stagedAttachments); err != nil {
			sendInvalidArgument(sender, err.Error())
			return
		}
	}

	// Track whether this agent was created via session resume or fork.
	// Marking a forked agent resumed ensures resolveResumeSessionID resumes its
	// newly minted native session after a Worker restart even before a new
	// user message is sent.
	resumed := ptrconv.BoolToInt64(hasExistingSession)

	agent.TraceStartupPhase(agentID, "gitmode_validated")

	// Register the startup BEFORE the row becomes visible. The startup
	// registry is the only source of STARTING: a reader that finds the row
	// of an agent that has no entry and no process reads INACTIVE. A
	// cold start in ensureAgentRunning registers before it launches for
	// the same reason, and OpenTerminal does the same for its row.
	//
	// The creation flight retains this claim across publication retries.
	// Handoff transfers it to runAgentStartup; otherwise flight teardown releases it.
	startupCtx, startupHandle, claimErr := op.acquireStartupAdmission(&svc.AgentStartup.startupCore, "")
	if claimErr != nil {
		svc.sendStartupRefused(sender, claimErr.Error())
		return
	}

	startupHandle.launchDirectories = roots.guards
	roots.guards = nil
	startupHandle.destinationGuards = destination
	plan.destinationGuards = destination
	destination = nil
	plan.sourceGuards = startupHandle.launchDirectories
	if err := plan.sourceGuards.guardSource(ctx, plan); err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	var scratch *scratchAllocation
	if launch.GetScratch() {
		scratch, err = svc.createScratchFolder(ctx, caller.UserID)
		if err != nil {
			sendCreationRefused(sender, err.Error())
			return
		}
		op.scratch = scratch
		defer scratch.finish(op)
		roots.ScratchID = scratch.row.ScratchID
		plan.WorkingDir = scratch.path
		plan.PlannedWorkingDir = scratch.path
	}
	releaseWorktree, admissionErr := svc.worktreeLifecycle.admit(append([]string{roots.WorkingDir, plan.PlannedWorkingDir}, roots.AdditionalDirs...)...)
	if admissionErr != nil {
		sendCreationRefused(sender, admissionErr.Error())
		return
	}
	releaseWorktree = sync.OnceFunc(releaseWorktree)
	defer releaseWorktree()
	if err := errors.Join(plan.sourceGuards.verify(), plan.destinationGuards.verify()); err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	if err := roots.checkPlannedPrimary(plan.PlannedWorkingDir); err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	roots.WorkingDir = plan.PlannedWorkingDir
	if plan.Mode == gitModeCreateWorktree || plan.Mode == gitModeUseWorktree {
		// The destination has its own identity, established by Git selection or creation.
		roots.Selection.Primary = nil
	}

	// Persist the agent row and any prior Worker transcript under a fresh
	// background context: the DB write must survive a mid-RPC disconnect so a
	// retry from the same client doesn't observe a half-created agent
	// (the validation phase above is the only step that should
	// fail-fast on disconnect). The actual worktree mutation happens
	// later inside runAgentStartup, which uses its own startupCtx.
	if err := pin.verify(ctx); err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	plan.PinnedSource = pin
	intent, intentErr := svc.prepareCreationStartup(ctx, plan)
	if intentErr != nil {
		sendCreationRefused(sender, intentErr.Error())
		return
	}
	// Hold the source root's transcript mutation lock across validation, runtime
	// encoding, and the snapshot transaction (acquired before op.persist opens
	// its SQLite transaction to preserve the transcriptMutationMutex -> SQLite
	// lock order) so no live message, session update, or child write lands
	// mid-clone and both runtime and SQLite derive from the same locked snapshot.
	var releaseSource func()
	defer func() {
		if releaseSource != nil {
			releaseSource()
		}
	}()
	var forkPrep *preparedForkSource
	if forkSourceAgentID != "" {
		var holdErr error
		releaseSource, holdErr = svc.InputQueue.HoldForkSource(ctx, forkSourceAgentID)
		if holdErr != nil {
			switch {
			case errors.Is(holdErr, inputqueue.ErrNotFound):
				sendNotFoundError(sender, "source agent not found")
			case errors.Is(holdErr, inputqueue.ErrInvalidInput):
				sendInvalidArgument(sender, holdErr.Error())
			case errors.Is(holdErr, inputqueue.ErrConflict):
				sendCreationRefused(sender, fmt.Sprintf("agent %s is busy. Wait for the current turn to finish before forking", forkSourceAgentID))
			default:
				sendInternalError(sender, holdErr.Error())
			}
			return
		}
		var ok bool
		forkPrep, ok = svc.prepareForkSource(ctx, forkSourceAgentID, agentProvider, plan, sender)
		if !ok {
			return
		}
		defer forkPrep.unlock()
		releaseSource, holdErr = svc.holdNativeFork(ctx, forkPrep.source, releaseSource)
		if holdErr != nil {
			sendCreationRefused(sender, holdErr.Error())
			return
		}
	}

	var sessionInit agent.SessionInit
	if forkPrep != nil {
		sessionInit = agent.ForkSession(forkPrep.sessionID, forkPrep.workingDir)
	} else if resumeSessionID != "" {
		sessionInit = agent.ResumeSession(resumeSessionID)
	}
	runtime := &agentCreationRuntime{
		Startup:         intent,
		Directories:     roots.Selection,
		Session:         sessionInit,
		Options:         options,
		DefaultedIDs:    resolved.DefaultedIDs,
		RolePreset:      rolePreset,
		PreferredPreset: preferredPreset,
	}

	if forkPrep != nil {
		runtime.SourceSequence = forkPrep.source.MessageSeqHwm
	}

	if err := errors.Join(plan.sourceGuards.verify(), plan.destinationGuards.verify()); err != nil {
		sendCreationRefused(sender, err.Error())
		return
	}
	if scratch != nil {
		if err := scratch.verify(); err != nil {
			sendCreationRefused(sender, err.Error())
			return
		}
	}
	// The last step before the tab exists, because it can end a run.
	reopened, err := svc.readReopenedTab(ctx, r.GetReopenedAgentId())
	if errors.Is(err, errNativeSessionAlreadyOpen) {
		sendCreationRefused(sender, err.Error())
		return
	}
	if err != nil {
		slog.Error("find the run of a reopened tab failed", "agent_id", agentID, "error", err)
		sendInternalError(sender, "failed to find the run of the closed tab")
		return
	}
	openers := channel.CallingAgents(caller.Agents)
	if reopened != nil {
		op.reopensRunTab, openers = true, reopened.openers
	}
	if err := op.persist(runtime, func(ctx context.Context, q *db.Queries, tx *sql.Tx) error {
		params := db.CreateAgentParams{
			ID:                    agentID,
			WorkingDir:            plan.PlannedWorkingDir,
			Title:                 title,
			TitleAutoGenerated:    ptrconv.BoolToInt64(titleAutoGenerated),
			Options:               marshalOptions(options),
			AgentProvider:         agentProvider,
			Resumed:               resumed,
			SelectedFileSessionID: selectedFileSessionID,
			OpenedByAgents:        openers,
			OpenedByRun:           statedRun,
			WorkspaceID:           r.GetCreation().GetPlacement().GetWorkspaceId(),

			RoleID:                     launch.GetRoleId(),
			RepositoryRoleInstructions: repoRoleInstructions,
			WithoutWorkspaceMemory:     launch.GetWithoutWorkspaceMemory(),
		}
		if forkPrep != nil {
			// An absent field means the one of the source. A present one counts also when it is empty or false.
			if launch.RoleId == nil {
				params.RoleID = forkPrep.source.RoleID
				params.RepositoryRoleInstructions = forkPrep.source.RepositoryRoleInstructions
			}
			params.WithoutWorkspaceMemory = *cmp.Or(launch.WithoutWorkspaceMemory, &forkPrep.source.WithoutWorkspaceMemory)
			if err := svc.createAgentRecordForForkUsing(ctx, q, params, forkPrep.source); err != nil {
				return err
			}
		} else {
			if err := svc.createAgentRecordWithTranscriptUsing(ctx, q, params, resumeSessionID); err != nil {
				return err
			}
		}
		if reopened != nil {
			if err := reopened.takePlace(ctx, svc, q, channel.CallingAgent{ID: agentID, Provider: agentProvider}); err != nil {
				return err
			}
		}
		encoded, err := json.Marshal(roots.AdditionalDirs)
		if err != nil {
			return err
		}
		n, err := q.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: agentID, ScratchID: roots.ScratchID, AdditionalDirs: string(encoded)})
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("the created agent disappeared before directory assignment")
		}
		if !hasInitialInput {
			return nil
		}
		return svc.InputQueue.StageInitialMessage(ctx, tx, agentID, r.GetInitialMessageId(), firstInput, r.GetInitialMessage(), stagedAttachments, initialSender)
	}); err != nil {
		// A commit failure leaves the outcome unknown. Retry through the durable creation record.
		if _, ended := errors.AsType[*rpcStatusError](err); ended || errors.Is(err, errNativeSessionAlreadyOpen) {
			sendCreationRefused(sender, err.Error())
			return
		}
		if errors.Is(err, inputqueue.ErrInvalidInput) || errors.Is(err, inputqueue.ErrItemTooLarge) {
			sendInvalidArgument(sender, err.Error())
			return
		}
		slog.Error("failed to create agent", "error", err)
		sendInternalError(sender, "failed to create agent")
		return
	}
	if scratch != nil {
		startupHandle.launchDirectories.close()
		startupHandle.launchDirectories = scratch.takeLaunchGuards()
		runtime.Startup.Plan.sourceGuards = startupHandle.launchDirectories
	}
	if forkPrep != nil {
		forkPrep.unlock()
	}
	if reopened != nil {
		svc.finishReopening(bgCtx(), reopened, agentID)
	}

	// The row is durable, so a reap can now find it -- but its cleanup is
	// only registered by spawnControlIPC below. Claim it so a close landing
	// in that window is remembered and the cleanup fires the moment it
	// arrives, instead of being stored for a tab nobody will close again.
	svc.agentCleanups.claim(agentID)

	dbAgent, err := svc.getAgentByID(bgCtx(), agentID)
	if err != nil {
		slog.Error("failed to fetch created agent", "error", err)
		svc.agentCleanups.abandonClaim(agentID)
		sendInternalError(sender, "failed to fetch created agent")
		return
	}

	releaseWorktree()
	svc.publishAgentTreeState(bgCtx(), agentID)
	runtime.releaseSource = releaseSource
	releaseSource = nil
	svc.finishAgentCreation(op, sender, dbAgent, runtime, startupCtx, startupHandle)
}

// agentCreationRuntime contains resolved launch intent while publication is pending.
type agentCreationRuntime struct {
	SourceSequence int64 `json:",omitempty"`
	releaseSource  func()
	Startup        creationStartupIntent
	Directories    agentDirectorySelection `json:",omitzero"`
	Session        agent.SessionInit
	Options        OptionMap
	DefaultedIDs   map[string]bool
	// RolePreset is the permission preset of the role, when the request states no permissions.
	RolePreset leapmuxv1.PermissionPresetKind `json:",omitempty"`
	// PreferredPreset is the user's preferred permission preset, when neither the request nor the
	// role states permissions.
	PreferredPreset leapmuxv1.PermissionPresetKind `json:",omitempty"`
}

func (svc *Service) handleOpenAgent(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenAgentRequest, sender channel.ResponseWriter) {
	svc.openAgentWithInput(ctx, caller, r, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, sender)
}

// openAgentWithInput is handleOpenAgent with the kind of the first input. Only the Worker itself states
// one: the engine of the Automations opens the agent of a run with AGENT_INPUT_KIND_AUTOMATION. The
// kind is a parameter and no member of OpenAgentRequest, so no client can choose it. The stored creation
// does not need it, because the agent and its first input enter the database together.
func (svc *Service) openAgentWithInput(ctx context.Context, caller channel.Caller, r *leapmuxv1.OpenAgentRequest, firstInput leapmuxv1.AgentInputKind, sender channel.ResponseWriter) {
	svc.coordinateCreation(ctx, caller, r, r.GetCreation(), leapmuxv1.TabType_TAB_TYPE_AGENT, sender, func(op *creationOperation, writer channel.ResponseWriter) {
		svc.prepareAgentCreation(op.coordinator.ctx, caller, op.request.(*leapmuxv1.OpenAgentRequest), firstInput, writer, op)
	})
}

func (svc *Service) restoreAgentCreation(op *creationOperation, sender channel.ResponseWriter) {
	var request leapmuxv1.OpenAgentRequest
	if err := proto.Unmarshal(op.record.RequestPayload, &request); err != nil {
		sendInternalError(sender, "failed to decode the saved agent creation request")
		return
	}
	op.request = &request
	var runtime agentCreationRuntime
	if err := json.Unmarshal(op.record.RuntimePayload, &runtime); err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	row, err := svc.getAgentByID(op.coordinator.ctx, op.key().tabID)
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
	op.runtime = &runtime
	// The row owns the current selection, including a pending or cleared ID.
	// The saved runtime contains the original launch intent. When a fork already
	// confirmed a new session ID on the row, resume that confirmed ID instead of
	// forking the source session a second time. When the row has no stored
	// session yet, preserve an unconfirmed fork intent and clear any stale
	// resume intent.
	if confirmedHandle := storedResumeHandle(row); confirmedHandle != "" {
		runtime.Session = agent.ResumeSession(confirmedHandle)
	} else if !runtime.Session.IsFork() {
		runtime.Session = agent.FreshSession()
	}
	ctx, handle, claimErr := op.acquireStartupAdmission(&svc.AgentStartup.startupCore, "")
	if claimErr != nil {
		sendFailedPrecondition(sender, claimErr.Error())
		return
	}

	if row.ScratchID != "" && handle.launchDirectories == nil {
		handle.launchDirectories, runtime.Startup.guardErr = svc.guardScratchFolder(ctx, op.caller.UserID, row.ScratchID, row.WorkingDir)
	}
	if runtime.Startup.guardErr == nil {
		runtime.Startup.guardErr = handle.restoreDirectories(ctx, &runtime.Startup, runtime.Directories)
	}
	svc.agentCleanups.claim(row.ID)
	svc.finishAgentCreation(op, sender, row, &runtime, ctx, handle)
}

func (svc *Service) finishAgentCreation(op *creationOperation, sender channel.ResponseWriter, row db.Agent, runtime *agentCreationRuntime, startupCtx context.Context, handle *startupEntry) {
	handedOff := false
	defer func() {
		if !handedOff {
			if runtime.releaseSource != nil {
				runtime.releaseSource()
			}
			svc.agentCleanups.retire(row.ID)

		}
	}()
	publication, err := op.publish()
	if err != nil {
		sendCreationError(sender, err)
		return
	}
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
		if latest, readErr := svc.Queries.GetAgentByID(op.coordinator.ctx, row.ID); readErr == nil {
			row = latest
		} else {
			sendInternalError(sender, readErr.Error())
			return
		}
		sendProtoResponse(sender, &leapmuxv1.OpenAgentResponse{Agent: svc.agentToProto(&row, svc.agentLivenessOf(&row), nil), Publication: publication})
		return
	}
	launchID := id.Generate()
	remoteEnvs, _, ipcErr := svc.spawnControlIPC(string(tabKindAgent), row.ID, "", func(tabID string, cleanup func()) bool {
		return svc.agentCleanups.registerResource(tabID, controlIPCResource{cleanup: cleanup, launchID: launchID})
	}, func() ([]string, func(), error) {
		return svc.spawnAgentControlSocket(AgentSpawnInfo{
			UserID: op.caller.UserID, WorkerID: svc.WorkerID, TabID: row.ID,
			WorkingDir: runtime.Startup.Plan.PlannedWorkingDir, ControlLaunchID: launchID,
		})
	})
	if ipcErr != nil {
		svc.failAgentStartup(&row, gitModeResult{}, ipcErr, nil, handle)
		svc.finishCreationStartup(op, svc.AgentStartup.creationOutcome(handle))
		sendProtoResponse(sender, &leapmuxv1.OpenAgentResponse{Agent: svc.agentToProto(&row, svc.agentLivenessOf(&row), nil), Publication: publication})
		return
	}
	roots, err := storedAgentDirectories(row)
	if err != nil {
		svc.failAgentStartup(&row, gitModeResult{}, err, nil, handle)
		svc.finishCreationStartup(op, svc.AgentStartup.creationOutcome(handle))
		sendProtoResponse(sender, &leapmuxv1.OpenAgentResponse{Agent: svc.agentToProto(&row, svc.agentLivenessOf(&row), nil), Publication: publication})
		return
	}
	roots.WorkingDir = runtime.Startup.Plan.PlannedWorkingDir
	opts := svc.launchOptionsForAgent(row, roots)
	opts.Session = runtime.Session
	if opts.Session.IsFork() {
		opts.ForkSourceAgentID = row.ForkedFromAgentID
	}
	opts.Options = runtime.Options
	launch := op.request.(*leapmuxv1.OpenAgentRequest).GetLaunch()
	opts.RequiredPermissionPreset = svc.Agents.Registry().PermissionPreset(row.AgentProvider, cmp.Or(launch.GetPermissionPreset(), runtime.RolePreset))
	opts.PreferredPermissionPreset = svc.Agents.Registry().PreferredPermissionPreset(row.AgentProvider, runtime.PreferredPreset, launch.GetOptions())
	opts.NewSessionDefaultOptionIDs = runtime.DefaultedIDs
	opts.ExtraEnv = remoteEnvs
	response := &leapmuxv1.OpenAgentResponse{
		Agent:            svc.agentToProto(&row, svc.agentLivenessOf(&row), nil),
		Publication:      publication,
		PermissionPreset: cmp.Or(opts.RequiredPermissionPreset.GetKind(), opts.PreferredPermissionPreset.GetKind()),
		Warnings:         svc.agentLaunchWarnings(op.coordinator.ctx, row.AgentProvider, launch.GetOptions(), runtime.Options),
	}
	if err := op.handoff(handle, func() { go svc.runAgentStartup(startupCtx, row, runtime.Startup.Plan, opts, handle) }); err != nil {
		sendCreationError(sender, err)
		return
	}
	handedOff = true
	sendProtoResponse(sender, response)
}
