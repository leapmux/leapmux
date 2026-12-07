package service

import (
	"context"
	"database/sql"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var (
	errArtifactAccess       = errors.New("artifact source or revision is unavailable")
	errArtifactNotFound     = errors.New("artifact source or revision was not found")
	errArtifactPrecondition = errors.New("artifact operation precondition failed")
)

func isDirectArtifactCaller(caller channel.Caller) bool {
	return !caller.LocalControl && caller.RelayWorkerID == "" && caller.SourceTabID == "" &&
		caller.ChannelLifetime != nil && caller.ChannelLifetime.Context().Err() == nil
}

func canWriteArtifactViewer(caller channel.Caller) bool {
	return isDirectArtifactCaller(caller) && caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE)
}

func (svc *Service) authorizeArtifactViewerCreation(ctx context.Context, q *db.Queries, caller channel.Caller, address *leapmuxv1.ArtifactAddress) error {
	if !canWriteArtifactViewer(caller) {
		return errArtifactAccess
	}
	if err := svc.authorizeArtifactAddressWithOptions(ctx, q, caller, address, artifactLaunch{}, true, true); err != nil {
		return err
	}
	_, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID, address.GetRef())
	return err
}

func checkArtifactViewerWorkspace(ctx context.Context, q *db.Queries, owner userid.UserID, address *leapmuxv1.ArtifactAddress) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	source := address.GetSource()
	switch path := source.GetReference().(type) {
	case *leapmuxv1.ArtifactSource_Library:
		if !path.Library {
			return errArtifactAccess
		}
		return nil
	case *leapmuxv1.ArtifactSource_TabId:
		if path.TabId == "" {
			return errArtifactAccess
		}
		payload, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: ownerID, TabID: path.TabId})
		if err != nil {
			return artifactNotFoundOrErr(err)
		}
		if payload.WorkspaceArchived {
			return errArtifactAccess
		}
		return nil
	case *leapmuxv1.ArtifactSource_MessageId:
		if path.MessageId == "" {
			return errArtifactAccess
		}
		row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
			OwnerUserID: ownerID, ArtifactID: address.GetRef().GetArtifactId(), MessageID: path.MessageId,
		})
		if err != nil {
			return artifactNotFoundOrErr(err)
		}
		return checkArtifactMessageWorkspaceNotArchived(ctx, q, row.AgentID)
	default:
		return errArtifactAccess
	}
}

func checkArtifactMessageWorkspaceNotArchived(ctx context.Context, q *db.Queries, agentID string) error {
	agent, err := q.GetAgentByID(ctx, agentID)
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	if agent.WorkspaceArchived {
		return errArtifactAccess
	}
	return nil
}

type artifactLaunch struct {
	agentID    string
	terminalID string
}

func (l artifactLaunch) valid() bool {
	return l.agentID != "" || l.terminalID != ""
}

func (l artifactLaunch) tabID() string {
	if l.agentID != "" {
		return l.agentID
	}
	return l.terminalID
}

func (r *cleanupRegistry) artifactLaunchLocked(caller channel.Caller) artifactLaunch {
	if !caller.LocalControl || caller.RelayWorkerID != "" || caller.SourceTabID == "" ||
		caller.ControlLaunchID == "" || r.m[caller.SourceTabID].launchID != caller.ControlLaunchID {
		return artifactLaunch{}
	}
	switch caller.SourceTabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return artifactLaunch{agentID: caller.SourceTabID}
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return artifactLaunch{terminalID: caller.SourceTabID}
	default:
		return artifactLaunch{}
	}
}

func (svc *Service) artifactLaunch(caller channel.Caller) artifactLaunch {
	if !caller.LocalControl {
		return artifactLaunch{}
	}
	switch caller.SourceTabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		svc.agentCleanups.mu.Lock()
		defer svc.agentCleanups.mu.Unlock()
		return svc.agentCleanups.artifactLaunchLocked(caller)
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		svc.terminalCleanups.mu.Lock()
		defer svc.terminalCleanups.mu.Unlock()
		return svc.terminalCleanups.artifactLaunchLocked(caller)
	default:
		return artifactLaunch{}
	}
}

func (svc *Service) authorizeArtifactCallerIdentity(caller channel.Caller, launch artifactLaunch) (bool, error) {
	if caller.UserID.IsZero() || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return false, errArtifactAccess
	}
	direct := isDirectArtifactCaller(caller)
	if !direct && (!launch.valid() || launch.tabID() != caller.SourceTabID) {
		return false, errArtifactAccess
	}
	return direct, nil
}

func verifyLocalArtifactCallerNotArchived(ctx context.Context, q *db.Queries, launch artifactLaunch) error {
	switch {
	case launch.agentID != "":
		row, err := q.GetAgentID(ctx, launch.agentID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && row.WorkspaceArchived) {
			return errArtifactAccess
		}
		return err
	case launch.terminalID != "":
		row, err := q.GetTerminalID(ctx, launch.terminalID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && row.WorkspaceArchived) {
			return errArtifactAccess
		}
		return err
	default:
		return errArtifactAccess
	}
}

func verifyArtifactFamilyNotArchived(ctx context.Context, q *db.Queries, family db.ArtifactFamily) error {
	if family.AuthorAgentID != "" {
		row, err := q.GetAgentID(ctx, family.AuthorAgentID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && row.WorkspaceArchived {
			return errArtifactAccess
		}
	}
	if family.AuthorTerminalID != "" {
		row, err := q.GetTerminalID(ctx, family.AuthorTerminalID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && row.WorkspaceArchived {
			return errArtifactAccess
		}
	}
	return nil
}

// authorizeArtifactAddressFor enforces owner match and direct/local-launch
// eligibility before touching storage, then verifies the source reference and
// archive boundaries.
func (svc *Service) authorizeArtifactAddressFor(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
) error {
	return svc.authorizeArtifactAddressWithOptions(ctx, q, caller, address, launch, true, false)
}

// authorizeArtifactAddressWithOptions authorizes an ArtifactAddress across
// Library, MessageId, and TabId sources. When requireRevision is false,
// ref.RevisionId may be empty (used by revision-less ListArtifactRevisions
// head/history lookups). When requireUnarchivedSource is true, direct callers
// must also reference a non-archived MessageId/TabId workspace (used when
// creating viewer pins so authorization and archive checks run in one pass).
func (svc *Service) authorizeArtifactAddressWithOptions(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	address *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
	requireRevision bool,
	requireUnarchivedSource bool,
) error {
	direct, err := svc.authorizeArtifactCallerIdentity(caller, launch)
	if err != nil {
		return err
	}
	ref, source := address.GetRef(), address.GetSource()
	if ref.GetArtifactId() == "" || (requireRevision && ref.GetRevisionId() == "") {
		return errArtifactAccess
	}
	if !direct {
		if err := verifyLocalArtifactCallerNotArchived(ctx, q, launch); err != nil {
			return err
		}
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	switch path := source.GetReference().(type) {
	case *leapmuxv1.ArtifactSource_Library:
		if !path.Library {
			return errArtifactAccess
		}
		family, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{
			OwnerUserID: ownerID, ID: ref.ArtifactId,
		})
		if err != nil {
			return artifactNotFoundOrErr(err)
		}
		if !direct {
			return verifyArtifactFamilyNotArchived(ctx, q, family)
		}
		return nil
	case *leapmuxv1.ArtifactSource_MessageId:
		if path.MessageId == "" {
			return errArtifactAccess
		}
		row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
			OwnerUserID: ownerID, ArtifactID: ref.ArtifactId, MessageID: path.MessageId,
		})
		if err != nil {
			return artifactNotFoundOrErr(err)
		}
		if requireUnarchivedSource {
			if err := checkArtifactMessageWorkspaceNotArchived(ctx, q, row.AgentID); err != nil {
				return err
			}
		}
		if !direct {
			if agentRow, err := q.GetAgentID(ctx, row.AgentID); err == nil && agentRow.WorkspaceArchived {
				return errArtifactAccess
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			family, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{
				OwnerUserID: ownerID, ID: ref.ArtifactId,
			})
			if err != nil {
				return artifactNotFoundOrErr(err)
			}
			return verifyArtifactFamilyNotArchived(ctx, q, family)
		}
		return nil
	case *leapmuxv1.ArtifactSource_TabId:
		if path.TabId == "" {
			return errArtifactAccess
		}
		_, err := q.GetArtifactTabAccess(ctx, db.GetArtifactTabAccessParams{
			UserID: ownerID, ArtifactID: ref.ArtifactId, TabID: path.TabId,
		})
		if err != nil {
			return artifactNotFoundOrErr(err)
		}
		if requireUnarchivedSource || !direct {
			payload, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: ownerID, TabID: path.TabId})
			if err != nil {
				return artifactNotFoundOrErr(err)
			}
			if payload.WorkspaceArchived {
				return errArtifactAccess
			}
		}
		if !direct {
			family, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{
				OwnerUserID: ownerID, ID: ref.ArtifactId,
			})
			if err != nil {
				return artifactNotFoundOrErr(err)
			}
			return verifyArtifactFamilyNotArchived(ctx, q, family)
		}
		return nil
	default:
		return errArtifactAccess
	}
}

func artifactNotFoundOrErr(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errArtifactNotFound
	}
	return err
}

func loadArtifactRevision(ctx context.Context, q *db.Queries, owner userid.UserID, ref *leapmuxv1.ArtifactRef) (db.GetArtifactRevisionRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.GetArtifactRevisionRow{}, errArtifactAccess
	}
	row, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: ownerID, ID: ref.GetRevisionId()})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ArtifactRevision.ArtifactID != ref.GetArtifactId()) {
		return db.GetArtifactRevisionRow{}, errArtifactNotFound
	}
	return row, err
}

func loadArtifactRevisionMetadata(ctx context.Context, q *db.Queries, owner userid.UserID, ref *leapmuxv1.ArtifactRef) (db.GetArtifactRevisionMetadataRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.GetArtifactRevisionMetadataRow{}, errArtifactAccess
	}
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: ref.GetRevisionId()})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.ArtifactRevision.ArtifactID != ref.GetArtifactId()) {
		return db.GetArtifactRevisionMetadataRow{}, errArtifactNotFound
	}
	return row, err
}
