package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

func (svc *Service) handleGetAgentLaunchStatus(ctx context.Context, caller channel.Caller, request *leapmuxv1.GetAgentLaunchStatusRequest, sender channel.ResponseWriter) {
	if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_WORKER_READ) {
		return
	}
	id := request.GetAttemptedAgentId()
	if id == "" {
		sendInvalidArgument(sender, "the attempted agent ID is required")
		return
	}
	response, err := svc.agentLaunchStatus(ctx, caller.UserID.String(), id)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) agentLaunchStatus(ctx context.Context, owner, attemptedID string) (*leapmuxv1.GetAgentLaunchStatusResponse, error) {
	unknown := &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN}
	ownerID, ownerOK := userid.New(owner)
	if !ownerOK || !svc.RegisteredBy().MatchesUser(ownerID) || svc.WorkerID == "" {
		return unknown, nil
	}
	owner = ownerID.String()
	const agentType = leapmuxv1.TabType_TAB_TYPE_AGENT
	c := svc.creations
	key := creationKey{owner: owner, tabID: attemptedID}
	c.mu.Lock()
	flight := c.flights[key]
	admitted := flight != nil && flight.tabType == agentType && flight.workerID == svc.WorkerID
	c.mu.Unlock()
	pending := &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_PENDING}
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: svc.WorkerID, TabID: attemptedID})
	if errors.Is(err, sql.ErrNoRows) {
		if admitted {
			return pending, nil
		}
		return unknown, nil
	}
	if err != nil {
		return nil, err
	}
	if row.TabType != int64(agentType) {
		return unknown, nil
	}
	switch row.State {
	case creationPending, creationCancelRequested:
		return pending, nil
	case creationRejected:
		return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_REFUSED, FailureMessage: row.FailureMessage}, nil
	case creationPublished, creationCommitted, creationCanceled:
	default:
		return unknown, nil
	}
	publication := &leapmuxv1.TabPublication{}
	if err := proto.Unmarshal(row.PublicationPayload, publication); err != nil {
		return nil, err
	}
	if publication.GetTabType() != agentType || publication.GetCreation().GetTabId() != attemptedID {
		return unknown, nil
	}
	current, err := svc.ResolveTabPublication(ctx, publication)
	if err != nil {
		// The Hub deletes the receipt of a tab after the Worker finished its close,
		// so an absent receipt does not mean an unknown launch.
		return svc.finishedLaunchStatus(ctx, row)
	}
	if refused := current.GetReceipt().GetRejected(); refused != nil {
		return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_REFUSED, FailureMessage: refused.GetMessage()}, nil
	}
	placement := current.GetReceipt().GetPublished()
	ident := &leapmuxv1.TabIdent{TabType: agentType, TabId: attemptedID}
	if !proto.Equal(placement.GetTab(), ident) ||
		placement.GetParentTabId() != publication.GetCreation().GetPlacement().GetParentTabId() {
		return unknown, nil
	}
	if current.GetPresence() == leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED {
		return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_READY, Publication: placement}, nil
	}
	if svc.CheckTabRetirement != nil {
		proofs, err := svc.CheckTabRetirement(ctx, []*leapmuxv1.TabIdent{ident})
		if err == nil && slices.ContainsFunc(proofs, func(proof *leapmuxv1.TabIdent) bool { return proto.Equal(proof, ident) }) {
			return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_RETIRED, Publication: placement}, nil
		}
	}
	return unknown, nil
}

// finishedLaunchStatus answers from the record of the Worker alone. That record
// is enough only for a launch whose tab the Worker finished closing.
func (svc *Service) finishedLaunchStatus(ctx context.Context, row db.TabCreation) (*leapmuxv1.GetAgentLaunchStatusResponse, error) {
	finished, err := svc.tabCloseFinished(ctx, row)
	if err != nil {
		return nil, err
	}
	if !finished {
		return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN}, nil
	}
	receipt := &leapmuxv1.PublishTabResponse{}
	if err := proto.Unmarshal(row.PublicationResult, receipt); err != nil {
		return nil, err
	}
	if placement := receipt.GetPublished(); placement != nil {
		return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_RETIRED, Publication: placement}, nil
	}
	return &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_REFUSED, FailureMessage: "Tab creation was canceled."}, nil
}
