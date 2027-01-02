package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	noComputerReason       = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED
	computerUnavailable    = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE
	computerAwaitsHandback = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK
)

func computerRefusal(code codes.Code, reason leapmuxv1.RpcErrorReason, message string) error {
	return &computer.DomainError{Code: code, Reason: reason, Message: message}
}

var (
	errComputerUnavailable = computerRefusal(codes.FailedPrecondition, computerUnavailable, msgComputerUnavailable)
	errComputerDisabled    = computerRefusal(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED,
		"Computer Use is disabled on this Worker; run `leapmux daemon worker computer enable` on the host")
	errComputerArchived  = computerRefusal(codes.FailedPrecondition, noComputerReason, "this computer tab belongs to an archived workspace")
	errComputerClosing   = computerRefusal(codes.FailedPrecondition, noComputerReason, "computer tab is closing")
	errComputerClosed    = computerRefusal(codes.NotFound, noComputerReason, "the computer tab is closed")
	errComputerStopping  = computerRefusal(codes.Unavailable, computerUnavailable, "the Worker is shutting down")
	errComputerRebound   = computerRefusal(codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD, "You are not the agent of this Computer tab any more. Somebody selected another agent for it, or none.")
	errComputerFailover  = computerRefusal(codes.FailedPrecondition, computerAwaitsHandback, "Another agent replaces the agent of this Computer tab. A user must give control to the new agent.")
	errNoDefaultComputer = computerRefusal(codes.NotFound, noComputerReason, "this tab opened no Computer tab and is bound to none; run `leapmux computer open`")
)

func computerNotFound(tabID string) error {
	return computerRefusal(codes.NotFound, noComputerReason, fmt.Sprintf("computer tab %s not found", tabID))
}

// computerTabState is the service's own state of the COMPUTER tabs.
type computerTabState struct{ tabLifetime }

func newComputerTabState() *computerTabState {
	return &computerTabState{tabLifetime: newTabLifetime(errComputerStopping)}
}

// computerRow is a COMPUTER tab's stored row, decoded.
type computerRow struct {
	row     db.WorkerTabPayload
	payload *leapmuxv1.ComputerTabPayload
}

// belongsTo reports whether the tab is a candidate for the default tab of the calling
// tab. An empty ID matches no tab.
func (r computerRow) belongsTo(sourceTabID string) bool {
	return sourceTabID != "" && (sourceTabID == r.payload.GetOwnerTabId() || sourceTabID == r.payload.GetBoundAgentId())
}

func (svc *Service) readComputerRow(ctx context.Context, userID userid.UserID, tabID string) (computerRow, bool, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || !tabcreation.ValidTabID(tabID) {
		return computerRow{}, false, nil
	}
	row, err := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return computerRow{}, false, nil
	}
	if err != nil {
		return computerRow{}, false, err
	}
	if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		return computerRow{}, false, nil
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return computerRow{}, false, err
	}
	if payload.GetComputer() == nil {
		return computerRow{}, false, fmt.Errorf("computer tab %s has no Computer payload", tabID)
	}
	return computerRow{row: row, payload: payload.GetComputer()}, true, nil
}

// readUsableComputerRowLocked reads the row of a tab that a call can use: it is open,
// its workspace is active, and nothing closes it. The caller holds the tab's lock.
func (svc *Service) readUsableComputerRowLocked(ctx context.Context, userID userid.UserID, tabID string) (row computerRow, pendingCreation bool, err error) {
	if !tabcreation.ValidTabID(tabID) {
		return computerRow{}, false, computerRefusal(codes.InvalidArgument, noComputerReason, "invalid tab_id")
	}
	row, found, err := svc.readComputerRow(ctx, userID, tabID)
	switch {
	case err != nil:
		return computerRow{}, false, err
	case found && row.row.WorkspaceArchived:
		return computerRow{}, false, errComputerArchived
	case svc.Computer == nil:
		return computerRow{}, false, errComputerUnavailable
	case !found:
		return computerRow{}, false, computerNotFound(tabID)
	}
	closing, pendingCreation, err := svc.tabCreationStatus(ctx, &svc.computerTabs.tabLifetime, userID, tabID)
	if err != nil {
		return computerRow{}, false, err
	}
	if closing {
		return computerRow{}, false, errComputerClosing
	}
	return row, pendingCreation, nil
}

// computerCall is a call that resolved its tab. ctx ends with the call, or with the
// reason why something else ended it, such as an archive.
type computerCall struct {
	ctx     context.Context
	release func()
	tabID   string
	stored  computerRow
}

// outcome returns the reason that ended the call, or else err. An interrupted request
// fails with an error that does not tell the client what happened to the tab.
func (c *computerCall) outcome(err error) error {
	if cause := context.Cause(c.ctx); cause != nil {
		return cause
	}
	return err
}

func (c *computerCall) respond(sender channel.ResponseWriter, response proto.Message, err error) {
	if err := c.outcome(err); err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, response)
}

// openComputerCallLocked registers a use of the tab without a session. The caller holds
// the tab's lock.
func (svc *Service) openComputerCallLocked(ctx context.Context, caller channel.Caller, tabID string) (call *computerCall, pendingCreation bool, err error) {
	row, pendingCreation, err := svc.readUsableComputerRowLocked(ctx, caller.UserID, tabID)
	if err != nil {
		return nil, false, err
	}
	useCtx, release := svc.computerTabs.beginUse(ctx, tabID, tabUse{owner: caller.UserID, delegated: !caller.IsDirectAccount(), cancelOnArchive: true})
	return &computerCall{ctx: useCtx, release: release, tabID: tabID, stored: row}, pendingCreation, nil
}

// resolveComputerCallLocked registers a use of the tab and starts its session when none
// runs. The caller holds the tab's lock.
func (svc *Service) resolveComputerCallLocked(ctx context.Context, caller channel.Caller, tabID string) (*computerCall, error) {
	call, pendingCreation, err := svc.openComputerCallLocked(ctx, caller, tabID)
	if err != nil {
		return nil, err
	}
	if err := call.outcome(svc.ensureComputerSession(call.ctx, caller, tabID, call.stored.payload)); err != nil {
		call.release()
		return nil, err
	}
	if !pendingCreation {
		svc.computerTabs.rememberInput(tabID, tabInputMeta{owner: caller.UserID})
	}
	// An agent that waits or reads the screen sends no action, but it uses its control.
	svc.Computer.RenewAgentLease(tabID, caller.SourceTabID)
	return call, nil
}

func (svc *Service) resolveComputerCall(ctx context.Context, caller channel.Caller, tabID string) (*computerCall, error) {
	defer svc.computerTabs.lock(tabID)()
	return svc.resolveComputerCallLocked(ctx, caller, tabID)
}

// resolveComputerInput registers a batch of viewer input. For a running session it reads
// no row and does not wait for the start of another tab, because the input of a person
// must not stop. The manager checks the session, its generation and its controller for
// each event.
func (svc *Service) resolveComputerInput(ctx context.Context, caller channel.Caller, tabID string) (*computerCall, error) {
	if svc.Computer != nil && svc.Computer.SessionState(tabID).GetStatus() == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		if _, useCtx, release, ok := svc.computerTabs.beginFastInputUse(ctx, caller.UserID, tabID); ok {
			return &computerCall{ctx: useCtx, release: release, tabID: tabID}, nil
		}
	}
	return svc.resolveComputerCall(ctx, caller, tabID)
}

// computerActor returns who uses a Computer tab, for the audit log and for the check of
// the control. A tab that calls acts for its agent, also with the grants of the user.
func computerActor(caller channel.Caller) computer.Actor {
	if !caller.IsDirectAccount() || caller.SourceTabID != "" {
		return computer.Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, ID: caller.SourceTabID}
	}
	return computer.Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: caller.UserID.String()}
}

// readingAgent returns the tab of the agent that reads a desktop, or "" for the user.
func readingAgent(caller channel.Caller) string {
	if actor := computerActor(caller); actor.Kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT {
		return actor.ID
	}
	return ""
}

func (svc *Service) ensureComputerSession(ctx context.Context, caller channel.Caller, tabID string, payload *leapmuxv1.ComputerTabPayload) error {
	if svc.Computer.SessionState(tabID) == nil {
		if err := svc.checkComputerMode(ctx, payload.GetMode()); err != nil {
			return err
		}
	}
	_, err := svc.Computer.OpenSession(ctx, computer.SessionOptions{
		TabID: tabID, UserID: caller.UserID, Mode: payload.GetMode(), DisplayID: payload.GetDisplayId(), BoundAgentID: payload.GetBoundAgentId(),
		Actor: computerActor(caller),
	})
	return err
}

// validComputerMode reports whether the protocol defines the mode of a new tab.
func validComputerMode(mode leapmuxv1.ComputerSessionMode) bool {
	switch mode {
	case leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_UNSPECIFIED,
		leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL,
		leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL:
		return true
	default:
		return false
	}
}

// checkComputerMode refuses a mode that this host cannot give. A companion without a
// virtual desktop can show the physical one instead. That second session would show the
// desktop while a viewer is in Private Entry in the first one, because Private Entry
// belongs to one session.
func (svc *Service) checkComputerMode(ctx context.Context, mode leapmuxv1.ComputerSessionMode) error {
	if !validComputerMode(mode) {
		return computerRefusal(codes.InvalidArgument, noComputerReason, "the mode of a Computer tab must be physical or virtual")
	}
	if mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL && !svc.Computer.Availability(ctx).GetVirtualModeAvailable() {
		return computerRefusal(codes.FailedPrecondition, computerUnavailable, "This Worker has no virtual desktop. Open the Computer tab in the physical mode.")
	}
	return nil
}

// checkComputerCreation refuses a new Computer tab that this Worker cannot use now. The
// answer can change later, so a recovery and a repeated request do not depend on it.
func (svc *Service) checkComputerCreation(ctx context.Context, payload *leapmuxv1.ComputerTabPayload) error {
	if svc.Computer == nil {
		return errComputerUnavailable
	}
	if svc.Computer.EffectivePolicy() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		return errComputerDisabled
	}
	return svc.checkComputerMode(ctx, payload.GetMode())
}

// authorizeComputerPayloadGrants checks what holds at the RPC entry and also when a
// recovery resumes the stored request.
func (svc *Service) authorizeComputerPayloadGrants(caller channel.Caller, payload *leapmuxv1.TabPayload) error {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_COMPUTER_WRITE) {
		return computerRefusal(codes.PermissionDenied, noComputerReason, "opening a Computer tab requires the computer:write permission")
	}
	if payload.GetComputer() == nil {
		return computerRefusal(codes.InvalidArgument, noComputerReason, "computer payload is missing")
	}
	return nil
}

// authorizeComputerPayload checks the caller and the request before withComputerOwner
// stamps it.
func (svc *Service) authorizeComputerPayload(caller channel.Caller, payload *leapmuxv1.TabPayload) error {
	if err := svc.authorizeComputerPayloadGrants(caller, payload); err != nil {
		return err
	}
	if !caller.IsDirectAccount() && caller.SourceTabID == "" {
		return computerRefusal(codes.FailedPrecondition, noComputerReason, "open a Computer tab from an agent or terminal tab, or as the user")
	}
	if payload.GetComputer().GetOwnerTabId() != "" {
		return computerRefusal(codes.InvalidArgument, noComputerReason, "owner_tab_id must be empty: the Worker sets the owner")
	}
	if !validComputerMode(payload.GetComputer().GetMode()) {
		return computerRefusal(codes.InvalidArgument, noComputerReason, "the mode of a Computer tab must be physical or virtual")
	}
	return nil
}

// withComputerOwner returns a copy of the request that states the calling tab as the
// owner, this Worker as the host, and the calling agent as the default for the bound
// agent. Only an agent of this Worker can be bound. A terminal tab, and an agent of
// another Worker, open a tab without a bound agent, and a user can bind one later.
func (svc *Service) withComputerOwner(caller channel.Caller, req *leapmuxv1.RegisterTabPayloadRequest) *leapmuxv1.RegisterTabPayloadRequest {
	stamped := proto.CloneOf(req)
	payload := stamped.GetPayload().GetComputer()
	payload.WorkerId = svc.WorkerID
	payload.OwnerTabId, payload.Place = "", ""
	if !caller.IsDirectAccount() {
		payload.OwnerTabId = caller.SourceTabID
	}
	if payload.GetBoundAgentId() == "" && caller.IsLocalIPC() && caller.RelayWorkerID == "" &&
		caller.SourceTabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
		payload.BoundAgentId = caller.SourceTabID
	}
	if payload.GetMode() == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_UNSPECIFIED {
		payload.Mode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
	}
	return stamped
}

// admitComputerRecordingStart runs start, which begins a recording, while nothing closes
// the tab. The manager calls it for each recording that somebody starts.
func (svc *Service) admitComputerRecordingStart(ctx context.Context, tabID string, start func() error) error {
	defer svc.computerTabs.lock(tabID)()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if svc.computerTabs.isClosing(tabID) {
		return errComputerClosing
	}
	return start()
}

// listOpenComputerRows returns the COMPUTER tabs of a user in active workspaces, the
// newest one first.
func (svc *Service) listOpenComputerRows(ctx context.Context, userID userid.UserID) ([]computerRow, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, nil
	}
	rows, err := svc.Queries.ListWorkerTabPayloadsByUserAndType(ctx, db.ListWorkerTabPayloadsByUserAndTypeParams{
		UserID: owner, TabType: int64(leapmuxv1.TabType_TAB_TYPE_COMPUTER),
	})
	if err != nil {
		return nil, err
	}
	open := make([]computerRow, 0, len(rows))
	for _, row := range rows {
		if row.WorkspaceArchived {
			continue
		}
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			slog.Warn("computer: skip an unreadable tab row", "tab_id", row.TabID, "error", err)
			continue
		}
		open = append(open, computerRow{row: row, payload: payload.GetComputer()})
	}
	return open, nil
}

// computerTabStateOf is the state of the live session of a tab. A tab without one has
// the status OFFLINE and the generation 0, and its next use starts a session.
func (svc *Service) computerTabStateOf(tab computerRow) *leapmuxv1.ComputerState {
	if state := svc.Computer.SessionState(tab.row.TabID); state != nil {
		return state
	}
	return &leapmuxv1.ComputerState{
		TabId:             tab.row.TabID,
		Mode:              tab.payload.GetMode(),
		Status:            leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_OFFLINE,
		Controller:        computer.IdleController(tab.payload.GetMode()),
		ActiveDisplayId:   tab.payload.GetDisplayId(),
		BoundAgentId:      tab.payload.GetBoundAgentId(),
		EffectivePolicy:   svc.Computer.EffectivePolicy(),
		LocalOptInCeiling: svc.Computer.LocalOptInCeiling(),
	}
}

// checkComputerBinding checks the agent that a Computer tab gets, inside the
// transaction that writes the binding. The agent must run on this Worker, because only
// this Worker checks the control of its actions.
func (svc *Service) checkComputerBinding(ctx context.Context, q *db.Queries, userID userid.UserID, agentID string) error {
	if agentID == "" {
		return nil
	}
	refuse := func(code codes.Code, format string, args ...any) error {
		return computerRefusal(code, noComputerReason, fmt.Sprintf(format, args...))
	}
	if !tabcreation.ValidTabID(agentID) {
		return refuse(codes.InvalidArgument, "bound_agent_id is not a valid tab id")
	}
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return refuse(codes.PermissionDenied, "invalid owner")
	}
	if registered := svc.RegisteredBy(); !registered.IsZero() && !registered.Matches(owner) {
		return refuse(codes.PermissionDenied, "caller does not own this Worker")
	}
	binding, agentRow, err := svc.readAgentBinding(ctx, q, userID, agentID)
	if err != nil {
		return err
	}
	switch binding {
	case agentElsewhere:
		return refuse(codes.NotFound, "agent %s not found", agentID)
	case agentInFailover:
		return refuse(codes.FailedPrecondition, "another agent replaces agent %s now; bind the new agent when the failover ends", agentID)
	case agentClosed:
		return refuse(codes.FailedPrecondition, "agent %s is closed", agentID)
	case agentClosing:
		return refuse(codes.FailedPrecondition, "agent %s is not active", agentID)
	case agentBindable:
	}
	if agentRow.WorkspaceArchived {
		return refuse(codes.FailedPrecondition, "agent %s belongs to an archived workspace", agentID)
	}
	rootID := agentID
	if agentRow.ParentAgentID.Valid {
		if root, err := q.GetRootAgentID(ctx, agentID); err == nil && root != "" {
			rootID = root
		}
	}
	creation, err := q.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: svc.WorkerID, TabID: rootID})
	if errors.Is(err, sql.ErrNoRows) {
		return refuse(codes.PermissionDenied, "agent %s is not owned by caller on this Worker", agentID)
	}
	if err != nil {
		return err
	}
	if creation.TabType != int64(leapmuxv1.TabType_TAB_TYPE_AGENT) || creation.TeardownPending ||
		creation.State == creationCanceled || creation.State == creationCancelRequested || creation.State == creationRejected {
		return refuse(codes.FailedPrecondition, "agent %s is not active", agentID)
	}
	return nil
}

// checkComputerOwner checks the tab that opens a Computer tab, inside the transaction
// that writes the owner. The owner can be a terminal, or an agent of another Worker.
func (svc *Service) checkComputerOwner(ctx context.Context, q *db.Queries, userID userid.UserID, ownerTabID string) error {
	if ownerTabID == "" {
		return nil
	}
	binding, _, err := svc.readAgentBinding(ctx, q, userID, ownerTabID)
	if err != nil {
		return err
	}
	switch binding {
	case agentInFailover, agentClosed, agentClosing:
		return computerRefusal(codes.FailedPrecondition, noComputerReason, "the agent that opens this Computer tab is closing, or another agent replaces it")
	case agentBindable, agentElsewhere:
	}
	return nil
}

// RebindComputerTab binds a Computer tab to another agent, or to none with "", and ends the
// control of the previous one. The write of the row commits before the live session changes,
// so a failed write never leaves the new binding in memory. A binding to the present agent
// changes nothing.
func (svc *Service) RebindComputerTab(ctx context.Context, caller channel.Caller, tabID, agentID string) (*leapmuxv1.ComputerState, error) {
	userID := caller.UserID
	defer svc.computerTabs.lock(tabID)()
	stored, _, err := svc.readUsableComputerRowLocked(ctx, userID, tabID)
	if err != nil {
		return nil, err
	}
	rebound := stored.payload.GetBoundAgentId() != agentID
	if rebound {
		if err := svc.checkComputerUser(caller, tabID); err != nil {
			return nil, err
		}
	}
	payload, err := svc.changeComputerPayloadLocked(ctx, userID, tabID, func(q *db.Queries, payload *leapmuxv1.ComputerTabPayload) (bool, error) {
		if err := svc.checkComputerBinding(ctx, q, userID, agentID); err != nil {
			return false, err
		}
		payload.BoundAgentId = agentID
		return rebound, nil
	})
	if err != nil {
		return nil, err
	}
	if !rebound {
		return svc.computerTabStateOf(stored), nil
	}

	state := svc.Computer.ChangeAgent(ctx, computerActor(caller), tabID, agentID)
	if svc.TabPayloads != nil {
		svc.TabPayloads.publishRegistered(userID, tabID, payload)
	}
	if state == nil {
		// No session runs, so only the row knows the mode and the display.
		return svc.computerTabStateOf(computerRow{row: stored.row, payload: payload.GetComputer()}), nil
	}
	return state, nil
}

// computerUse returns what somebody does in the session of a tab.
func (svc *Service) computerUse(tabID string) computer.SessionUse {
	if svc.Computer == nil {
		return computer.SessionUse{}
	}
	return svc.Computer.SessionUse(tabID)
}

// checkComputerUser refuses a request of an agent that would end what the user does in
// the tab. It also refuses a terminal tab of the user, because an agent can type into it.
// A caller that acts on the result holds the tab's lock, because a change of control and
// the start of a recording take it also.
func (svc *Service) checkComputerUser(caller channel.Caller, tabID string) error {
	if caller.IsDirectAccount() {
		return nil
	}
	var doing string
	switch use := svc.computerUse(tabID); {
	case use.PrivateEntry:
		doing = userInPrivateEntry
	case use.UserControls:
		doing = userControlsComputer
	case use.RecordedByUser:
		doing = "The user records this Computer tab."
	default:
		return nil
	}
	return computerRefusal(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD,
		doing+" Only the user can close the tab or change its agent now.")
}

const (
	userInPrivateEntry   = "The user is in Private Entry in this Computer tab."
	userControlsComputer = "The user controls this Computer tab."
	// computerRecords says also how to keep the recording. No command makes an artifact of it.
	computerRecords = "This Computer tab records, and the close deletes the recording. To keep it, run `leapmux computer record stop`. " +
		`A user can then save it as an artifact under "Activity & Recordings" of the tab.`
)

// computerCloseRefusal returns why the close of a tab needs force, or "". The control of
// the agent that closes the tab is no reason. checkComputerUser comes before it.
func (svc *Service) computerCloseRefusal(caller channel.Caller, tabID string) string {
	use, byAgent := svc.computerUse(tabID), len(caller.Agents) > 0
	controlOfAgent := ""
	switch {
	case use.ControllingAgentID == "" || (byAgent && caller.Agents[0].ID == use.ControllingAgentID):
	case byAgent:
		controlOfAgent = "Another agent controls this Computer tab."
	default:
		controlOfAgent = "An agent controls this Computer tab."
	}
	switch {
	case controlOfAgent != "" && !caller.IsDirectAccount():
		return controlOfAgent // Such a caller cannot stop the recording of this agent.
	case use.Recording:
		return computerRecords
	case use.PrivateEntry:
		return userInPrivateEntry
	case use.UserControls:
		return userControlsComputer
	}
	return controlOfAgent
}
