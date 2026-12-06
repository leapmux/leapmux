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
	if _, err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, artifactLaunch{}); err != nil {
		return err
	}
	if _, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID.String(), address.GetRef()); err != nil {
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
	agent, err := q.GetAgentByID(ctx, row.AgentID)
	if err != nil {
		return err
	}
	if agent.WorkspaceArchived {
		return errArtifactAccess
	}
	return nil
}

type artifactLaunch struct{ agentID string }

func (r *cleanupRegistry) artifactLaunchLocked(caller channel.Caller) artifactLaunch {
	if caller.LocalControl && caller.RelayWorkerID == "" && caller.SourceTabID != "" &&
		caller.ControlLaunchID != "" && r.m[caller.SourceTabID].launchID == caller.ControlLaunchID {
		return artifactLaunch{agentID: caller.SourceTabID}
	}
	return artifactLaunch{}
}

func (svc *Service) artifactLaunch(caller channel.Caller) artifactLaunch {
	if !caller.LocalControl {
		return artifactLaunch{}
	}
	svc.agentCleanups.mu.Lock()
	defer svc.agentCleanups.mu.Unlock()
	return svc.agentCleanups.artifactLaunchLocked(caller)
}

// authorizeArtifactAddress checks the message or saved tab that supplies access
// to the requested revision. Local agents may read an exact own occurrence.
func (svc *Service) authorizeArtifactAddress(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
) error {
	_, err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, svc.artifactLaunch(caller))
	return err
}

// authorizeArtifactAddressFor returns the exact transcript origin for local
// agents. A direct owner proves access to the family through the selected source.
func (svc *Service) authorizeArtifactAddressFor(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
) (*leapmuxv1.ArtifactOrigin, error) {
	ref, source := address.GetRef(), address.GetSource()
	if caller.UserID.IsZero() || !caller.UserID.MatchesUser(svc.RegisteredBy()) ||
		ref.GetArtifactId() == "" || ref.GetRevisionId() == "" {
		return nil, errArtifactAccess
	}
	direct := isDirectArtifactCaller(caller)
	if !direct && (launch.agentID == "" || launch.agentID != caller.SourceTabID) {
		return nil, errArtifactAccess
	}
	owner := caller.UserID.String()
	var messageID string
	switch path := source.GetReference().(type) {
	case *leapmuxv1.ArtifactSource_MessageId:
		if path.MessageId == "" {
			return nil, errArtifactAccess
		}
		if direct {
			_, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
				OwnerUserID: owner, ArtifactID: ref.ArtifactId, MessageID: path.MessageId,
			})
			return nil, artifactSourceAccessError(err)
		}
		messageID = path.MessageId
	case *leapmuxv1.ArtifactSource_TabId:
		pin, err := q.GetArtifactTabAccess(ctx, db.GetArtifactTabAccessParams{
			UserID: owner, ArtifactID: ref.ArtifactId, TabID: path.TabId,
		})
		if err != nil || direct {
			return nil, artifactSourceAccessError(err)
		}
		// A saved tab identifies a candidate revision for local control. The
		// launching agent must still have its own exact occurrence below.
		if pin.RevisionID != ref.RevisionId {
			return nil, errArtifactAccess
		}
	default:
		return nil, errArtifactAccess
	}
	row, err := q.FindOwnArtifactRevisionOrigin(ctx, db.FindOwnArtifactRevisionOriginParams{
		OwnerUserID: owner, ArtifactID: ref.ArtifactId, RevisionID: ref.RevisionId,
		AgentID: launch.agentID, MessageID: messageID,
	})
	if err != nil {
		return nil, artifactSourceAccessError(err)
	}
	return &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.ID, MessageSeq: row.Seq}, nil
}

func artifactSourceAccessError(err error) error {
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

func loadArtifactRevisionMetadata(ctx context.Context, q *db.Queries, owner string, ref *leapmuxv1.ArtifactRef) (db.GetArtifactRevisionMetadataRow, error) {
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: owner, ID: ref.GetRevisionId()})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ArtifactRevision.ArtifactID != ref.GetArtifactId()) {
		return db.GetArtifactRevisionMetadataRow{}, errArtifactAccess
	}
	return row, err
}
