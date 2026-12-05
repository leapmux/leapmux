package service

import (
	"context"
	"database/sql"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var errArtifactAccess = errors.New("artifact source or revision is unavailable")

func isDirectArtifactCaller(caller channel.Caller) bool {
	return !caller.LocalControl && caller.RelayWorkerID == "" && caller.SourceTabID == "" &&
		caller.ChannelLifetime != nil && caller.ChannelLifetime.Context().Err() == nil
}

func canWriteArtifactViewer(caller channel.Caller) bool {
	return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE)
}

func (svc *Service) authorizeArtifactViewerCreation(ctx context.Context, q *db.Queries, caller channel.Caller, address *leapmuxv1.ArtifactAddress) error {
	if !canWriteArtifactViewer(caller) {
		return errArtifactAccess
	}
	if err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, false); err != nil {
		return err
	}
	if _, err := loadArtifactRevision(ctx, q, caller.UserID.String(), address.GetRef()); err != nil {
		return err
	}
	return checkArtifactViewerWorkspace(ctx, q, caller.UserID.String(), address)
}

func checkArtifactViewerWorkspace(ctx context.Context, q *db.Queries, owner string, address *leapmuxv1.ArtifactAddress) error {
	source := address.GetSource()
	if tabID := source.GetTabId(); tabID != "" {
		payload, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
		if err != nil {
			return err
		}
		if payload.WorkspaceArchived {
			return errArtifactAccess
		}
		return nil
	}
	row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
		OwnerUserID: owner, ArtifactID: address.GetRef().GetArtifactId(), MessageID: source.GetMessageId(),
	})
	if err != nil {
		return err
	}
	agent, err := q.GetAgentByID(ctx, row.Message.AgentID)
	if err != nil {
		return err
	}
	if agent.WorkspaceArchived {
		return errArtifactAccess
	}
	return nil
}

func (r *cleanupRegistry) matchesArtifactLaunchLocked(caller channel.Caller) bool {
	return caller.LocalControl && caller.RelayWorkerID == "" && caller.SourceTabID != "" &&
		caller.ControlLaunchID != "" && r.m[caller.SourceTabID].launchID == caller.ControlLaunchID
}

func (svc *Service) matchesArtifactLaunch(caller channel.Caller) bool {
	svc.agentCleanups.mu.Lock()
	defer svc.agentCleanups.mu.Unlock()
	return svc.agentCleanups.matchesArtifactLaunchLocked(caller)
}

// authorizeArtifactAddress checks the message or saved tab that supplies access
// to the requested revision. Local agents may read an exact own occurrence.
func (svc *Service) authorizeArtifactAddress(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
) error {
	local := caller.LocalControl && svc.matchesArtifactLaunch(caller)
	return svc.authorizeArtifactAddressFor(ctx, q, caller, address, local)
}

// authorizeArtifactAddressFor lets publication provide a launch match while
// its caller already holds the launch registry lock through the transaction.
func (svc *Service) authorizeArtifactAddressFor(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
	currentLocalLaunch bool,
) error {
	ref, source := address.GetRef(), address.GetSource()
	if caller.UserID.IsZero() || !caller.UserID.MatchesUser(svc.RegisteredBy()) ||
		ref.GetArtifactId() == "" || ref.GetRevisionId() == "" {
		return errArtifactAccess
	}
	direct := isDirectArtifactCaller(caller)
	if !direct && !currentLocalLaunch {
		return errArtifactAccess
	}
	var err error
	switch path := source.GetReference().(type) {
	case *leapmuxv1.ArtifactSource_MessageId:
		check := db.GetArtifactMessageAccessParams{
			OwnerUserID: caller.UserID.String(), ArtifactID: ref.ArtifactId, MessageID: path.MessageId,
		}
		if !direct {
			check.AgentID, check.RevisionID = caller.SourceTabID, ref.RevisionId
		}
		_, err = q.GetArtifactMessageAccess(ctx, check)
	case *leapmuxv1.ArtifactSource_TabId:
		if !direct {
			return errArtifactAccess
		}
		_, err = q.GetArtifactTabAccess(ctx, db.GetArtifactTabAccessParams{
			UserID: caller.UserID.String(), ArtifactID: ref.ArtifactId, TabID: path.TabId,
		})
	default:
		return errArtifactAccess
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errArtifactAccess
	}
	return err
}

func loadArtifactRevision(ctx context.Context, q *db.Queries, owner string, ref *leapmuxv1.ArtifactRef) (db.GetArtifactRevisionRow, error) {
	row, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: owner, ID: ref.GetRevisionId()})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ArtifactRevision.ArtifactID != ref.GetArtifactId()) {
		return db.GetArtifactRevisionRow{}, errArtifactAccess
	}
	return row, err
}
