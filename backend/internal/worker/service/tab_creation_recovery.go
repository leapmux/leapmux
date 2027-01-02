package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// creationRecoveryInputs retains the admitted grant with private launch intent.
// Recovery never constructs a grant broader than the one that admitted creation.
type creationRecoveryInputs struct {
	Runtime  json.RawMessage
	Scopes   []leapmuxv1.Scope
	Unscoped bool
	// Agents are channel.Caller.Agents of the call that opened the tab. Without
	// them, a tab that an agent opened would run as the user's after a restart.
	Agents []channel.CallingAgent `json:",omitempty"`
}

func encodeCreationRecoveryInputs(runtime creationRuntime, caller channel.Caller) ([]byte, error) {
	payload, err := json.Marshal(runtime)
	if err != nil {
		return nil, fmt.Errorf("encode tab creation recovery runtime: %w", err)
	}
	if len(payload) == 0 || payload[0] != '{' {
		return nil, errors.New("tab creation recovery runtime must be a non-null JSON object")
	}
	return json.Marshal(creationRecoveryInputs{
		Runtime: payload, Scopes: caller.Scopes.Scopes(), Unscoped: caller.Scopes.IsUnscoped(), Agents: caller.Agents,
	})
}

func decodeCreationRecoveryInputs(payload []byte) (creationRecoveryInputs, error) {
	var inputs creationRecoveryInputs
	if err := json.Unmarshal(payload, &inputs); err != nil {
		return inputs, fmt.Errorf("decode tab creation recovery inputs: %w", err)
	}
	if runtime := bytes.TrimSpace(inputs.Runtime); len(runtime) == 0 || runtime[0] != '{' {
		return inputs, errors.New("tab creation recovery runtime must be a non-null JSON object")
	}
	return inputs, nil
}

// PrepareTabInventory resolves exact publication and cancellation admission.
// The Worker continues already admitted cleanup independently of the report.
//
// A creation that it cannot resolve does not stop the report of the other tabs. The
// report states this tab also, because its row exists, so the Hub keeps the tab and its
// receipt. The background recovery after the report tries the creation again.
func (svc *Service) PrepareTabInventory(ctx context.Context) error {
	return svc.resolvePendingTabCreations(ctx, false, func(tabID string, err error) {
		slog.Warn("a pending tab creation stays unresolved in the tab inventory", "tab_id", tabID, "error", err)
	})
}

// ResolvePendingTabCreations also joins local cleanup during background recovery. It
// tries every creation, and returns the failures of all of them.
func (svc *Service) ResolvePendingTabCreations(ctx context.Context) error {
	var failures []error
	err := svc.resolvePendingTabCreations(ctx, true, func(tabID string, err error) {
		failures = append(failures, fmt.Errorf("resolve the pending creation of tab %s: %w", tabID, err))
	})
	return errors.Join(append(failures, err)...)
}

func (svc *Service) resolvePendingTabCreations(ctx context.Context, waitForCleanup bool, failed func(tabID string, err error)) error {
	validatedOwner, ownerOK := userid.OwnerFilter(svc.RegisteredBy())
	if !ownerOK {
		return errCreationOwnerMissing
	}
	if err := svc.recoverAgentFailovers(ctx, validatedOwner); err != nil {
		return err
	}
	rows, err := svc.Queries.ListPendingTabCreations(ctx, db.ListPendingTabCreationsParams{UserID: validatedOwner, WorkerID: svc.WorkerID, PendingState: creationPending, CancelRequestedState: creationCancelRequested, PublishedState: creationPublished, CanceledState: creationCanceled, RejectedState: creationRejected})
	if err != nil {
		return err
	}
	for _, row := range rows {
		err := svc.resolvePendingTabCreation(ctx, row, waitForCleanup)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			failed(row.TabID, err)
		}
	}
	return nil
}

func (svc *Service) resolvePendingTabCreation(ctx context.Context, row db.TabCreation, waitForCleanup bool) error {
	finishCancellation := func(row db.TabCreation) error {
		if waitForCleanup {
			_, err := svc.finishPendingCreationCancellation(ctx, row)
			return err
		}
		if err := svc.admitCreationCancellation(ctx, row); err != nil {
			return err
		}
		_, err := svc.startCreationCancellation(row)
		return err
	}
	switch row.State {
	case creationCancelRequested:
		return finishCancellation(row)
	case creationCanceled, creationRejected:
		if !waitForCleanup {
			return nil
		}
		return svc.resumeTabCreation(ctx, row)
	}
	if err := svc.resumeTabCreation(ctx, row); err != nil {
		return err
	}
	owner, ok := userid.New(row.UserID)
	if !ok {
		return errCreationOwnerMissing
	}
	current, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner.String(), WorkerID: row.WorkerID, TabID: row.TabID})
	if err != nil {
		return err
	}
	if current.State == creationCancelRequested {
		return finishCancellation(current)
	}
	return nil
}

func (svc *Service) resumeTabCreation(ctx context.Context, row db.TabCreation) error {
	owner, ok := userid.New(row.UserID)
	if !ok || !svc.RegisteredBy().Matches(row.UserID) {
		return errors.New("pending tab creation has no matching Worker owner")
	}
	if row.TabType == int64(leapmuxv1.TabType_TAB_TYPE_AGENT) {
		failover, err := svc.Queries.IsFailoverSuccessorCreation(ctx, db.IsFailoverSuccessorCreationParams{
			NewAgentID: row.TabID, OwnerUserID: owner.String(), WorkerID: row.WorkerID,
		})
		if err != nil {
			return err
		}
		if failover {
			return &rpcStatusError{code: codes.FailedPrecondition, message: "the agent has a pending failover"}
		}
	}
	if row.State == creationRejected {
		return svc.drainRejectedTabCreation(ctx, row)
	}
	if row.State == creationCanceled {
		if err := svc.cleanupCompletedCreationCancellation(ctx, row); err != nil {
			slog.Warn("clean up completed tab cancellation failed", "tab_id", row.TabID, "error", err)
		}
		return ctx.Err()
	}
	// Nothing of a run that may not start a program happens at the Hub or in Git either. The creation keeps
	// its state, and the other ones continue. TriggerTabCreationRecovery starts it when the run allows it.
	//
	// A reopened tab of an ended run goes on, because only its program waits for the user (see waitsForUserAfterReopening).
	may, err := svc.mayStartProgram(ctx, row.TabID)
	if err == nil && !may {
		may, err = reopensTabOfCreation(row)
	}
	if err != nil || !may {
		return err
	}
	inputs, err := decodeCreationRecoveryInputs(row.RuntimePayload)
	if err != nil {
		return err
	}
	var scopes authscope.ScopeSet
	if inputs.Unscoped {
		scopes = authscope.UnscopedGrant()
	} else {
		var ok bool
		scopes, ok = authscope.ScopesFromWire(inputs.Scopes)
		if !ok {
			return errors.New("pending tab creation has an invalid grant")
		}
	}
	caller := channel.NewCaller(owner, scopes)
	caller.Agents = inputs.Agents
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return fmt.Errorf("decode pending tab publication: %w", err)
	}
	caller.InitiatingWorkerID = publication.GetInitiatingWorkerId()
	// These are the same resource permissions checked by the dispatcher. Recovery
	// bypasses transport decoding, so it must check them before entering a handler.
	var request proto.Message
	switch kind := leapmuxv1.TabType(row.TabType); {
	case kind == leapmuxv1.TabType_TAB_TYPE_AGENT:
		if !caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE) {
			return errors.New("pending agent creation has no creation grant")
		}
		request = &leapmuxv1.OpenAgentRequest{}
	case kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		if !caller.Allows(leapmuxv1.Scope_SCOPE_TERMINAL_WRITE) {
			return errors.New("pending terminal creation has no creation grant")
		}
		request = &leapmuxv1.OpenTerminalRequest{}
	case kind == leapmuxv1.TabType_TAB_TYPE_BROWSER:
		if !callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_BROWSER) || !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE) {
			return errors.New("pending browser creation has no creation grant")
		}
		request = &leapmuxv1.RegisterTabPayloadRequest{}
	case kind == leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		if !callerReadsTabType(caller, leapmuxv1.TabType_TAB_TYPE_COMPUTER) || !caller.Allows(leapmuxv1.Scope_SCOPE_COMPUTER_WRITE) {
			return errors.New("pending computer creation has no creation grant")
		}
		request = &leapmuxv1.RegisterTabPayloadRequest{}
	case tabcreation.IsArtifactViewerTabType(kind):
		if !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) ||
			!caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) ||
			!caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE) {
			return errors.New("pending artifact creation has no creation grant")
		}
		request = &leapmuxv1.RegisterTabPayloadRequest{}
	case isPayloadTabType(kind):
		if !callerReadsTabType(caller, kind) {
			return errors.New("pending payload creation has no creation grant")
		}
		request = &leapmuxv1.RegisterTabPayloadRequest{}
	default:
		return errors.New("pending tab creation has an invalid resource type")
	}
	if err := proto.Unmarshal(row.RequestPayload, request); err != nil {
		return fmt.Errorf("decode pending tab creation request: %w", err)
	}
	flight := &creationFlight{}
	writer := creationResponse{flight: flight}
	switch request := request.(type) {
	case *leapmuxv1.OpenAgentRequest:
		svc.handleOpenAgent(ctx, caller, request, writer)
	case *leapmuxv1.OpenTerminalRequest:
		svc.handleOpenTerminal(ctx, caller, request, writer)
	case *leapmuxv1.RegisterTabPayloadRequest:
		private := metadataOnlyPayloadWriter{
			ResponseWriter: writer,
			procedure:      leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		}
		kind, err := tabPayloadType(request.GetPayload())
		if err != nil || int64(kind) != row.TabType || request.GetCreation().GetTabId() != row.TabID {
			return errors.New("pending tab payload does not match its creation record")
		}
		if kind == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			if err := svc.authorizeBrowserPayloadGrants(caller, request.GetPayload()); err != nil {
				return err
			}
		}
		if kind == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
			if err := svc.authorizeComputerPayloadGrants(caller, request.GetPayload()); err != nil {
				return err
			}
		}
		if !tabcreation.IsArtifactViewerTabType(kind) {
			// The inner function, not the RPC entry: the stored request already
			// holds the owner that the entry stamped.
			svc.registerTabPayloadCreation(ctx, caller, request, kind, private)
			break
		}
		// The pending row, payload and pin committed together after direct
		// owner admission. Replay publishes that exact row with no live channel.
		svc.coordinateCreation(ctx, caller, request, request.GetCreation(), kind, private, func(op *creationOperation, result channel.ResponseWriter) {
			if op.record == nil {
				sendFailedPrecondition(result, "the admitted artifact creation is missing")
				return
			}
			svc.preparePayloadCreation(op, result)
		})
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if flight.code == int32(codes.Aborted) {
		return nil
	}
	if flight.code != 0 {
		current, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
		if err != nil {
			return err
		}
		if current.State == creationRejected || current.State == creationCanceled {
			return nil
		}
		return fmt.Errorf("resume pending tab creation: %s", flight.message)
	}
	return nil
}

// TriggerTabCreationRecovery coalesces reconciliation and unarchive notifications.
func (svc *Service) TriggerTabCreationRecovery() {
	c := svc.creations
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	if c.recoveryRunning {
		c.recoveryAgain = true
		c.mu.Unlock()
		return
	}
	c.recoveryRunning = true
	c.workers.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.workers.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				c.mu.Lock()
				c.recoveryRunning = false
				c.mu.Unlock()
				slog.Error("tab creation recovery panicked", "panic", recovered)
			}
		}()
		for {
			if err := svc.ResolvePendingTabCreations(c.ctx); err != nil {
				if err := c.waitRetry(); err != nil {
					c.mu.Lock()
					c.recoveryRunning = false
					c.mu.Unlock()
					return
				}
				continue
			}
			c.mu.Lock()
			again := c.recoveryAgain
			c.recoveryAgain = false
			if !again {
				c.recoveryRunning = false
				c.mu.Unlock()
				return
			}
			c.mu.Unlock()
		}
	}()
}

// awaitCreationStartup keeps other process starters behind the captured plan.
func (svc *Service) awaitCreationStartup(ctx context.Context, kind leapmuxv1.TabType, tabID string) error {
	validatedOwner, ownerOK := userid.OwnerFilter(svc.RegisteredBy())
	if !ownerOK {
		return errCreationOwnerMissing
	}
	c := svc.creations
	key := creationKey{validatedOwner, tabID}
	for {
		c.mu.Lock()
		flight := c.flights[key]
		c.mu.Unlock()
		if flight != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-flight.done:
			}
			if flight.code != 0 {
				return fmt.Errorf("tab creation failed: %s", flight.message)
			}
			continue
		}
		row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: key.owner, WorkerID: svc.WorkerID, TabID: tabID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.TabType != int64(kind) {
			return errors.New("the resource type does not match its creation")
		}
		if row.State != creationPending && row.State != creationPublished && row.State != creationCommitted {
			return errors.New("tab creation was rejected or canceled")
		}
		var checkpoint <-chan struct{}
		switch kind {
		case leapmuxv1.TabType_TAB_TYPE_AGENT:
			resource, err := svc.Queries.GetAgentID(ctx, tabID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && resource.WorkspaceArchived {
				return errAgentArchivedDuringLaunch
			}
			checkpoint = svc.AgentStartup.creationCheckpointDone(tabID)
		case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
			resource, err := svc.Queries.GetTerminal(ctx, tabID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && resource.WorkspaceArchived {
				return errors.New("the terminal belongs to an archived workspace")
			}
			checkpoint = svc.TerminalStartup.creationCheckpointDone(tabID)
		default:
			return errors.New("this tab kind has no process startup")
		}
		// A creation that may not start has no end to wait for.
		if row.State != creationCommitted {
			if err := svc.checkProgramStart(ctx, tabID); err != nil {
				return err
			}
		}
		if checkpoint != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-checkpoint:
			}
			continue
		}
		// The durable write precedes finishEntry. Public replacements also join
		// that tail so their admission cannot collide with the original claim.
		if row.State == creationCommitted {
			return nil
		}
		if err := svc.resumeTabCreation(ctx, row); err != nil {
			return err
		}
	}
}

func (svc *Service) awaitAgentCreationCheckpoint(agentID string) error {
	ctx, cancel := context.WithTimeout(svc.creations.ctx, svc.agentStartupTimeout())
	defer cancel()
	return svc.awaitCreationStartup(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
}
