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
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func (svc *Service) linkArtifactRevision(ctx context.Context, caller channel.Caller, req *leapmuxv1.LinkArtifactRevisionRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactRevisionView, error) {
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
	if err := svc.authorizeArtifactAddressFor(ctx, q, caller, base, artifactLaunch{}); err != nil {
		return nil, err
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errArtifactAccess
	}
	original, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID, base.GetRef())
	if err != nil {
		return nil, err
	}
	candidate, occurrence, err := loadLinkCandidateOccurrence(ctx, q, caller.UserID, req)
	if err != nil {
		return nil, err
	}
	if original.Kind != candidate.Kind || original.ArtifactFamily.ID == candidate.ArtifactFamily.ID {
		return nil, artifactInvalid("choose a different artifact of the same kind")
	}
	baseID := original.ArtifactRevision.ID
	link, err := q.GetArtifactRevisionLink(ctx, baseID)
	replayed := err == nil
	switch {
	case replayed:
		if link.CandidateRevisionID != candidate.ArtifactRevision.ID || link.CandidateMessageID != occurrence.ID {
			return nil, artifactLinkConflict()
		}
	case errors.Is(err, sql.ErrNoRows):
		if err := authorizeArtifactSource(ctx, q, caller.UserID, base.GetRef(), base.GetSource(), true); err != nil {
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
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: link.PromotedRevisionID})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if !replayed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, row.ArtifactFamily.RootGroupID, row.ArtifactFamily.ID)
	}
	return artifactMessageView(row, isDirectArtifactCaller(caller), occurrence.AgentID, occurrence.ID, occurrence.Seq), nil
}

func loadLinkCandidateOccurrence(ctx context.Context, q *db.Queries, owner userid.UserID, req *leapmuxv1.LinkArtifactRevisionRequest) (db.GetArtifactRevisionMetadataRow, db.GetArtifactMessageAccessRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.GetArtifactRevisionMetadataRow{}, db.GetArtifactMessageAccessRow{}, errArtifactAccess
	}
	candidate, err := loadArtifactRevisionMetadata(ctx, q, owner, req.GetCandidate())
	if err != nil {
		return candidate, db.GetArtifactMessageAccessRow{}, err
	}
	row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
		OwnerUserID: ownerID, ArtifactID: candidate.ArtifactFamily.ID, RevisionID: candidate.ArtifactRevision.ID,
		MessageID: req.GetCandidateMessageId(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return candidate, row, errArtifactAccess
	}
	return candidate, row, err
}

func checkLinkCandidateEligibility(ctx context.Context, q *db.Queries, occurrence db.GetArtifactMessageAccessRow) error {
	fingerprint := occurrence.ObservedMessageSha256
	if len(fingerprint) != 0 {
		message, err := q.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{
			AgentID: occurrence.AgentID, ID: occurrence.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errArtifactAccess
			}
			return err
		}
		if !bytes.Equal(fingerprint, storedArtifactFingerprint(message)) {
			return errArtifactAccess
		}
	}
	agent, err := q.GetAgentByID(ctx, occurrence.AgentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && agent.WorkspaceArchived) {
		return errArtifactAccess
	}
	return err
}

// appendLinkedArtifactRevision appends the candidate to the family of the base,
// also when another agent published the candidate. The new revision records the
// agent of the candidate as its own origin.
func (svc *Service) appendLinkedArtifactRevision(ctx context.Context, q *db.Queries, base, candidate db.GetArtifactRevisionMetadataRow, occurrence db.GetArtifactMessageAccessRow) (db.ArtifactRevisionLink, error) {
	family := base.ArtifactFamily
	// The base row came from an owner-filtered read, so its owner is stored
	// data. A blank one must reach no row.
	owner, ok := userid.New(family.OwnerUserID)
	if !ok {
		return db.ArtifactRevisionLink{}, errArtifactAccess
	}
	head, err := q.GetArtifactHead(ctx, family.ID)
	if err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	if head.ID != base.ArtifactRevision.ID {
		return db.ArtifactRevisionLink{}, artifactLinkConflict()
	}
	agentRow, err := q.GetAgentByID(ctx, occurrence.AgentID)
	if err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	workingDir := ""
	if agentRow.WorkingDir != "" {
		workingDir = pathutil.CanonicalizeAbsent(agentRow.WorkingDir)
	}
	if _, err := q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{
		OwnerUserID: owner.String(), ID: family.ID,
	}); err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	if family.ParentGroupID.Valid {
		if err := prepareGroupedRevision(ctx, q, owner, family, base.UncompressedSize, candidate.UncompressedSize); err != nil {
			return db.ArtifactRevisionLink{}, err
		}
	}
	revision, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: id.Generate(), ArtifactID: family.ID, SnapshotID: candidate.ArtifactRevision.SnapshotID,
		Title: candidate.ArtifactRevision.Title, Summary: candidate.ArtifactRevision.Summary,
		AuthorAgentID: occurrence.AgentID, WorkingDir: workingDir, SourcePath: candidate.ArtifactRevision.SourcePath,
		CreatedAt: sqltime.NewSQLiteTime(svc.Clock.Now()),
	})
	if err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: occurrence.ID, BlockLocator: "linked:" + head.ID, RevisionID: revision.ID,
		ObservedMessageSha256: occurrence.ObservedMessageSha256,
	}); err != nil {
		return db.ArtifactRevisionLink{}, err
	}
	link := db.ArtifactRevisionLink{
		BaseRevisionID: head.ID, CandidateRevisionID: candidate.ArtifactRevision.ID,
		CandidateMessageID: occurrence.ID, PromotedRevisionID: revision.ID,
	}
	return link, q.CreateArtifactRevisionLink(ctx, db.CreateArtifactRevisionLinkParams(link))
}

func artifactLinkConflict() error {
	return &rpcStatusError{code: codes.Aborted, message: "the base revision already has a successor"}
}
