package service

import (
	"context"
	"database/sql"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/protobuf/types/known/emptypb"
)

func (svc *Service) handleOpenNativeAgentTab(ctx context.Context, caller channel.Caller, request *leapmuxv1.OpenNativeAgentTabRequest, sender channel.ResponseWriter) {
	if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_WORKER_READ) ||
		refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE) {
		return
	}
	creation := request.GetCreation()
	if err := tabcreation.Validate(creation, leapmuxv1.TabType_TAB_TYPE_AGENT); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if svc.PlaceNativeAgentTab == nil || creation.GetPlacement().GetParentTabId() != "" {
		sendFailedPrecondition(sender, "The native transcript cannot use this placement")
		return
	}
	child, err := svc.Queries.GetAgentLifecycleMeta(ctx, creation.GetTabId())
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!child.ParentAgentID.Valid || child.ClosedAt.Valid)) {
		sendFailedPrecondition(sender, "The native transcript is unavailable")
		return
	}
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	rootID, err := svc.Queries.GetRootAgentID(ctx, child.ID)
	if err != nil {
		sendFailedPrecondition(sender, "The transcript's root agent is unavailable")
		return
	}
	root, err := svc.Queries.GetAgentLifecycleMeta(ctx, rootID)
	if err != nil || root.ParentAgentID.Valid || root.ClosedAt.Valid {
		sendFailedPrecondition(sender, "The transcript's root agent is unavailable")
		return
	}
	placement := &leapmuxv1.PlaceNativeAgentTabRequest{Creation: creation, RootAgentId: rootID}
	if caller.InitiatingWorkerID == "" {
		placement.InitiatingAuthority = &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}}
	} else {
		placement.InitiatingAuthority = &leapmuxv1.PlaceNativeAgentTabRequest_InitiatingWorkerId{InitiatingWorkerId: caller.InitiatingWorkerID}
	}
	result, err := svc.PlaceNativeAgentTab(ctx, placement)
	if err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	sendProtoResponse(sender, result)
}
