package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

// A pin follows a path across remounts and directory replacements. Git paths
// distinguish a checkout from a plain folder and detect redirected worktrees.
type pinGitPaths struct {
	GitDir    string `json:"gitDir"`
	CommonDir string `json:"commonDir"`
}

type locationIdentity struct {
	Git *pinGitPaths `json:"git,omitempty"`
}

type pinnedLocation struct {
	Path     string
	Identity locationIdentity
}

var errPinChanged = errors.New("the pinned location changed or is unavailable. Inspect it again")

func registerCheckoutPinHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, dispatchTracked, svc.prepareCheckoutPin)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceResolveSidebarLocationsProcedure, dispatchPlain, svc.resolveSidebarLocations)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure, dispatchPlain, svc.resolveCheckoutPins)
}

func capturePin(ctx context.Context, path string) (*pinnedLocation, error) {
	loc, _, err := capturePinDetails(ctx, path)
	return loc, err
}

func capturePinDetails(ctx context.Context, path string) (*pinnedLocation, *gitPathInfo, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, nil, err
	}
	canonical, err = validate.ResolveLiteralPath(canonical, "")
	if err != nil {
		return nil, nil, err
	}
	if _, err := verifyWorktreeDirectory(canonical); err != nil {
		return nil, nil, err
	}
	canonical, err = nativeDirectory(canonical)
	if err != nil {
		return nil, nil, err
	}
	info, err := queryGitPathInfo(ctx, canonical)
	loc := &pinnedLocation{Path: canonical}
	if err == nil {
		loc.Path, err = validate.ResolveLiteralPath(info.TopLevel, "")
		if err != nil {
			return nil, nil, err
		}
		if !utf8.ValidString(info.GitDir) || !utf8.ValidString(info.CommonDir) {
			return nil, nil, errors.New("the Git directory path is not valid UTF-8")
		}
		for _, dir := range []string{info.GitDir, info.CommonDir} {
			if _, err := verifyWorktreeDirectory(dir); err != nil {
				return nil, nil, err
			}
		}
		loc.Identity.Git = &pinGitPaths{GitDir: info.GitDir, CommonDir: info.CommonDir}
		return loc, info, nil
	} else if !errors.Is(err, errNotGitRepo) {
		return nil, nil, err
	}
	return loc, nil, nil
}

// Only the private pin resolution response includes these details. A launch
// or Git operation still reports errPinChanged without disclosing paths.
type pinMismatch string

func (m pinMismatch) Error() string { return errPinChanged.Error() }
func (m pinMismatch) Unwrap() error { return errPinChanged }

func comparePinPath(label, saved, current string) error {
	if saved != current {
		return pinMismatch(fmt.Sprintf("%s path changed from %q to %q.", label, saved, current))
	}
	return nil
}

func (p *pinGitPaths) sameRepository(commonDir string) bool {
	return p != nil && p.CommonDir == commonDir
}

func (p *pinGitPaths) compare(other *pinGitPaths) error {
	switch {
	case p == nil && other == nil:
		return nil
	case p == nil:
		return pinMismatch("The folder is now a Git checkout.")
	case other == nil:
		return pinMismatch("The folder is no longer a Git checkout.")
	}
	if err := comparePinPath("Shared Git directory", p.CommonDir, other.CommonDir); err != nil {
		return err
	}
	return comparePinPath("Worktree Git directory", p.GitDir, other.GitDir)
}

func (p *pinnedLocation) compare(other *pinnedLocation) error {
	if err := comparePinPath("Folder", p.Path, other.Path); err != nil {
		return err
	}
	return p.Identity.Git.compare(other.Identity.Git)
}

func (p *pinnedLocation) verify(ctx context.Context) error {
	if p == nil {
		return nil
	}
	_, err := p.recheck(ctx)
	return err
}

func (p *pinnedLocation) recheck(ctx context.Context) (*gitPathInfo, error) {
	if _, err := validate.ResolveLiteralPath(p.Path, ""); err != nil {
		return nil, err
	}
	current, info, err := capturePinDetails(ctx, p.Path)
	if err != nil {
		return nil, err
	}
	return info, p.compare(current)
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

func readPin(ctx context.Context, row db.CheckoutPinPayload) (*pinnedLocation, leapmuxv1.CheckoutPinState, string) {
	loc, _, state, mismatch := readPinDetails(ctx, row)
	return loc, state, mismatch
}

func readPinDetails(ctx context.Context, row db.CheckoutPinPayload) (*pinnedLocation, *gitPathInfo, leapmuxv1.CheckoutPinState, string) {
	var identity *locationIdentity
	if !filepath.IsAbs(row.Path) || json.Unmarshal([]byte(row.IdentityJson), &identity) != nil || identity == nil {
		return nil, nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN, ""
	}
	if _, err := os.Lstat(row.Path); errors.Is(err, os.ErrNotExist) {
		return nil, nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_MISSING, ""
	}
	loc := &pinnedLocation{Path: row.Path, Identity: *identity}
	info, err := loc.recheck(ctx)
	const replaced = leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED
	var mismatch pinMismatch
	switch {
	case err == nil:
		return loc, info, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_READY, ""
	case errors.As(err, &mismatch):
		return nil, nil, replaced, string(mismatch)
	case errors.Is(err, errSelectedWorktreeNotDirectory):
		return nil, nil, replaced, "The saved path is no longer a folder."
	case errors.Is(err, os.ErrNotExist):
		return nil, nil, replaced, "The folder exists, but a linked path or Git directory is missing."
	default:
		return nil, nil, leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_INACCESSIBLE, ""
	}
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
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		canReadGit := caller.Allows(leapmuxv1.Scope_SCOPE_GIT_READ)
		for _, row := range rows {
			// The owner and pin ID identify one row and one reply entry.
			result := locations[row.PinID]
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				loc, info, state, mismatch := readPinDetails(ctx, row)
				result.State, result.Mismatch = state, mismatch
				if loc != nil && info != nil && canReadGit {
					remote := gitutil.ReadRemoteIdentity(ctx, loc.Path)
					result.Git = &leapmuxv1.CheckoutPinGitDetails{
						RepoRoot:      info.RepoRoot,
						RepoLabel:     filepath.Base(info.RepoRoot),
						BranchName:    branchOrShortSHA(info),
						OriginUrl:     remote.OriginURL,
						RepositoryKey: remote.RepositoryKey,
						IsWorktree:    info.IsWorktree,
					}
				}
				if result.State != leapmuxv1.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN {
					if path, err := validate.ResolveLiteralPath(row.Path, ""); err == nil {
						result.Path = path
					}
				}
			})
		}
		wg.Wait()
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
	// A case-insensitive spelling is valid only if the filesystem resolves
	// it to the exact directory saved in the pin.
	actual, err := nativeDirectory(literal)
	if err != nil || actual != rows[0].Path {
		return nil, errPinChanged
	}
	loc, _, _ := readPin(ctx, rows[0])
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
