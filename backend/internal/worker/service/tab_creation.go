package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/util/userid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/config"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

var errCreationOwnerMissing = errors.New("tab creation requires a user identity")

const (
	creationPending         = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_PENDING)
	creationCommitted       = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED)
	creationRejected        = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_REJECTED)
	creationCancelRequested = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED)
	creationCanceled        = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCELED)
	creationPublished       = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_PUBLISHED)
)

type creationKey struct{ owner, tabID string }
type creationLock struct {
	mutex sync.Mutex
	users int
}
type creationFlight struct {
	hash     []byte
	tabType  leapmuxv1.TabType
	workerID string
	done     chan struct{}
	response *leapmuxv1.InnerRpcResponse
	code     int32
	message  string
	domain   leapmuxv1.RpcErrorDomain
	reason   leapmuxv1.RpcErrorReason
}

// tabCreationCoordinator owns admitted creation until a definite result or shutdown.
// Its key locks protect persistence and startup handoff. Close admission also
// holds the lock while it verifies proof for the exact attempt.
type tabCreationCoordinator struct {
	svc             *Service
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	stopped         bool
	recoveryRunning bool
	recoveryAgain   bool
	flights         map[creationKey]*creationFlight
	cancellations   map[creationKey]*creationCancellationFlight
	teardowns       map[creationKey]struct{}
	locks           map[creationKey]*creationLock
	workers         sync.WaitGroup
	generation      uint64
	reads           map[*tabReconciliationPass]uint64
	versions        map[ownedTabKey]uint64
}

func newTabCreationCoordinator(svc *Service) *tabCreationCoordinator {
	ctx, cancel := context.WithCancel(context.Background())
	return &tabCreationCoordinator{svc: svc, ctx: ctx, cancel: cancel, flights: make(map[creationKey]*creationFlight), cancellations: make(map[creationKey]*creationCancellationFlight), locks: make(map[creationKey]*creationLock), reads: make(map[*tabReconciliationPass]uint64), versions: make(map[ownedTabKey]uint64)}
}

func (c *tabCreationCoordinator) lock(key creationKey) func() {
	c.mu.Lock()
	entry := c.locks[key]
	if entry == nil {
		entry = &creationLock{}
		c.locks[key] = entry
	}
	entry.users++
	c.mu.Unlock()
	entry.mutex.Lock()
	return func() {
		entry.mutex.Unlock()
		c.mu.Lock()
		entry.users--
		if entry.users == 0 {
			delete(c.locks, key)
		}
		c.mu.Unlock()
	}
}

// creationResponse captures only a unary result. Publication never retains a
// disconnected transport or writes through it from its owned goroutine.
type creationResponse struct{ flight *creationFlight }

func (w creationResponse) SendResponse(r *leapmuxv1.InnerRpcResponse) error {
	w.flight.response = proto.CloneOf(r)
	return nil
}
func (w creationResponse) SendError(code int32, message string) error {
	return w.SendErrorWithDetails(code, message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}
func (w creationResponse) SendErrorWithDetails(code int32, message string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	w.flight.code = code
	w.flight.message = message
	w.flight.domain = domain
	w.flight.reason = reason
	return nil
}
func (creationResponse) SendStream(context.Context, *leapmuxv1.InnerStreamMessage) error {
	return errors.New("tab creation cannot stream")
}
func (creationResponse) ChannelID() string                                  { return "" }
func (creationResponse) MaxPayloadBudget() int                              { return 0 }
func (creationResponse) BindStream(channel.StreamController) (func(), bool) { return nil, false }

type creationOperation struct {
	commitAttempted bool
	coordinator     *tabCreationCoordinator
	caller          channel.Caller
	request         proto.Message
	publication     *leapmuxv1.TabPublication
	hash            []byte
	record          *db.TabCreation
	runtime         creationRuntime
	// scratch is the scratch folder that this creation made, or nil.
	scratch   *scratchAllocation
	admission *creationStartupAdmission
	persisted bool
	// reopensRunTab: the new agent takes the place of a closed one in an Automation run (see reopenedTab).
	reopensRunTab bool
}

func (op *creationOperation) key() creationKey {
	return creationKey{op.caller.UserID.String(), op.publication.GetCreation().GetTabId()}
}
func (op *creationOperation) dbKey() db.GetTabCreationParams {
	return db.GetTabCreationParams{UserID: op.key().owner, WorkerID: op.coordinator.svc.WorkerID, TabID: op.key().tabID}
}

func (svc *Service) coordinateCreation(ctx context.Context, caller channel.Caller, request proto.Message, creation *leapmuxv1.TabCreation, kind leapmuxv1.TabType, sender channel.ResponseWriter, prepare func(*creationOperation, channel.ResponseWriter)) {
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if err := tabcreation.Validate(creation, kind); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE) {
		return
	}
	if svc.WorkerID == "" {
		sendFailedPrecondition(sender, "the Worker has no registered identity")
		return
	}
	captured := proto.Clone(request)
	hash, err := tabcreation.Fingerprint(captured)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	c := svc.creations
	key := creationKey{caller.UserID.String(), creation.GetTabId()}
	c.mu.Lock()
	flight := c.flights[key]
	if flight != nil && !bytes.Equal(flight.hash, hash) {
		c.mu.Unlock()
		sendFailedPrecondition(sender, "the tab ID belongs to a different creation request")
		return
	}
	if flight == nil {
		if c.stopped {
			c.mu.Unlock()
			sendFailedPrecondition(sender, "the Worker is shutting down")
			return
		}
		flight = &creationFlight{hash: hash, tabType: kind, workerID: svc.WorkerID, done: make(chan struct{})}
		c.flights[key] = flight
		c.workers.Add(1)
		publication := &leapmuxv1.TabPublication{Creation: proto.CloneOf(creation), TabType: kind}
		if caller.InitiatingWorkerID == "" {
			publication.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
		} else {
			publication.InitiatingAuthority = &leapmuxv1.TabPublication_InitiatingWorkerId{InitiatingWorkerId: caller.InitiatingWorkerID}
		}
		op := &creationOperation{coordinator: c, caller: caller, request: captured, publication: publication, hash: hash}
		privateWriter, _ := sender.(metadataOnlyPayloadWriter)
		privateProcedure := privateWriter.procedure
		go func() {
			defer c.workers.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					if privateProcedure != "" {
						slog.Error("tab creation panicked", "method", privateProcedure)
					} else {
						slog.Error("tab creation panicked", "tab_id", key.tabID, "panic", recovered)
					}
					flight.code = int32(codes.Internal)
					flight.message = "Tab creation failed."
					flight.domain = leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED
					flight.reason = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED
				}
				op.releaseStartupAdmission()
				c.mu.Lock()
				delete(c.flights, key)
				close(flight.done)
				c.mu.Unlock()
			}()
			c.runCreationFlight(op, flight, privateProcedure, prepare)
		}()
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		sendFailedPrecondition(sender, "tab creation continues on the Worker; retry the same request to learn its result")
	case <-flight.done:
		if flight.code != 0 {
			_ = sender.SendErrorWithDetails(flight.code, flight.message, flight.domain, flight.reason)
		} else if flight.response != nil {
			sendInnerResponse(sender, proto.CloneOf(flight.response))
		} else {
			sendInternalError(sender, "tab creation returned no result")
		}
	}
}

// persist commits the resource and pending recovery record in one transaction.
func (op *creationOperation) persist(runtime creationRuntime, write func(context.Context, *db.Queries, *sql.Tx) error) error {
	unlock := op.coordinator.lock(op.key())
	defer unlock()
	return op.persistLocked(runtime, write)
}

// persistLocked requires the creation-key lock through the caller's post-commit work.
func (op *creationOperation) persistLocked(runtime creationRuntime, write func(context.Context, *db.Queries, *sql.Tx) error) error {
	c := op.coordinator
	svc := c.svc
	if err := c.ctx.Err(); err != nil {
		return err
	}
	owner, ok := userid.OwnerFilter(op.caller.UserID)
	if !ok {
		return errCreationOwnerMissing
	}
	envelope, err := encodeCreationRecoveryInputs(runtime, op.caller)
	if err != nil {
		return err
	}
	var selectedWorktree []byte
	if startup := runtime.startupIntent(); startup != nil && startup.Plan.SelectedWorktree != nil {
		selectedWorktree, err = json.Marshal(startup.Plan.SelectedWorktree)
		if err != nil {
			return fmt.Errorf("encode the selected worktree: %w", err)
		}
	}
	request, err := proto.Marshal(op.request)
	if err != nil {
		return err
	}
	publication, err := proto.Marshal(op.publication)
	if err != nil {
		return err
	}
	tx, err := svc.DB.BeginTx(c.ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if parentID := op.publication.GetCreation().GetPlacement().GetParentTabId(); parentID != "" && svc.HubAuthorityID != "" {
		_, err := q.FindActiveAgentFailoverForAttempt(c.ctx, db.FindActiveAgentFailoverForAttemptParams{
			OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, AgentID: parentID,
		})
		if err == nil {
			return &rpcStatusError{code: codes.FailedPrecondition, message: "the parent tab has a pending failover"}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := write(c.ctx, q, tx); err != nil {
		return err
	}
	if !op.reopensRunTab {
		if err := refuseTabOfEndedRun(c.ctx, q, op.caller, op.key().tabID); err != nil {
			return err
		}
	}
	createdScratchID := ""
	if op.scratch != nil {
		if err := q.InsertScratchFolder(c.ctx, op.scratch.row); err != nil {
			return err
		}
		createdScratchID = op.scratch.row.ScratchID
	}
	if err := op.addFolderToRun(c.ctx, q, runtime); err != nil {
		return err
	}
	if err := q.InsertTabCreation(c.ctx, db.InsertTabCreationParams{
		UserID: owner, WorkerID: svc.WorkerID, TabID: op.key().tabID, TabType: int64(op.publication.GetTabType()),
		RequestHash: op.hash, RequestPayload: request, PublicationPayload: publication, RuntimePayload: envelope,
		SelectedWorktreeIdentity: selectedWorktree, CreatedScratchID: createdScratchID, PublicationResult: []byte{}, State: creationPending,
	}); err != nil {
		return err
	}
	// A failed Commit can still have made the inventory durable.
	op.commitAttempted = true
	commit := svc.commitCreationFn
	if commit == nil {
		commit = (*sql.Tx).Commit
	}
	if err := commit(tx); err != nil {
		return err
	}
	op.persisted = true
	op.runtime = runtime
	return nil
}

// refusedPublication returns the refusal that a permanent error of PublishTab means, and nil for every other error.
// The Hub gives the same error to each repetition. The refusal has the form of an answer, because
// closeRetiredTabWithCaller accepts a rejected creation only with a stored receipt.
func refusedPublication(err error) *leapmuxv1.PublishTabResponse {
	status, ok := errors.AsType[*connect.Error](err)
	if !ok || status.Code() != connect.CodeInvalidArgument && status.Code() != connect.CodeFailedPrecondition {
		return nil
	}
	return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{
		Rejected: &leapmuxv1.RejectedTabPublication{Message: status.Message()},
	}}
}

func (op *creationOperation) publish() (*leapmuxv1.PublishedTab, error) {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return nil, errCreationOwnerMissing
	}
	queryKey := op.dbKey()
	queryKey.UserID = validatedOwner
	c := op.coordinator
	svc := c.svc
	for {
		unlock := c.lock(op.key())
		row, err := svc.Queries.GetTabCreation(c.ctx, queryKey)
		present := true
		if err == nil && (row.State == creationPending || row.State == creationPublished || row.State == creationCommitted) {
			present, err = op.resourcePresent(c.ctx, svc.Queries)
			if err == nil && !present {
				err = op.markLostResourceLocked(c.ctx, row)
			}
		}
		unlock()
		if err != nil {
			if err := c.waitRetry(); err != nil {
				return nil, err
			}
			continue
		}
		if !present {
			return nil, &creationAbortedError{message: "the Worker no longer has the tab's resource"}
		}
		if row.State == creationPublished || row.State == creationCommitted {
			result := &leapmuxv1.PublishTabResponse{}
			if err := proto.Unmarshal(row.PublicationResult, result); err != nil {
				return nil, err
			}
			if !op.matchesPublication(result.GetPublished()) {
				return nil, errors.New("the saved tab publication is invalid")
			}
			return proto.CloneOf(result.GetPublished()), nil
		}
		if row.State == creationRejected {
			return nil, &creationAbortedError{message: row.FailureMessage}
		}
		if row.State == creationCancelRequested || row.State == creationCanceled {
			return nil, &creationAbortedError{message: "tab creation was canceled"}
		}
		if row.State != creationPending {
			return nil, errors.New("the saved tab creation state is invalid")
		}
		timeout := svc.creationAttemptTimeout()
		attempt, cancel := context.WithTimeout(c.ctx, timeout)
		response, publishErr := svc.PublishTab(attempt, op.publication)
		cancel()
		if refusal := refusedPublication(publishErr); refusal != nil {
			response, publishErr = refusal, nil
		}
		var hosted *leapmuxv1.ResolveTabPublicationResponse
		// Exclude the artifact viewer tabs, because they use atomic
		// pin retirement without a ResolveTabPublication confirmation step.
		payloadTab := isPayloadTabType(op.publication.GetTabType()) &&
			!tabcreation.IsArtifactViewerTabType(op.publication.GetTabType())
		if payloadTab && publishErr == nil && response.GetPublished() != nil {
			attempt, cancel := context.WithTimeout(c.ctx, timeout)
			hosted, publishErr = svc.ResolveTabPublication(attempt, op.publication)
			cancel()
			if publishErr == nil && hosted.GetReceipt().GetRejected() != nil {
				return nil, op.finishUnavailablePublication("the Hub canceled this tab creation")
			}
			if publishErr == nil && !proto.Equal(hosted.GetReceipt(), response) {
				publishErr = errors.New("the Hub could not confirm the publication receipt")
			}
		}
		if publishErr == nil && response.GetOutcome() != nil {
			unlock := c.lock(op.key())
			if rejected := response.GetRejected(); rejected != nil {
				payload, marshalErr := proto.Marshal(response)
				if marshalErr != nil {
					unlock()
					return nil, marshalErr
				}
				message := fmt.Sprintf("the Hub rejected tab creation: %s", rejected.GetMessage())
				changed, rejectErr := svc.rejectTabCreation(c.ctx, row, message, payload)
				unlock()
				if rejectErr == nil {
					if changed == 0 {
						return nil, &creationAbortedError{message: "tab creation was canceled"}
					}
					// The saved refusal fences this attempt on the Worker. The Hub keeps
					// none for an archived or a missing workspace, and none for a permanent
					// error. Independent recovery joins startup after this flight releases
					// its claim.
					svc.TriggerTabCreationRecovery()
					return nil, &creationAbortedError{message: message}
				}
			} else if published := response.GetPublished(); published != nil {
				present, err := op.resourcePresent(c.ctx, svc.Queries)
				if err != nil {
					unlock()
					return nil, err
				}
				if !present {
					err := op.markLostResourceLocked(c.ctx, row)
					unlock()
					if err != nil {
						return nil, err
					}
					return nil, &creationAbortedError{message: "the Worker no longer has the tab's resource"}
				}
				if !op.matchesPublication(published) {
					unlock()
					return nil, errors.New("the Hub returned an invalid tab publication")
				}
				if payloadTab && hosted.GetPresence() != leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED {
					unlock()
					return nil, op.finishUnavailablePublication("the Hub no longer hosts this tab on this Worker")
				}
				payload, marshalErr := proto.Marshal(response)
				if marshalErr != nil {
					unlock()
					return nil, marshalErr
				}
				var changed int64
				if op.publication.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT || op.publication.GetTabType() == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
					changed, err = svc.Queries.PublishTabCreation(c.ctx, db.PublishTabCreationParams{State: creationPublished, PublicationResult: payload, UserID: validatedOwner, WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationPending})
				} else {
					changed, err = svc.Queries.CommitTabCreation(c.ctx, db.CommitTabCreationParams{State: creationCommitted, PublicationResult: payload, UserID: validatedOwner, WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationPending})
				}
				if err == nil && changed != 0 {
					c.mu.Lock()
					c.generation++
					c.versions[newOwnedTabKey(op.publication.GetTabType(), row.TabID, row.UserID)] = c.generation
					c.pruneVersionsLocked()
					c.mu.Unlock()
				}
				unlock()
				if err == nil {
					if changed == 0 {
						return nil, &creationAbortedError{message: "tab creation was canceled"}
					}
					return proto.CloneOf(published), nil
				}
			} else {
				unlock()
			}
		}
		if err := c.waitRetry(); err != nil {
			return nil, err
		}
	}
}

// rejectTabCreation runs under the creation lock. Artifact rejection records
// the definitive Hub result and removes the unpublished viewer in one commit.
func (svc *Service) rejectTabCreation(ctx context.Context, row db.TabCreation, message string, payload []byte) (int64, error) {
	// The row is stored data. A blank owner must reach no row, because "" would
	// match every blank-owner creation instead of none.
	owner, ok := userid.New(row.UserID)
	if !ok {
		return 0, errCreationOwnerMissing
	}
	kind := leapmuxv1.TabType(row.TabType)
	if !tabcreation.IsArtifactViewerTabType(kind) {
		return svc.Queries.SaveTabCreationRejection(ctx, db.SaveTabCreationRejectionParams{
			State: creationRejected, FailureMessage: message, PublicationResult: payload,
			UserID: owner.String(), WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationPending,
		})
	}
	params := db.RejectTabCreationParams{
		State: creationRejected, FailureMessage: message, UserID: owner.String(),
		WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationPending,
	}

	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	changed, err := q.RejectTabCreation(ctx, params)
	if err != nil || changed == 0 {
		return changed, err
	}
	key := newOwnedTabKey(kind, row.TabID, row.UserID)
	retirement, err := svc.retireTabResource(ctx, q, key)
	if err != nil {
		return 0, err
	}
	if retirement.PayloadRevoked && retirement.PayloadKind != kind {
		return 0, errors.New("tab payload kind changed before publication rejection")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return changed, svc.applyTabCloseEffects(ctx, key, retirement)
}

const tabCreationRetryTimerTag = "tab-creation-retry"

func (c *tabCreationCoordinator) waitRetry() error {
	timer := c.svc.Clock.NewTimer(time.Second, tabCreationRetryTimerTag)
	defer timer.Stop(tabCreationRetryTimerTag)
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *tabCreationCoordinator) stop() {
	c.mu.Lock()
	c.stopped = true
	c.cancel()
	c.mu.Unlock()
	done := make(chan struct{})
	go func() { c.workers.Wait(); close(done) }()
	c.svc.ShutdownDeadline.Wait(done, "shutdown deadline passed while tab creation still ran; abandoning it")
}

// handoff serializes process startup admission against close and reconciliation.
func (op *creationOperation) handoff(handle *startupEntry, start func()) error {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		return errCreationOwnerMissing
	}
	queryKey := op.dbKey()
	queryKey.UserID = validatedOwner
	unlock := op.coordinator.lock(op.key())
	defer unlock()
	row, err := op.coordinator.svc.Queries.GetTabCreation(op.coordinator.ctx, queryKey)
	if err != nil {
		return err
	}
	if row.State != creationPublished {
		return errors.New("tab creation was canceled")
	}
	live, liveErr := op.resourceLive(op.coordinator.ctx, op.coordinator.svc.Queries)
	if liveErr != nil {
		return liveErr
	}
	if !live {
		return errors.New("the tab closed or was archived before startup")
	}
	if err := op.coordinator.ctx.Err(); err != nil {
		return err
	}
	if op.admission == nil || op.admission.entry != handle {
		return errors.New("the creation has no matching startup admission")
	}
	if err := op.admission.registry.admitCreationProcess(handle, op); err != nil {
		return err
	}
	start()
	return nil
}

// replyCommittedCreation checks present ownership without repeating lifecycle work.
// A negative replay observation does not close a resource or interrupt startup;
// the existing reconciliation and explicit-close paths own those transitions.
func (svc *Service) replyCommittedCreation(op *creationOperation, sender channel.ResponseWriter) {
	result := &leapmuxv1.PublishTabResponse{}
	if err := proto.Unmarshal(op.record.PublicationResult, result); err != nil || result.GetPublished() == nil {
		sendInternalError(sender, "the saved tab publication is invalid")
		return
	}
	observed, err := op.readPublicationLifecycle()
	if err != nil {
		sendCreationError(sender, err)
		return
	}
	defer observed.archive.done()
	if observed.state.GetReceipt().GetRejected() != nil || observed.state.GetPresence() != leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED {
		sendCreationError(sender, &creationAbortedError{message: "the Hub no longer hosts this tab on this Worker"})
		return
	}
	switch op.publication.GetTabType() {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		row, err := svc.Queries.GetAgentByID(op.coordinator.ctx, op.key().tabID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.ClosedAt.Valid {
			sendCreationError(sender, &creationAbortedError{message: "the created agent was closed"})
			return
		}
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, &leapmuxv1.OpenAgentResponse{Agent: svc.agentToProto(&row, svc.agentLivenessOf(&row), nil), Publication: result.GetPublished()})
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		row, err := svc.Queries.GetTerminal(op.coordinator.ctx, op.key().tabID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.ClosedAt.Valid {
			sendCreationError(sender, &creationAbortedError{message: "the created terminal was closed"})
			return
		}
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, &leapmuxv1.OpenTerminalResponse{
			TerminalId: row.ID, Title: row.Title, Publication: result.GetPublished(),
			ScratchId: row.ScratchID, WorkingDir: row.WorkingDir,
		})
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, leapmuxv1.TabType_TAB_TYPE_BROWSER, leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS:
		if _, err := svc.TabPayloads.Get(op.coordinator.ctx, op.key().owner, op.key().tabID); err != nil {
			if errors.Is(err, ErrTabPayloadNotFound) {
				sendCreationError(sender, &creationAbortedError{message: "the created payload was closed"})
			} else {
				sendInternalError(sender, err.Error())
			}
			return
		}
		sendProtoResponse(sender, &leapmuxv1.RegisterTabPayloadResponse{Publication: result.GetPublished()})
	default:
		sendInternalError(sender, "the saved tab type is invalid")
	}
}

// runCreationFlight retains ownership through transient reads after persistence.
func (c *tabCreationCoordinator) runCreationFlight(op *creationOperation, flight *creationFlight, privateProcedure string, prepare func(*creationOperation, channel.ResponseWriter)) {
	validatedOwner, ownerOK := userid.OwnerFilter(op.caller.UserID)
	if !ownerOK {
		sendFailedPrecondition(creationResponse{flight}, errCreationOwnerMissing.Error())
		return
	}
	queryKey := op.dbKey()
	queryKey.UserID = validatedOwner
	svc := c.svc
	var writer channel.ResponseWriter = creationResponse{flight}
	if privateProcedure != "" {
		writer = metadataOnlyPayloadWriter{ResponseWriter: writer, procedure: privateProcedure}
	}
	for {
		if err := c.ctx.Err(); err != nil {
			sendFailedPrecondition(writer, "the Worker stopped before creation finished")
			return
		}
		flight.response = nil
		flight.code = 0
		flight.message = ""
		flight.domain = leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED
		flight.reason = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED
		unlock := c.lock(op.key())
		row, err := svc.Queries.GetTabCreation(c.ctx, queryKey)
		unlock()
		switch {
		case errors.Is(err, sql.ErrNoRows) && !op.persisted:
			prepare(op, writer)
			if !op.persisted || flight.response != nil || flight.code == int32(codes.Aborted) {
				return
			}
		case err != nil:
			// A transient read cannot abandon an admitted durable creation.
		default:
			if err := op.loadSavedPublication(row); err != nil {
				sendFailedPrecondition(writer, "the tab ID belongs to a different creation request")
				return
			}
			op.record = &row
			op.persisted = true
			if row.State == creationCommitted || (row.State == creationPublished && svc.creationStartupOwned(op.publication.GetTabType(), row.TabID)) {
				present, err := op.resourcePresent(c.ctx, svc.Queries)
				if err != nil {
					sendInternalError(writer, err.Error())
					return
				}
				if !present {
					if err := op.finishClosedResource(); err != nil {
						sendInternalError(writer, err.Error())
					} else {
						sendCreationError(writer, &creationAbortedError{message: "the Worker no longer has the tab's resource"})
					}
					return
				}
				svc.replyCommittedCreation(op, writer)
				return
			}
			if row.State == creationRejected || row.State == creationCancelRequested || row.State == creationCanceled {
				message := row.FailureMessage
				if message == "" {
					message = "tab creation was rejected or canceled"
				}
				sendCreationError(writer, &creationAbortedError{message: message})
				return
			}
			if row.State != creationPending && row.State != creationPublished {
				sendInternalError(writer, "the saved tab creation state is invalid")
				return
			}
			inputs, decodeErr := decodeCreationRecoveryInputs(row.RuntimePayload)
			if decodeErr != nil {
				sendInternalError(writer, decodeErr.Error())
			} else {
				op.record.RuntimePayload = inputs.Runtime
				prepare(op, writer)
				if flight.response != nil || flight.code == int32(codes.Aborted) {
					return
				}
			}
		}
		if err := c.waitRetry(); err != nil {
			sendFailedPrecondition(writer, "the Worker stopped before creation finished")
			return
		}
	}
}

func (svc *Service) creationStartupOwned(kind leapmuxv1.TabType, id string) bool {
	switch kind {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return svc.AgentStartup.hasProcessStartup(id) || svc.Agents.HasAgent(id)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return svc.TerminalStartup.hasProcessStartup(id) || svc.Terminals.IsRunning(id)
	default:
		return false
	}
}

func (svc *Service) creationAttemptTimeout() time.Duration {
	if svc.APITimeout > 0 {
		return svc.APITimeout
	}
	return config.DefaultAPITimeout
}

func (op *creationOperation) matchesPublication(published *leapmuxv1.PublishedTab) bool {
	placement := op.publication.GetCreation().GetPlacement()
	return published != nil &&
		proto.Equal(published.GetTab(), &leapmuxv1.TabIdent{TabType: op.publication.GetTabType(), TabId: op.key().tabID}) &&
		published.GetWorkspaceId() == placement.GetWorkspaceId() && published.GetParentTabId() == placement.GetParentTabId()
}

func (op *creationOperation) loadSavedPublication(row db.TabCreation) error {
	expected := op.dbKey()
	if row.UserID != expected.UserID || row.WorkerID != expected.WorkerID || row.TabID != expected.TabID ||
		!bytes.Equal(row.RequestHash, op.hash) || row.TabType != int64(op.publication.GetTabType()) {
		return errors.New("the saved tab creation has a different identity")
	}
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return fmt.Errorf("decode the saved publication: %w", err)
	}
	if publication.GetTabType() != op.publication.GetTabType() || !proto.Equal(publication.GetCreation(), op.publication.GetCreation()) {
		return errors.New("the saved publication has different placement or presentation")
	}
	op.publication = publication
	return nil
}
