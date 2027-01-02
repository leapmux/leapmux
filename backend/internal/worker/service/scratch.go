package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"google.golang.org/grpc/codes"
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
	registerUserOnly(d, leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure, dispatchTracked, svc.deleteScratchFolder)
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

// finish releases the allocation. It removes the folder of a creation that the Worker did not store.
// removeRefusedScratch does so for a stored creation that the Hub refuses.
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
	scratchRoot := filepath.Join(base, scratchID)
	if !nativePathContains(scratchRoot, path) {
		return nil, errors.New("the Scratch folder moved or was replaced")
	}
	guards, err := openScratchLaunchGuards(base, scratchID)
	if err != nil {
		return nil, fmt.Errorf("the Scratch folder moved or was replaced: %w", err)
	}
	if path != scratchRoot {
		if err := guards.add(path); err != nil {
			guards.close()
			return nil, fmt.Errorf("the Scratch folder moved or was replaced: %w", err)
		}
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
	if !nativePathContains(filepath.Join(base, scratchID), path) || row.OwnerUserID != user || !scratchMatches(base, row) {
		return errors.New("the Scratch folder moved or was replaced")
	}
	return nil
}

// scratchFolderOf inspects dir against the Worker's Scratch base directory.
// inScratch is true when either the raw or canonicalized path lies under the
// Scratch base directory (including nested subdirectories of a Scratch folder).
// When the canonicalized path stays strictly under the canonical Scratch base
// and a link inside the base did not redirect to a different child,
// scratchID is the top-level Scratch folder ID, canonicalDir is the resolved native path,
// and isRoot reports whether canonicalDir is the Scratch folder root itself (not a subdirectory).
func (svc *Service) scratchFolderOf(dir string) (scratchID, canonicalDir string, isRoot, inScratch bool) {
	if dir == "" || svc.DataDir == "" {
		return "", "", false, false
	}
	base, err := svc.scratchBase()
	if err != nil {
		base = filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch")
	}
	rawBase := filepath.Join(svc.DataDir, "scratch")
	selected, err := nativeDirectory(dir)
	if err != nil {
		selected = pathutil.Canonicalize(dir)
	}
	inCanonical := nativePathContains(base, selected) && selected != base
	inRawBase := pathutil.HasPathPrefix(dir, base) && !pathutil.SamePath(dir, base)
	inRawUnresolved := pathutil.HasPathPrefix(dir, rawBase) && !pathutil.SamePath(dir, rawBase)
	inRaw := inRawBase || inRawUnresolved
	if !inCanonical && !inRaw {
		return "", "", false, false
	}
	if !inCanonical {
		return "", "", false, true
	}
	rel, err := filepath.Rel(base, selected)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", "", false, true
	}
	first, _, hasChild := strings.Cut(rel, string(filepath.Separator))
	// A generated child ID selects its own database row. Never let a
	// link inside the base choose the identity of a different child.
	if inRaw {
		rawRoot := rawBase
		if inRawBase {
			rawRoot = base
		}
		rawRel, relErr := filepath.Rel(rawRoot, filepath.Clean(dir))
		if relErr != nil || rawRel == "." || strings.HasPrefix(rawRel, "..") {
			return "", "", false, true
		}
		rawFirst, _, _ := strings.Cut(rawRel, string(filepath.Separator))
		if rawFirst != first {
			return "", "", false, true
		}
	}
	return first, selected, !hasChild, true
}

// retainedScratchID returns the ID of the scratch folder containing dir (including
// nested subdirectories), or "" for every other directory and for a folder that moved
// or was replaced.
func (svc *Service) retainedScratchID(ctx context.Context, owner userid.UserID, dir string) string {
	scratchID, selected, _, inScratch := svc.scratchFolderOf(dir)
	if !inScratch || scratchID == "" || svc.verifyScratchFolder(ctx, owner, scratchID, selected) != nil {
		return ""
	}
	return scratchID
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

const (
	scratchInUseBlock    = "a tab uses this folder; close the tab first, also when it is in an archived workspace"
	scratchStoppingBlock = "a tab in this folder is still stopping"
	// A linked worktree has its commits in the repository that it belongs to.
	scratchRepositoryInUseBlock = "a tab works in a worktree of a repository in this folder; close the tab first, also when it is in an archived workspace"
)

var errScratchByAgent = &rpcStatusError{code: codes.PermissionDenied, message: msgDeleteScratchFolder}

func (svc *Service) deleteScratchFolder(ctx context.Context, caller channel.Caller, r *leapmuxv1.DeleteScratchFolderRequest, sender channel.ResponseWriter) {
	if err := svc.removeScratch(ctx, caller.UserID, r.GetScratchId()); err != nil {
		sendStatusError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteScratchFolderResponse{})
}

// removeScratch deletes one scratch folder with every file in it. A deleted folder cannot come
// back, so it refuses each folder that a tab still uses, with the cause *folderInUseError. The
// causes errScratchGone and errScratchReplaced do not pass with time, and every other fault can.
//
// It does not know who asks, so the caller must refuse an agent.
func (svc *Service) removeScratch(ctx context.Context, owner userid.UserID, scratchID string) error {
	folder, err := svc.readScratchFolder(ctx, owner, scratchID)
	if err != nil {
		return err
	}
	// The wait holds no lock, so it never blocks a tab that opens. removeUnusedScratch
	// decides every refusal.
	if err := svc.awaitScratchTeardown(ctx, owner, folder.path); err != nil {
		return withStatus(codes.FailedPrecondition, err)
	}
	err = svc.removeUnusedScratch(ctx, folder, removeOwnFolder)
	if _, inUse := errors.AsType[*folderInUseError](err); err != nil && !inUse {
		slog.Warn("Cannot delete the Scratch folder", "path", folder.path, "error", err)
	}
	return err
}

// removeRefusedScratch removes the scratch folder that a creation made before the Hub refused the
// tab. The refusal can take hours to arrive, and a file or another tab can be in the folder then.
// Such a folder stays, and the user finds it in the list of the scratch folders.
//
// The caller closes the refused tab first, because that tab uses the folder until then. Each step
// works again after a stop of the Worker.
func (svc *Service) removeRefusedScratch(ctx context.Context, creation db.TabCreation) error {
	if creation.CreatedScratchID == "" {
		return nil
	}
	owner, ok := userid.New(creation.UserID)
	if !ok {
		return errCreationOwnerMissing
	}
	checkCtx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()
	folder, err := svc.readScratchFolder(checkCtx, owner, creation.CreatedScratchID)
	if err == nil {
		err = svc.removeUnusedScratchWith(checkCtx, folder, removeEmptyScratchFolder)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, errScratchGone) {
		if _, refused := errors.AsType[*rpcStatusError](err); !refused {
			return err
		}
		slog.Warn("Keeping the Scratch folder of a refused tab", "tab_id", creation.TabID, "scratch_id", creation.CreatedScratchID, "error", err)
	}
	return svc.Queries.ForgetCreatedScratch(ctx, db.ForgetCreatedScratchParams{
		UserID: owner.String(), WorkerID: creation.WorkerID, TabID: creation.TabID, State: creationRejected,
	})
}

var (
	// errScratchGone says that the Worker has no row of a scratch folder, so nothing is left to remove.
	errScratchGone         = errors.New("the Scratch folder does not exist")
	errScratchReplaced     = errors.New("the Scratch folder moved or was replaced, so LeapMux does not delete it")
	errScratchOwnerMissing = errors.New("the request has no owner")
)

// storedScratchFolder is one scratch folder with its place on the disk.
type storedScratchFolder struct {
	owner      userid.UserID
	row        db.ScratchFolder
	base, path string
}

func (svc *Service) readScratchFolder(ctx context.Context, owner userid.UserID, scratchID string) (storedScratchFolder, error) {
	user, ok := userid.OwnerFilter(owner)
	if !ok {
		return storedScratchFolder{}, withStatus(codes.PermissionDenied, errScratchOwnerMissing)
	}
	if !id.IsGenerated(scratchID) {
		return storedScratchFolder{}, withStatus(codes.InvalidArgument, errors.New("invalid Scratch folder ID"))
	}
	row, err := svc.Queries.GetScratchFolder(ctx, db.GetScratchFolderParams{OwnerUserID: user, ScratchID: scratchID})
	if errors.Is(err, sql.ErrNoRows) {
		return storedScratchFolder{}, withStatus(codes.NotFound, errScratchGone)
	}
	if err != nil {
		return storedScratchFolder{}, err
	}
	base, err := svc.scratchBase()
	if err != nil {
		return storedScratchFolder{}, withStatus(codes.FailedPrecondition, err)
	}
	return storedScratchFolder{owner: owner, row: row, base: base, path: filepath.Join(base, row.ScratchID)}, nil
}

// removeUnusedScratch removes a folder that no tab uses, and then its row. remove is
// removeOwnFolder, or (*os.Root).Remove for a folder that must be empty.
func (svc *Service) removeUnusedScratch(ctx context.Context, folder storedScratchFolder, remove func(*os.Root, string) error) error {
	return svc.removeUnusedScratchWith(ctx, folder, func(f storedScratchFolder) error {
		return removeScratchFolder(f, remove)
	})
}

func (svc *Service) removeUnusedScratchWith(ctx context.Context, folder storedScratchFolder, remove func(storedScratchFolder) error) error {
	user, ok := userid.OwnerFilter(folder.owner)
	if !ok {
		return withStatus(codes.PermissionDenied, errScratchOwnerMissing)
	}
	// A tab that opens now takes a shared lock on the folder until its row exists. So it
	// either finishes first and the check sees it, or it finds no folder.
	unlock := svc.worktreeLifecycle.remove(folder.path)
	defer unlock()
	lastCheck := func() error { return svc.checkScratchUnused(ctx, folder.path) }
	if err := svc.stopSideChatsIn(ctx, folder.path, lastCheck); err != nil {
		return withStatus(codes.FailedPrecondition, err)
	}
	if err := remove(folder); err != nil {
		return withStatus(codes.FailedPrecondition, err)
	}
	// The files are gone, so the row must go also when the client left.
	return svc.Queries.DeleteScratchFolder(bgCtx(), db.DeleteScratchFolderParams{OwnerUserID: user, ScratchID: folder.row.ScratchID})
}

// awaitScratchTeardown waits for each tab of the folder that is closing. Then it closes
// an open quake terminal of the folder that no tab uses, and waits for that shell also.
// It returns nil when the time for a teardown passes, because checkScratchUnused after it
// decides every refusal.
func (svc *Service) awaitScratchTeardown(ctx context.Context, owner userid.UserID, path string) error {
	deadline := svc.Clock.Now().Add(svc.reviewedRemovalTeardownWait())
	if err := svc.waitWhile(ctx, deadline, func() (bool, error) {
		// A close records its teardown before it retires the row. So read the live tabs
		// first, and a running close appears in at least one of the two reads.
		live, err := svc.liveTabsInside(ctx, path)
		if err != nil || svc.tabsClosing(owner.String(), live) {
			return err == nil, err
		}
		return svc.retiringTabInside(ctx, path)
	}); err != nil {
		return err
	}
	// A tab that keeps the folder also keeps the shell, for example one of an archived
	// workspace.
	if live, err := svc.liveTabsInside(ctx, path); err != nil || len(live) > 0 {
		return err
	}
	unused, _, err := unusedQuakeTerminals(ctx, svc.Queries, svc.QuakeTerminals.ListOpen)
	if err != nil {
		return err
	}
	for _, shell := range unused {
		inside, err := anyDirInside(path, []string{shell.WorkingDir})
		if err != nil {
			return err
		}
		if inside {
			svc.closeQuakeTerminal(shell.ID)
		}
	}
	return svc.waitWhile(ctx, deadline, func() (bool, error) {
		return anyDirInside(path, svc.QuakeTerminals.removalReferenceDirs(false))
	})
}

// checkScratchUnused refuses a folder that a tab refers to. A tab of an archived workspace
// counts, because Unarchive starts it there again, and so does an additional directory of
// an agent. The caller holds the exclusive lock of the folder.
func (svc *Service) checkScratchUnused(ctx context.Context, path string) error {
	live, err := svc.liveTabsInside(ctx, path)
	if err != nil {
		return err
	}
	if len(live) > 0 {
		return &folderInUseError{scratchInUseBlock}
	}
	linked, err := svc.liveTabUsesRepositoryInside(ctx, path)
	if err != nil {
		return err
	}
	if linked {
		return &folderInUseError{scratchRepositoryInUseBlock}
	}
	stopping, err := svc.retiringTabInside(ctx, path)
	if err == nil && !stopping {
		stopping, err = anyDirInside(path, svc.QuakeTerminals.removalReferenceDirs(true))
	}
	if err == nil && stopping {
		err = &folderInUseError{scratchStoppingBlock}
	}
	return err
}

// liveTabUsesRepositoryInside reports whether a tab outside the folder works in a checkout
// whose repository is inside it. A terminal of the folder can create such a worktree, and
// the deletion of the repository would take the commits of the worktree along.
func (svc *Service) liveTabUsesRepositoryInside(ctx context.Context, path string) (bool, error) {
	tabs, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return false, err
	}
	asked := map[string]bool{}
	for _, tab := range tabs {
		if tab.err != nil {
			return false, tab.err
		}
		for _, dir := range tab.referenceDirs() {
			if dir == "" || asked[dir] {
				continue
			}
			asked[dir] = true
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				continue
			}
			repository, err := gitutil.QueryCommonGitDir(ctx, dir)
			if isAmbiguousGitDiscoveryFailure(err) || isGitWorktreeAbsent(err) {
				continue
			}
			if err != nil {
				return false, fmt.Errorf("cannot verify the repository of %s: %w", dir, err)
			}
			if inside, err := anyDirInside(path, []string{repository}); err != nil || inside {
				return inside, err
			}
		}
	}
	return false, nil
}

func (svc *Service) liveTabsInside(ctx context.Context, path string) ([]*leapmuxv1.TabIdent, error) {
	tabs, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	var inside []*leapmuxv1.TabIdent
	for _, tab := range tabs {
		if tab.err != nil {
			return nil, tab.err
		}
		refers, err := anyDirInside(path, tab.referenceDirs())
		if err != nil {
			return nil, err
		}
		if refers {
			inside = append(inside, &leapmuxv1.TabIdent{TabType: tab.key.tabType, TabId: tab.key.tabID})
		}
	}
	return inside, nil
}

func (svc *Service) retiringTabInside(ctx context.Context, path string) (bool, error) {
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return false, err
	}
	dirs, err := worktreeReferenceDirs(retiring)
	if err != nil {
		return false, err
	}
	return anyDirInside(path, dirs)
}

// anyDirInside reports whether one of dirs is folder or is inside it. It returns an error
// when a directory cannot be resolved and could be inside.
func anyDirInside(folder string, dirs []string) (bool, error) {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if pathutil.HasPathPrefix(filepath.Clean(dir), folder) {
			return true, nil
		}
		inside, err := worktreeDirectoryCandidate(dir, folder)
		if err != nil {
			return false, fmt.Errorf("cannot verify the directory %s of a tab: %w", dir, err)
		}
		if inside != "" {
			return true, nil
		}
	}
	return false, nil
}

// removeEmptyScratchFolder removes a Scratch folder only when nothing besides its
// metadata marker exists inside it, using verified directory handles.
func removeEmptyScratchFolder(folder storedScratchFolder) error {
	if _, err := os.Lstat(folder.path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var identity scratchIdentity
	if !id.IsGenerated(folder.row.ScratchID) || folder.row.OwnerUserID == "" ||
		json.Unmarshal([]byte(folder.row.IdentityJson), &identity) != nil ||
		!id.IsGenerated(identity.BaseToken) || !id.IsGenerated(identity.DirectoryToken) {
		return errScratchReplaced
	}
	root, err := openScratchBase(folder.base, identity.BaseToken)
	if err != nil {
		return errScratchReplaced
	}
	child, err := root.openChild(folder.row.ScratchID)
	if err != nil {
		root.close()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errScratchReplaced
	}
	childGuard, err := guardScratchDirectory(child)
	if err != nil {
		child.close()
		root.close()
		return errScratchReplaced
	}
	meta, err := child.openChild(scratchMetadataDir)
	if err != nil {
		_ = childGuard.Close()
		child.close()
		root.close()
		return errScratchReplaced
	}
	metadataGuard, err := guardScratchDirectory(meta)
	meta.close()
	child.close()
	if err != nil {
		_ = childGuard.Close()
		root.close()
		return errScratchReplaced
	}
	allocation := &scratchAllocation{
		base:          root,
		path:          folder.path,
		identity:      identity,
		childGuard:    childGuard,
		metadataGuard: metadataGuard,
		row: db.InsertScratchFolderParams{
			OwnerUserID:  folder.row.OwnerUserID,
			ScratchID:    folder.row.ScratchID,
			IdentityJson: folder.row.IdentityJson,
		},
	}
	defer allocation.close()
	return allocation.rollback()
}

// removeScratchFolder calls remove for the folder, and succeeds when it is already gone. It
// removes through a handle on the Scratch directory, so a replaced path cannot redirect it.
func removeScratchFolder(folder storedScratchFolder, remove func(*os.Root, string) error) error {
	if _, err := os.Lstat(folder.path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	root, err := os.OpenRoot(folder.base)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(folder.base)
	if err != nil || !os.SameFile(opened, current) || !scratchMatches(folder.base, folder.row) {
		return errScratchReplaced
	}
	return remove(root, folder.row.ScratchID)
}

// removeOwnFolder deletes a folder that belongs to LeapMux with everything in it, or a single file. name is below root.
//
// It refuses a folder with a mount in it before it deletes anything, because the files in the mount are somewhere else, such
// as on another computer. RemoveAll would go into the mount and delete them.
//
// It also makes each folder writable. Some programs create read-only folders, such as Go for its module cache, and nobody
// can delete a file in one.
func removeOwnFolder(root *os.Root, name string) error {
	nativeRoot, err := nativeDirectory(root.Name())
	if err != nil {
		return err
	}
	mounts, err := readCheckoutMounts(nativeRoot)
	if err != nil {
		return err
	}
	target := filepath.Join(nativeRoot, name)
	err = filepath.WalkDir(target, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if mounts.checkDirectory != nil && !entry.Type().IsRegular() {
			if err := mounts.checkDirectory(path, entry); err != nil {
				if errors.Is(err, errCheckoutBoundary) {
					return fmt.Errorf("something is mounted at %s; unmount it first", path)
				}
				return err
			}
		}
		if !entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		const owner = 0o700
		if mode := info.Mode().Perm(); mode&owner != owner {
			below, err := filepath.Rel(nativeRoot, path)
			if err != nil {
				return err
			}
			return root.Chmod(below, mode|owner)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if mounts.checkTree != nil {
		current, err := readCheckoutMounts(nativeRoot)
		if err != nil {
			return err
		}
		if err := current.checkTree(target); err != nil {
			if errors.Is(err, errCheckoutBoundary) {
				return fmt.Errorf("something is mounted at %s; unmount it first", target)
			}
			return err
		}
	}
	err = root.RemoveAll(name)
	if failed, ok := errors.AsType[*fs.PathError](err); ok { // Its path is the one below root.
		return fmt.Errorf("%s: %w", filepath.Join(root.Name(), name), failed.Err)
	}
	return err
}
