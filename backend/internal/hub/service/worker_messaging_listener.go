package service

import (
	"context"

	"connectrpc.com/connect/v2"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *WorkerConnectorService) messagingRevision(ctx context.Context, owner userid.UserID, channelID string) (uint64, error) {
	objectID := seal.MessagingChannelObjectPrefix + channelID
	if err := seal.ValidateObjectID(objectID); err != nil {
		return 0, connect.NewError(connect.CodeInvalidArgument, "invalid messaging channel ID")
	}
	rows, err := s.store.AccountStore().ListRevisions(ctx, owner, []string{objectID})
	if err != nil {
		return 0, wrappedConnectError(connect.CodeInternal, err)
	}
	if len(rows) != 1 || rows[0].Deleted {
		return 0, nil
	}
	return rows[0].Revision, nil
}

func (s *WorkerConnectorService) RenewMessagingListener(ctx context.Context, req *v1.RenewMessagingListenerRequest) (*v1.RenewMessagingListenerResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	revision, err := s.messagingRevision(ctx, owner, req.GetChannelId())
	if err != nil {
		return nil, err
	}
	if revision == 0 || revision != req.GetConfigRevision() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the committed channel revision changed")
	}
	lease, err := s.workerMgr.RenewMessagingLease(owner.String(), worker.ID, req.GetChannelId(), req.GetConnectionId(),
		req.GetLeaseId(), revision, req.GetMembershipGeneration())
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, "the messaging listener lease is unavailable")
	}
	return &v1.RenewMessagingListenerResponse{LeaseId: lease.LeaseID, LeaseMilliseconds: uint32(workermgr.MessagingLeaseDuration.Milliseconds())}, nil
}

func (s *WorkerConnectorService) ReleaseMessagingListener(ctx context.Context, req *v1.ReleaseMessagingListenerRequest) (*v1.ReleaseMessagingListenerResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	s.workerMgr.ReleaseMessagingLease(owner.String(), worker.ID, req.GetChannelId(), req.GetConnectionId(), req.GetLeaseId())
	return &v1.ReleaseMessagingListenerResponse{}, nil
}

func (s *WorkerConnectorService) GetMessagingListener(ctx context.Context, req *v1.GetMessagingListenerRequest) (*v1.GetMessagingListenerResponse, error) {
	_, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	channelID := req.GetChannelId()
	before, active := s.workerMgr.MessagingLease(owner.String(), channelID)
	revision, err := s.messagingRevision(ctx, owner, channelID)
	if err != nil {
		return nil, err
	}
	after, stillActive := s.workerMgr.MessagingLease(owner.String(), channelID)
	if !active || !stillActive || before.LeaseID != after.LeaseID || revision != after.Revision {
		return &v1.GetMessagingListenerResponse{}, nil
	}
	return &v1.GetMessagingListenerResponse{WorkerId: after.WorkerID, ConfigRevision: after.Revision, LeaseId: after.LeaseID}, nil
}
