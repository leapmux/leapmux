package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/leapmux/leapmux/util/pathutil"
)

const scratchPageSize = 50

func closeScratchDirectory(dir io.Closer) {
	if err := dir.Close(); err != nil {
		slog.Warn("Cannot close the Scratch directory handle", "error", err)
	}
}

type scratchIdentity struct {
	Base      worktreeDirectoryID
	Directory worktreeDirectoryID
}

// An unregistered child can belong to an interrupted allocation. Without
// a committed identity even an empty child cannot be proved safe to remove.
func (svc *Service) inspectScratchInventory(ctx context.Context) {
	user, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok || svc.DataDir == "" || svc.Queries == nil {
		return
	}
	base, err := svc.scratchBase()
	if err != nil {
		return
	}
	registered := make(map[string]bool)
	var loadedBaseID worktreeDirectoryID
	var after string
	for {
		rows, err := svc.Queries.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: user, AfterID: after, PageSize: scratchPageSize})
		if err != nil {
			slog.Warn("Cannot check the Scratch inventory", "error", err)
			return
		}
		for _, row := range rows {
			var loc scratchIdentity
			if json.Unmarshal([]byte(row.IdentityJson), &loc) == nil && loc.Base.known() {
				loadedBaseID = loc.Base
			}
			registered[row.ScratchID] = true
			after = row.ScratchID
		}
		if len(rows) < scratchPageSize {
			break
		}
	}
	svc.scratchMu.Lock()
	if loadedBaseID.known() {
		svc.scratchBaseID = loadedBaseID
	}
	recordedBaseID := svc.scratchBaseID
	svc.scratchMu.Unlock()
	expected, err := knownDirectory(base)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !recordedBaseID.matches(expected) {
		slog.Warn("Keeping an unverified Scratch directory", "path", base)
		return
	}
	dir, err := os.Open(base) //nolint:forbidigo // A directory that LeapMux created.
	if err != nil {
		slog.Warn("Cannot check the Scratch directory", "path", base, "error", err)
		return
	}
	defer closeScratchDirectory(dir)
	info, err := dir.Stat()
	current, statErr := os.Lstat(base)
	if err != nil || statErr != nil || !os.SameFile(current, info) {
		slog.Warn("The Scratch directory moved", "path", base)
		return
	}
	children, err := dir.ReadDir(-1)
	if err != nil {
		slog.Warn("Cannot list Scratch folders", "path", base, "error", err)
		return
	}
	for _, child := range children {
		if !registered[child.Name()] {
			slog.Warn("Keeping an unverified Scratch folder", "path", filepath.Join(base, child.Name()))
		}
	}
}

type scratchAllocation struct {
	base     *os.Root
	path     string
	identity worktreeDirectoryID
	row      db.InsertScratchFolderParams
}

func registerScratchHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure, dispatchPlain, svc.listScratchFolders)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure, dispatchTracked, svc.deleteScratchFolder)
}

func (svc *Service) scratchBase() (string, error) {
	data, err := canonicalGitDirectory(svc.DataDir)
	if err != nil {
		return "", fmt.Errorf("cannot find the Worker data directory: %w", err)
	}
	return filepath.Join(data, "scratch"), nil
}

func (svc *Service) createScratchFolder(ctx context.Context, owner userid.UserID) (*scratchAllocation, error) {
	user, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errCreationOwnerMissing
	}
	base, err := svc.scratchBase()
	if err != nil {
		return nil, err
	}
	data, err := os.OpenRoot(filepath.Dir(base))
	if err != nil {
		return nil, err
	}
	defer closeScratchDirectory(data)
	if _, err := preflightGitRepository(ctx, filepath.Dir(base)); !errors.Is(err, errNotGitRepo) {
		return nil, errors.New("the Worker data directory must be outside Git to use Scratch")
	}
	if err := data.Mkdir("scratch", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	baseID, err := knownDirectory(base)
	if err != nil {
		return nil, err
	}
	svc.scratchMu.Lock()
	if !svc.scratchBaseID.known() {
		svc.scratchBaseID = baseID
	}
	unchanged := svc.scratchBaseID.matches(baseID)
	svc.scratchMu.Unlock()
	if !unchanged {
		return nil, errors.New("the Scratch directory changed")
	}
	if _, err := preflightGitRepository(ctx, base); !errors.Is(err, errNotGitRepo) {
		return nil, errors.New("the Scratch directory cannot be inside a Git repository")
	}
	root, err := data.OpenRoot("scratch")
	if err != nil {
		return nil, err
	}
	result, err := allocateScratch(root, base, baseID, user)
	if err != nil {
		_ = root.Close()
	}
	return result, err
}

func allocateScratch(root *os.Root, base string, expected worktreeDirectoryID, user string) (*scratchAllocation, error) {
	baseInfo, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	current, err := os.Lstat(base)
	if err != nil || !os.SameFile(baseInfo, current) {
		return nil, errors.New("the Scratch directory changed")
	}
	actual, err := knownDirectory(base)
	if err != nil || !expected.matches(actual) {
		return nil, errors.New("the Scratch directory changed")
	}
	scratchID := id.Generate()
	if err := root.Mkdir(scratchID, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(base, scratchID)
	dir, err := knownDirectory(path)
	if err != nil {
		return nil, fmt.Errorf("cannot verify the new Scratch folder at %s: %w", path, err)
	}
	data, err := json.Marshal(scratchIdentity{Base: expected, Directory: dir})
	if err != nil {
		return nil, err
	}
	allocation := &scratchAllocation{base: root, path: path, identity: dir, row: db.InsertScratchFolderParams{OwnerUserID: user, ScratchID: scratchID, IdentityJson: string(data)}}
	if err := allocation.verify(); err != nil {
		return nil, err
	}
	return allocation, nil
}

func (a *scratchAllocation) verify() error {
	saved, err := a.base.Lstat(a.row.ScratchID)
	if err != nil {
		return err
	}
	current, err := os.Lstat(a.path)
	if err != nil || !os.SameFile(saved, current) {
		return errors.New("the new Scratch folder moved")
	}
	actual, err := knownDirectory(a.path)
	if err != nil || !a.identity.matches(actual) {
		return errors.New("the new Scratch folder changed")
	}
	return nil
}

func (a *scratchAllocation) finish(op *creationOperation) {
	defer closeScratchDirectory(a.base)
	if op.persisted {
		return
	}
	if op.commitAttempted {
		slog.Warn("The Scratch folder may have committed. Keeping it", "path", a.path)
		return
	}
	// Remove never traverses a directory. A late file, including a hidden
	// file, makes the removal fail and keeps the folder.
	err := a.verify()
	if err == nil {
		err = a.base.Remove(a.row.ScratchID)
	}
	if err != nil {
		slog.Warn("Keeping an unverified or nonempty Scratch folder", "path", a.path, "error", err)
	}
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
	if !pathutil.SamePath(path, filepath.Join(base, scratchID)) || !scratchMatches(base, row) {
		return errors.New("the Scratch folder moved or was replaced")
	}
	return nil
}

// retainedScratchID returns the ID of the scratch folder that dir is, or "" for every
// other directory and for a folder that moved or was replaced.
func (svc *Service) retainedScratchID(ctx context.Context, owner userid.UserID, dir string) string {
	if svc.DataDir == "" {
		return ""
	}
	base, err := svc.scratchBase()
	if err != nil {
		return ""
	}
	folder := pathutil.Canonicalize(dir)
	if !pathutil.SamePath(filepath.Dir(folder), base) || svc.verifyScratchFolder(ctx, owner, filepath.Base(folder), folder) != nil {
		return ""
	}
	return filepath.Base(folder)
}

func scratchMatches(base string, row db.ScratchFolder) bool {
	if !id.IsGenerated(row.ScratchID) {
		return false
	}
	var loc scratchIdentity
	if json.Unmarshal([]byte(row.IdentityJson), &loc) != nil || !loc.Directory.known() || !loc.Base.known() {
		return false
	}
	if current, err := knownDirectory(base); err != nil || !loc.Base.matches(current) {
		return false
	}
	actual, err := knownDirectory(filepath.Join(base, row.ScratchID))
	return err == nil && loc.Directory.matches(actual)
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

// deleteScratchFolder deletes one scratch folder with every file in it. A deleted folder
// cannot come back, so the call refuses each folder that a tab still uses.
func (svc *Service) deleteScratchFolder(ctx context.Context, caller channel.Caller, r *leapmuxv1.DeleteScratchFolderRequest, sender channel.ResponseWriter) {
	if len(caller.Agents) > 0 {
		sendPermissionDenied(sender, "an agent cannot delete a scratch folder; ask the user to delete it")
		return
	}
	user, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "the request has no owner")
		return
	}
	if !id.IsGenerated(r.GetScratchId()) {
		sendInvalidArgument(sender, "invalid Scratch folder ID")
		return
	}
	row, err := svc.Queries.GetScratchFolder(ctx, db.GetScratchFolderParams{OwnerUserID: user, ScratchID: r.GetScratchId()})
	if errors.Is(err, sql.ErrNoRows) {
		sendNotFoundError(sender, "the Scratch folder does not exist")
		return
	}
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	base, err := svc.scratchBase()
	if err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	path := filepath.Join(base, row.ScratchID)

	// The wait holds no lock, so it never blocks a tab that opens. The check below
	// decides every refusal.
	if err := svc.awaitScratchTeardown(ctx, caller.UserID, path); err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	// A tab that opens now takes a shared lock on the folder until its row exists. So it
	// either finishes first and the check sees it, or it finds no folder.
	unlock := svc.worktreeLifecycle.remove(path)
	defer unlock()
	if err := svc.checkScratchUnused(ctx, path); err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	if err := removeScratchFolder(base, row); err != nil {
		slog.Warn("Cannot delete the Scratch folder", "path", path, "error", err)
		sendFailedPrecondition(sender, err.Error())
		return
	}
	// The files are gone, so the row must go also when the client left.
	if err := svc.Queries.DeleteScratchFolder(bgCtx(), db.DeleteScratchFolderParams{OwnerUserID: user, ScratchID: row.ScratchID}); err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteScratchFolderResponse{})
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
		return errors.New(scratchInUseBlock)
	}
	linked, err := svc.liveTabUsesRepositoryInside(ctx, path)
	if err != nil {
		return err
	}
	if linked {
		return errors.New(scratchRepositoryInUseBlock)
	}
	stopping, err := svc.retiringTabInside(ctx, path)
	if err == nil && !stopping {
		stopping, err = anyDirInside(path, svc.QuakeTerminals.removalReferenceDirs(true))
	}
	if err == nil && stopping {
		err = errors.New(scratchStoppingBlock)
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

// removeScratchFolder removes the folder of row, and succeeds when it is already gone. It
// removes through a handle on the Scratch directory, so a replaced path cannot redirect it.
func removeScratchFolder(base string, row db.ScratchFolder) error {
	if _, err := os.Lstat(filepath.Join(base, row.ScratchID)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer closeScratchDirectory(root)
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(base)
	if err != nil || !os.SameFile(opened, current) || !scratchMatches(base, row) {
		return errors.New("the Scratch folder moved or was replaced, so LeapMux does not delete it")
	}
	return root.RemoveAll(row.ScratchID)
}
