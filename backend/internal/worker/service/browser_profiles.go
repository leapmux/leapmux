package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const browserProfilesDomain = leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_BROWSER_PROFILES
const browserProfileOwnerRequired = "browser profiles require a live direct account caller"

var errBrowserProfileAccess = browserRefusal(codes.PermissionDenied, "the browser profile has not been handed back to this agent")

func browserProfilePayloadVisible(caller channel.Caller, payload *leapmuxv1.TabPayload) bool {
	return payload.GetBrowser().GetProfileId() == "" || caller.IsLiveDirectAccount()
}

func profileBoundAgent(payload *leapmuxv1.BrowserTabPayload) string {
	if payload.GetProfileId() != "" {
		return payload.GetBoundAgentId()
	}
	return ""
}

func (svc *Service) browserProfileAccess(caller channel.Caller, row browserRow) context.Context {
	agentID := caller.SourceTabID
	if agentID == "" || agentID != row.payload.GetBoundAgentId() || len(caller.Agents) == 0 || caller.Agents[0].ID != agentID {
		return nil
	}
	workerID := caller.RelayWorkerID
	if caller.IsLocalIPC() && caller.SourceTabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
		workerID = svc.WorkerID
	}
	if workerID == "" {
		return nil
	}
	if session := svc.registeredBrowserSession(caller.UserID, row.row.TabID); session != nil {
		if grant := session.ProfileAccess(workerID, agentID); grant != nil && grant.Err() == nil {
			return grant
		}
	}
	return nil
}

func (svc *Service) handBackBrowserProfile(call *browserCall, caller channel.Caller, current browserRow) error {
	agentID := current.payload.GetBoundAgentId()
	if !svc.isBrowserProfileOwner(caller) || agentID == "" || call.expectedProfileAgent != agentID || call.expectedProfileGeneration == "" {
		return browserRefusal(codes.FailedPrecondition, "the browser profile session or binding changed")
	}
	if svc.LocateBrowserAgent == nil {
		return browserRefusal(codes.Unavailable, "the Worker cannot locate the browser's bound agent")
	}
	workerID, err := svc.LocateBrowserAgent(call.ctx, caller.UserID, agentID)
	if err != nil || workerID == "" {
		return browserRefusal(codes.FailedPrecondition, "the browser's bound agent is unavailable")
	}
	if err := context.Cause(call.ctx); err != nil {
		return err
	}
	return call.session.GrantProfileAccess(call.expectedProfileGeneration, workerID, agentID)
}

func registerBrowserProfileHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerUserOnly(d, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, dispatchPlain, svc.handleListBrowserProfiles)
	registerUserOnly(d, leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure, dispatchPlain, svc.handleCreateBrowserProfile)
	registerUserOnly(d, leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure, dispatchPlain, svc.handleUpdateBrowserProfile)
	registerUserOnly(d, leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, dispatchTracked, svc.handleDeleteBrowserProfile)
}

func (svc *Service) isBrowserProfileOwner(caller channel.Caller) bool {
	return caller.IsLiveDirectAccount() && svc.RegisteredBy().MatchesUser(caller.UserID)
}

func (svc *Service) requireBrowserProfileOwner(caller channel.Caller, sender channel.ResponseWriter) bool {
	if !svc.isBrowserProfileOwner(caller) {
		sendPermissionDenied(sender, browserProfileOwnerRequired)
		return false
	}
	return true
}

func (svc *Service) handleListBrowserProfiles(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListBrowserProfilesRequest, sender channel.ResponseWriter) {
	if !svc.requireBrowserProfileOwner(caller, sender) || svc.refuseBrowsersDisabled(sender) {
		return
	}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, browserProfileOwnerRequired)
		return
	}
	rows, err := svc.Queries.ListBrowserProfiles(ctx, owner)
	if err != nil {
		sendBrowserError(sender, err)
		return
	}
	profiles := make([]*leapmuxv1.BrowserProfile, 0, len(rows))
	for _, row := range rows {
		profiles = append(profiles, browserProfileProto(row.BrowserProfile, row.ActiveTabID))
	}
	sendProtoResponse(sender, &leapmuxv1.ListBrowserProfilesResponse{Profiles: profiles})
}

func browserProfileProto(row db.BrowserProfile, activeTabID string) *leapmuxv1.BrowserProfile {
	return &leapmuxv1.BrowserProfile{
		Id: row.ID, Name: row.Name, ActiveTabId: activeTabID,
		CreatedAt: timestamppb.New(row.CreatedAt.Time), UpdatedAt: timestamppb.New(row.UpdatedAt.Time),
	}
}

func browserProfileName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", browserRefusal(codes.InvalidArgument, "enter a profile name with 1 to 80 characters and no control characters")
	}
	return name, nil
}

func browserProfileWriteError(err error) error {
	if sqlitedb.IsUniqueConstraint(err) {
		return browserRefusal(codes.AlreadyExists, "a browser profile already has this name")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return browserRefusal(codes.NotFound, "the browser profile is unavailable")
	}
	return err
}

func (svc *Service) handleCreateBrowserProfile(ctx context.Context, caller channel.Caller, req *leapmuxv1.CreateBrowserProfileRequest, sender channel.ResponseWriter) {
	if !svc.requireBrowserProfileOwner(caller, sender) || svc.refuseBrowsersDisabled(sender) {
		return
	}
	name, err := browserProfileName(req.GetName())
	if err != nil {
		sendBrowserError(sender, err)
		return
	}
	profile, err := svc.Queries.InsertBrowserProfile(ctx, db.InsertBrowserProfileParams{ID: id.Generate(), OwnerUserID: caller.UserID.String(), Name: name})
	if err != nil {
		sendBrowserError(sender, browserProfileWriteError(err))
		return
	}
	svc.publishBrowserProfilesChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.CreateBrowserProfileResponse{Profile: browserProfileProto(profile, "")})
}

func (svc *Service) handleUpdateBrowserProfile(ctx context.Context, caller channel.Caller, req *leapmuxv1.UpdateBrowserProfileRequest, sender channel.ResponseWriter) {
	if !svc.requireBrowserProfileOwner(caller, sender) || svc.refuseBrowsersDisabled(sender) {
		return
	}
	name, err := browserProfileName(req.GetName())
	if err != nil {
		sendBrowserError(sender, err)
		return
	}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, browserProfileOwnerRequired)
		return
	}
	var row db.BrowserProfile
	var activeTabID string
	err = svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		var err error
		row, err = q.RenameBrowserProfile(ctx, db.RenameBrowserProfileParams{ID: req.GetProfileId(), OwnerUserID: owner, Name: name})
		if err != nil {
			return err
		}
		reservation, err := q.GetBrowserProfileReservation(ctx, db.GetBrowserProfileReservationParams{OwnerUserID: owner, ProfileID: row.ID})
		if err == nil {
			activeTabID = reservation.TabID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	if err != nil {
		sendBrowserError(sender, browserProfileWriteError(err))
		return
	}
	svc.publishBrowserProfilesChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.UpdateBrowserProfileResponse{Profile: browserProfileProto(row, activeTabID)})
}

func (svc *Service) handleDeleteBrowserProfile(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteBrowserProfileRequest, sender channel.ResponseWriter) {
	if !svc.requireBrowserProfileOwner(caller, sender) || svc.refuseBrowsersDisabled(sender) {
		return
	}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, browserProfileOwnerRequired)
		return
	}
	profileID := req.GetProfileId()
	if !tabcreation.ValidTabID(profileID) {
		sendBrowserError(sender, browserRefusal(codes.InvalidArgument, "profile_id must be a valid profile ID"))
		return
	}
	rows, err := svc.Queries.MarkBrowserProfileDeleting(ctx, db.MarkBrowserProfileDeletingParams{ID: profileID, OwnerUserID: owner})
	if err == nil && rows == 0 {
		_, err = svc.Queries.GetBrowserProfile(ctx, db.GetBrowserProfileParams{ID: profileID, OwnerUserID: owner})
		if err == nil {
			err = browserRefusal(codes.FailedPrecondition, "close the browser tab that uses this profile before deleting it")
		}
	}
	if err == nil {
		err = svc.finishBrowserProfileDeletion(ctx, owner, profileID)
	}
	if err != nil {
		sendBrowserError(sender, browserProfileWriteError(err))
		return
	}
	svc.publishBrowserProfilesChanged(caller.UserID)
	sendProtoResponse(sender, &leapmuxv1.DeleteBrowserProfileResponse{})
}

func (svc *Service) finishBrowserProfileDeletion(ctx context.Context, owner, profileID string) error {
	user, ok := userid.New(owner)
	if !ok {
		return browserRefusal(codes.PermissionDenied, browserProfileOwnerRequired)
	}
	if svc.Browsers == nil {
		return browserRefusal(codes.Unavailable, "the browser manager is unavailable")
	}
	if err := svc.Browsers.RemoveProfile(ctx, profileID); err != nil {
		return err
	}
	_, err := svc.Queries.DeleteBrowserProfile(ctx, db.DeleteBrowserProfileParams{ID: profileID, OwnerUserID: user.String()})
	return err
}

func (svc *Service) publishBrowserProfilesChanged(owner userid.UserID) {
	svc.PrivateEvents.PublishState(owner, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_BrowserProfilesChanged{BrowserProfilesChanged: &leapmuxv1.BrowserProfilesChanged{}},
	})
}

func reserveBrowserProfile(ctx context.Context, q *db.Queries, owner, tabID, profileID string) error {
	if profileID == "" {
		return nil
	}
	user, ok := userid.New(owner)
	if !ok {
		return browserRefusal(codes.PermissionDenied, browserProfileOwnerRequired)
	}
	ownerID := user.String()
	profile, err := q.GetBrowserProfile(ctx, db.GetBrowserProfileParams{ID: profileID, OwnerUserID: ownerID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && profile.Deleting {
		return browserRefusal(codes.NotFound, "the browser profile is unavailable")
	}
	if err != nil {
		return err
	}
	rows, err := q.ReserveBrowserProfile(ctx, db.ReserveBrowserProfileParams{TabID: tabID, ProfileID: profileID, OwnerUserID: ownerID})
	if err != nil || rows == 1 {
		return err
	}
	reservation, err := q.GetBrowserProfileReservation(ctx, db.GetBrowserProfileReservationParams{ProfileID: profileID, OwnerUserID: ownerID})
	if err == nil && reservation.TabID == tabID && !reservation.Releasing {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return browserRefusal(codes.FailedPrecondition, "the browser profile is reserved by another tab")
}

func (svc *Service) recoverBrowserProfileDeletions(ctx context.Context) {
	if svc.Browsers == nil {
		return
	}
	rows, err := svc.Queries.ListDeletingBrowserProfiles(ctx)
	if err != nil {
		slog.Warn("read browser profiles awaiting deletion", "error", err)
		return
	}
	for _, row := range rows {
		if err := svc.finishBrowserProfileDeletion(ctx, row.OwnerUserID, row.ID); err != nil {
			slog.Warn("resume browser profile deletion", "profile_id", row.ID, "error", err)
		}
	}
	reservations, err := svc.Queries.ListReleasingBrowserProfiles(ctx)
	if err != nil {
		slog.Warn("read browser profiles awaiting release", "error", err)
		return
	}
	for _, row := range reservations {
		if err := svc.releaseRetiredBrowserProfile(ctx, row.OwnerUserID, row.TabID); err != nil {
			slog.Warn("resume browser profile release", "profile_id", row.ProfileID, "error", err)
		}
	}
}

func (svc *Service) releaseRetiredBrowserProfile(ctx context.Context, owner, tabID string) error {
	user, ok := userid.New(owner)
	if !ok {
		return nil
	}
	ownerID := user.String()
	profileID, err := svc.Queries.GetReleasingBrowserProfileForTab(ctx, db.GetReleasingBrowserProfileForTabParams{OwnerUserID: ownerID, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if svc.Browsers == nil {
		return browserRefusal(codes.Unavailable, "the browser manager is unavailable")
	}
	if err := svc.Browsers.WaitProfileInactive(ctx, profileID); err != nil {
		return err
	}
	changed, err := svc.Queries.ReleaseBrowserProfile(ctx, db.ReleaseBrowserProfileParams{ProfileID: profileID, TabID: tabID, OwnerUserID: ownerID})
	if err == nil && changed != 0 {
		svc.publishBrowserProfilesChanged(user)
	}
	return err
}
