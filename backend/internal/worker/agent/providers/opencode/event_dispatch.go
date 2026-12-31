package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func (a *Agent) acceptNativeEvent(ctx context.Context, raw json.RawMessage) error {
	event, err := parseOpenCodeEvent(raw)
	if err != nil {
		return err
	}
	a.dispatch.Lock()
	var (
		refreshedCommands []agent.CommandEntry
		commandsChanged   bool
	)
	if event.sessionID == "global" {
		err = a.dispatchGlobalControlLocked(event)
		a.dispatch.Unlock()
		return err
	}
	if event.sessionID == "" {
		switch event.Type {
		case "agent.updated", "model.updated", "provider.updated", "config.updated":
			refreshedCommands, commandsChanged, err = a.refreshNativeCatalogLocked(ctx)
		}
		a.dispatch.Unlock()
		if err == nil && commandsChanged && a.sink != nil {
			a.sink.NotifyCommandsChanged(refreshedCommands)
		}
		return err
	}
	defer a.dispatch.Unlock()
	a.Mu.Lock()
	run := a.runs[event.sessionID]
	a.Mu.Unlock()
	if run == nil {
		if event.Type == "session.deleted" {
			return nil
		}
		run, err = a.ensureOwnedRunLocked(ctx, event.sessionID)
		if errors.Is(err, errOpenCodeUnowned) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if event.Durable != nil && event.Durable.Seq <= run.lastSeq {
		return nil
	}
	// The output queue finishes a held write later, so the event is done.
	err = a.dispatchRunEventLocked(ctx, run, event)
	if agent.OutputFailed(err) {
		return err
	}
	if event.Durable != nil {
		run.lastSeq = event.Durable.Seq
	}
	return err
}

func (a *Agent) controlOwner(run *openCodeRun) openCodeControlOwner {
	return openCodeControlOwner{nativeSessionID: run.id, sessionID: run.id, sink: run.sink, replyInputs: run.controlReplyInputs, current: func() bool {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return !a.StoppedLocked() && run.ctx.Err() == nil && a.runs[run.id] == run
	}}
}
func (a *Agent) dispatchGlobalControlLocked(event openCodeEvent) error {
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if root == nil {
		return nil
	}
	switch event.Type {
	case contracts.OpenCodeNativeEventFormCreated:
		var data struct {
			Form json.RawMessage `json:"form"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		owner := a.controlOwner(root)
		owner.nativeSessionID = "global"
		owner.replyInputs = nil
		return a.controls.publishForm(owner, data.Form)
	case "form.replied", "form.cancelled":
		var data struct {
			ID string `json:"id"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		if data.ID == "" {
			return errors.New("the native OpenCode form settlement has no ID")
		}
		a.controls.retire("form", "global", data.ID)
	}
	return nil
}
func (a *Agent) dispatchRunEventLocked(ctx context.Context, run *openCodeRun, event openCodeEvent) error {
	if event.Type == contracts.OpenCodeNativeEventStepEnded || event.Type == contracts.OpenCodeNativeEventStepFirstToken {
		var data struct {
			MessageID string `json:"assistantMessageID"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		if data.MessageID == "" {
			return errors.New("the OpenCode step output has no assistant message ID")
		}
	}
	if event.Type == contracts.OpenCodeNativeEventStepFirstToken || event.Type == contracts.OpenCodeNativeEventStepEnded || event.Type == contracts.OpenCodeNativeEventExecutionSucceeded {
		run.retryResolution.Resolve(run.sink)
	}
	// An observer that passes the event on can still hold a write, as the text
	// flush at a content boundary does. The event goes on to the next step, and
	// the result reports the first held write.
	var retained openCodeRetainedOutput
	for _, observe := range []func(openCodeEvent) (bool, error){run.text.observe, run.tools.observe, run.observeInbox} {
		accepted, err := observe(event)
		if err := retained.failure(err); err != nil {
			return err
		}
		if accepted {
			return retained.first
		}
	}
	if err := retained.failure(a.applyRunEventLocked(ctx, run, event)); err != nil {
		return err
	}
	return retained.first
}

// applyRunEventLocked applies an event that no output observer took.
func (a *Agent) applyRunEventLocked(ctx context.Context, run *openCodeRun, event openCodeEvent) error {
	switch event.Type {
	case openCodeGoalChangedEvent:
		return a.observeGoalLocked(run, event)
	case contracts.OpenCodeNativeEventRetryScheduled:
		var retained openCodeRetainedOutput
		if err := retained.failure(run.persistNativeRecord(agent.MessageContent{Original: event.Raw, AgentSessionID: run.id, IdempotencyKey: "event:" + event.ID})); err != nil {
			return err
		}
		run.retryResolution.NoteRetry()
		return retained.first
	case contracts.OpenCodeNativeEventStepStarted:
		var data struct {
			MessageID    string            `json:"assistantMessageID"`
			Model        *openCodeModelRef `json:"model"`
			CredentialID string            `json:"credentialID"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		if data.MessageID != "" {
			if data.Model != nil {
				if run.stepModels == nil {
					run.stepModels = make(map[string]openCodeModelRef)
				}
				run.stepModels[data.MessageID] = *data.Model
			}
			if data.CredentialID != "" {
				if run.stepCredentials == nil {
					run.stepCredentials = make(map[string]string)
				}
				run.stepCredentials[data.MessageID] = data.CredentialID
			}
		}
	case contracts.OpenCodeNativeEventStepEnded, contracts.OpenCodeNativeEventStepFailed:
		run.publishNativeStepUsage(event.Data, event.createdAt())
	case contracts.OpenCodeNativeEventUsageUpdated:
		run.publishNativeTotalCost(event.Data)
	case "session.execution.started":
		run.mu.Lock()
		compacting := run.compacting
		run.mu.Unlock()
		run.setNativeActivity(true, compacting)
		if run.childAgentID != "" {
			if err := run.sink.ReviveBackgroundTask(run.id); err != nil {
				return err
			}
			return run.sink.UpdateBackgroundTaskStatus(run.id, bgtask.StatusRunning, "")
		}
		return nil
	case contracts.OpenCodeNativeEventExecutionSucceeded:
		return a.finishRunExecutionEventLocked(ctx, run, event, agent.MessageCompletionComplete)
	case contracts.OpenCodeNativeEventExecutionFailed:
		return a.finishRunExecutionEventLocked(ctx, run, event, agent.MessageCompletionError)
	case contracts.OpenCodeNativeEventExecutionInterrupted:
		var data struct {
			Reason string `json:"reason"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		// Native execution interruptions default to shutdown, including permission rejection.
		// Ignore that reason only while this adapter is ending its process.
		if data.Reason == "shutdown" {
			if a.IntentionalStopRequested() || a.Context().Err() != nil {
				return nil
			}
			// OpenCode retains the claim on shutdown and writes no ending message.
			if err := run.retirePendingInputReplies(); err != nil {
				return err
			}
			return a.finishRunExecutionLocked(run, nativeMessageIDForEvent(event.ID), event.Raw, agent.MessageCompletionInterrupted)
		}
		return a.finishRunExecutionEventLocked(ctx, run, event, agent.MessageCompletionInterrupted)
	case "session.agent.selected", "session.model.selected", "session.moved", "session.updated":
		info, err := a.rpc.session(ctx, run.id)
		if err != nil {
			return err
		}
		if err := run.observeSessionInfo(info); err != nil {
			return err
		}
		if err := a.reconcileRunPermissionsLocked(ctx, run); err != nil {
			return err
		}
		if run.parentID == "" {
			a.sink.PersistSettingsRefresh(a.SettingsSnapshot().SurfacedOptions)
		}
		return nil
	case contracts.OpenCodeNativeEventSessionPermissions:
		var data struct {
			Permissions []openCodePermissionRule `json:"permissions"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		// Another client can replace the list. A list without the rules of LeapMux
		// would run changes that Ask Before Changes promises to ask about.
		run.observePermissions(data.Permissions)
		if err := a.reconcileRunPermissionsLocked(ctx, run); err != nil {
			return err
		}
	case contracts.OpenCodeNativeEventPermissionAsked:
		return a.controls.publishPermission(a.controlOwner(run), event.Data)
	case "permission.replied":
		var data struct {
			ID string `json:"requestID"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		if data.ID == "" {
			return errors.New("the native OpenCode permission settlement has no ID")
		}
		a.controls.retire("permission", run.id, data.ID)
		return nil
	case contracts.OpenCodeNativeEventFormCreated:
		var data struct {
			Form json.RawMessage `json:"form"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		return a.controls.publishForm(a.controlOwner(run), data.Form)
	case "form.replied", "form.cancelled":
		var data struct {
			ID string `json:"id"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		if data.ID == "" {
			return errors.New("the native OpenCode form settlement has no ID")
		}
		a.controls.retire("form", run.id, data.ID)
		return nil
	case contracts.OpenCodeNativeEventCompactionStarted:
		var data struct {
			Reason string `json:"reason"`
		}
		if err := event.decodeData(&data); err != nil {
			return err
		}
		// A start is live state, and only the end becomes a stored row. A stored
		// start would show the running compaction twice.
		run.beginLiveCompaction(data.Reason)
		run.setNativeActivity(true, true)
		return nil
	case contracts.OpenCodeNativeEventCompactionDelta:
		// The text of the summary that OpenCode writes. The live state already
		// says that the compaction runs.
		return nil
	case contracts.OpenCodeNativeEventCompactionEnded, contracts.OpenCodeNativeEventCompactionFailed:
		run.mu.Lock()
		active := run.active
		run.mu.Unlock()
		run.setNativeActivity(active, false)
		run.endLiveCompaction()
	case "session.deleted":
		return a.retireRunLocked(run, agent.MessageCompletionInterrupted)
	}
	// Hidden metadata events render no transcript row and must not enter
	// PersistNotification, which resets live model generation progress.
	if slices.Contains(contracts.OpenCodeNativeMetadataEventMembers, event.Type) {
		return nil
	}
	return run.persistNativeRecord(agent.MessageContent{Original: event.Raw, AgentSessionID: run.id, IdempotencyKey: "event:" + event.ID})
}
func nativeMessageIDForEvent(eventID string) string {
	if after, ok := strings.CutPrefix(eventID, "evt_"); ok {
		return "msg_" + after
	}
	return eventID
}
func (a *Agent) finishRunExecutionEventLocked(ctx context.Context, run *openCodeRun, event openCodeEvent, completion agent.MessageCompletion) error {
	id := nativeMessageIDForEvent(event.ID)
	if run.hasPendingInputReplies() {
		projection, err := run.readReplyProjection(ctx, id)
		if err != nil {
			return err
		}
		if err := run.publishInputReply(projection); err != nil {
			return err
		}
	}
	return a.finishRunExecutionLocked(run, id, event.Raw, completion)
}

// finishRunExecutionLocked ends one execution of the run. The output queue can hold a
// row of the execution after its write failed, and it writes that row and every later
// one in order when the store recovers. So a held row does not stop the end of the
// execution: the turn end follows it in the queue, and the turn state ends now. Only a
// failed write stops it. The result reports the first held row.
func (a *Agent) finishRunExecutionLocked(run *openCodeRun, id string, raw []byte, completion agent.MessageCompletion) error {
	var retained openCodeRetainedOutput
	if run.ended[id] {
		if err := retained.failure(run.sink.OutputQueue().Flush()); err != nil {
			return err
		}
		if err := retained.failure(run.closeNativeBackgroundTask(completion)); err != nil {
			return err
		}
		return retained.first
	}
	if err := retained.failure(run.text.finish(completion)); err != nil {
		return err
	}
	if completion == agent.MessageCompletionInterrupted {
		if err := retained.failure(run.tools.finish(completion)); err != nil {
			return err
		}
	}
	count := run.tools.count - run.lastToolCount
	content := agent.WithToolUseCount(agent.MessageContent{Original: raw, AgentSessionID: run.id, IdempotencyKey: "completion:" + id, Completion: completion}, count)
	if err := retained.failure(run.sink.PersistTurnEnd(content, agent.SpanInfo{})); err != nil {
		return err
	}
	if completion == agent.MessageCompletionInterrupted {
		providerkit.ResetSpansAndProgress(run.sink)
	}
	run.ended[id] = true
	run.retryResolution.Reset()
	run.stepModels = nil
	run.stepCredentials = nil
	run.lastToolCount = run.tools.count
	run.setNativeActivity(false, false)
	run.endLiveCompaction()
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if run == root {
		// A turn uses the plan, so the usage can have changed.
		a.requestUsageRefresh()
	}
	if err := retained.failure(run.closeNativeBackgroundTask(completion)); err != nil {
		return err
	}
	return retained.first
}

func (run *openCodeRun) closeNativeBackgroundTask(completion agent.MessageCompletion) error {
	if run.childAgentID == "" {
		return nil
	}
	status := bgtask.StatusSucceeded
	switch completion {
	case agent.MessageCompletionComplete, agent.MessageCompletionFinished:
	case agent.MessageCompletionError:
		status = bgtask.StatusFailed
	case agent.MessageCompletionInterrupted:
		status = bgtask.StatusInterrupted
	}
	return run.sink.CloseBackgroundTask(run.id, status)
}
func (a *Agent) retireRunLocked(run *openCodeRun, completion agent.MessageCompletion) error {
	a.Mu.Lock()
	var children []*openCodeRun
	for _, child := range a.runs {
		if child.parentID == run.id {
			children = append(children, child)
		}
	}
	delete(a.runs, run.id)
	a.Mu.Unlock()
	// agent.OutputRetained reports a joined error as held when any part of it
	// is held. So the real failures are joined apart from the first held
	// write, and the result reports a held write only when no step failed.
	var retained openCodeRetainedOutput
	var failures error
	for _, child := range children {
		failures = errors.Join(failures, retained.failure(a.retireRunLocked(child, completion)))
	}
	run.cancel()
	a.controls.retireOwner(run.id)
	for _, err := range []error{run.text.finish(completion), run.tools.finish(completion), run.retirePendingInputReplies(), run.closeNativeBackgroundTask(completion)} {
		failures = errors.Join(failures, retained.failure(err))
	}
	providerkit.ResetSpansAndProgress(run.sink)
	run.endLiveCompaction()
	run.finishPendingSteers()
	if run.childLease != nil && run.childLease.Cleanup != nil {
		run.childLease.Cleanup()
	}
	if failures != nil {
		return failures
	}
	return retained.first
}
func (a *Agent) refreshNativeCatalogLocked(ctx context.Context) ([]agent.CommandEntry, bool, error) {
	catalog, err := loadOpenCodeCatalog(ctx, a.rpc)
	if err != nil {
		return nil, false, err
	}
	commands, commandsLoaded := loadOpenCodeLiveCommands(ctx, a.rpc)
	a.Mu.Lock()
	a.catalog = catalog
	var (
		commandsChanged bool
		commandSnapshot []agent.CommandEntry
	)
	if commandsLoaded {
		if a.seenCommands == nil {
			a.seenCommands = make(map[string]struct{}, len(commands))
		}
		for _, entry := range commands {
			a.seenCommands[entry.Name] = struct{}{}
		}
		if !a.liveCommandsReady || !openCodeCommandsEqual(a.liveCommands, commands) {
			a.liveCommands = agent.CloneCommands(commands)
			a.liveCommandsReady = true
			a.liveCommandsRev++
			commandsChanged = true
			commandSnapshot = agent.CloneCommands(commands)
		}
	}
	runs := make([]*openCodeRun, 0, len(a.runs))
	for _, run := range a.runs {
		runs = append(runs, run)
	}
	a.Mu.Unlock()
	for _, run := range runs {
		run.mu.Lock()
		run.catalog = catalog
		if commandsLoaded {
			run.setLiveCommandsLocked(commands)
		}
		run.settingsVersion++
		run.mu.Unlock()
	}
	// A changed rule of the configuration must reach the rules that repeat it.
	if err := a.reconcileAllPermissionsLocked(ctx); err != nil {
		return nil, false, err
	}
	a.sink.PersistSettingsRefresh(a.SettingsSnapshot().SurfacedOptions)
	return commandSnapshot, commandsChanged, nil
}
func (a *Agent) finishNativeOutputs(completion agent.MessageCompletion) error {
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if root == nil {
		return nil
	}
	// The output queue finishes a held write later, so only a real failure
	// leaves the transcript unfinished.
	if err := a.retireRunLocked(root, completion); agent.OutputFailed(err) {
		return fmt.Errorf("finish native OpenCode output: %w", err)
	}
	return nil
}
