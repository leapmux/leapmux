package service

import (
	"context"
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
