package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

type pinGitIdentity struct {
	GitDir      string              `json:"gitDir"`
	CommonDir   string              `json:"commonDir"`
	GitDirID    worktreeDirectoryID `json:"gitDirID"`
	CommonDirID worktreeDirectoryID `json:"commonDirID"`
}

type locationIdentity struct {
	Directory worktreeDirectoryID `json:"directory"`
	Git       *pinGitIdentity     `json:"git,omitempty"`
}

type pinnedLocation struct {
	Path     string
	Identity locationIdentity
}

var errPinChanged = errors.New("the pinned location changed or is unavailable. Inspect it again")

func registerCheckoutPinHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, dispatchTracked, svc.prepareCheckoutPin)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure, dispatchPlain, svc.resolveCheckoutPins)
}

func knownDirectory(path string) (worktreeDirectoryID, error) {
	dir, err := worktreeDirectoryIdentity(path)
	if err == nil && !dir.known() {
		err = errSelectedWorktreeUnproved
	}
	return dir, err
}

func capturePin(ctx context.Context, path string) (*pinnedLocation, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	canonical, err = validate.ResolveLiteralPath(canonical, "")
	if err != nil {
		return nil, err
	}
	info, err := queryGitPathInfo(ctx, canonical)
	loc := &pinnedLocation{Path: canonical}
	if err == nil {
		loc.Path, err = validate.ResolveLiteralPath(info.TopLevel, "")
		if err != nil {
			return nil, err
		}
		loc.Identity.Git, err = capturePinGitIdentity(info)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, errNotGitRepo) {
		return nil, err
	}
	loc.Identity.Directory, err = knownDirectory(loc.Path)
	if err != nil {
		return nil, err
	}
	return loc, nil
}

func capturePinGitIdentity(info *gitPathInfo) (*pinGitIdentity, error) {
	if !utf8.ValidString(info.GitDir) || !utf8.ValidString(info.CommonDir) {
		return nil, errors.New("the Git directory path is not valid UTF-8")
	}
	gitDirID, err := knownDirectory(info.GitDir)
	if err != nil {
		return nil, err
	}
	commonDirID, err := knownDirectory(info.CommonDir)
	if err != nil {
		return nil, err
	}
	return &pinGitIdentity{GitDir: info.GitDir, CommonDir: info.CommonDir, GitDirID: gitDirID, CommonDirID: commonDirID}, nil
}

func (p *pinGitIdentity) sameRepository(other *pinGitIdentity) bool {
	return p != nil && other != nil && p.CommonDirID.known() &&
		pathutil.SamePath(p.CommonDir, other.CommonDir) && p.CommonDirID.matches(other.CommonDirID)
}

func (p *pinGitIdentity) matches(other *pinGitIdentity) bool {
	if p == nil || other == nil {
		return p == other
	}
	return p.sameRepository(other) && p.GitDirID.known() &&
		pathutil.SamePath(p.GitDir, other.GitDir) && p.GitDirID.matches(other.GitDirID)
}

func (p *pinnedLocation) matches(other *pinnedLocation) bool {
	if !pathutil.SamePath(p.Path, other.Path) || !p.Identity.Directory.known() || !p.Identity.Directory.matches(other.Identity.Directory) {
		return false
	}
	return p.Identity.Git.matches(other.Identity.Git)
}

func (p *pinnedLocation) verify(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if _, err := validate.ResolveLiteralPath(p.Path, ""); err != nil {
		return err
	}
	current, err := capturePin(ctx, p.Path)
	if err != nil {
		return err
	}
	if !p.matches(current) {
		return errPinChanged
	}
	return nil
}

func (svc *Service) prepareCheckoutPin(ctx context.Context, caller channel.Caller, r *leapmuxv1.PrepareCheckoutPinRequest, sender channel.ResponseWriter) {
	if !caller.IsDirectAccount() || !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
		sendPermissionDenied(sender, "pinning requires direct account and file read access")
		return
	}
	path, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	loc, err := capturePin(ctx, path)
	if err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	if svc.ReserveCheckoutPin == nil {
		sendFailedPrecondition(sender, "the Hub cannot reserve pins")
		return
	}
	reservation, err := svc.ReserveCheckoutPin(ctx)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	if !caller.UserID.Matches(reservation.GetOwnerUserId()) || !id.IsGenerated(reservation.GetPinId()) || !svc.RegisteredBy().Matches(reservation.GetOwnerUserId()) {
		sendPermissionDenied(sender, "the pin reservation does not match this account")
		return
	}
	if err := loc.verify(ctx); err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	data, err := json.Marshal(loc.Identity)
	if err == nil {
		err = svc.Queries.InsertCheckoutPin(ctx, db.InsertCheckoutPinParams{OwnerUserID: caller.UserID.String(), PinID: reservation.PinId, Path: loc.Path, IdentityJson: string(data)})
	}
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.PrepareCheckoutPinResponse{PinId: reservation.PinId})
}

func readPin(ctx context.Context, row db.CheckoutPinPayload) (*pinnedLocation, leapmuxv1.CheckoutPinState) {
	loc := &pinnedLocation{Path: row.Path}
	if !filepath.IsAbs(row.Path) || json.Unmarshal([]byte(row.IdentityJson), &loc.Identity) != nil || !loc.Identity.Directory.known() {
		return nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN
	}
	if _, err := os.Lstat(row.Path); errors.Is(err, os.ErrNotExist) {
		return nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_MISSING
	}
	if err := loc.verify(ctx); err != nil {
		if errors.Is(err, errPinChanged) || errors.Is(err, errSelectedWorktreeNotDirectory) || errors.Is(err, os.ErrNotExist) {
			return nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED
		}
		return nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_INACCESSIBLE
	}
	return loc, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_READY
}

func (svc *Service) resolveCheckoutPins(ctx context.Context, caller channel.Caller, r *leapmuxv1.ResolveCheckoutPinsRequest, sender channel.ResponseWriter) {
	ids := r.GetPinIds()
	if len(ids) > contracts.MaxArtifactBatch {
		sendInvalidArgument(sender, "too many pins")
		return
	}
	locations := make(map[string]*leapmuxv1.CheckoutPinLocation, len(ids))
	reply := &leapmuxv1.ResolveCheckoutPinsResponse{}
	for _, pin := range ids {
		if !id.IsGenerated(pin) || locations[pin] != nil {
			sendInvalidArgument(sender, "invalid or duplicate pin ID")
			return
		}
		loc := &leapmuxv1.CheckoutPinLocation{PinId: pin, State: leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN}
		locations[pin] = loc
		reply.Locations = append(reply.Locations, loc)
	}
	if len(ids) > 0 {
		user, ok := userid.OwnerFilter(caller.UserID)
		if !ok {
			sendPermissionDenied(sender, "the request has no owner")
			return
		}
		rows, err := svc.Queries.ListCheckoutPins(ctx, db.ListCheckoutPinsParams{OwnerUserID: user, PinIds: ids})
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		type resolvedPin struct {
			loc   *pinnedLocation
			state leapmuxv1.CheckoutPinState
		}
		resolved := make([]resolvedPin, len(rows))
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for i, row := range rows {
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, r db.CheckoutPinPayload) {
				defer wg.Done()
				defer func() { <-sem }()
				loc, state := readPin(ctx, r)
				resolved[idx] = resolvedPin{loc: loc, state: state}
			}(i, row)
		}
		wg.Wait()
		for i, row := range rows {
			locations[row.PinID].State = resolved[i].state
			if resolved[i].loc != nil {
				locations[row.PinID].Path = resolved[i].loc.Path
			}
		}
	}
	sendProtoResponse(sender, reply)
}

func (svc *Service) verifyCheckoutPin(ctx context.Context, owner userid.UserID, pinID, path string) (*pinnedLocation, error) {
	if pinID == "" {
		return nil, nil
	}
	if !id.IsGenerated(pinID) || !filepath.IsAbs(path) {
		return nil, errPinChanged
	}
	literal, err := validate.ResolveLiteralPath(path, svc.HomeDir)
	if err != nil {
		return nil, errPinChanged
	}
	user, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errPinChanged
	}
	rows, err := svc.Queries.ListCheckoutPins(ctx, db.ListCheckoutPinsParams{OwnerUserID: user, PinIds: []string{pinID}})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || !pathutil.SamePath(literal, rows[0].Path) {
		return nil, errPinChanged
	}
	loc, _ := readPin(ctx, rows[0])
	if loc == nil {
		return nil, errPinChanged
	}
	return loc, nil
}

func (svc *Service) verifyPinnedGit(ctx context.Context, owner userid.UserID, pinID, path string) (*pinnedLocation, error) {
	loc, err := svc.verifyCheckoutPin(ctx, owner, pinID, path)
	if err != nil {
		return nil, err
	}
	if loc != nil && loc.Identity.Git == nil {
		return nil, errPinChanged
	}
	return loc, nil
}

// ReconcileCheckoutPins removes only descriptors the Hub confirmed as retired.
func (svc *Service) ReconcileCheckoutPins(ctx context.Context) error {
	owner, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok || svc.CheckPinRetirement == nil {
		return nil
	}
	var after string
	for {
		ids, err := svc.Queries.ListPinCandidates(ctx, db.ListPinCandidatesParams{OwnerUserID: owner, AfterID: after, PageSize: contracts.MaxArtifactBatch + 1})
		if err != nil || len(ids) == 0 {
			return err
		}
		more := len(ids) > contracts.MaxArtifactBatch
		if more {
			ids = ids[:contracts.MaxArtifactBatch]
		}
		resp, err := svc.CheckPinRetirement(ctx, ids)
		if err != nil {
			return err
		}
		if resp.GetOwnerUserId() != owner || !svc.RegisteredBy().Matches(owner) {
			return errors.New("the pin retirement owner changed")
		}
		requested := make(map[string]bool, len(ids))
		for _, pin := range ids {
			requested[pin] = true
		}
		for _, pin := range resp.RetiredPinIds {
			if !requested[pin] {
				return errors.New("unexpected pin retirement proof")
			}
		}
		if len(resp.RetiredPinIds) > 0 {
			if err := svc.Queries.DeleteCheckoutPins(ctx, db.DeleteCheckoutPinsParams{OwnerUserID: owner, PinIds: resp.RetiredPinIds}); err != nil {
				return err
			}
		}
		if !more {
			return nil
		}
		after = ids[len(ids)-1]
	}
}
