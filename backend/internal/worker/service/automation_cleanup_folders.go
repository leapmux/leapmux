package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

// The folders of an old run. The cleanup never sets a force: a worktree with work that exists nowhere else stays, and the
// list of the runs says why. Everything that Git ignores goes with the worktree, also a clone with its commits, and a
// scratch folder goes with each file.
//
// A worktree goes in two steps. It first moves to its trash, a hidden folder beside it, and Git forgets it. Then its files
// go, its branch, and at the end the trash itself. So a trash folder says that a cleanup began, and the next one goes on
// there (see finishWorktree).

// The reasons in the list of the runs. Each one completes "Its worktree stays: ".
const (
	keptInUse          = scratchInUseBlock
	keptForShell       = "the Quake terminal is open in this folder; close it first"
	keptPinned         = "this folder is pinned in the sidebar; unpin it first"
	keptByAnswer       = "you kept it when you closed the last tab in it"
	keptWorktreeInside = "a worktree in it stays"
	keptDiskGone       = "its disk is not there now"
	keptInRebase       = "a rebase in it did not finish"
)

// errAnotherWorktree says that the worktree of a run is gone, and that its path holds something else now.
var errAnotherWorktree = errors.New("the path has another worktree now")

// folderStaysError refuses the deletion of a folder that got a user, or an answer of the user, after the first look at it.
type folderStaysError struct{ fate folderFate }

func (e *folderStaysError) Error() string { return e.fate.reason }

// folderFate is what became of a folder: it is gone, or it stays for a reason. The next cleanup tries again, because the
// reason can pass, unless forGood is set.
type folderFate struct {
	reason         string
	forGood        bool
	deletionFailed bool
}

func (f folderFate) isGone() bool { return f.reason == "" }

// failedFor is the fate of a folder after a fault of Git, of the disk, or of the database. what is the thing that LeapMux
// could not delete.
func failedFor(what string, err error) folderFate {
	if errors.Is(err, context.DeadlineExceeded) {
		return folderFate{reason: "Git took too long"}
	}
	return folderFate{reason: "LeapMux could not delete " + what + ": " + reasonOf(err), deletionFailed: true}
}

// reasonOf is the first line of an error, which can have the text of Git, without its final period.
func reasonOf(err error) string {
	line, _, _ := strings.Cut(strings.TrimSpace(shellwrap.CleanOutput([]byte(err.Error()))), "\n")
	return strings.TrimSuffix(line, ".")
}

// pathOfFolder is the path of a folder of a run. base is Service.scratchBase.
func pathOfFolder(base string, folder stored.Folder) string {
	if folder.ScratchID != "" {
		return filepath.Join(base, folder.ScratchID)
	}
	return folder.Worktree
}

// trashOf is the path to which a worktree moves for its deletion. It is on the same disk, so the move is one step. Its name
// comes from the ID of the tab and not from the branch, so it is short, and no other worktree has the same one.
func trashOf(folder stored.Folder) string {
	return filepath.Join(filepath.Dir(folder.Worktree), ".leapmux-removing-"+folder.TabID)
}

// isThere reports whether something is at a path. An error of the disk counts as something.
func isThere(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func hasTab(tabs []*leapmuxv1.TabIdent, tab *leapmuxv1.TabIdent) bool {
	return slices.ContainsFunc(tabs, func(other *leapmuxv1.TabIdent) bool { return proto.Equal(other, tab) })
}

func isAnyInside(paths []string, folder string) bool {
	return slices.ContainsFunc(paths, func(path string) bool { return pathutil.HasPathPrefix(path, folder) })
}

// deleteFolders deletes each folder of a run whose tabs are closed. The run is done when each folder is gone or stays for
// good.
func (e *AutomationEngine) deleteFolders(ctx context.Context, owner userid.UserID, run *db.AutomationRun, workspaceID string) error {
	changed, done := false, true
	defer func() {
		if changed {
			e.publishRuns(run.AutomationID)
		}
	}()
	// The worktrees go before the scratch folders, because a scratch folder can have a worktree of the run in it.
	order := slices.Clone(run.Folders)
	slices.SortStableFunc(order, func(a, b stored.Folder) int { return strings.Compare(a.ScratchID, b.ScratchID) })
	for _, next := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The user can keep a folder at any moment (see keepWorktree).
		present, err := e.svc.Queries.GetAutomationRun(ctx, run.ID)
		if err != nil {
			return fmt.Errorf("read the folders of the run: %w", err)
		}
		i := stored.FolderOfTab(present.Folders, next.TabID)
		if i < 0 || present.Folders[i].StaysForGood {
			continue
		}
		var fate folderFate
		if folder := present.Folders[i]; folder.ScratchID != "" {
			fate = e.deleteScratchOfRun(ctx, owner, &present, workspaceID, folder)
		} else {
			fate = e.deleteWorktree(ctx, owner, &present, workspaceID, folder)
		}
		if !fate.isGone() && !fate.forGood && ctx.Err() != nil {
			return ctx.Err() // The stop of the Worker can be the reason.
		}
		// The folder can be gone already, so a stop of the Worker does not interrupt this.
		differs, err := e.storeFate(context.WithoutCancel(ctx), run.ID, next.TabID, fate)
		if err != nil {
			return err
		}
		changed = changed || differs
		done = done && (fate.isGone() || fate.forGood)
	}
	if !done {
		return nil
	}
	// The branch of a run in a shared folder. The list says nothing about it, because the folder belongs to the user. While
	// it is checked out, the run is not done, so the next cleanup looks at it again.
	if run.BranchRepository != "" && isThere(run.BranchRepository) {
		checkedOut, err := e.svc.deleteUnneededBranch(context.WithoutCancel(ctx), run.BranchRepository, run.Branch)
		if err != nil {
			return fmt.Errorf("delete the branch of the run: %w", err)
		}
		if checkedOut {
			return nil
		}
	}
	if err := e.svc.Queries.SetAutomationRunCleaned(ctx, db.SetAutomationRunCleanedParams{ID: run.ID, At: sqltime.SQLiteNullTimeOf(e.svc.Clock.Now())}); err != nil {
		return fmt.Errorf("store that the run is deleted: %w", err)
	}
	changed = true
	return nil
}

// storeFate stores what became of the folder that a tab created, and removes the element of a folder that is gone. A folder
// that stays for good keeps its first reason, because the user can have decided it in the meantime.
func (e *AutomationEngine) storeFate(ctx context.Context, runID, tabID string, fate folderFate) (changed bool, err error) {
	return e.changeFolder(ctx, runID, tabID, func(folder *stored.Folder) {
		switch {
		case fate.isGone():
			*folder = stored.Folder{}
		case !folder.StaysForGood:
			folder.Kept, folder.StaysForGood, folder.DeletionFailed = fate.reason, fate.forGood, fate.deletionFailed
		}
	})
}

// changeFolder changes the folder that a tab created in the row of its run, and reports whether something differs. The
// empty folder removes the element.
func (e *AutomationEngine) changeFolder(ctx context.Context, runID, tabID string, change func(*stored.Folder)) (changed bool, err error) {
	err = e.svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := e.svc.Queries.WithTx(tx)
		run, err := q.GetAutomationRun(ctx, runID)
		if err != nil {
			return err
		}
		i := stored.FolderOfTab(run.Folders, tabID)
		if i < 0 {
			return nil
		}
		before := run.Folders[i]
		change(&run.Folders[i])
		if changed = run.Folders[i] != before; !changed {
			return nil
		}
		if run.Folders[i] == (stored.Folder{}) {
			run.Folders = slices.Delete(run.Folders, i, i+1)
		}
		return q.SetAutomationRunFolders(ctx, db.SetAutomationRunFoldersParams{ID: runID, Folders: run.Folders})
	})
	if err != nil {
		return false, fmt.Errorf("store what became of a folder of the run: %w", err)
	}
	return changed, nil
}

// keepCloses holds the closes of the user with WORKTREE_ACTION_KEEP that run now, by their tab, with the folder of the tab.
// A close of several tabs in one worktree sends one request for each tab, so each one sees that the others carry the same
// answer, and useOfFolder waits while the last one stores it.
type keepCloses struct {
	mu   sync.Mutex
	tabs map[tabTypeIDKey]string
}

func (k *keepCloses) begin(tab *leapmuxv1.TabIdent, dir string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tabs == nil {
		k.tabs = make(map[tabTypeIDKey]string)
	}
	k.tabs[tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}] = dir
}

func (k *keepCloses) end(tab *leapmuxv1.TabIdent) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.tabs, tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()})
}

func (k *keepCloses) has(tab *leapmuxv1.TabIdent) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.tabs[tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}]
	return ok
}

func (k *keepCloses) dirs() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	dirs := make([]string, 0, len(k.tabs))
	for _, dir := range k.tabs {
		dirs = append(dirs, dir)
	}
	return dirs
}

// beginWorktreeAnswer records what the user answered about a worktree at the close of its last tab. Keep ends the claim of
// the cleanup for good, and Remove ends an earlier Keep. A close by an agent, and a close without a question, change
// nothing.
//
// The caller runs finish after the close, with whether the close retired the tab. When no other open tab uses the worktree
// (or every other open tab in it closes with Keep at the same time), Keep is stored before the row of the tab closes.
// Otherwise finish looks again after the close while keeps still holds the folder against a cleanup.
func (e *AutomationEngine) beginWorktreeAnswer(ctx context.Context, caller channel.Caller, tab *leapmuxv1.TabIdent, choice worktreeCloseChoice) (finish func(confirmed bool)) {
	noop := func(bool) {}
	if len(caller.Agents) > 0 {
		return noop
	}
	if choice.Action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP && choice.Action != leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		return noop
	}
	folder, err := e.svc.getTabWorkingDir(ctx, tab.GetTabType(), tab.GetTabId(), caller.UserID.String())
	if err != nil {
		return noop // The tab has no folder.
	}
	if choice.Action == leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE {
		readCtx, cancel := context.WithTimeout(ctx, gitReadTimeout)
		info, infoErr := queryGitPathInfo(readCtx, folder)
		var creator, runID, automationID string
		if infoErr == nil {
			if c, run, runErr := e.runOfWorktree(readCtx, info); runErr == nil && run != nil {
				creator, runID, automationID = c, run.ID, run.AutomationID
			}
		}
		cancel()
		if runID == "" {
			return noop
		}
		return func(confirmed bool) {
			if confirmed {
				e.clearKeptWorktreeOfRun(bgCtx(), info.TopLevel, runID, automationID, creator)
			}
		}
	}
	e.keeps.begin(tab, folder)
	stored := e.tryKeepLastWorktreeTab(ctx, folder)
	return func(confirmed bool) {
		defer e.keeps.end(tab)
		if !stored && confirmed {
			e.tryKeepLastWorktreeTab(bgCtx(), folder)
		}
	}
}

func (e *AutomationEngine) tryKeepLastWorktreeTab(ctx context.Context, path string) bool {
	readCtx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	info, err := queryGitPathInfo(readCtx, path)
	if errors.Is(err, errNotGitRepo) {
		return true
	}
	if err != nil {
		slog.Warn("keep the worktree of an Automation run failed; the cleanup of old runs can delete it", "path", path, "error", err)
		return false
	}
	live, err := e.svc.liveTabsInside(readCtx, info.TopLevel)
	if err == nil && slices.ContainsFunc(live, func(tab *leapmuxv1.TabIdent) bool { return !e.keeps.has(tab) }) {
		return false
	}
	if err := e.keepWorktreeInfo(readCtx, info); err != nil {
		slog.Warn("keep the worktree of an Automation run failed; the cleanup of old runs can delete it", "path", path, "error", err)
		return false
	}
	return true
}

func (e *AutomationEngine) keepWorktreeInfo(ctx context.Context, info *gitPathInfo) error {
	creator, run, err := e.runOfWorktree(ctx, info)
	if err != nil || run == nil {
		return err
	}
	changed, err := e.storeFate(ctx, run.ID, creator, folderFate{reason: keptByAnswer, forGood: true})
	if changed {
		e.publishRuns(run.AutomationID)
	}
	return err
}

// forgetKeptWorktree ends an earlier Keep of the user when the user asks to delete the worktree after closing its last tab,
// also when Git refuses the deletion.
func (e *AutomationEngine) forgetKeptWorktree(ctx context.Context, path string) {
	readCtx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	info, err := queryGitPathInfo(readCtx, path)
	if err != nil {
		return
	}
	creator, run, err := e.runOfWorktree(readCtx, info)
	if err != nil || run == nil {
		return
	}
	e.clearKeptWorktreeOfRun(readCtx, info.TopLevel, run.ID, run.AutomationID, creator)
}

func (e *AutomationEngine) clearKeptWorktreeOfRun(ctx context.Context, topLevel, runID, automationID, creator string) {
	if isThere(topLevel) {
		live, err := e.svc.liveTabsInside(ctx, topLevel)
		if err != nil || len(live) > 0 {
			return
		}
	}
	changed, err := e.changeFolder(ctx, runID, creator, func(folder *stored.Folder) {
		if !isThere(topLevel) {
			*folder = stored.Folder{}
		} else if folder.Kept == keptByAnswer {
			folder.Kept, folder.StaysForGood = "", false
		}
	})
	if err != nil {
		slog.Warn("clear the kept worktree of an Automation run failed", "path", topLevel, "error", err)
		return
	}
	if changed {
		e.publishRuns(automationID)
	}
}

func (e *AutomationEngine) runOfWorktree(ctx context.Context, info *gitPathInfo) (creator string, run *db.AutomationRun, err error) {
	creator, err = creatorOfWorktree(info)
	if err != nil || creator == "" {
		return "", nil, err
	}
	found, err := e.svc.Queries.GetRunOfFolder(ctx, creator)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("find the run of a worktree: %w", err)
	}
	ours, err := isWorktreeOfTab(info, found.Folders[stored.FolderOfTab(found.Folders, creator)])
	if err != nil || !ours {
		return "", nil, err
	}
	return creator, &found, nil
}

// deleteWorktree deletes a worktree that a tab of a run created, and then its branch, unless work goes with them. It
// changes nothing before it knows that the worktree goes.
func (e *AutomationEngine) deleteWorktree(ctx context.Context, owner userid.UserID, run *db.AutomationRun, workspaceID string, folder stored.Folder) folderFate {
	if began, fate := e.finishMovedWorktree(ctx, folder); began {
		return fate
	}
	info, fate := e.findWorktree(ctx, folder)
	if info == nil {
		return fate
	}
	// "git worktree remove" does not look at a rebase that stopped in the middle. Its list of commits, and the changes that
	// --autostash took away, are only in the folder that Git deletes with the worktree.
	for _, state := range []string{"rebase-merge", "rebase-apply"} {
		if isThere(filepath.Join(info.GitDir, state)) {
			return folderFate{reason: keptInRebase, forGood: true}
		}
	}
	views, fate := e.usersOfFolder(ctx, owner, run, workspaceID, folder.Worktree)
	if !fate.isGone() {
		return fate
	}
	removal := worktreeRemoval{
		path: folder.Worktree, keepBranch: true, dropIgnoredCheckouts: true, trash: trashOf(folder),
		checkTarget: func(info *gitPathInfo) error { return e.checkWorktreeToMove(ctx, owner, run.ID, folder, info) },
	}
	looks, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	err := e.svc.checkWorktreeRemovable(looks, info, removal)
	cancel()
	if err != nil {
		return e.fateOfRefusal(ctx, folder.Worktree, err)
	}
	if fate := e.closeViews(ctx, owner, views); !fate.isGone() {
		return fate
	}
	// The programs know only a folder that is still there.
	e.svc.untrustFolder(ctx, folder.Worktree)
	// From here on, a stop of the Worker does not interrupt Git. Each step has its own time limit.
	_, err = e.svc.removeLinkedWorktree(context.WithoutCancel(ctx), removal)
	if !isThere(trashOf(folder)) {
		return e.fateOfRefusal(ctx, folder.Worktree, err)
	}
	return e.finishWorktree(ctx, folder)
}

// checkWorktreeToMove is the last look at a worktree, directly before its move and under the lock. The looks before it can
// take a minute for a large folder, and the user sees the tabs of the run close in this time.
func (e *AutomationEngine) checkWorktreeToMove(ctx context.Context, owner userid.UserID, runID string, folder stored.Folder, info *gitPathInfo) error {
	ours, err := isWorktreeOfTab(info, folder)
	if err != nil {
		return err
	}
	if !ours {
		return errAnotherWorktree
	}
	reason, err := e.useOfFolder(ctx, owner, folder.Worktree, nil)
	if err != nil {
		return err
	}
	if reason != "" {
		return &folderStaysError{folderFate{reason: reason}}
	}
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	if err != nil {
		return err
	}
	if i := stored.FolderOfTab(run.Folders, folder.TabID); i >= 0 && run.Folders[i].StaysForGood {
		return &folderStaysError{folderFate{reason: run.Folders[i].Kept, forGood: true}}
	}
	return nil
}

// findWorktree returns the worktree of a run at its path, or nil with the fate of the folder.
func (e *AutomationEngine) findWorktree(ctx context.Context, folder stored.Folder) (*gitPathInfo, folderFate) {
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	if !isThere(folder.Worktree) {
		if e.svc.isDiskAway(ctx, folder) {
			return nil, folderFate{reason: keptDiskGone}
		}
		return nil, folderFate{}
	}
	info, err := queryGitPathInfo(ctx, folder.Worktree)
	if errors.Is(err, errNotGitRepo) {
		return nil, folderFate{}
	}
	ours := false
	if err == nil {
		ours, err = isWorktreeOfTab(info, folder)
	}
	if err != nil {
		return nil, failedFor("it", err)
	}
	if !ours {
		return nil, folderFate{}
	}
	return info, folderFate{}
}

// isDiskAway reports whether the missing worktree of a run can be on an external disk that is not connected: the folder
// above it is not there either, and Git still knows the worktree.
func (svc *Service) isDiskAway(ctx context.Context, folder stored.Folder) bool {
	return !isThere(filepath.Dir(folder.Worktree)) &&
		svc.gitStillListsWorktree(ctx, db.Worktree{WorktreePath: folder.Worktree, RepoGitDir: folder.Repository})
}

// fateOfRefusal is the fate of a worktree after an error of its removal. A nil error means that it is gone.
func (e *AutomationEngine) fateOfRefusal(ctx context.Context, path string, err error) folderFate {
	if err == nil || errors.Is(err, errAnotherWorktree) {
		return folderFate{}
	}
	if stays, ok := errors.AsType[*folderStaysError](err); ok {
		return stays.fate
	}
	if errors.Is(err, errSideChatStopping) {
		return folderFate{reason: errSideChatStopping.message}
	}
	if _, inUse := errors.AsType[*folderInUseError](err); inUse {
		return folderFate{reason: keptInUse}
	}
	if needs, ok := errors.AsType[*worktreeForceRequiredError](err); ok {
		return folderFate{reason: e.svc.keptWork(ctx, path, needs.reasons), forGood: true}
	}
	// A refusal stays until the worktree changes, except when the worktree changed between two looks at it.
	if status, ok := errors.AsType[*rpcStatusError](err); ok && status.code == codes.FailedPrecondition && !errors.Is(err, errSelectedWorktreeChanged) {
		return folderFate{reason: reasonOf(err), forGood: true}
	}
	return failedFor("it", err)
}

// keptWork says which work a worktree has that exists nowhere else, such as "2 changed files".
func (svc *Service) keptWork(ctx context.Context, path string, reasons []worktreeForceReason) string {
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	texts := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		switch {
		case reason.kind == worktreeForceReasonUncommittedChanges:
			status, err := gitutil.Bytes(ctx, path, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=all")
			if changed := len(parseStatusV2(status)); err == nil && changed > 0 {
				texts = append(texts, count(changed, "changed file", "changed files"))
				continue
			}
			texts = append(texts, "changed files")
		case reason.kind == worktreeForceReasonCommitLoss && !reason.loss.countFailed:
			texts = append(texts, count(int(reason.loss.commits), "commit that no branch has", "commits that no branch has"))
		default:
			texts = append(texts, reason.String())
		}
	}
	return strings.Join(texts, ", ")
}

// finishMovedWorktree goes on with the deletion of a worktree that an earlier cleanup moved to its trash. began is false
// when nothing is at the path of the trash.
//
// The move is one step, so a trash is always a real folder, and the worktree is never at both places. Everything else there
// comes from somebody else, and stays.
func (e *AutomationEngine) finishMovedWorktree(ctx context.Context, folder stored.Folder) (began bool, fate folderFate) {
	trash, err := os.Lstat(trashOf(folder))
	if errors.Is(err, os.ErrNotExist) {
		return false, folderFate{}
	}
	if err != nil {
		return true, failedFor("it", err)
	}
	info, fate := e.findWorktree(ctx, folder)
	if !fate.isGone() {
		return true, fate
	}
	if info != nil || !trash.IsDir() {
		return true, folderFate{reason: "something else is at " + trashOf(folder)}
	}
	return true, e.finishWorktree(ctx, folder)
}

// finishWorktree deletes a worktree that moved to its trash. The trash goes last, so after a stop or a fault, the next
// cleanup goes on here. Without a trash, somebody else deleted the worktree, and can have kept its branch on purpose.
func (e *AutomationEngine) finishWorktree(ctx context.Context, folder stored.Folder) folderFate {
	hasRepository := isThere(folder.Repository)
	if hasRepository {
		if err := e.svc.forgetMovedWorktree(context.WithoutCancel(ctx), folder); err != nil {
			return failedFor("it", err)
		}
	}
	trash := trashOf(folder)
	root, err := os.OpenRoot(filepath.Dir(trash))
	if err != nil {
		return failedFor("it", err)
	}
	defer func() { _ = root.Close() }()
	entries, err := os.ReadDir(trash)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return failedFor("it", ctx.Err()) // The next start goes on here.
		}
		err = errors.Join(err, removeOwnFolder(root, filepath.Join(filepath.Base(trash), entry.Name())))
	}
	if err != nil {
		return failedFor("all of its files", err)
	}
	if hasRepository {
		if _, err := e.svc.deleteUnneededBranch(context.WithoutCancel(ctx), folder.Repository, folder.Branch); err != nil {
			return failedFor("its branch", err)
		}
	}
	if err := os.Remove(trash); err != nil {
		return failedFor("it", err)
	}
	return folderFate{}
}

// forgetMovedWorktree lets Git forget a worktree that moved to its trash, unless Git forgot it already. A new worktree at
// the same path stays.
func (svc *Service) forgetMovedWorktree(ctx context.Context, folder stored.Folder) error {
	ctx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()
	return svc.withGitIndexLock(folder.Repository, func() error {
		if isThere(folder.Worktree) || !svc.gitStillListsWorktree(ctx, db.Worktree{WorktreePath: folder.Worktree, RepoGitDir: folder.Repository}) {
			return nil
		}
		return gitutil.Repository{GitDir: folder.Repository}.Run(ctx, worktreeRemoveArgs(folder.Worktree, false)...)
	})
}

// untrustFolder takes a folder that goes away out of the list of each program that got an entry for it. Without that, the
// list of the user gets one more dead entry with each run. A failure stops nothing.
func (svc *Service) untrustFolder(ctx context.Context, path string) {
	registry := svc.Agents.Registry()
	for _, provider := range registry.Providers() {
		registration, _ := registry.Registration(provider)
		if registration.UntrustFolder == nil {
			continue
		}
		folders, err := svc.Queries.ListAgentFoldersOfProvider(ctx, provider)
		if err == nil && isAnyInside(folders, path) {
			err = registration.UntrustFolder(ctx, svc.baseAgentOptions("", path, provider), path)
		}
		if err != nil {
			slog.Warn("take the folder of an old Automation run out of the trusted folders failed", "provider", provider, "path", path, "error", err)
		}
	}
}

// deleteUnneededBranch deletes a branch when another branch, a tag, or a remote branch has each of its commits. Otherwise the
// branch stays for good. While a worktree or the main checkout has it checked out, it stays also, and checkedOut says so.
func (svc *Service) deleteUnneededBranch(ctx context.Context, repoGitDir, branch string) (checkedOut bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()
	err = svc.withGitIndexLock(repoGitDir, func() error {
		common, err := openRemovalCommon(repoGitDir)
		if err != nil {
			return err
		}
		defer func() { _ = common.Close() }()
		tip, err := readExactRemovalBranch(ctx, common, branch)
		if err != nil || tip == "" {
			return err
		}
		kept := deleteRemovedWorktreeBranch(ctx, common, branch, tip, func(commitLoss) bool { return false }).GetKeptReason()
		if fault, failed := strings.CutPrefix(kept, branchKeptGitFailed); failed {
			return errors.New(fault)
		}
		if strings.HasPrefix(kept, branchStateUnknown) || kept == branchRepositoryChanged {
			return errors.New(kept)
		}
		checkedOut = kept == branchKeptCheckedOut
		return nil
	})
	return checkedOut, err
}

// deleteScratchOfRun deletes the scratch folder of an old run. The worktrees of the run are decided already. An agent can
// clone a repository into its scratch folder, and the worktree of a helper then stands in it also. When this worktree
// stays, the scratch folder stays with it.
func (e *AutomationEngine) deleteScratchOfRun(ctx context.Context, owner userid.UserID, run *db.AutomationRun, workspaceID string, scratch stored.Folder) folderFate {
	base, err := e.svc.scratchBase()
	if err != nil {
		return failedFor("it", err)
	}
	path := pathOfFolder(base, scratch)
	for _, folder := range run.Folders {
		if folder.Kept != "" && folder.Worktree != "" && pathutil.HasPathPrefix(folder.Worktree, path) {
			return folderFate{reason: keptWorktreeInside, forGood: folder.StaysForGood}
		}
	}
	views, fate := e.usersOfFolder(ctx, owner, run, workspaceID, path)
	if !fate.isGone() {
		return fate
	}
	looks, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	linked, err := e.svc.liveTabUsesRepositoryInside(looks, path)
	cancel()
	if err != nil {
		return failedFor("it", err)
	}
	if linked {
		return folderFate{reason: scratchRepositoryInUseBlock}
	}
	if fate := e.closeViews(ctx, owner, views); !fate.isGone() {
		return fate
	}
	return e.deleteScratch(context.WithoutCancel(ctx), owner, scratch.ScratchID)
}

// deleteScratch deletes a scratch folder with each file in it, unless somebody uses it.
func (e *AutomationEngine) deleteScratch(ctx context.Context, owner userid.UserID, scratchID string) folderFate {
	base, err := e.svc.scratchBase()
	if err != nil {
		return failedFor("it", err)
	}
	if reason, err := e.useOfFolder(ctx, owner, filepath.Join(base, scratchID), nil); err != nil {
		return failedFor("it", err)
	} else if reason != "" {
		return folderFate{reason: reason}
	}
	ctx, cancel := context.WithTimeout(ctx, e.svc.reviewedRemovalTeardownWait()+branchMutationTimeout)
	defer cancel()
	err = e.svc.removeScratch(ctx, owner, scratchID)
	inUse, isInUse := errors.AsType[*folderInUseError](err)
	switch {
	case err == nil, errors.Is(err, errScratchGone):
		return folderFate{}
	case errors.Is(err, errScratchReplaced):
		return folderFate{reason: reasonOf(err), forGood: true}
	case isInUse:
		return folderFate{reason: inUse.message}
	default:
		return failedFor("it", err)
	}
}

// usersOfFolder is useOfFolder for a folder of an old run. The views of the run do not count. The fate is empty when nobody
// uses the folder, and the caller then closes the views.
func (e *AutomationEngine) usersOfFolder(ctx context.Context, owner userid.UserID, run *db.AutomationRun, workspaceID, path string) (views []*leapmuxv1.TabIdent, fate folderFate) {
	views, err := e.viewsOfFolder(ctx, owner, run, workspaceID, path)
	if err != nil {
		return nil, failedFor("it", err)
	}
	reason, err := e.useOfFolder(ctx, owner, path, views)
	if err != nil {
		return nil, failedFor("it", err)
	}
	return views, folderFate{reason: reason}
}

// useOfFolder says who uses a folder, or a folder in it: a tab, an open Quake terminal, a pin in the sidebar, or an
// Automation. Only LeapMux knows this, and the user expects that such a folder stays. It is empty when nobody uses the
// folder. The tabs in views do not count.
func (e *AutomationEngine) useOfFolder(ctx context.Context, owner userid.UserID, path string, views []*leapmuxv1.TabIdent) (reason string, err error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return "", errCreationOwnerMissing
	}
	tabs, err := e.svc.liveTabsInside(ctx, path)
	if err != nil {
		return "", fmt.Errorf("list the open tabs: %w", err)
	}
	for _, tab := range tabs {
		if !hasTab(views, tab) {
			return keptInUse, nil
		}
	}
	if inside, err := anyDirInside(path, e.keeps.dirs()); err != nil || inside {
		return keptInUse, err
	}
	if inside, err := anyDirInside(path, e.svc.QuakeTerminals.removalReferenceDirs(true)); err != nil || inside {
		return keptForShell, err
	}
	pins, err := e.svc.pinnedFolders(ctx, owner)
	if err != nil {
		return "", err
	}
	if isAnyInside(pins, path) {
		return keptPinned, nil
	}
	automations, err := e.svc.Queries.ListAutomationsOfOwner(ctx, db.ListAutomationsOfOwnerParams{
		OwnerUserID: ownerID, HubUrl: e.svc.sshHubScopeURL(), Deleted: workspaceDeleted,
	})
	if err != nil {
		return "", fmt.Errorf("list the Automations: %w", err)
	}
	for _, automation := range automations {
		spec, err := decodeAutomationSpec(automation)
		if err != nil {
			return "", err
		}
		if automation.WorkspaceState == workspaceReady && isAnyInside(e.svc.foldersOfLaunch(spec.GetLaunch()), path) {
			return fmt.Sprintf("the Automation “%s” uses this folder", spec.GetName()), nil
		}
	}
	return "", nil
}

// pinnedFolders returns the folders that the user pinned in the sidebar, in the canonical form.
func (svc *Service) pinnedFolders(ctx context.Context, owner userid.UserID) ([]string, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errCreationOwnerMissing
	}
	folders, err := svc.Queries.ListPinnedPaths(ctx, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list the pinned folders: %w", err)
	}
	return folders, nil
}

// foldersOfLaunch returns the folders that an agent with this launch gets, in the canonical form.
func (svc *Service) foldersOfLaunch(launch *leapmuxv1.AgentLaunch) []string {
	var folders []string
	for _, folder := range append([]string{launch.GetWorkingDir(), launch.GetGitSetup().GetUseWorktree().GetPath()}, launch.GetAdditionalDirs()...) {
		if path, err := validate.ResolveLiteralPath(folder, svc.HomeDir); folder != "" && err == nil {
			folders = append(folders, pathutil.CanonicalizeAbsent(path))
		}
	}
	return folders
}

// viewsOfFolder returns the tabs that only show something in a folder of an old run: each file, and each page that the run
// opened in the browser. They stand in the workspace of the Automation, and nobody pinned them. They go with the folder.
//
// A terminal, an agent, and a page of the user are not there, because they can hold work of the user.
func (e *AutomationEngine) viewsOfFolder(ctx context.Context, owner userid.UserID, run *db.AutomationRun, workspaceID, path string) ([]*leapmuxv1.TabIdent, error) {
	tabs, err := e.svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the open tabs: %w", err)
	}
	outside := func(dir string) bool {
		inside, err := anyDirInside(path, []string{dir})
		return dir != "" && (err != nil || !inside)
	}
	var views []*leapmuxv1.TabIdent
	for _, tab := range tabs {
		dirs := tab.referenceDirs()
		if tab.err != nil || !owner.Matches(tab.key.userID) || slices.ContainsFunc(dirs, outside) || strings.Join(dirs, "") == "" {
			continue
		}
		isView := tab.key.tabType == leapmuxv1.TabType_TAB_TYPE_FILE
		if tab.key.tabType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			if isView, err = e.isPageOfRun(ctx, owner, run, tab.key.tabID); err != nil {
				return nil, err
			}
		}
		if isView {
			views = append(views, &leapmuxv1.TabIdent{TabType: tab.key.tabType, TabId: tab.key.tabID})
		}
	}
	if len(views) == 0 {
		return nil, nil
	}
	pinned, err := e.svc.pinnedTabsIn(ctx, []string{workspaceID})
	if err != nil {
		return nil, err
	}
	atHub, err := e.svc.tabsAtHub(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(views, func(view *leapmuxv1.TabIdent) bool {
		inWorkspace := slices.ContainsFunc(atHub, func(state *leapmuxv1.WorkerTabState) bool {
			return proto.Equal(state.GetTab(), view) && state.GetWorkspaceId() == workspaceID
		})
		return !inWorkspace || hasTab(pinned, view)
	}), nil
}

// closeViews closes the views of a folder that goes. The fate is empty when they are closed.
func (e *AutomationEngine) closeViews(ctx context.Context, owner userid.UserID, views []*leapmuxv1.TabIdent) folderFate {
	for _, view := range views {
		pinned, err := e.svc.closeTabAsWorker(ctx, owner, view)
		if err != nil {
			return failedFor("it", err)
		}
		if pinned {
			return folderFate{reason: keptInUse}
		}
	}
	return folderFate{}
}

// isPageOfRun reports whether an agent or a terminal of a run opened a page of the browser, and the user did not take it
// over.
func (e *AutomationEngine) isPageOfRun(ctx context.Context, owner userid.UserID, run *db.AutomationRun, tabID string) (bool, error) {
	if session := e.svc.registeredBrowserSession(owner, tabID); session != nil && session.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return false, nil
	}
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return false, errCreationOwnerMissing
	}
	row, err := e.svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: userID, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return false, err
	}
	opener := payload.GetBrowser().GetOwnerTabId()
	if opener == "" {
		return false, nil
	}
	openedBy, err := runOfTab(ctx, e.svc.Queries, opener)
	return openedBy != nil && openedBy.ID == run.ID, err
}

// correctFolders finishes each deletion that an earlier cleanup began. The move of the worktree decided about it, whatever
// became of the run since then.
//
// It also removes each element of the closed runs whose folder is gone. The user deletes a folder that stayed, and the
// line of the run can go then (see shortenLists).
//
// It also takes back the reason of a folder that no cleanup wants to delete any more, because the user continued the run,
// pinned it, or chose a larger number. tried has the runs that this cleanup wanted to delete.
func (e *AutomationEngine) correctFolders(ctx context.Context, tried map[string]bool) error {
	owner := e.svc.RegisteredBy()
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil
	}
	runs, err := e.svc.Queries.ListRunsWithFolders(ctx, db.ListRunsWithFoldersParams{OwnerUserID: ownerID, HubUrl: e.svc.sshHubScopeURL()})
	if err != nil {
		return fmt.Errorf("list the runs with folders: %w", err)
	}
	for _, run := range runs {
		changed := false
		for _, folder := range run.Folders {
			if folder.Worktree != "" && !tried[run.ID] {
				if began, fate := e.finishMovedWorktree(ctx, folder); began {
					differs, err := e.storeFate(context.WithoutCancel(ctx), run.ID, folder.TabID, fate)
					if err != nil {
						return err
					}
					changed = changed || differs
					continue
				}
			}
			gone := false
			if run.ReleasedAt.Valid { // Otherwise the folder can come now.
				if gone, err = e.isGone(ctx, owner, folder); err != nil {
					return err
				}
			}
			waits := folder.Kept != "" && !folder.StaysForGood
			if !gone && (!waits || tried[run.ID]) {
				continue
			}
			differs, err := e.changeFolder(ctx, run.ID, folder.TabID, func(folder *stored.Folder) {
				if gone {
					*folder = stored.Folder{}
				} else if !folder.StaysForGood {
					folder.Kept = ""
				}
			})
			if err != nil {
				return err
			}
			changed = changed || differs
		}
		if changed {
			e.publishRuns(run.AutomationID)
		}
	}
	return nil
}

// isGone reports whether nothing is left of a folder. The user can see and delete a scratch folder as long as it has its
// row, also when its files are gone.
func (e *AutomationEngine) isGone(ctx context.Context, owner userid.UserID, folder stored.Folder) (bool, error) {
	if folder.ScratchID != "" {
		ownerID, ok := userid.OwnerFilter(owner)
		if !ok {
			return false, errCreationOwnerMissing
		}
		_, err := e.svc.Queries.GetScratchFolder(ctx, db.GetScratchFolderParams{OwnerUserID: ownerID, ScratchID: folder.ScratchID})
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	return !isThere(folder.Worktree) && !isThere(trashOf(folder)) && !e.svc.isDiskAway(ctx, folder), nil
}
