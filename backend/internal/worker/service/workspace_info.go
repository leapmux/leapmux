package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/validate"
)

// accountStoreRefreshTimeout is how long a call waits for the changes of the other machines. It
// then uses what this machine has.
const accountStoreRefreshTimeout = 2 * time.Second

func registerWorkspaceInfoHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, dispatchPlain, svc.handleListWorkspaceInfo)
	registerUserOnly(d, leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure, dispatchTracked, svc.handleSetWorkspaceTitle)
}

func (svc *Service) handleListWorkspaceInfo(ctx context.Context, _ channel.Caller, r *leapmuxv1.ListWorkspaceInfoRequest, sender channel.ResponseWriter) {
	if r.GetRefresh() {
		svc.refreshAccountStore(ctx)
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read the titles of the workspaces", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListWorkspaceInfoResponse{Level: view.Level(), Workspaces: workspaceInfoViews(view)})
}

// refreshAccountStore reads the changes of the other machines, for at most
// accountStoreRefreshTimeout.
func (svc *Service) refreshAccountStore(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, accountStoreRefreshTimeout)
	defer cancel()
	svc.AccountStore.Refresh(ctx)
}

// workspaceInfoViews returns every title that is not deleted, by the workspace ID. The first
// title of a workspace counts while it waits for the Hub, and so does each title that the Hub
// confirmed. Another title that waits does not count, because nobody knows its result.
func workspaceInfoViews(view accountstore.View) []*leapmuxv1.WorkspaceInfoView {
	views := map[string]*leapmuxv1.WorkspaceInfoView{}
	for _, v := range view.Objects(seal.WorkspaceObjectPrefix) {
		if !v.Object.GetDeleted() {
			views[v.Object.GetObjectId()] = workspaceInfoView(v, false)
		}
	}
	for _, change := range view.Waiting() {
		for _, v := range change.Versions {
			o := v.Object
			if strings.HasPrefix(o.GetObjectId(), seal.WorkspaceObjectPrefix) && !o.GetDeleted() && (change.Confirmed || !view.IsKnown(o.GetObjectId())) {
				views[o.GetObjectId()] = workspaceInfoView(v, !change.Confirmed)
			}
		}
	}
	out := make([]*leapmuxv1.WorkspaceInfoView, 0, len(views))
	for _, v := range views {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b *leapmuxv1.WorkspaceInfoView) int {
		return strings.Compare(a.GetWorkspaceId(), b.GetWorkspaceId())
	})
	return out
}

func workspaceInfoView(v accountstore.Version, waiting bool) *leapmuxv1.WorkspaceInfoView {
	view := &leapmuxv1.WorkspaceInfoView{
		WorkspaceId: strings.TrimPrefix(v.Object.GetObjectId(), seal.WorkspaceObjectPrefix), Revision: v.Object.GetRevision(),
		Info: v.Object.GetWorkspace(), Waiting: waiting, ChangeId: v.ChangeID,
	}
	if waiting {
		view.Revision = 0
	}
	return view
}

var (
	// errWorkspaceTitleChanged: the title has another version than the one that the caller saw.
	errWorkspaceTitleChanged = errors.New("another device renamed this workspace")
	// errAutomationWorkspace: the title is the name of an Automation. A new title would also drop
	// the two members of WorkspaceInfo that belong to the Automation.
	errAutomationWorkspace = errors.New("the workspace belongs to an Automation")
)

// workspaceInfoViewOf returns the non-deleted WorkspaceInfoView for one workspaceID, or nil,
// without scanning or sorting all workspaces in view.
func workspaceInfoViewOf(view accountstore.View, workspaceID string) *leapmuxv1.WorkspaceInfoView {
	objectID := seal.WorkspaceObjectPrefix + workspaceID
	var found *leapmuxv1.WorkspaceInfoView
	if v, ok := view.Object(objectID); ok && !v.Object.GetDeleted() {
		found = workspaceInfoView(v, false)
	}
	known := view.IsKnown(objectID)
	for _, change := range view.Waiting() {
		for _, v := range change.Versions {
			o := v.Object
			if o.GetObjectId() == objectID && !o.GetDeleted() && (change.Confirmed || !known) {
				found = workspaceInfoView(v, !change.Confirmed)
			}
		}
	}
	return found
}

// belongsToAutomation asks the same rule as the app, so a first title that waits for the Hub
// counts also.
func belongsToAutomation(view accountstore.View, workspaceID string) bool {
	return workspaceInfoViewOf(view, workspaceID).GetInfo().GetAutomationId() != ""
}

func (svc *Service) handleSetWorkspaceTitle(ctx context.Context, caller channel.Caller, r *leapmuxv1.SetWorkspaceTitleRequest, sender channel.ResponseWriter) {
	// The Hub refuses CreateWorkspace for the same callers. A terminal of the user counts
	// also, because its token reaches every process in it.
	if !caller.IsDirectAccount() {
		sendPermissionDenied(sender, msgRenameWorkspace)
		return
	}
	objectID := seal.WorkspaceObjectPrefix + r.GetWorkspaceId()
	if err := errors.Join(seal.ValidateObjectID(objectID), seal.ValidateChangeID(r.GetChangeId())); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	title, err := validate.SanitizeName(r.GetTitle())
	if err != nil {
		sendInvalidArgument(sender, "the title of a workspace: "+err.Error())
		return
	}
	build := func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
		if view.IsDeleted(objectID) {
			return nil, accountstore.ErrWorkspaceGone
		}
		if belongsToAutomation(view, r.GetWorkspaceId()) {
			return nil, errAutomationWorkspace
		}
		present, titled := view.Object(objectID)
		switch {
		case r.GetNewWorkspace() && titled:
			return nil, nil // Another device was faster, so its title counts.
		case !r.GetNewWorkspace() && !titled && view.WaitReason() != nil:
			return nil, view.WaitReason() // This machine cannot tell whether there is a title.
		}
		if expected := r.GetExpectedChangeId(); (expected != "" && expected != present.ChangeID) || (r.GetExpectedUntitled() && titled) {
			if reason := view.WaitReason(); reason != nil {
				return nil, reason // This machine cannot tell which of the two titles is the newer one.
			}
			return nil, errWorkspaceTitleChanged
		}
		if present.Object.GetWorkspace().GetTitle() == title {
			return nil, nil
		}
		return []*leapmuxv1.StoredObject{{
			ObjectId: objectID, ChangedBy: changedByUser(),
			Body: &leapmuxv1.StoredObject_Workspace{Workspace: &leapmuxv1.WorkspaceInfo{Title: title}},
		}}, nil
	}
	// The app can close directly after the call, and the title must still arrive.
	ctx = context.WithoutCancel(ctx)
	outcome, err := svc.AccountStore.Change(ctx, r.GetChangeId(), build)
	if errors.Is(err, errWorkspaceTitleChanged) {
		// The caller can have seen a title that this machine does not have yet.
		svc.refreshAccountStore(ctx)
		outcome, err = svc.AccountStore.Change(ctx, r.GetChangeId(), build)
	}
	if err != nil {
		sendAccountStoreError(sender, "set the title of a workspace", err)
		return
	}
	if len(outcome.Versions) > 0 && (len(outcome.Versions) > 1 || outcome.Versions[0].Object.GetObjectId() != objectID) {
		sendInvalidArgument(sender, "this change ID belongs to another change")
		return
	}
	// A repeated call can come after a change of another device, so the result of the first one
	// would show an old title.
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read the title of a workspace", err)
		return
	}
	titles := workspaceInfoViews(view)
	i := slices.IndexFunc(titles, func(v *leapmuxv1.WorkspaceInfoView) bool { return v.GetWorkspaceId() == r.GetWorkspaceId() })
	if i < 0 {
		sendAccountStoreError(sender, "read the title of a workspace", accountstore.ErrWorkspaceGone)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.SetWorkspaceTitleResponse{Workspace: titles[i], Level: view.Level()})
}

// sendAccountStoreError tells the user what a failed call of the account store means. what
// belongs to the log, for a failure of this machine.
func sendAccountStoreError(sender channel.ResponseWriter, what string, err error) {
	for _, known := range []struct {
		err  error
		code codes.Code
		text string
	}{
		{accountstore.ErrOffline, codes.Unavailable, "This change needs the connection to the Hub, and nothing is saved. Try again when the machine is online."},
		{accountstore.ErrNoOwner, codes.Unavailable, "This machine does not know its owner yet. Try again in a moment."},
		{accountstore.ErrWaitsForCopy, codes.FailedPrecondition, "This machine waits for a copy from another machine, so it cannot change this now."},
		{accountstore.ErrUnknownResult, codes.Unavailable, "LeapMux does not know yet whether this is saved. It tries again by itself."},
		{accountstore.ErrWorkspaceGone, codes.NotFound, "This workspace does not exist any more."},
		{accountstore.ErrConflict, codes.Aborted, "Another device changed the same thing at the same moment. Try again."},
		{accountstore.ErrTooLarge, codes.InvalidArgument, "This change is too large."},
		{errWorkspaceTitleChanged, codes.Aborted, "Another device renamed this workspace."},
		{errAutomationWorkspace, codes.FailedPrecondition, "This workspace belongs to an Automation. Rename the Automation."},
	} {
		if errors.Is(err, known.err) {
			_ = sender.SendError(int32(known.code), known.text)
			return
		}
	}
	slog.Error("the account store failed", "operation", what, "error", err)
	sendInternalError(sender, "failed to "+what)
}
