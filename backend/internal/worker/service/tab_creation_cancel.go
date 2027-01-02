package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

// cancelPendingCreation reads and writes the journal under the caller's
// creation lock. It releases the lock before waiting for the Hub. When it
// returns false, the caller still holds the lock for ordinary retirement.
// A pending close also changes canonical workspace state, so it requires write.
//
// It keeps its synchronous checks and their RPC errors. A close that it
// accepts replies at once, and the result of the cancellation arrives later as
// the outcome of the request's close_id.
func (svc *Service) cancelPendingCreation(caller channel.Caller, request *leapmuxv1.CloseTabRequest, sender channel.ResponseWriter, unlock func()) bool {
	validatedOwner, ownerOK := userid.OwnerFilter(caller.UserID)
	if !ownerOK {
		unlock()
		sendFailedPrecondition(sender, errCreationOwnerMissing.Error())
		return true
	}
	kind := request.GetTab().GetTabType()
	scope := authscope.TabCloseScope(kind)
	if scope == leapmuxv1.Scope_SCOPE_UNSPECIFIED || scope == leapmuxv1.Scope_SCOPE_NEVER {
		return false
	}
	if tabcreation.IsArtifactViewerTabType(kind) && !canWriteArtifactViewer(caller) {
		unlock()
		sendPermissionDenied(sender, "artifact viewer cancellation requires direct owner access")
		return true
	}
	key := creationKey{validatedOwner, request.GetTab().GetTabId()}
	c := svc.creations
	row, err := svc.Queries.GetTabCreation(c.ctx, db.GetTabCreationParams{UserID: key.owner, WorkerID: svc.WorkerID, TabID: key.tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		unlock()
		sendInternalError(sender, err.Error())
		return true
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_AGENT && svc.hasFailoverAttempt(c.ctx, key.owner, key.tabID) {
		unlock()
		sendFailedPrecondition(sender, "the agent has a failover in progress")
		return true
	}
	if storedKind := leapmuxv1.TabType(row.TabType); tabcreation.IsArtifactViewerTabType(storedKind) &&
		(kind != storedKind || !canWriteArtifactViewer(caller)) {
		unlock()
		sendPermissionDenied(sender, "artifact viewer cancellation requires its exact tab kind and direct owner access")
		return true
	}
	if row.TeardownPending || row.State == creationCommitted || row.State == creationRejected || (row.State == creationCanceled && !row.CancelAction.Valid) {
		return false
	}
	if row.TabType != int64(kind) {
		unlock()
		sendInvalidArgument(sender, "the tab type does not match its creation")
		return true
	}
	if request.GetWorktreeAction() == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE && !tabcreation.TabTypeParticipatesInGit(kind) {
		unlock()
		sendInvalidArgument(sender, contracts.TabTypeWireToken[kind]+" tab cancellation does not remove a worktree")
		return true
	}
	if !requireCloseScopes(sender, caller, kind, scope, request.GetWorktreeAction()) {
		unlock()
		return true
	}
	if row.State == creationCanceled && row.CancelAction.Valid {
		choice, actionErr := creationCloseChoice(request)
		if actionErr != nil {
			unlock()
			sendInvalidArgument(sender, actionErr.Error())
			return true
		}
		if !sameCreationClose(row, choice) {
			unlock()
			sendFailedPrecondition(sender, "the creation already has a different close action")
			return true
		}
		result, resultErr := recordedCreationCloseResponse(row)
		unlock()
		if resultErr != nil {
			sendInternalError(sender, resultErr.Error())
		} else {
			svc.reportAndAcknowledge(sender, caller.UserID, request, result)
			if row.CancelProgressPayload != nil {
				svc.TriggerTabCreationRecovery()
			}
		}
		return true
	}
	if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE) {
		unlock()
		return true
	}
	choice, actionErr := creationCloseChoice(request)
	if actionErr != nil {
		unlock()
		sendInvalidArgument(sender, actionErr.Error())
		return true
	}
	if row.State == creationCancelRequested && !sameCreationClose(row, choice) {
		unlock()
		sendFailedPrecondition(sender, "the creation already has a different close action")
		return true
	}
	if row.State == creationPending || row.State == creationPublished {
		var endClosing func()
		if leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			browserUnlock := svc.lockTabForRetirement(newOwnedTabKey(leapmuxv1.TabType(row.TabType), row.TabID, row.UserID))
			err := svc.checkBrowserClose(c.ctx, caller, row.TabID)
			if err != nil {
				browserUnlock()
				unlock()
				sendBrowserError(sender, err)
				return true
			}
			// Fence browser mutations BEFORE contacting the Hub so a user
			// takeover cannot race CancelTabPublication and cause Hub/Worker
			// split-brain. Released after setCreationCancel commits or if the
			// Hub refuses cancellation.
			endClosing = svc.browserTabs.beginClosing(row.TabID)
			if owner, ok := userid.New(row.UserID); ok {
				svc.browserTabs.cancelUses(owner, row.TabID, errBrowserClosing, nil)
			}
			browserUnlock()
		}
		if leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
			computerUnlock := svc.computerTabs.lock(row.TabID)
			// This check comes before the Hub removes the tab, so a refusal leaves both in place.
			if err := svc.checkComputerUser(caller, row.TabID); err != nil {
				computerUnlock()
				unlock()
				sendComputerError(sender, err)
				return true
			}
			endClosing = svc.computerTabs.beginClosing(row.TabID)
			if owner, ok := userid.New(row.UserID); ok {
				svc.computerTabs.cancelUses(owner, row.TabID, errComputerClosing, nil)
			}
			computerUnlock()
		}
		mode := cancelUnpublished
		if row.State == creationPublished {
			mode = cancelRetired
		}
		svc.admitPendingCreationClose(caller.UserID, request, row, choice, mode, unlock, endClosing, sender)
		return true
	}
	unlock()
	svc.reportCancellationLater(sender, caller.UserID, request, func() (*leapmuxv1.TabCloseOutcome, error) {
		return svc.finishPendingCreationCancellation(svc.creations.ctx, row)
	})
	return true
}

// reportCancellationLater acknowledges the request at once, and reports the
// result of the cancellation that wait returns as the outcome of the request's
// close_id. A goroutine that beginCleanup counts waits for the result, so
// Shutdown waits for the report too.
func (svc *Service) reportCancellationLater(sender channel.ResponseWriter, owner userid.UserID, r *leapmuxv1.CloseTabRequest, wait func() (*leapmuxv1.TabCloseOutcome, error)) {
	if !svc.beginCleanup() {
		svc.reportAndAcknowledge(sender, owner, r, teardownResult(teardownPending, "the Worker is shutting down"))
		return
	}
	go func() {
		var outcome *leapmuxv1.TabCloseOutcome
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("tab cancellation report panicked", "tab_id", r.GetTab().GetTabId(), "panic", recovered, "stack", string(debug.Stack()))
				outcome = teardownResult(teardownFailed, "The Worker could not finish closing the tab")
			}
			svc.closeOutcomes.report(owner, r.GetTab(), r.GetCloseId(), outcome)
			svc.Cleanup.Done()
		}()
		result, err := wait()
		if err != nil {
			outcome = cancellationOutcome(err)
			return
		}
		outcome = result
	}()
	sendProtoResponse(sender, &leapmuxv1.CloseTabResponse{})
}

// cancellationOutcome is the outcome of a creation cancellation that ended with
// err. A refused cancellation is final, and any other error leaves the close
// pending for the recovery to finish.
func cancellationOutcome(err error) *leapmuxv1.TabCloseOutcome {
	state := teardownPending
	if errors.Is(err, errCancellationRefused) {
		state = teardownFailed
	}
	return &leapmuxv1.TabCloseOutcome{
		TeardownState:  state,
		FailureMessage: "The Worker could not stop the tab's startup",
		FailureDetail:  err.Error(),
	}
}

// admitPendingCreationClose owns the exact fence and hands the result to the
// existing cleanup flight. It acknowledges the request at once; the result of
// the cancellation arrives as the outcome of the request's close_id.
func (svc *Service) admitPendingCreationClose(owner userid.UserID, r *leapmuxv1.CloseTabRequest, row db.TabCreation, choice worktreeCloseChoice, mode leapmuxv1.TabPublicationCancellationMode, unlock func(), endClosing func(), sender channel.ResponseWriter) {
	c := svc.creations
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		if endClosing != nil {
			endClosing()
		}
		unlock()
		sendFailedPrecondition(sender, "the Worker is shutting down")
		return
	}
	c.workers.Add(1)
	c.mu.Unlock()
	type closeOutcome struct {
		result *leapmuxv1.TabCloseOutcome
		err    error
	}
	done := make(chan closeOutcome, 1)
	go func() {
		defer c.workers.Done()
		saved, err := func() (db.TabCreation, error) {
			defer unlock()
			if endClosing != nil {
				defer endClosing()
			}
			for {
				err := svc.confirmCancellation(c.ctx, row, mode)
				if err == nil {
					if leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_BROWSER {
						browserUnlock := svc.browserTabs.lock(row.TabID)
						defer browserUnlock()
					}
					if leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
						computerUnlock := svc.computerTabs.lock(row.TabID)
						defer computerUnlock()
					}
					saved, err := setCreationCancel(c.ctx, svc.Queries, row, choice, mode, true)
					if err == nil && leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_BROWSER {
						if owner, ok := userid.New(row.UserID); ok {
							svc.browserTabs.cancelUses(owner, row.TabID, errBrowserClosing, nil)
						}
					}
					if err == nil && leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
						if owner, ok := userid.New(row.UserID); ok {
							svc.computerTabs.cancelUses(owner, row.TabID, errComputerClosing, nil)
						}
					}
					return saved, err
				}
				if errors.Is(err, errCancellationRefused) {
					return row, err
				}
				if err := c.waitRetry(); err != nil {
					return row, err
				}
			}
		}()
		if err != nil {
			done <- closeOutcome{err: err}
			return
		}
		result, err := svc.finishPendingCreationCancellation(c.ctx, saved)
		done <- closeOutcome{result: result, err: err}
	}()
	svc.reportCancellationLater(sender, owner, r, func() (*leapmuxv1.TabCloseOutcome, error) {
		outcome := <-done
		return outcome.result, outcome.err
	})
}

type creationCancellationFlight struct {
	done   chan struct{}
	result *leapmuxv1.TabCloseOutcome
	err    error
}

const (
	cancelUnpublished = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY
	cancelRetired     = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT
	cancelLost        = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE
)

var errCancellationRefused = errors.New("tab cancellation refused")

func (svc *Service) confirmCancellation(ctx context.Context, row db.TabCreation, mode leapmuxv1.TabPublicationCancellationMode) error {
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return fmt.Errorf("%w: decode pending cancellation: %w", errCancellationRefused, err)
	}
	if publication.GetCreation().GetTabId() != row.TabID || int64(publication.GetTabType()) != row.TabType || row.WorkerID != svc.WorkerID {
		return fmt.Errorf("%w: the canceled publication has a different identity", errCancellationRefused)
	}
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	outcome, err := svc.CancelTabPublication(attempt, publication, mode)
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodePermissionDenied,
			connect.CodeUnauthenticated, connect.CodeFailedPrecondition, connect.CodeUnimplemented:
			return fmt.Errorf("%w: %w", errCancellationRefused, err)
		default:
			return err
		}
	}
	switch outcome {
	case leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED:
		return nil
	case leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED:
		return fmt.Errorf("%w: the tab is hosted. Close it in the workspace before stopping startup", errCancellationRefused)
	default:
		return errors.New("the Hub did not confirm tab cancellation")
	}
}

func setCreationCancel(ctx context.Context, q *db.Queries, row db.TabCreation, choice worktreeCloseChoice, mode leapmuxv1.TabPublicationCancellationMode, admitted bool) (db.TabCreation, error) {
	ownerID, ownerOK := userid.New(row.UserID)
	if !ownerOK {
		return row, errCreationOwnerMissing
	}
	row.UserID = ownerID.String()
	actionValue, modeValue := sql.NullInt64{Int64: int64(choice.Action), Valid: true}, sql.NullInt64{Int64: int64(mode), Valid: true}
	pinValue := storedHeadPin(choice.ExpectedHeadCommit)
	reasonsValue, err := encodeReviewedForceReasons(choice.ReviewedForceReasons)
	if err != nil {
		return row, err
	}
	changed, err := q.RequestTabCreationCancel(ctx, db.RequestTabCreationCancelParams{
		State: creationCancelRequested, CancelAction: actionValue, CancelMode: modeValue, CancelAdmitted: admitted,
		CancelExpectedHeadCommit: pinValue, CancelForceWorktreeRemoval: choice.ForceWorktreeRemoval,
		CancelReviewedForceReasons: reasonsValue,
		UserID:                     row.UserID, WorkerID: row.WorkerID, TabID: row.TabID, State_2: row.State,
	})
	if err != nil {
		return row, err
	}
	if changed != 1 {
		return row, errors.New("tab creation changed before cancellation was saved")
	}
	row.State, row.CancelAction, row.CancelMode, row.CancelAdmitted = creationCancelRequested, actionValue, modeValue, admitted
	row.CancelExpectedHeadCommit = pinValue
	row.CancelForceWorktreeRemoval = choice.ForceWorktreeRemoval
	row.CancelReviewedForceReasons = reasonsValue
	return row, nil
}

// encodeReviewedForceReasons serializes pinned force reasons for SQLite
// persistence. Empty slices serialize as "" so the CHECK constraint stays crisp.
func encodeReviewedForceReasons(reasons []string) (string, error) {
	if len(reasons) == 0 {
		return "", nil
	}
	normalized := slices.Clone(reasons)
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	raw, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("encode reviewed force reasons: %w", err)
	}
	return string(raw), nil
}

func decodeReviewedForceReasons(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var reasons []string
	if err := json.Unmarshal([]byte(raw), &reasons); err != nil {
		return nil, fmt.Errorf("decode reviewed force reasons: %w", err)
	}
	return reasons, nil
}

// storedHeadPin is the cancel_expected_head_commit value of a HEAD pin: NULL
// for no pin.
func storedHeadPin(pin *string) sql.NullString {
	if pin == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *pin, Valid: true}
}

// sameCreationClose reports whether choice asks for the close that row already
// admitted: the same action, HEAD pin, force-removal flag, and reviewed force
// reasons.
func sameCreationClose(row db.TabCreation, choice worktreeCloseChoice) bool {
	encoded, err := encodeReviewedForceReasons(choice.ReviewedForceReasons)
	if err != nil {
		return false
	}
	return row.CancelAction.Int64 == int64(choice.Action) &&
		row.CancelExpectedHeadCommit == storedHeadPin(choice.ExpectedHeadCommit) &&
		row.CancelForceWorktreeRemoval == choice.ForceWorktreeRemoval &&
		row.CancelReviewedForceReasons == encoded
}

func creationCloseChoice(request *leapmuxv1.CloseTabRequest) (worktreeCloseChoice, error) {
	action, err := normalizedCreationCloseAction(request.GetWorktreeAction())
	if err != nil {
		return worktreeCloseChoice{}, err
	}
	// handleCloseTab validated ExpectedHeadCommit, ForceWorktreeRemoval, and
	// ReviewedForceReasons before this call.
	return worktreeCloseChoice{
		Action:               action,
		ExpectedHeadCommit:   request.ExpectedHeadCommit,
		ForceWorktreeRemoval: request.GetForceWorktreeRemoval(),
		ReviewedForceReasons: slices.Clone(request.GetReviewedForceReasons()),
	}, nil
}

func normalizedCreationCloseAction(action leapmuxv1.WorktreeAction) (leapmuxv1.WorktreeAction, error) {
	if action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED {
		return leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, nil
	}
	if action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP && action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		return action, errors.New("the worktree action is invalid")
	}
	return action, nil
}
func recordedCreationCloseResponse(row db.TabCreation) (*leapmuxv1.TabCloseOutcome, error) {
	if !row.CloseResponsePayload.Valid {
		return nil, errors.New("the completed cancellation has no recorded result")
	}
	response := &leapmuxv1.TabCloseOutcome{}
	if err := proto.Unmarshal(row.CloseResponsePayload.V, response); err != nil {
		return nil, fmt.Errorf("decode the recorded close result: %w", err)
	}
	return response, nil
}

func (svc *Service) finishPendingCreationCancellation(ctx context.Context, row db.TabCreation) (*leapmuxv1.TabCloseOutcome, error) {
	flight, err := svc.startCreationCancellation(row)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-flight.done:
		return proto.CloneOf(flight.result), flight.err
	}
}

func (svc *Service) startCreationCancellation(row db.TabCreation) (*creationCancellationFlight, error) {
	ownerID, ownerOK := userid.New(row.UserID)
	if !ownerOK {
		return nil, errCreationOwnerMissing
	}
	c := svc.creations
	key := creationKey{ownerID.String(), row.TabID}
	c.mu.Lock()
	flight := c.cancellations[key]
	if flight == nil {
		if c.stopped {
			c.mu.Unlock()
			return nil, errors.New("the Worker stopped before cancellation finished")
		}
		flight = &creationCancellationFlight{done: make(chan struct{})}
		c.cancellations[key] = flight
		c.workers.Go(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					slog.Error("tab cancellation panicked", "tab_id", row.TabID, "panic", recovered)
					flight.err = errors.New("tab cancellation failed")
				}
				c.mu.Lock()
				delete(c.cancellations, key)
				close(flight.done)
				c.mu.Unlock()
			}()
			for {
				flight.result, flight.err = svc.runCreationCancellation(c.ctx, row)
				if flight.err == nil || errors.Is(flight.err, errCancellationRefused) {
					return
				}
				if err := c.waitRetry(); err != nil {
					flight.err = err
					return
				}
			}
		})
	}
	c.mu.Unlock()
	return flight, nil
}

// admitCreationCancellation records the exact Hub fence before any local
// teardown. A lost-resource intent alone cannot exclude a tab from inventory.
func (svc *Service) admitCreationCancellation(ctx context.Context, row db.TabCreation) error {
	validatedOwner, ownerOK := userid.OwnerFilter(svc.RegisteredBy())
	if !ownerOK || row.UserID != validatedOwner || row.WorkerID != svc.WorkerID {
		return errors.New("tab cancellation has no matching Worker registration")
	}
	row.UserID = validatedOwner
	if !row.CancelMode.Valid {
		return errors.New("tab cancellation has no mode")
	}
	if row.CancelAdmitted {
		return nil
	}
	if err := svc.confirmCancellation(ctx, row, leapmuxv1.TabPublicationCancellationMode(row.CancelMode.Int64)); err != nil {
		return err
	}
	// Another continuation may already have recorded the same fence.
	changed, err := svc.Queries.ConfirmTabCreationCancel(ctx, db.ConfirmTabCreationCancelParams{
		UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID, State: creationCancelRequested,
	})
	if err != nil || changed == 1 {
		return err
	}
	current, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID,
	})
	if err != nil {
		return err
	}
	if current.State == creationCanceled && current.CancelAdmitted {
		return nil
	}
	return errors.New("the creation changed before the Worker recorded its cancellation fence")
}

func (svc *Service) runCreationCancellation(ctx context.Context, row db.TabCreation) (*leapmuxv1.TabCloseOutcome, error) {
	ownerID, ownerOK := userid.New(row.UserID)
	if !ownerOK {
		return nil, errCreationOwnerMissing
	}
	key := db.GetTabCreationParams{UserID: ownerID.String(), WorkerID: row.WorkerID, TabID: row.TabID}
	current, err := svc.Queries.GetTabCreation(ctx, key)
	if err != nil {
		return nil, err
	}
	if current.State == creationCanceled {
		if err := svc.cleanupCompletedCreationCancellation(ctx, current); err != nil {
			slog.Warn("clean up completed tab cancellation failed", "tab_id", row.TabID, "error", err)
		}
		return recordedCreationCloseResponse(current)
	}
	if current.State != creationCancelRequested {
		return nil, errors.New("tab cancellation has no admitted close")
	}
	if !current.CancelAction.Valid || !current.CancelMode.Valid {
		return nil, errors.New("tab cancellation has no mode or worktree action")
	}
	action := leapmuxv1.WorktreeAction(current.CancelAction.Int64)
	if _, err := normalizedCreationCloseAction(action); err != nil {
		return nil, err
	}
	if err := svc.admitCreationCancellation(ctx, current); err != nil {
		return nil, err
	}
	registry := svc.tabStartupRegistry(leapmuxv1.TabType(current.TabType))
	if registry != nil {
		release := registry.holdCloseAdmission(row.TabID)
		defer release()
		entry := registry.cancelStartup(row.TabID, false, func(entry *startupEntry) { entry.closeRaced = true; entry.closeDisposition = keepWorktreeOnClose })
		if err := registry.waitForRetirement(ctx, entry); err != nil {
			return nil, err
		}
	}
	unlock := svc.creations.lock(creationKey{ownerID.String(), row.TabID})
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	current, err = svc.Queries.GetTabCreation(ctx, key)
	if err != nil {
		return nil, err
	}
	if current.State == creationCanceled {
		return recordedCreationCloseResponse(current)
	}
	if current.State != creationCancelRequested {
		return nil, errors.New("tab cancellation changed before cleanup")
	}
	journal, err := loadCreationCancelJournal(svc, current)
	if err != nil {
		return nil, err
	}
	if err := journal.prepare(ctx, current); err != nil {
		return nil, err
	}
	if err := journal.retireAndApplyEffects(ctx); err != nil {
		return nil, err
	}
	snapshot := journal.progress.Snapshot
	retirement := *journal.progress.Retirement
	unlock()
	unlock = nil
	ident := &leapmuxv1.TabIdent{TabType: snapshot.TabType, TabId: snapshot.TabID}
	if err := svc.joinRetiredTabProcess(ctx, ident, registry); err != nil {
		return nil, err
	}
	if snapshot.TabType == leapmuxv1.TabType_TAB_TYPE_AGENT && svc.CheckTabRetirement != nil && svc.RetireNativeAgentTabs != nil {
		proofs, err := svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{ident})
		if err != nil {
			return nil, err
		}
		for _, proof := range proofs {
			if proto.Equal(proof, ident) {
				if err := svc.RetireNativeAgentTabs(ctx, ident); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	result, err := svc.continueTabClose(ctx, snapshot, retirement.RetiredLiveRow, journal)
	if err != nil {
		return nil, err
	}
	result.DescendantAgentIds = retirement.Descendants
	result.TeardownState = leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED

	payload, err := proto.Marshal(result)
	if err != nil {
		return nil, err
	}
	if payload == nil {
		payload = []byte{}
	}
	changed, err := svc.Queries.FinishTabCreationCancel(ctx, db.FinishTabCreationCancelParams{
		State: creationCanceled, CloseResponsePayload: sql.Null[[]byte]{V: payload, Valid: true},
		UserID: ownerID.String(), WorkerID: row.WorkerID, TabID: row.TabID,
		State_2: creationCancelRequested,
	})
	if err != nil {
		return nil, err
	}
	if changed != 1 {
		return nil, errors.New("tab cancellation state changed during teardown")
	}
	if err := journal.cleanupAfterResult(ctx, releaseWorktreeRemovalIdentity); err != nil {
		slog.Warn("clean up completed tab cancellation failed", "tab_id", row.TabID, "error", err)
	}
	return result, nil
}
