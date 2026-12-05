package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func (svc *Service) linkArtifactRevision(ctx context.Context, caller channel.Caller, req *leapmuxv1.LinkArtifactRevisionRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactRevision, error) {
	if !canWriteArtifactViewer(caller) {
		return nil, errArtifactAccess
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	base := req.GetBase()
	if err := svc.authorizeArtifactAddressFor(ctx, q, caller, base, false); err != nil {
		return nil, err
	}
	owner := caller.UserID.String()
	original, err := loadArtifactRevision(ctx, q, owner, base.GetRef())
	if err != nil {
		return nil, err
	}
	candidate, occurrence, err := loadLinkCandidateOccurrence(ctx, q, owner, req)
	if err != nil {
		return nil, err
	}
	if original.ArtifactSnapshot.Kind != candidate.ArtifactSnapshot.Kind || original.ArtifactFamily.ID == candidate.ArtifactFamily.ID {
		return nil, artifactInvalid("choose a different artifact of the same kind")
	}
	baseID := original.ArtifactRevision.ID
	link, err := q.GetArtifactRevisionLink(ctx, baseID)
	replayed := err == nil
	switch {
	case replayed:
		if link.CandidateRevisionID != candidate.ArtifactRevision.ID || link.CandidateMessageID != occurrence.Message.ID {
			return nil, artifactLinkConflict()
		}
	case errors.Is(err, sql.ErrNoRows):
		if err := checkArtifactViewerWorkspace(ctx, q, owner, base); err != nil {
			return nil, err
		}
		if err := checkLinkCandidateEligibility(ctx, q, occurrence); err != nil {
			return nil, err
		}
		link, err = svc.appendLinkedArtifactRevision(ctx, q, original, candidate, occurrence)
		if err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	row, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: owner, ID: link.PromotedRevisionID})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if !replayed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, row.ArtifactFamily.ID)
	}
	message := occurrence.Message
	meta := artifactMeta(row, artifactMessageSource(message.ID))
	meta.OriginAgentId, meta.OriginMessageId, meta.OriginMessageSeq = message.AgentID, message.ID, message.Seq
	return meta, nil
}

func loadLinkCandidateOccurrence(ctx context.Context, q *db.Queries, owner string, req *leapmuxv1.LinkArtifactRevisionRequest) (db.GetArtifactRevisionRow, db.GetArtifactMessageAccessRow, error) {
	candidate, err := loadArtifactRevision(ctx, q, owner, req.GetCandidate())
	if err != nil {
		return candidate, db.GetArtifactMessageAccessRow{}, err
	}
	row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
		OwnerUserID: owner, ArtifactID: candidate.ArtifactFamily.ID, RevisionID: candidate.ArtifactRevision.ID,
		MessageID: req.GetCandidateMessageId(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return candidate, row, errArtifactAccess
	}
	return candidate, row, err
}

func checkLinkCandidateEligibility(ctx context.Context, q *db.Queries, occurrence db.GetArtifactMessageAccessRow) error {
	fingerprint := occurrence.ArtifactMessageRef.ObservedMessageSha256
	if len(fingerprint) != 0 && !bytes.Equal(fingerprint, storedArtifactFingerprint(occurrence.Message)) {
		return errArtifactAccess
	}
	agent, err := q.GetAgentByID(ctx, occurrence.Message.AgentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && agent.WorkspaceArchived) {
		return errArtifactAccess
	}
	return err
}

func (svc *Service) appendLinkedArtifactRevision(ctx context.Context, q *db.Queries, base, candidate db.GetArtifactRevisionRow, occurrence db.GetArtifactMessageAccessRow) (db.ArtifactRevisionLink, error) {
	family := base.ArtifactFamily
	head, err := q.GetArtifactHead(ctx, family.ID)
	if err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	if head.ID != base.ArtifactRevision.ID {
		return db.ArtifactRevisionLink{}, artifactLinkConflict()
	}
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	if occurrence.Message.AgentID != family.AuthorAgentID {
		family.ID = id.Generate()
		if err := q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: family.ID, OwnerUserID: family.OwnerUserID, AuthorAgentID: occurrence.Message.AgentID,
			DerivedFromRevisionID: head.ID, CreatedAt: now,
		}); err != nil {
			return db.ArtifactRevisionLink{}, err
		}
	}
	revision, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: id.Generate(), ArtifactID: family.ID, SnapshotID: candidate.ArtifactRevision.SnapshotID,
		Title: candidate.ArtifactRevision.Title, Summary: candidate.ArtifactRevision.Summary, CreatedAt: now,
	})
	if err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: occurrence.Message.ID, BlockLocator: "linked:" + head.ID, RevisionID: revision.ID,
		ObservedMessageSha256: occurrence.ArtifactMessageRef.ObservedMessageSha256,
	}); err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	link := db.ArtifactRevisionLink{
		BaseRevisionID: head.ID, CandidateRevisionID: candidate.ArtifactRevision.ID,
		CandidateMessageID: occurrence.Message.ID, PromotedRevisionID: revision.ID,
	}
	return link, q.CreateArtifactRevisionLink(ctx, db.CreateArtifactRevisionLinkParams(link))
}

func artifactLinkConflict() error {
	return &artifactRequestError{code: codes.Aborted, message: "the base revision already has a successor"}
}
