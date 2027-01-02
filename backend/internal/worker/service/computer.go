package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/permissions"
	"github.com/leapmux/leapmux/util/procutil"
)

const (
	msgComputerUserOnly       = "only a signed-in human user may control Computer Use handback, input, picker, or Private Entry"
	msgComputerPolicyUserOnly = "only a signed-in human user may update Computer Use policy"
	msgComputerUnavailable    = "Computer Use is unavailable on this Worker"
)

// registerComputerHandlers wires all 18 WorkerComputerService RPCs.
// SendComputerInput, SetComputerControl, SetComputerPicker, and SetComputerPolicy
// are registered via registerUserOnly (and enforce direct-account human control);
// ActOnComputer, HandOffComputer, SetComputerRecording, BindComputerTab, CheckComputerClose,
// and read RPCs are registered via registerOwnerGuarded.
func registerComputerHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, dispatchPlain, svc.handleGetComputerAvailability)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, dispatchPlain, svc.handleListComputerSessions)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, dispatchTracked, svc.handleWatchComputer)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, dispatchTracked, svc.handleInspectComputer)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure, dispatchTracked, svc.handleHitTestComputerElement)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, dispatchTracked, svc.handleWaitForComputer)
	registerUserOnly(o, leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, dispatchPlain, svc.handleSendComputerInput)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, dispatchTracked, svc.handleActOnComputer)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, dispatchTracked, svc.handleHandOffComputer)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, dispatchTracked, svc.handleSetComputerRecording)
	registerUserOnly(o, leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, dispatchTracked, svc.handleSetComputerControl)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, dispatchTracked, svc.handleBindComputerTab)
	registerUserOnly(o, leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure, dispatchPlain, svc.handleSetComputerPicker)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceListComputerRecordingsProcedure, dispatchPlain, svc.handleListComputerRecordings)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceReadComputerRecordingProcedure, dispatchTracked, svc.handleReadComputerRecording)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, dispatchPlain, svc.handleListComputerAuditLog)
	registerUserOnly(o, leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure, dispatchTracked, svc.handleSetComputerPolicy)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, dispatchTracked, svc.handleCheckComputerClose)
}

// StartComputerManager creates the manager of Computer Use with cfg. The service adds its
// database, its clock, and each hook, so every manager of a service has them.
func (svc *Service) StartComputerManager(cfg computer.ManagerConfig) error {
	cfg.LinuxInputSetup = func(dir string) *leapmuxv1.LinuxInputSetup {
		guide, _ := permissions.LinuxInput(dir)
		return guide
	}
	cfg.Queries, cfg.Clock = svc.Queries, svc.Clock
	cfg.AdmitRecordingStart = svc.admitComputerRecordingStart
	cfg.OnHandoff, cfg.OnHandoffEnded = svc.computerHandoffRequested, svc.computerHandoffEnded
	cfg.OnDisplay = svc.computerDisplayShown
	cfg.OnUse = svc.WakeLock.RecordActivity // The machine stays awake while somebody uses a desktop.
	manager, err := computer.NewManager(cfg)
	if err != nil {
		return err
	}
	svc.Computer = manager
	return nil
}

// computerRPCError gives an error of a Computer call its status code, domain and reason,
// for the reply of the RPC and for a publication that captures the desktop.
func computerRPCError(err error) *rpcStatusError {
	if status, ok := errors.AsType[*rpcStatusError](err); ok {
		return status
	}
	status := &rpcStatusError{domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, message: err.Error(), cause: err}
	var (
		refusal      *computer.DomainError
		argument     *mediarecord.ArgumentError
		notFound     *mediarecord.NotFoundError
		unavailable  *mediarecord.UnavailableError
		precondition *mediarecord.FailedPreconditionError
	)
	switch {
	case errors.As(err, &refusal):
		status.code, status.reason = refusal.Code, refusal.Reason
	case errors.As(err, &argument):
		status.code = codes.InvalidArgument
	case errors.As(err, &notFound):
		status.code = codes.NotFound
	case errors.As(err, &unavailable):
		status.code, status.reason = codes.Unavailable, computerUnavailable
	case errors.As(err, &precondition):
		status.code = codes.FailedPrecondition
	case errors.Is(err, context.Canceled):
		status.code, status.message = codes.Canceled, "computer request cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		status.code, status.message = codes.DeadlineExceeded, "computer request timed out"
	default:
		slog.Error("computer: a request failed", "error", err)
		status.code, status.message = codes.Internal, "computer request failed"
	}
	return status
}

func sendComputerError(sender channel.ResponseWriter, err error) {
	status := computerRPCError(err)
	_ = sender.SendErrorWithDetails(int32(status.code), status.message, status.domain, status.reason)
}

func requireComputerUser(caller channel.Caller, sender channel.ResponseWriter, refusal string) bool {
	if !caller.IsDirectAccount() {
		sendPermissionDenied(sender, refusal)
		return false
	}
	return true
}

// serveComputerTab answers one call that uses the session of a tab.
func serveComputerTab[R proto.Message](
	ctx context.Context, svc *Service, caller channel.Caller, tabID string, sender channel.ResponseWriter,
	run func(call *computerCall) (R, error),
) {
	call, err := svc.resolveComputerCall(ctx, caller, tabID)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	defer call.release()
	response, err := run(call)
	call.respond(sender, response, err)
}

func (svc *Service) handleGetComputerAvailability(ctx context.Context, _ channel.Caller, _ *leapmuxv1.GetComputerAvailabilityRequest, sender channel.ResponseWriter) {
	if svc.Computer == nil {
		sendProtoResponse(sender, &leapmuxv1.ComputerAvailability{
			EffectivePolicy:   leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
			LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
			Diagnostics:       []string{msgComputerUnavailable},
		})
		return
	}
	sendProtoResponse(sender, svc.Computer.Availability(ctx))
}

func (svc *Service) handleListComputerSessions(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListComputerSessionsRequest, sender channel.ResponseWriter) {
	if svc.Computer == nil {
		sendProtoResponse(sender, &leapmuxv1.ListComputerSessionsResponse{})
		return
	}
	if req.TabId != nil {
		tab, err := svc.selectComputerTab(ctx, caller, req.GetTabId())
		if err != nil {
			sendComputerError(sender, err)
			return
		}
		sendProtoResponse(sender, svc.computerSessionList(tab))
		return
	}
	tabs, err := svc.listOpenComputerRows(ctx, caller.UserID)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, svc.computerSessionList(tabs...))
}

func (svc *Service) computerSessionList(tabs ...computerRow) *leapmuxv1.ListComputerSessionsResponse {
	resp := &leapmuxv1.ListComputerSessionsResponse{}
	for _, tab := range tabs {
		resp.Sessions = append(resp.Sessions, svc.computerTabStateOf(tab))
		if svc.Computer.HasRecordings(tab.row.TabID) {
			resp.RecordedTabIds = append(resp.RecordedTabIds, tab.row.TabID)
		}
	}
	return resp
}

// selectComputerTab returns the requested tab. An empty ID selects the newest one that
// the calling tab opened or that is bound to it.
func (svc *Service) selectComputerTab(ctx context.Context, caller channel.Caller, tabID string) (computerRow, error) {
	if tabID != "" {
		tab, found, err := svc.readComputerRow(ctx, caller.UserID, tabID)
		switch {
		case err != nil:
			return computerRow{}, err
		case !found:
			return computerRow{}, computerNotFound(tabID)
		case tab.row.WorkspaceArchived:
			return computerRow{}, errComputerArchived
		}
		return tab, nil
	}
	if caller.IsDirectAccount() {
		return computerRow{}, computerRefusal(codes.InvalidArgument, noComputerReason, "tab_id must not be empty")
	}
	tabs, err := svc.listOpenComputerRows(ctx, caller.UserID)
	if err != nil {
		return computerRow{}, err
	}
	for _, tab := range tabs {
		if tab.belongsTo(caller.SourceTabID) {
			return tab, nil
		}
	}
	return computerRow{}, errNoDefaultComputer
}

func (svc *Service) handleInspectComputer(ctx context.Context, caller channel.Caller, req *leapmuxv1.InspectComputerRequest, sender channel.ResponseWriter) {
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.InspectComputerResponse, error) {
		resp, err := svc.Computer.Inspect(call.ctx, req, readingAgent(caller))
		svc.attributeComputerWindows(call.ctx, resp.GetWindows().GetWindows())
		return resp, err
	})
}

// attributeComputerWindows adds to each window the agent whose process tree holds it.
func (svc *Service) attributeComputerWindows(ctx context.Context, windows []*leapmuxv1.ComputerWindow) {
	if len(windows) == 0 || svc.Agents == nil {
		return
	}
	agentRoots := svc.Agents.RootPIDs()
	if len(agentRoots) == 0 {
		return
	}
	pt, err := procutil.SnapshotProcessTable(ctx)
	if err != nil || pt == nil {
		return
	}
	ppidByPID := parentPIDMap(pt)
	tabRoots := buildTabRootOwners(agentRoots, nil)
	for _, window := range windows {
		if window.GetPid() > 0 {
			window.AttributedAgentId = findNearestTabOwner(ppidByPID, int(window.GetPid()), tabRoots).agentID
		}
	}
}

func (svc *Service) handleHitTestComputerElement(ctx context.Context, caller channel.Caller, req *leapmuxv1.HitTestComputerElementRequest, sender channel.ResponseWriter) {
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.HitTestComputerElementResponse, error) {
		return svc.Computer.HitTest(call.ctx, req)
	})
}

func (svc *Service) handleSendComputerInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.SendComputerInputRequest, sender channel.ResponseWriter) {
	if !requireComputerUser(caller, sender, msgComputerUserOnly) {
		return
	}
	call, err := svc.resolveComputerInput(ctx, caller, req.GetTabId())
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	defer call.release()
	resp, err := svc.Computer.SendViewerInput(call.ctx, caller.UserID.String(), req)
	call.respond(sender, resp, err)
}

func (svc *Service) handleActOnComputer(ctx context.Context, caller channel.Caller, req *leapmuxv1.ActOnComputerRequest, sender channel.ResponseWriter) {
	actor := computerActor(caller)
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.ActOnComputerResponse, error) {
		return svc.Computer.Act(call.ctx, actor.Kind, actor.ID, req)
	})
}

func (svc *Service) handleHandOffComputer(ctx context.Context, caller channel.Caller, req *leapmuxv1.HandOffComputerRequest, sender channel.ResponseWriter) {
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.ComputerState, error) {
		return svc.Computer.HandOff(call.ctx, computerActor(caller), req)
	})
}

func (svc *Service) handleSetComputerRecording(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetComputerRecordingRequest, sender channel.ResponseWriter) {
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.ComputerState, error) {
		return svc.Computer.SetRecording(call.ctx, computerActor(caller), req)
	})
}

// handleSetComputerControl holds the tab's lock until the change is complete, because a
// close reads the state of the session under the same lock.
func (svc *Service) handleSetComputerControl(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetComputerControlRequest, sender channel.ResponseWriter) {
	if !requireComputerUser(caller, sender, msgComputerUserOnly) {
		return
	}
	defer svc.computerTabs.lock(req.GetTabId())()
	call, err := svc.resolveComputerCallLocked(ctx, caller, req.GetTabId())
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	defer call.release()
	state, err := svc.Computer.SetControl(call.ctx, caller.UserID.String(), req)
	call.respond(sender, state, err)
}

func (svc *Service) handleBindComputerTab(ctx context.Context, caller channel.Caller, req *leapmuxv1.BindComputerTabRequest, sender channel.ResponseWriter) {
	if !caller.IsDirectAccount() && caller.SourceTabID == "" {
		sendPermissionDenied(sender, "delegated agent actor identity is required")
		return
	}
	state, err := svc.RebindComputerTab(ctx, caller, req.GetTabId(), req.GetBoundAgentId())
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, state)
}

func (svc *Service) handleSetComputerPicker(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetComputerPickerRequest, sender channel.ResponseWriter) {
	if !requireComputerUser(caller, sender, msgComputerUserOnly) {
		return
	}
	serveComputerTab(ctx, svc, caller, req.GetTabId(), sender, func(call *computerCall) (*leapmuxv1.ComputerState, error) {
		return svc.Computer.SetPicker(call.ctx, req)
	})
}

// checkComputerRecordingTab checks a read of the recordings of a tab. The recordings are
// on the disk, so the read needs no session, and an archived workspace permits it. The
// store also holds the recordings of BROWSER tabs, so the tab must be a COMPUTER tab of
// the caller.
func (svc *Service) checkComputerRecordingTab(ctx context.Context, caller channel.Caller, tabID string) error {
	if !tabcreation.ValidTabID(tabID) {
		return computerRefusal(codes.InvalidArgument, noComputerReason, "invalid tab_id")
	}
	_, found, err := svc.readComputerRow(ctx, caller.UserID, tabID)
	switch {
	case err != nil:
		return err
	case !found:
		return computerNotFound(tabID)
	case svc.Computer == nil:
		return errComputerUnavailable
	}
	return nil
}

func (svc *Service) handleListComputerRecordings(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListComputerRecordingsRequest, sender channel.ResponseWriter) {
	if err := svc.checkComputerRecordingTab(ctx, caller, req.GetTabId()); err != nil {
		sendComputerError(sender, err)
		return
	}
	recordings, err := svc.Computer.Recordings(req.GetTabId())
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListComputerRecordingsResponse{Recordings: recordings})
}

func (svc *Service) handleReadComputerRecording(ctx context.Context, caller channel.Caller, req *leapmuxv1.ReadComputerRecordingRequest, sender channel.ResponseWriter) {
	if err := svc.checkComputerRecordingTab(ctx, caller, req.GetTabId()); err != nil {
		sendComputerError(sender, err)
		return
	}
	resp, err := svc.Computer.ReadRecording(ctx, req)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, resp)
}

// handleListComputerAuditLog checks only the form of the tab. A request without a tab lists
// every entry, and the log of a closed tab stays readable.
func (svc *Service) handleListComputerAuditLog(ctx context.Context, _ channel.Caller, req *leapmuxv1.ListComputerAuditLogRequest, sender channel.ResponseWriter) {
	if req.TabId != nil && !tabcreation.ValidTabID(req.GetTabId()) {
		sendComputerError(sender, computerRefusal(codes.InvalidArgument, noComputerReason, "invalid tab_id"))
		return
	}
	if svc.Computer == nil {
		sendProtoResponse(sender, &leapmuxv1.ListComputerAuditLogResponse{})
		return
	}
	entries, err := svc.Computer.ListAuditLog(ctx, req.GetLimit(), req.GetBeforeSeq(), req.TabId)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListComputerAuditLogResponse{Entries: entries})
}

func (svc *Service) handleSetComputerPolicy(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetComputerPolicyRequest, sender channel.ResponseWriter) {
	if !requireComputerUser(caller, sender, msgComputerPolicyUserOnly) {
		return
	}
	if svc.Computer == nil {
		sendComputerError(sender, errComputerUnavailable)
		return
	}
	avail, err := svc.Computer.SetRemotePolicy(ctx, caller.UserID.String(), req)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	sendProtoResponse(sender, avail)
}

// handleCheckComputerClose answers a client that wants to close tabs. It lists each tab whose
// close needs force, with the reason. An agent never ends a use of the user. The client asks
// before the Hub removes the tab. After that, the close always ends the session, also when a
// use began meanwhile.
func (svc *Service) handleCheckComputerClose(ctx context.Context, caller channel.Caller, req *leapmuxv1.CheckComputerCloseRequest, sender channel.ResponseWriter) {
	resp := &leapmuxv1.CheckComputerCloseResponse{}
	var reasons []string
	for _, tabID := range slices.Compact(slices.Sorted(slices.Values(req.GetTabIds()))) {
		row, found, err := svc.readComputerRow(ctx, caller.UserID, tabID)
		if err != nil {
			sendComputerError(sender, err)
			return
		}
		if !found {
			continue
		}
		if refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_COMPUTER_WRITE, row.row.WorkspaceArchived, "computer tab") {
			return
		}
		if err := svc.checkComputerUser(caller, tabID); err != nil {
			// An error, because the client offers a forced close for an active tab. The request
			// can list many tabs, so the message says which one.
			sendComputerError(sender, fmt.Errorf("%w Tab: %s", err, tabID))
			return
		}
		if req.GetForce() {
			continue
		}
		if reason := svc.computerCloseRefusal(caller, tabID); reason != "" {
			resp.ActiveTabIds = append(resp.ActiveTabIds, tabID)
			reasons = append(reasons, reason+" Tab: "+tabID)
		}
	}
	resp.RefusalReason = strings.Join(reasons, "; ")
	sendProtoResponse(sender, resp)
}

// --- Artifact Computer Capture & Provenance helpers ---

func (svc *Service) parseOptionalComputerProvenance(caller channel.Caller, prov *leapmuxv1.ArtifactComputerProvenance) (*leapmuxv1.ArtifactProvenance, error) {
	if prov == nil {
		return nil, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_COMPUTER_READ) {
		return nil, &rpcStatusError{
			code:    codes.PermissionDenied,
			message: "attaching computer provenance needs the computer:read permission",
			domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
		}
	}
	if captureKindToken(prov.GetCaptureKind()) == "" {
		return nil, artifactInvalid("computer_provenance requires a valid capture_kind")
	}
	if !tabcreation.ValidTabID(prov.GetTabId()) {
		return nil, artifactInvalid("computer_provenance requires a valid tab_id")
	}
	capturedAt := prov.GetCapturedAtUnixMs()
	if capturedAt <= 0 {
		capturedAt = svc.Clock.Now().UnixMilli()
	}
	return buildComputerProvenance(computerProvenanceSpec{
		captureKind:      prov.GetCaptureKind(),
		tabID:            prov.GetTabId(),
		displayID:        prov.GetDisplayId(),
		appName:          prov.GetAppName(),
		windowTitle:      prov.GetWindowTitle(),
		elementLabel:     prov.GetElementLabel(),
		capturedAtUnixMs: capturedAt,
		imageWidth:       prov.GetImageWidth(),
		imageHeight:      prov.GetImageHeight(),
	}), nil
}

// checkStatedComputerProvenance checks what a publisher states about a picture that the
// Worker did not capture itself: the tab must belong to the publisher.
//
// It runs after the lookup of the publication's receipt, because a repeated request
// returns its artifact also when the tab closed meanwhile.
func (svc *Service) checkStatedComputerProvenance(ctx context.Context, caller channel.Caller, stated *leapmuxv1.ArtifactComputerProvenance) error {
	_, found, err := svc.readComputerRow(ctx, caller.UserID, stated.GetTabId())
	if err != nil {
		return err
	}
	if !found {
		return computerRPCError(computerNotFound(stated.GetTabId()))
	}
	return nil
}

// checkComputerCaptureRequest checks what only a computer_capture has: its permission, its
// source and the kind of the artifact.
func checkComputerCaptureRequest(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) error {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_COMPUTER_READ) {
		return &rpcStatusError{
			code:    codes.PermissionDenied,
			message: "publishing a computer capture needs the computer:read permission",
			domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
		}
	}
	capture := req.GetComputerCapture()
	if !tabcreation.ValidTabID(capture.GetTabId()) {
		return artifactInvalid("computer_capture requires a valid tab_id")
	}
	if capture.GetCapture() == nil {
		return artifactInvalid("computer_capture requires one capture target")
	}
	expected, label := computerCaptureKind(capture)
	return requireCaptureKind(req.GetKind(), expected, label)
}

// computerCaptureKind returns the kind of the artifact that a capture becomes, and how an
// error describes the capture.
func computerCaptureKind(capture *leapmuxv1.ArtifactComputerCapture) (leapmuxv1.ArtifactKind, string) {
	if capture.GetRecordingClip() != nil {
		return leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, "computer recording clip capture"
	}
	return leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "computer picture capture"
}

// computerCapture holds the use of the tab whose content a publication stores.
type computerCapture struct {
	call *computerCall
	// permitted reports whether the content may still leave this Worker.
	permitted func() error
}

// check runs directly before the publication commits. An archive, a close, Private Entry or
// a pause can begin after the capture.
func (c *computerCapture) check() error {
	if err := c.call.outcome(nil); err != nil {
		return computerRPCError(err)
	}
	if err := c.permitted(); err != nil {
		return computerRPCError(err)
	}
	return nil
}

// openComputerCapture registers the use of the tab. A screenshot needs the session. A
// recording is on the disk, so its capture starts no session.
func (svc *Service) openComputerCapture(ctx context.Context, caller channel.Caller, capture *leapmuxv1.ArtifactComputerCapture) (*computerCapture, error) {
	tabID := capture.GetTabId()
	defer svc.computerTabs.lock(tabID)()
	switch capture.GetCapture().(type) {
	case *leapmuxv1.ArtifactComputerCapture_RecordingFrame, *leapmuxv1.ArtifactComputerCapture_RecordingClip:
		call, _, err := svc.openComputerCallLocked(ctx, caller, tabID)
		if err != nil {
			return nil, err
		}
		return &computerCapture{call: call, permitted: func() error {
			if svc.Computer.EffectivePolicy() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
				return errComputerDisabled
			}
			return nil
		}}, nil
	default:
		call, err := svc.resolveComputerCallLocked(ctx, caller, tabID)
		if err != nil {
			return nil, err
		}
		state, err := svc.Computer.AdmitInspection(tabID, 0)
		if err != nil {
			call.release()
			return nil, err
		}
		return &computerCapture{call: call, permitted: func() error {
			// The content belongs to this generation. A pause ends it.
			_, err := svc.Computer.AdmitInspection(tabID, state.GetSessionGeneration())
			return err
		}}, nil
	}
}

// resolveComputerCapture reads the content that a publication captures. The caller
// releases the capture after the commit, and calls its check before it.
func (svc *Service) resolveComputerCapture(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.PublishArtifactRequest,
	in artifactPublicationInput,
) (artifactPublicationInput, *computerCapture, error) {
	capture, err := svc.openComputerCapture(ctx, caller, req.GetComputerCapture())
	if err != nil {
		return in, nil, computerRPCError(err)
	}
	in, err = svc.readComputerCapture(capture.call, req.GetComputerCapture(), in)
	if err := capture.call.outcome(err); err != nil {
		capture.call.release()
		if _, invalid := errors.AsType[*artifact.InputError](err); invalid {
			return in, nil, err
		}
		return in, nil, computerRPCError(err)
	}
	return in, capture, nil
}

func (svc *Service) readComputerCapture(call *computerCall, capture *leapmuxv1.ArtifactComputerCapture, in artifactPublicationInput) (artifactPublicationInput, error) {
	var (
		data      []byte
		mediaType string
		fileName  string
	)
	spec := computerProvenanceSpec{tabID: call.tabID, capturedAtUnixMs: svc.Clock.Now().UnixMilli()}

	switch target := capture.GetCapture().(type) {
	case *leapmuxv1.ArtifactComputerCapture_Screenshot:
		mediaType = "image/png"
		fileName = "computer-screenshot.png"
		if target.Screenshot.GetFormat() == leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG {
			mediaType = "image/jpeg"
			fileName = "computer-screenshot.jpg"
		}
		resp, err := svc.Computer.Inspect(call.ctx, &leapmuxv1.InspectComputerRequest{
			TabId: call.tabID,
			Query: &leapmuxv1.InspectComputerRequest_Screenshot{Screenshot: target.Screenshot},
		}, "") // The picture goes into the artifact.
		if err != nil {
			return in, err
		}
		data = resp.GetScreenshot().GetImage()
		spec.captureKind = leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT
		spec.displayID = cmp.Or(target.Screenshot.GetDisplayId(), svc.Computer.SessionState(call.tabID).GetActiveDisplayId())

	case *leapmuxv1.ArtifactComputerCapture_RecordingFrame:
		still, err := svc.Computer.ReadRecordingFrame(call.ctx, call.tabID, target.RecordingFrame)
		if err != nil {
			return in, err
		}
		data = still.GetImage()
		mediaType = still.GetMediaType()
		fileName = "computer-recording-frame.jpg"
		if mediaType == "image/png" {
			fileName = "computer-recording-frame.png"
		}
		spec.captureKind = leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_RECORDING_FRAME
		spec.capturedAtUnixMs = cmp.Or(still.GetTimeUnixMs(), spec.capturedAtUnixMs)

	case *leapmuxv1.ArtifactComputerCapture_RecordingClip:
		q := target.RecordingClip
		clip, recordingStart, err := svc.Computer.ExtractRecordingClip(call.tabID, q.GetRecordingId(), q.GetStartOffsetMs(), q.GetEndOffsetMs(), mediarecord.MaxClipBytes)
		if err != nil {
			return in, err
		}
		data = clip
		mediaType = "video/mp4"
		fileName = "computer-recording-clip.mp4"
		spec.captureKind = leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_RECORDING_CLIP
		spec.capturedAtUnixMs = recordingStart + q.GetStartOffsetMs()

	default:
		return in, artifactInvalid("unsupported computer_capture variant")
	}

	if len(data) == 0 || len(data) > contracts.MaxArtifactSourceBytes {
		return in, artifactInvalid("captured computer artifact is empty or exceeds size limit")
	}
	spec.imageWidth, spec.imageHeight = decodeImageDimensions(data)
	in.source = data
	in.kind, _ = computerCaptureKind(capture)
	in.mediaType = cmp.Or(in.mediaType, mediaType)
	in.fileName = cmp.Or(in.fileName, fileName)
	in.title = cmp.Or(in.title, fileName)
	in.provenance = buildComputerProvenance(spec)
	return in, nil
}

type computerProvenanceSpec struct {
	captureKind      leapmuxv1.ArtifactComputerCaptureKind
	tabID            string
	displayID        string
	appName          string
	windowTitle      string
	elementLabel     string
	capturedAtUnixMs int64
	imageWidth       int32
	imageHeight      int32
}

func buildComputerProvenance(spec computerProvenanceSpec) *leapmuxv1.ArtifactProvenance {
	return &leapmuxv1.ArtifactProvenance{
		Source: &leapmuxv1.ArtifactProvenance_Computer{
			Computer: &leapmuxv1.ArtifactComputerProvenance{
				CaptureKind:      spec.captureKind,
				TabId:            truncateUTF8Runes(stripNUL(spec.tabID), contracts.MaxArtifactProvenanceTabIdChars),
				DisplayId:        truncateUTF8Runes(stripNUL(spec.displayID), 64),
				AppName:          truncateUTF8Runes(stripNUL(spec.appName), 128),
				WindowTitle:      truncateUTF8Runes(stripNUL(spec.windowTitle), contracts.MaxArtifactProvenancePageTitleChars),
				ElementLabel:     truncateUTF8Runes(stripNUL(spec.elementLabel), contracts.MaxArtifactProvenanceElementLabelChars),
				CapturedAtUnixMs: max(int64(0), spec.capturedAtUnixMs),
				ImageWidth:       max(int32(0), spec.imageWidth),
				ImageHeight:      max(int32(0), spec.imageHeight),
			},
		},
	}
}
