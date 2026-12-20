package service

import (
	"context"
	"errors"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func (s *agentOutputSink) storeSessionIdentity(q *db.Queries, id string) error {
	return q.UpdateAgentSessionID(bgCtx(), db.UpdateAgentSessionIDParams{ID: s.agentID, AgentSessionID: id})
}
func (s *agentOutputSink) storeSessionHandle(q *db.Queries, handle string) error {
	return q.UpdateAgentSessionHandle(bgCtx(), db.UpdateAgentSessionHandleParams{ID: s.agentID, ResumeHandle: handle})
}

// The original row and the concrete sink belong to this launch alone.
func (svc *Service) resumeDecision(ctx context.Context, cancel context.CancelFunc, sink *agentOutputSink, row db.Agent) *agent.ResumeOutput {
	expected := row.AgentSessionID
	if expected == "" {
		expected = row.SelectedFileSessionID
	}
	var verified nativeSessionSource
	decision := agent.NewResumeOutput(storedResumeHandle(row), expected, func(proof agent.ResumeProof) error {
		var err error
		verified, err = svc.commitResumeIdentity(ctx, sink, row, proof)
		return err
	}, cancel)
	decision.OnDeferredSettings(func(options map[string]string, groups []*leapmuxv1.AvailableOptionGroup) error {
		return svc.settleResumeSettings(ctx, verified, row, options, groups)
	})
	sink.resumeOutput = decision
	return decision
}

func (svc *Service) commitResumeIdentity(ctx context.Context, sink *agentOutputSink, row db.Agent, proof agent.ResumeProof) (nativeSessionSource, error) {
	var source nativeSessionSource
	if proof.VerifiedHandle != "" {
		id, file, err := sink.plugin.ResumeFileIdentity(proof.VerifiedHandle)
		if err != nil {
			return source, err
		}
		if !file || id != proof.ObservedID {
			return source, errResumeChanged
		}
	}
	lock := svc.Output.transcriptMutationMutex(row.ID)
	lock.Lock()
	defer lock.Unlock()
	err := sink.resumeOutput.CommitIfPending(func() error {
		if !sink.registeredCurrent() || sink.outputGeneration != svc.Output.currentOutputGeneration(row.ID) || sink.processOutputRetired.Load() || svc.AgentStartup.closing(row.ID) {
			return errResumeChanged
		}
		tx, err := svc.DB.BeginTx(ctx, nil)
		if err != nil {
			return restartStoreFailure("the Worker could not save the verified session", err)
		}
		defer func() { _ = tx.Rollback() }()
		q := svc.Queries.WithTx(tx)
		current, err := q.GetAgentByID(ctx, row.ID)
		if err != nil {
			return restartStoreFailure("the Worker could not save the verified session", err)
		}
		if !sameRestartSession(row, current) || row.ResumeHandle != current.ResumeHandle || current.WorkspaceArchived || current.ClosedAt.Valid || sink.currentMessageSessionFact().id != row.AgentSessionID {
			return errResumeChanged
		}
		if current.AgentSessionID == "" {
			if current.PendingResumeSessionID == "" {
				return errResumeChanged
			}
			if err = sink.storeSessionIdentity(q, proof.ObservedID); err != nil {
				return restartStoreFailure("the Worker could not save the verified session", err)
			}
		} else if current.AgentSessionID != proof.ObservedID {
			return errResumeChanged
		}
		if proof.VerifiedHandle != "" && proof.VerifiedHandle != current.ResumeHandle {
			if err = sink.storeSessionHandle(q, proof.VerifiedHandle); err != nil {
				return restartStoreFailure("the Worker could not save the verified session", err)
			}
		}
		if err = tx.Commit(); err != nil {
			return restartStoreFailure("the Worker could not save the verified session", err)
		}
		sink.messageSessionMu.Lock()
		if current.AgentSessionID == "" {
			sink.messageSession = newNativeSessionFact(proof.ObservedID)
		}
		fact := sink.messageSession
		sink.messageSessionMu.Unlock()
		source = nativeSessionSource{sink: sink, publisher: sink, session: fact, publisherSession: fact}
		return nil
	})
	return source, err
}

func (svc *Service) settleResumeSettings(ctx context.Context, source nativeSessionSource, row db.Agent, confirmed OptionMap, groups []*leapmuxv1.AvailableOptionGroup) error {
	catalog, err := marshalOptionGroups(groups)
	if err != nil {
		return err
	}
	release := source.lock()
	defer release()
	if !source.currentLocked() || source.sink.processOutputRetired.Load() {
		return errResumeChanged
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	current, err := q.GetAgentByID(ctx, row.ID)
	if err != nil {
		return err
	}
	if current.ClosedAt.Valid || current.WorkspaceArchived || current.Options != row.Options || current.PendingPermissionPreset != row.PendingPermissionPreset {
		return errors.New("settings changed while the session was starting")
	}
	if pending := row.PendingPermissionPreset; pending.Valid {
		preset := svc.Agents.Registry().PermissionPreset(row.AgentProvider, leapmuxv1.PermissionPresetKind(pending.Int64))
		if preset == nil {
			return agent.ErrPermissionPresetUnavailable
		}
		if err = commitPendingPreset(ctx, q, row.ID, pending, preset.GetOptions()); err != nil {
			return err
		}
		current, err = q.GetAgentByID(ctx, row.ID)
		if err != nil {
			return err
		}
	}
	final := confirmedOptions(svc.Agents.Registry(), row.AgentProvider, parseOptions(current.Options), confirmed)
	_, err = q.UpdateAgentConfirmedSettings(ctx, db.UpdateAgentConfirmedSettingsParams{ID: row.ID, ExpectedOptions: current.Options, Options: marshalOptions(final), ExpectedOptionGroups: row.OptionGroups, OptionGroups: catalog})
	if err != nil {
		return err
	}
	return tx.Commit()
}

// finishRejectedResume runs inside the exit callback, before another
// process can take the slot. Never acquire lifecycle ownership here.
func (svc *Service) finishRejectedResume(exit agent.ProcessExit) {
	if exit.ResumeOutput == nil || svc.shuttingDown.Load() {
		return
	}
	admitted, _, failure := exit.ResumeOutput.Decision()
	if failure == nil || errors.Is(failure, context.Canceled) {
		return
	}
	id := exit.AgentID
	if _, active := svc.AgentStartup.readSnapshot(id); active {
		return
	}
	root, ok := svc.Output.rootSinks.Load(id)
	if !ok {
		return
	}
	sink := root.(*agentOutputSink)
	if sink.resumeOutput != exit.ResumeOutput || exit.Output != agent.NewProviderServices(sink) {
		return
	}
	message := "The agent could not verify the saved session. Check the session before restarting."
	if admitted {
		message = "The agent resumed the session but could not confirm its settings."
	}
	source := nativeSessionSource{sink: sink, publisher: sink, session: sink.currentMessageSessionFact()}
	source.publisherSession = source.session
	release := source.lock()
	if !source.currentLocked() || svc.AgentStartup.closing(id) || svc.shuttingDown.Load() {
		release()
		return
	}
	row, err := svc.readOpenAgentForLaunch(id)
	if err == nil {
		err = svc.setRestartError(id, message)
	}
	release()
	if err == nil {
		svc.broadcastAgentFailed(&row, message, nil)
	} else if !isLaunchInterruptedError(err) {
		slog.Error("could not record the failed session check", "agent_id", id, "error", err)
	}
}
