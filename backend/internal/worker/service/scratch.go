package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

const scratchPageSize = 50

const (
	scratchBaseMarker   = "scratch-base-id"
	scratchMetadataDir  = ".leapmux"
	scratchFolderMarker = "scratch-token"
)

var errScratchBaseChanged = errors.New("the Scratch directory changed")

type scratchIdentity struct{ BaseToken, DirectoryToken string }

type scratchAllocation struct {
	base                      *markerDirectory
	path                      string
	identity                  scratchIdentity
	childGuard, metadataGuard *gitutil.DirectoryGuard
	row                       db.InsertScratchFolderParams
}

// A paged read can wait for a transaction. Do it without scratchMu and
// check the owner object again before installing any result.
func (svc *Service) loadScratchBaseToken(ctx context.Context, owner userid.UserID, registered map[string]bool) (string, error) {
	user, ok := userid.OwnerFilter(owner)
	if !ok {
		return "", errCreationOwnerMissing
	}
	var expected, after string
	for {
		rows, err := svc.Queries.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: user, AfterID: after, PageSize: scratchPageSize})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			var saved scratchIdentity
			if json.Unmarshal([]byte(row.IdentityJson), &saved) != nil || !id.IsGenerated(saved.BaseToken) || expected != "" && expected != saved.BaseToken {
				return "", errScratchBaseChanged
			}
			expected = saved.BaseToken
			if registered != nil {
				registered[row.ScratchID] = true
			}
			after = row.ScratchID
		}
		if len(rows) < scratchPageSize {
			return expected, nil
		}
	}
}

func (svc *Service) inspectScratchInventory(ctx context.Context) {
	owner := svc.owner.Load()
	if owner == nil || svc.Queries == nil || svc.DataDir == "" {
		return
	}
	base, err := svc.scratchBase()
	if err != nil {
		return
	}
	registered := make(map[string]bool)
	token, err := svc.loadScratchBaseToken(ctx, owner.id, registered)
	if err != nil {
		slog.Warn("Cannot check the Scratch inventory", "error", err)
		return
	}
	svc.scratchMu.Lock()
	if svc.owner.Load() != owner {
		svc.scratchMu.Unlock()
		return
	}
	if svc.scratchBaseToken == "" {
		svc.scratchBaseToken = token
	}
	expected := svc.scratchBaseToken
	svc.scratchMu.Unlock()
	root, err := openScratchBase(base, expected)
	if errors.Is(err, os.ErrNotExist) && expected == "" {
		return
	}
	if err != nil {
		slog.Warn("Keeping an unverified Scratch directory", "path", base, "error", err)
		return
	}
	defer root.close()
	entries, err := root.readEntryNames()
	if err != nil {
		slog.Warn("Cannot list Scratch folders", "error", err)
		return
	}
	for _, name := range entries {
		if name != scratchBaseMarker && !registered[name] {
			slog.Warn("Keeping an unverified Scratch folder", "path", filepath.Join(base, name))
		}
	}
}

func registerScratchHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure, dispatchPlain, svc.listScratchFolders)
}

func (svc *Service) scratchBase() (string, error) {
	data, err := nativeDirectory(svc.DataDir)
	if err != nil {
		return "", fmt.Errorf("cannot find the Worker data directory: %w", err)
	}
	return filepath.Join(data, "scratch"), nil
}

func openScratchBase(base, expected string) (*markerDirectory, error) {
	parent, err := openMarkerDirectory(filepath.Dir(base))
	if err != nil {
		return nil, err
	}
	defer parent.close()
	root, err := parent.openChild("scratch")
	if err != nil {
		if expected != "" {
			return nil, errScratchBaseChanged
		}
		return nil, err
	}
	token, err := readDirectoryMarker(root, scratchBaseMarker)
	if err != nil || expected != "" && token != expected {
		root.close()
		return nil, errScratchBaseChanged
	}
	return root, nil
}

func (svc *Service) createScratchFolder(ctx context.Context, owner userid.UserID) (*scratchAllocation, error) {
	return svc.createScratchWithHooks(ctx, owner, svc.scratchMarkerHooks)
}

func (svc *Service) createScratchWithHooks(ctx context.Context, owner userid.UserID, hooks *markerHooks) (*scratchAllocation, error) {
	registration := svc.owner.Load()
	if registration == nil || !registration.id.MatchesUser(owner) {
		return nil, errCreationOwnerMissing
	}
	base, err := svc.scratchBase()
	if err != nil {
		return nil, err
	}
	if _, err := preflightGitRepository(ctx, filepath.Dir(base)); !errors.Is(err, errNotGitRepo) {
		return nil, errors.New("the Worker data directory must be outside Git to use Scratch")
	}
	svc.scratchMu.Lock()
	expected := svc.scratchBaseToken
	svc.scratchMu.Unlock()
	if expected == "" {
		expected, err = svc.loadScratchBaseToken(ctx, owner, nil)
		if err != nil {
			return nil, err
		}
	}
	data, err := openMarkerDirectory(filepath.Dir(base))
	if err != nil {
		return nil, err
	}
	defer data.close()
	data.hooks = hooks
	root, token, err := svc.prepareScratchBase(ctx, registration, data, expected)
	if err != nil {
		return nil, err
	}
	allocation, err := allocateScratch(root, token, owner.String())
	if err != nil {
		root.close()
		return nil, err
	}
	if registration != svc.owner.Load() {
		allocation.close()
		return nil, errCreationOwnerMissing
	}
	return allocation, nil
}

// Only the creator of a new base can initialize its marker. Never infer
// ownership of an existing unmarked directory from a missing database row.
func (svc *Service) prepareScratchBase(ctx context.Context, owner *workerOwner, data *markerDirectory, expected string) (*markerDirectory, string, error) {
	svc.scratchMu.Lock()
	defer svc.scratchMu.Unlock()
	if owner != svc.owner.Load() {
		return nil, "", errCreationOwnerMissing
	}
	if svc.scratchBaseToken != "" {
		if expected != "" && expected != svc.scratchBaseToken {
			return nil, "", errScratchBaseChanged
		}
		expected = svc.scratchBaseToken
	}
	root, err := data.openChild("scratch")
	fresh := errors.Is(err, os.ErrNotExist) && expected == ""
	if fresh {
		root, err = data.mkdir("scratch")
	}
	if err != nil {
		return nil, "", errors.Join(errScratchBaseChanged, err)
	}
	if _, err := preflightGitRepository(ctx, root.path); !errors.Is(err, errNotGitRepo) {
		root.close()
		return nil, "", errors.New("the Scratch directory cannot be inside a Git repository")
	}
	if fresh {
		expected = id.Generate()
		if err := root.createMarker(scratchBaseMarker, expected, singleWriterMarker); err != nil {
			root.close()
			return nil, "", err
		}
	}
	// No saved or cached proof confirms an existing base's file barrier.
	token, err := readScratchBaseMarker(root, expected == "")
	if err != nil || expected != "" && token != expected {
		root.close()
		return nil, "", errors.Join(errScratchBaseChanged, err)
	}
	if svc.scratchBaseToken == "" {
		// Reconfirm an interrupted first publication before using its evidence.
		if !fresh {
			err = root.sync()
		}
		if err == nil {
			err = data.sync()
		}
		if err != nil {
			root.close()
			return nil, "", err
		}
	}
	svc.scratchBaseToken = token
	return root, token, nil
}

func readScratchBaseMarker(root *markerDirectory, ensureDurable bool) (string, error) {
	if !ensureDurable {
		return readDirectoryMarker(root, scratchBaseMarker)
	}
	marker, err := root.openMarker(scratchBaseMarker)
	if err != nil {
		return "", err
	}
	defer func() { _ = marker.Close() }()
	token, err := readMarkerToken(marker)
	if err != nil {
		return "", err
	}
	if err := root.syncMarkerFile(marker, scratchBaseMarker); err != nil {
		return "", err
	}
	if err := root.verify(); err != nil {
		return "", err
	}
	return token, nil
}

func allocateScratch(root *markerDirectory, baseToken, user string) (*scratchAllocation, error) {
	scratchID := id.Generate()
	child, err := root.mkdir(scratchID)
	if err != nil {
		return nil, err
	}
	defer child.close()
	a := &scratchAllocation{base: root, path: child.path, identity: scratchIdentity{BaseToken: baseToken, DirectoryToken: id.Generate()}, row: db.InsertScratchFolderParams{OwnerUserID: user, ScratchID: scratchID}}
	saved, err := json.Marshal(a.identity)
	if err != nil {
		return nil, err
	}
	a.row.IdentityJson = string(saved)
	a.childGuard, err = guardScratchDirectory(child)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			a.closeGuards()
		}
	}()
	metadata, err := child.mkdir(scratchMetadataDir)
	if err != nil {
		return nil, err
	}
	defer metadata.close()
	a.metadataGuard, err = guardScratchDirectory(metadata)
	if err != nil {
		return nil, err
	}
	if err := a.verifyGuards(); err != nil {
		return nil, err
	}
	if err := metadata.createMarker(scratchFolderMarker, a.identity.DirectoryToken, singleWriterMarker); err != nil {
		return nil, err
	}
	if err := child.sync(); err != nil {
		return nil, err
	}
	if err := root.sync(); err != nil {
		return nil, err
	}
	if err := a.verify(); err != nil {
		return nil, err
	}
	success = true
	return a, nil
}

func guardScratchDirectory(d *markerDirectory) (*gitutil.DirectoryGuard, error) {
	guard, err := gitutil.OpenDirectoryGuard(d.path)
	if err != nil {
		return nil, err
	}
	if err = d.verify(); err != nil || guard.Path() != d.path {
		_ = guard.Close()
		return nil, errors.New("the Scratch directory moved")
	}
	return guard, nil
}

func openScratchMetadata(base *markerDirectory, scratchID string) (*markerDirectory, error) {
	if !id.IsGenerated(scratchID) {
		return nil, errInvalidMarker
	}
	child, err := base.openChild(scratchID)
	if err != nil {
		return nil, err
	}
	defer child.close()
	return child.openChild(scratchMetadataDir)
}

func (a *scratchAllocation) verifyGuards() error {
	return errors.Join(a.base.verify(), a.childGuard.Verify(), a.metadataGuard.Verify())
}

func (a *scratchAllocation) verify() error {
	if err := a.verifyGuards(); err != nil {
		return err
	}
	if !scratchMatches(a.base.path, db.ScratchFolder{ScratchID: a.row.ScratchID, OwnerUserID: a.row.OwnerUserID, IdentityJson: a.row.IdentityJson}) {
		return errors.New("the new Scratch folder changed")
	}
	return nil
}

func (a *scratchAllocation) closeGuards() {
	if a.metadataGuard != nil {
		_ = a.metadataGuard.Close()
		a.metadataGuard = nil
	}
	if a.childGuard != nil {
		_ = a.childGuard.Close()
		a.childGuard = nil
	}
}
func (a *scratchAllocation) close() { a.closeGuards(); a.base.close() }

func (a *scratchAllocation) finish(op *creationOperation) {
	defer a.close()
	if op.persisted {
		return
	}
	if op.commitAttempted {
		slog.Warn("The Scratch folder may have committed. Keeping it", "path", a.path)
		return
	}
	if err := a.rollback(); err != nil {
		slog.Warn("Keeping the remaining Scratch files", "path", a.path, "error", err)
	}
}

func onlyScratchEntry(d *markerDirectory, want string) error {
	entries, err := d.readEntryNames()
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0] != want {
		return errors.New("the Scratch folder contains other files")
	}
	return nil
}

// A late writer can leave an unregistered directory. Only empty directories
// may be removed after unlinking the token. Never remove a tree recursively.
func (a *scratchAllocation) rollback() error {
	if err := a.verify(); err != nil {
		return err
	}
	child, err := a.base.openChild(a.row.ScratchID)
	if err != nil {
		return err
	}
	if err := a.removeScratchMetadata(child); err != nil {
		child.close()
		return err
	}
	child.close()
	token, err := readDirectoryMarker(a.base, scratchBaseMarker)
	if err != nil || token != a.identity.BaseToken {
		return errScratchBaseChanged
	}
	if err := errors.Join(a.base.verify(), a.childGuard.Verify()); err != nil {
		return err
	}
	if err := a.base.removeEmptyChild(a.row.ScratchID); err != nil {
		return err
	}
	_ = a.childGuard.Close()
	a.childGuard = nil
	return a.base.sync()
}

func (a *scratchAllocation) removeScratchMetadata(child *markerDirectory) error {
	if err := onlyScratchEntry(child, scratchMetadataDir); err != nil {
		return err
	}
	meta, err := child.openChild(scratchMetadataDir)
	if err != nil {
		return err
	}
	if err = a.removeScratchToken(meta); err != nil {
		meta.close()
		return err
	}
	meta.close()
	if err := a.verifyGuards(); err != nil {
		return err
	}
	if err := child.removeEmptyChild(scratchMetadataDir); err != nil {
		return err
	}
	_ = a.metadataGuard.Close()
	a.metadataGuard = nil
	return child.sync()
}

func (a *scratchAllocation) removeScratchToken(meta *markerDirectory) error {
	if err := onlyScratchEntry(meta, scratchFolderMarker); err != nil {
		return err
	}
	if err := a.verifyGuards(); err != nil {
		return err
	}
	if err := meta.removeMarker(scratchFolderMarker, a.identity.DirectoryToken); err != nil {
		return err
	}
	return meta.sync()
}

// takeLaunchGuards transfers the original allocation handles after its row
// commits and the allocation can no longer roll back.
func (a *scratchAllocation) takeLaunchGuards() *directoryGuards {
	guards := scratchLaunchGuards(a.childGuard, a.metadataGuard)
	a.childGuard, a.metadataGuard = nil, nil
	return guards
}

func scratchLaunchGuards(child, metadata *gitutil.DirectoryGuard) *directoryGuards {
	return &directoryGuards{handles: map[string]*gitutil.DirectoryGuard{
		child.Path():    child,
		metadata.Path(): metadata,
	}}
}

// A retained folder can be restored before admission. Keep handles to both
// directories across the saved token check and up to process dispatch.
func (svc *Service) guardScratchFolder(ctx context.Context, owner userid.UserID, scratchID, path string) (*directoryGuards, error) {
	if !id.IsGenerated(scratchID) {
		return nil, errors.New("invalid Scratch folder ID")
	}
	base, err := svc.scratchBase()
	if err != nil {
		return nil, err
	}
	if path != filepath.Join(base, scratchID) {
		return nil, errors.New("the Scratch folder moved or was replaced")
	}
	guards, err := openScratchLaunchGuards(base, scratchID)
	if err != nil {
		return nil, fmt.Errorf("the Scratch folder moved or was replaced: %w", err)
	}
	if err := errors.Join(svc.verifyScratchFolder(ctx, owner, scratchID, path), guards.verify()); err != nil {
		guards.close()
		return nil, err
	}
	return guards, nil
}

func openScratchLaunchGuards(base, scratchID string) (*directoryGuards, error) {
	root, err := openMarkerDirectory(base)
	if err != nil {
		return nil, err
	}
	defer root.close()
	child, err := root.openChild(scratchID)
	if err != nil {
		return nil, err
	}
	defer child.close()
	childGuard, err := guardScratchDirectory(child)
	if err != nil {
		return nil, err
	}

	metadata, err := child.openChild(scratchMetadataDir)
	if err != nil {
		_ = childGuard.Close()
		return nil, err
	}
	defer metadata.close()
	metadataGuard, err := guardScratchDirectory(metadata)
	if err != nil {
		_ = childGuard.Close()
		return nil, err
	}
	return scratchLaunchGuards(childGuard, metadataGuard), nil
}

func (svc *Service) verifyScratchFolder(ctx context.Context, owner userid.UserID, scratchID, path string) error {
	if !id.IsGenerated(scratchID) {
		return errors.New("invalid Scratch folder ID")
	}
	user, ok := userid.OwnerFilter(owner)
	if !ok {
		return errCreationOwnerMissing
	}
	row, err := svc.Queries.GetScratchFolder(ctx, db.GetScratchFolderParams{OwnerUserID: user, ScratchID: scratchID})
	if err != nil {
		return errors.New("the Scratch folder is unavailable")
	}
	base, err := svc.scratchBase()
	if err != nil {
		return err
	}
	if path != filepath.Join(base, scratchID) || row.OwnerUserID != user || !scratchMatches(base, row) {
		return errors.New("the Scratch folder moved or was replaced")
	}
	return nil
}

func scratchMatches(base string, row db.ScratchFolder) bool {
	if !id.IsGenerated(row.ScratchID) {
		return false
	}
	var loc scratchIdentity
	if row.OwnerUserID == "" || json.Unmarshal([]byte(row.IdentityJson), &loc) != nil || !id.IsGenerated(loc.BaseToken) || !id.IsGenerated(loc.DirectoryToken) || loc.DirectoryToken == row.ScratchID || loc.BaseToken == loc.DirectoryToken {
		return false
	}
	root, err := openScratchBase(base, loc.BaseToken)
	if err != nil {
		return false
	}
	defer root.close()
	metadata, err := openScratchMetadata(root, row.ScratchID)
	if err != nil {
		return false
	}
	defer metadata.close()
	actual, err := readDirectoryMarker(metadata, scratchFolderMarker)
	return err == nil && actual == loc.DirectoryToken
}

func (svc *Service) listScratchFolders(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListScratchFoldersRequest, sender channel.ResponseWriter) {
	after := r.GetAfterId()
	if after != "" && !id.IsGenerated(after) {
		sendInvalidArgument(sender, "invalid Scratch cursor")
		return
	}
	base, err := svc.scratchBase()
	if err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	user, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "the request has no owner")
		return
	}
	rows, err := svc.Queries.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: user, AfterID: after, PageSize: scratchPageSize + 1})
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	reply := &leapmuxv1.ListScratchFoldersResponse{}
	if len(rows) > scratchPageSize {
		rows = rows[:scratchPageSize]
		reply.NextAfterId = rows[len(rows)-1].ScratchID
	}
	for _, row := range rows {
		if scratchMatches(base, row) {
			reply.Folders = append(reply.Folders, &leapmuxv1.ScratchFolder{ScratchId: row.ScratchID, Path: filepath.Join(base, row.ScratchID), CreatedAt: timefmt.Format(row.CreatedAt.Time)})
		}
	}
	sendProtoResponse(sender, reply)
}
