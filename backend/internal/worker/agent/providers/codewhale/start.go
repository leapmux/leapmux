package codewhale

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.StartFunc = Start
var _ agent.CatalogProbeFunc = ProbeCatalog

// ProbeCatalog launches a disposable Codewhale runtime backed by a temporary
// store directory, discovers the active provider's model catalog, stops the
// runtime, and deletes the temporary store so nothing leaks into
// codewhaleStoresRoot.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return probeCatalogWith(ctx, opts, quartz.NewReal())
}

func probeCatalogWith(ctx context.Context, opts agent.Options, clock quartz.Clock) ([]*leapmuxv1.AvailableOptionGroup, error) {
	spec, err := providerkit.ResolveLaunch(ctx, opts, Registration())
	if err != nil {
		return nil, err
	}
	storeRoot, err := os.MkdirTemp("", "leapmux-codewhale-probe-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary Codewhale store root: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(storeRoot)
	}()
	store, err := newCodewhaleStore(storeRoot)
	if err != nil {
		return nil, err
	}
	defer discardFreshStore(true, store)
	token, err := providerkit.NewServerSecret()
	if err != nil {
		return nil, err
	}
	launched, err := launchRuntime(ctx, agent.NewProbeProviderServices(), runtimeLaunch{opts: opts, spec: spec, store: store, token: token, clock: clock})
	if err != nil {
		return nil, err
	}
	a := launched.agent
	defer func() {
		a.Stop()
		_ = a.Wait()
	}()
	thread, err := a.openThread(opts)
	if err != nil {
		return nil, a.FormatStartupError("thread open", err)
	}
	detail, err := a.readThread(thread.ID)
	if err != nil {
		return nil, a.FormatStartupError("thread read", err)
	}
	a.Mu.Lock()
	a.threadID = thread.ID
	a.applyThreadRecordLocked(detail.Thread)
	a.settings.defaultModel = a.settings.model
	provider, providerID := a.settings.provider, a.settings.providerID
	a.Mu.Unlock()
	if provider != "" {
		models, err := a.listProviderModels(provider, providerID)
		if err != nil {
			return nil, a.FormatStartupError("model catalog", err)
		}
		a.applyModelCatalog(models)
	}
	return a.OptionGroups(), nil
}

// Start runs one Codewhale runtime for the agent and opens its thread.
//
// A fresh agent gets a fresh store and a new thread. A resume finds the store
// that holds the thread, ends a runtime that a dead worker left on it, and
// resumes the thread there. A resume that fails is fatal: see
// providerkit.ResumeFailedError.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	return startWith(ctx, opts, sink, quartz.NewReal())
}

func startWith(ctx context.Context, opts agent.Options, sink agent.ProviderServices, clock quartz.Clock) (agent.Agent, error) {
	style, err := resolveOutputStyle(opts.Get(OptionOutputStyle))
	if err != nil {
		return nil, err
	}
	opts.Options = opts.Options.Clone()
	opts.Options[OptionOutputStyle] = style
	spec, err := providerkit.ResolveLaunch(ctx, opts, Registration())
	if err != nil {
		return nil, err
	}
	root := codewhaleStoresRoot(agent.StoredSessionQuery{HomeDir: opts.HomeDir})

	resumeID := opts.Session.ResumeID()
	var store codewhaleStore
	fresh := resumeID == ""
	if fresh {
		if store, err = newCodewhaleStore(root); err != nil {
			return nil, err
		}
	} else {
		threadID, err := (codewhaleProvider{}).ResolveResumeHandle(resumeID, opts.HomeDir)
		if err != nil {
			return nil, providerkit.ResumeFailedError(resumeID, fmt.Errorf("the stored Codewhale thread id is not valid: %w", err))
		}
		if store, err = findCodewhaleStore(root, threadID); err != nil {
			return nil, providerkit.ResumeFailedError(resumeID, err)
		}
		if err := reclaimStore(ctx, store, clock); err != nil {
			return nil, providerkit.ResumeFailedError(resumeID, err)
		}
	}

	token, err := providerkit.NewServerSecret()
	if err != nil {
		return nil, err
	}
	launched, err := launchRuntime(ctx, sink, runtimeLaunch{opts: opts, spec: spec, store: store, token: token, clock: clock})
	if err != nil {
		discardFreshStore(fresh, store)
		return nil, err
	}
	a := launched.agent
	cleanup := func() {
		a.Stop()
		_ = a.Wait()
	}

	slog.Debug("codewhale runtime ready", "agent_id", a.AgentID(), "store", store.dir)

	thread, err := a.openThread(opts)
	if err != nil {
		cleanup()
		if fresh {
			discardFreshStore(fresh, store)
			return nil, a.FormatStartupError("thread open", err)
		}
		return nil, providerkit.ResumeFailedError(resumeID, err)
	}
	detail, err := a.readThread(thread.ID)
	if err != nil {
		cleanup()
		return nil, a.FormatStartupError("thread read", err)
	}
	a.Mu.Lock()
	a.threadID = thread.ID
	a.applyThreadRecordLocked(detail.Thread)
	if fresh && agent.UsesAccountDefaultModel(opts.Model()) {
		// The runtime chose the model, so the thread's model is the provider's
		// default.
		a.settings.defaultModel = a.settings.model
	}
	a.lastSeq = detail.LatestSeq
	a.settings.effort = opts.Effort()
	for _, turn := range detail.Turns {
		// A thread the runtime still runs a turn on -- one a dead worker left, which
		// the runtime recovered -- is busy until that turn ends.
		if turn.Status == turnStatusInProgress || turn.Status == turnStatusQueued {
			a.turnID = turn.ID
		}
	}
	a.Mu.Unlock()

	// Everything below reads the runtime, and no failure in it fails the start.
	a.refreshModelCatalog()
	if !fresh {
		a.syncGoalSnapshot(thread.ID)
	}

	a.startEventStream(a.Context())
	a.sink.UpdateSessionID(thread.ID)
	a.sink.BroadcastStatusActive(thread.ID)
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	a.PublishTurnActive()
	a.refreshContextUsage()
	return a, nil
}

// newAgent builds an agent that has no process yet.
func newAgent(opts agent.Options, sink agent.ProviderServices, clock quartz.Clock) *Agent {
	sink = agent.NewOrderedProviderServices(sink.OutputQueue(), agent.NewModelProgressResetSink(sink))
	style := opts.Get(OptionOutputStyle)
	if style == "" {
		style = codewhaleOutputStyleGroup.GetDefaultValue()
	}
	return &Agent{
		sink:       sink,
		workingDir: opts.WorkingDir,
		clock:      clock,
		settings:   codewhaleSettings{outputStyle: style},
		replies: providerkit.NativeReplyLedger{
			Provider: "Codewhale",
			AgentID:  opts.AgentID,
		},
	}
}

// openThread creates the agent's thread, or resumes the stored one, with the
// settings the launch asked for.
func (a *Agent) openThread(opts agent.Options) (threadRecord, error) {
	mode := opts.Get(contracts.CodewhaleOptionMode)
	posture := opts.PermissionMode()
	if !postureIsKnown(posture) {
		posture = ""
	}
	resumeID := opts.Session.ResumeID()
	if resumeID == "" {
		request := createThreadRequest{
			Workspace:         opts.WorkingDir,
			Mode:              mode,
			PermissionPosture: posture,
			AllowShell:        true,
		}
		if model := opts.Model(); !agent.UsesAccountDefaultModel(model) {
			request.Model = model
		}
		return a.createThread(request)
	}
	thread, err := a.resumeThread(resumeID)
	if err != nil {
		return threadRecord{}, err
	}
	// A resumed thread keeps the settings it last ran with. The launch states the
	// settings LeapMux stored for the agent, which are the reader's latest
	// choice, so they are applied over the thread's own.
	var update updateThreadRequest
	patched := false
	if model := opts.Model(); !agent.UsesAccountDefaultModel(model) && model != thread.Model {
		update.Model = &model
		patched = true
	}
	if mode != "" && mode != thread.Mode {
		update.Mode = &mode
		patched = true
	}
	if posture != "" && posture != thread.PermissionPosture {
		update.PermissionPosture = &posture
		patched = true
	}
	if !patched {
		return thread, nil
	}
	updated, err := a.updateThread(thread.ID, update)
	if err != nil {
		// The thread runs on its own settings, which the snapshot reports, and the
		// reader can change them again.
		slog.Warn("codewhale apply launch settings to a resumed thread", "agent_id", a.AgentID(), "error", err)
		return thread, nil
	}
	return updated, nil
}

// syncGoalSnapshot reports the goal a resumed thread already holds. It RESTATES
// the goal, so it writes no transcript row.
func (a *Agent) syncGoalSnapshot(threadID string) {
	var goal codewhaleGoal
	err := a.call(http.MethodGet, threadPath(threadID, threadRouteGoal), nil, nil, &goal)
	switch {
	case err == nil && goal.Objective != "":
		a.sink.UpsertGoal(agent.GoalUpdate{
			NativeID:        goal.GoalID,
			Objective:       goal.Objective,
			Status:          codewhaleGoalStatus(goal.Status),
			StatusDetail:    goal.Status,
			CreatedAt:       codewhaleGoalTime(goal.CreatedAt),
			TokensUsed:      goal.TokensUsed,
			TokenBudget:     goal.TokenBudget,
			TimeUsedSeconds: goal.TimeUsedSeconds,
			Iterations:      goal.ContinuationCount,
			Snapshot:        true,
		})
	case providerkit.IsHTTPStatus(err, httpStatusNotFound):
		a.sink.ClearGoal(true)
	case err != nil:
		slog.Debug("codewhale read the goal of a resumed thread", "agent_id", a.AgentID(), "error", err)
	}
}

// discardFreshStore removes a store this start made and never used, with its
// private runtime home. A store that holds a thread is never removed here: a
// resume may need it.
func discardFreshStore(fresh bool, store codewhaleStore) {
	if !fresh || store.dir == "" {
		return
	}
	if err := os.RemoveAll(store.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Debug("codewhale remove an unused store", "store", store.dir, "error", err)
	}
	if home := store.runtimeHome(); home != "" {
		if err := os.RemoveAll(home); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Debug("codewhale remove an unused store home", "home", home, "error", err)
		}
	}
}
