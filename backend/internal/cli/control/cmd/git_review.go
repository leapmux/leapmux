package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/reviewmessage"
	"github.com/leapmux/leapmux/internal/util/unifieddiff"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The `git review` group reads and changes the review of a branch: the files that the user
// viewed, and the comments that the user did not send yet. The Worker keeps both for a branch of
// a repository, and the app shows the same review. An agent can read a review, but it cannot
// change one.

const reviewPathHelp = "The file's path on the Worker: absolute, or relative to --dir."

func newGitReviewCommand(workingDirFlags func(*pflag.FlagSet)) *cobra.Command {
	baseFlag := map[string]cobra.CompletionFunc{"base": completeGitBranchFlag}
	return cli.Group("review", "Review the changes of a branch, and send comments to an agent",
		cli.NewLeaf(cli.Leaf{
			Use:              "status",
			Short:            "List the changed files of the branch, and which of them you viewed",
			QuietUnsupported: true,
			Long: `List every file that differs between the branch and its base: committed changes,
uncommitted changes, and untracked files. The column VIEWED says "viewed" for a
file that you marked and that did not change after it, "changed" for a file that
changed after the mark, and "no" for every other file.

The unreviewed lines are the added and deleted lines of the files that are not
viewed.`,
			Examples: []cli.Example{
				{Command: "leapmux git review status"},
				{Command: "leapmux git review status --base release/1.4"},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				addReviewBaseFlag(fs)
			},
			FlagComplete: baseFlag,
			Run:          runGitReviewStatus,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "mark <path>...",
			Short:   "Mark changed files as viewed",
			Mutates: true,
			Long: `Mark changed files as viewed. A mark holds for the content that the file has now:
after the next change, "git review status" shows the file as "changed", and
"git review diff" shows what changed.`,
			Args: map[string]string{"path": reviewPathHelp},
			Examples: []cli.Example{
				{Command: "leapmux git review mark src/login.ts src/session.ts"},
			},
			Flags: func(fs *pflag.FlagSet) {
				workingDirFlags(fs)
				addReviewBaseFlag(fs)
			},
			FlagComplete: baseFlag,
			Run:          runGitReviewMark,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "unmark <path>...",
			Short:   "Remove the viewed mark of files",
			Mutates: true,
			Args:    map[string]string{"path": reviewPathHelp},
			Examples: []cli.Example{
				{Command: "leapmux git review unmark src/login.ts"},
			},
			Flags: workingDirFlags,
			Run:   runGitReviewUnmark,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "diff [path]...",
			Short:            "Show what changed in files after you viewed them",
			QuietUnsupported: true,
			Args:             map[string]string{"path": reviewPathHelp + " Without a path, the command takes each viewed file that changed."},
			Examples: []cli.Example{
				{Command: "leapmux git review diff"},
				{Command: "leapmux git review diff src/login.ts"},
			},
			Flags: workingDirFlags,
			Run:   runGitReviewDiff,
		}),
		cli.Group("comment", "Write, list and delete the review comments that you did not send yet",
			cli.NewLeaf(cli.Leaf{
				Use:     "create <location> <text>",
				Aliases: []string{"new"},
				Short:   "Write a comment on lines of a file, to send it later",
				Mutates: true,
				Args: map[string]string{
					"location": `The lines: "<path>:<line>" or "<path>:<line>-<line>". The path is absolute on the Worker, or relative to --dir.`,
					"text":     `The comment, or "-" to read standard input.`,
				},
				Examples: []cli.Example{
					{Command: `leapmux git review comment create src/login.ts:42-44 "Check the state parameter first."`},
					{Comment: "Comment on a line that the branch deleted.", Command: `leapmux git review comment create src/login.ts:17 "Why is this gone?" --side old`},
				},
				Flags: func(fs *pflag.FlagSet) {
					workingDirFlags(fs)
					fs.String("side", "new", `the version that has these lines: the working file ("new") or the merge base ("old")`)
					cli.SetEnum(fs, "side", "old", "new")
					addReviewBaseFlag(fs)
				},
				FlagComplete: baseFlag,
				Run:          runGitReviewCommentCreate,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:     "list",
				Aliases: []string{"ls"},
				Short:   "List the comments that you did not send yet",
				Examples: []cli.Example{
					{Command: "leapmux git review comment list"},
				},
				Flags: workingDirFlags,
				Run:   runGitReviewCommentList,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:         "delete <comment>...",
				Aliases:     []string{"rm"},
				Short:       "Delete comments that you did not send yet",
				Mutates:     true,
				Destructive: true,
				Args:        map[string]string{"comment": `The comment's id, as "git review comment list" prints it, or a unique prefix of it.`},
				Examples: []cli.Example{
					{Command: "leapmux git review comment delete 7Hq2mXc9"},
				},
				Flags: workingDirFlags,
				Run:   runGitReviewCommentDelete,
			}),
		),
		cli.NewLeaf(cli.Leaf{
			Use:     "send <agent>",
			Short:   "Send your review comments to an agent in one message, and delete them",
			Mutates: true,
			Long: `Send every comment that you wrote on the branch to an agent, in one message, and
then delete the comments. The agent reads the message during its present turn
when its provider allows that, and after the turn otherwise.`,
			Examples: []cli.Example{
				{Command: "leapmux git review send 87a19d5f"},
			},
			Flags:    workingDirFlags,
			Complete: completeOtherAgents,
			Run:      runGitReviewSend,
		}),
	)
}

func addReviewBaseFlag(fs *pflag.FlagSet) {
	fs.String("base", "", "the base branch (default: the default branch of origin, else main or master)")
}

func reviewBase(inv *cli.Invocation) (string, error) {
	base := gitutil.TrimRefPadding(stringFlag(inv, "base"))
	if inv.Changed("base") && base == "" {
		return "", cli.Usagef("--base is empty")
	}
	return base, nil
}

// reviewCall is one command on the review of the checkout that holds --dir. Every call of the
// command uses one channel.
type reviewCall struct {
	s    *session
	w    workerCall
	dir  string
	base string

	// locate sets these. root is the root of the checkout, and place is the path of dir in it.
	// Both use the separator that Git uses, also for a Worker on Windows.
	root, place string
	// branch is empty while HEAD is detached.
	branch string
}

func withReview(inv *cli.Invocation, body func(r *reviewCall) error) error {
	r := &reviewCall{}
	if inv.Command.Flags().Lookup("base") != nil {
		var err error
		if r.base, err = reviewBase(inv); err != nil {
			return err
		}
	}
	s, workerID, dir, err := openWorkerSessionWithDir(inv)
	if err != nil {
		return err
	}
	defer s.Close()
	r.s, r.dir = s, dir
	return withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		r.w = w
		return body(r)
	})
}

func (r *reviewCall) call(method string, req, resp proto.Message) error {
	return r.w.Call(r.s.ctx, method, req, resp)
}

var errReviewByAgent = errors.New("an agent cannot change a review")

// write makes a call that changes the review. The Worker decides who may do that. This only
// replaces its refusal of a process in a tab by the reason and the way out.
func (r *reviewCall) write(method string, req, resp proto.Message) error {
	err := r.call(method, req, resp)
	if _, inTab := r.s.c.(*control.WorkerIPCClient); inTab && connect.CodeOf(err) == connect.CodePermissionDenied {
		return cli.Newf(cli.CodePermissionDenied, "An agent cannot change the review of the user, because it states what the user read.").
			WithHint(`read the review with "leapmux git review status"`).WithCause(errReviewByAgent)
	}
	return err
}

// locate finds the checkout, and the place of --dir in it.
func (r *reviewCall) locate() error {
	var info leapmuxv1.GetGitInfoResponse
	var dir string
	var g errgroup.Group
	g.Go(func() error {
		return r.call(leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: r.dir}, &info)
	})
	g.Go(func() (err error) {
		dir, err = r.canonicalDir(r.dir)
		return err
	})
	if err := g.Wait(); err != nil {
		return err
	}
	if info.GetCheckoutRoot() == "" {
		e := cli.Newf(cli.CodeNotFound, "%s is not in a Git checkout", r.dir)
		if hint := info.GetErrorHint(); hint != "" {
			return e.WithHint("%s", hint)
		}
		return e
	}
	r.root, r.branch = slashWorkerPath(info.GetCheckoutRoot()), info.GetAttachedBranch()
	// The Worker found the checkout from dir, so dir is outside its root only when the two use
	// different names of one folder. A relative path then starts at the root.
	r.place, _ = relativeWorkerPath(r.root, dir)
	return nil
}

// canonicalDir returns the path of a directory without its symbolic links, as Git reports the
// root of a checkout.
func (r *reviewCall) canonicalDir(dir string) (string, error) {
	var stat leapmuxv1.StatFileResponse
	if err := r.call(leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: dir}, &stat); err != nil {
		return "", err
	}
	return slashWorkerPath(stat.GetCanonicalPath()), nil
}

// file returns the path of arg from the root of the checkout, as Git writes it. locate must run
// first.
func (r *reviewCall) file(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return "", cli.Usagef("a path is empty")
	}
	target := path.Join(r.root, r.place, r.slash(arg))
	// On a system without drives, "c:x" is the name of a file.
	if isAbsoluteWorkerPath(arg) && (!isWindowsWorkerPath(arg) || isWindowsWorkerPath(r.root)) {
		var err error
		if target, err = r.canonicalFile(path.Clean(slashWorkerPath(arg))); err != nil {
			return "", err
		}
	}
	relative, inside := relativeWorkerPath(r.root, target)
	if !inside || relative == "" {
		return "", cli.Usagef("%s is not a file in the checkout %s", arg, r.root)
	}
	return relative, nil
}

// slash replaces the separators of a relative path for a Worker on Windows. On every other
// system, a backslash is a character of a file name.
func (r *reviewCall) slash(relative string) string {
	if isWindowsWorkerPath(r.root) {
		return strings.ReplaceAll(relative, `\`, "/")
	}
	return relative
}

// canonicalFile resolves the symbolic links of the directories of an absolute path. The file
// itself stays as it is, because Git tracks a symbolic link as a link. The branch can have
// deleted the file with its directories, so the nearest existing directory decides.
func (r *reviewCall) canonicalFile(file string) (string, error) {
	dir, rest := path.Dir(file), path.Base(file)
	for {
		if strings.HasSuffix(dir, ":") {
			dir += "/" // The root of a Windows drive.
		}
		canonical, err := r.canonicalDir(dir)
		if err == nil {
			return path.Join(canonical, rest), nil
		}
		parent := path.Dir(dir)
		if connect.CodeOf(err) != connect.CodeNotFound || parent == dir || parent == "." {
			return "", err
		}
		dir, rest = parent, path.Join(path.Base(dir), rest)
	}
}

// onWorker returns the absolute path of a file of the checkout.
func (r *reviewCall) onWorker(relative string) string { return path.Join(r.root, relative) }

func (r *reviewCall) changes() (*leapmuxv1.ListGitBranchChangesResponse, error) {
	resp := &leapmuxv1.ListGitBranchChangesResponse{}
	return resp, r.call(leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure,
		&leapmuxv1.ListGitBranchChangesRequest{Path: r.dir, BaseRef: r.base}, resp)
}

func (r *reviewCall) marks() (map[string]*leapmuxv1.ReviewMark, error) {
	var resp leapmuxv1.ListReviewMarksResponse
	if err := r.call(leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, &leapmuxv1.ListReviewMarksRequest{Path: r.dir}, &resp); err != nil {
		return nil, err
	}
	marks := make(map[string]*leapmuxv1.ReviewMark, len(resp.GetMarks()))
	for _, mark := range resp.GetMarks() {
		marks[mark.GetFilePath()] = mark
	}
	return marks, nil
}

func (r *reviewCall) comments() ([]*leapmuxv1.ReviewDraftComment, error) {
	var resp leapmuxv1.ListReviewDraftCommentsResponse
	if err := r.call(leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, &leapmuxv1.ListReviewDraftCommentsRequest{Path: r.dir}, &resp); err != nil {
		return nil, err
	}
	reviewmessage.SortComments(resp.GetComments())
	return resp.GetComments(), nil
}

// deleteComments deletes comments by their IDs. claimID is the claim under which this command sent
// them, or "" for comments that it did not send. expectedRevisions guards a claimed delete against
// wiping out an edit written after the claim expired.
func (r *reviewCall) deleteComments(claimID string, expectedRevisions map[string]int64, ids ...string) error {
	return r.write(leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure,
		&leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: ids, ClaimId: claimID, ExpectedRevisions: expectedRevisions}, &leapmuxv1.DeleteReviewDraftCommentsResponse{})
}

// claimComments reserves comments for one message to agentID, so no other device sends them also.
// The Worker refuses an agent here, before anything leaves.
func (r *reviewCall) claimComments(agentID string, ids []string, partIndex, partCount int32) (*leapmuxv1.ClaimReviewDraftCommentsResponse, error) {
	claim := &leapmuxv1.ClaimReviewDraftCommentsResponse{}
	err := r.write(leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure,
		&leapmuxv1.ClaimReviewDraftCommentsRequest{
			Path:      r.dir,
			Ids:       ids,
			AgentId:   agentID,
			PartIndex: partIndex,
			PartCount: partCount,
		}, claim)
	return claim, err
}

// releaseComments ends a claim, so the user can send, change, or delete the comments at once, also
// after an interrupt. Without it, the claim ends by itself after a minute, so a failure changes
// nothing here.
func (r *reviewCall) releaseComments(claim *leapmuxv1.ClaimReviewDraftCommentsResponse) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.s.ctx), 5*time.Second)
	defer cancel()
	_ = r.w.Call(ctx, leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure,
		&leapmuxv1.ReleaseReviewDraftCommentsRequest{ClaimId: claim.GetClaimId()}, &leapmuxv1.ReleaseReviewDraftCommentsResponse{})
}

// The states of a changed file in a review.
const (
	reviewViewed    = "viewed"
	reviewChanged   = "changed"
	reviewNotViewed = "no"
)

// gitReviewStatus is the result of `git review status`.
type gitReviewStatus struct {
	Branch    string          `json:"branch,omitempty"`
	Base      string          `json:"base"`
	MergeBase string          `json:"merge_base"`
	Files     []gitReviewFile `json:"files"`
	// UnreviewedLines is the sum of the added and the deleted lines of the files that are not
	// viewed.
	UnreviewedLines int64 `json:"unreviewed_lines"`
	// Truncated reports that the Worker cut the list of files.
	Truncated bool `json:"truncated,omitempty"`
}

type gitReviewFile struct {
	Path         string `json:"path" table:"PATH"`
	OldPath      string `json:"old_path,omitempty"`
	Status       string `json:"status" table:"STATUS"`
	LinesAdded   int32  `json:"lines_added" table:"ADDED"`
	LinesDeleted int32  `json:"lines_deleted" table:"DELETED"`
	Binary       bool   `json:"binary,omitempty"`
	// Viewed is "viewed", "changed" after the user viewed the file, or "no".
	Viewed string `json:"viewed" table:"VIEWED"`
}

func reviewStateOf(file *leapmuxv1.GitBranchChange, marks map[string]*leapmuxv1.ReviewMark) string {
	mark, marked := marks[file.GetPath()]
	switch {
	case !marked:
		return reviewNotViewed
	case mark.GetReviewedBlobOid() == file.GetBlobOid():
		// A deleted file has no blob, and neither has the mark of its deletion.
		return reviewViewed
	default:
		return reviewChanged
	}
}

func runGitReviewStatus(inv *cli.Invocation) (any, error) {
	var result gitReviewStatus
	err := withReview(inv, func(r *reviewCall) error {
		var changes *leapmuxv1.ListGitBranchChangesResponse
		var marks map[string]*leapmuxv1.ReviewMark
		var g errgroup.Group
		g.Go(func() (err error) { changes, err = r.changes(); return err })
		g.Go(func() (err error) { marks, err = r.marks(); return err })
		if err := g.Wait(); err != nil {
			return err
		}
		result = gitReviewStatus{
			Branch:    changes.GetBranch(),
			Base:      changes.GetBaseRef(),
			MergeBase: changes.GetMergeBaseOid(),
			Files:     make([]gitReviewFile, 0, len(changes.GetFiles())),
			Truncated: changes.GetTruncated(),
		}
		for _, file := range changes.GetFiles() {
			row := gitReviewFile{
				Path:         file.GetPath(),
				OldPath:      file.GetOldPath(),
				Status:       enumToken(file.GetStatus()),
				LinesAdded:   file.GetLinesAdded(),
				LinesDeleted: file.GetLinesDeleted(),
				Binary:       file.GetBinary(),
				Viewed:       reviewStateOf(file, marks),
			}
			if row.Viewed != reviewViewed {
				result.UnreviewedLines += int64(row.LinesAdded) + int64(row.LinesDeleted)
			}
			result.Files = append(result.Files, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result.Truncated {
		_ = inv.Printer.Notice("the branch has more changed files than the Worker lists, so the list and the unreviewed lines are not complete")
	}
	return result, nil
}

// gitReviewMarks is the result of `git review mark` and `git review unmark`.
type gitReviewMarks struct {
	Files []gitReviewMark `json:"files"`
}

func (l gitReviewMarks) QuietLines() []string {
	out := make([]string, len(l.Files))
	for i, file := range l.Files {
		out[i] = file.Path
	}
	return out
}

type gitReviewMark struct {
	Path   string `json:"path" table:"PATH"`
	Viewed bool   `json:"viewed" table:"VIEWED"`
}

// eachReviewPath runs change for each path of the command line, and goes on after a failure.
func eachReviewPath(inv *cli.Invocation, viewed bool, change func(r *reviewCall, file string) error, prepare func(r *reviewCall) error) (any, error) {
	paths := inv.Variadic("path")
	result := gitReviewMarks{Files: []gitReviewMark{}}
	var failures []error
	err := withReview(inv, func(r *reviewCall) error {
		if err := prepare(r); err != nil {
			return err
		}
		files := make([]string, len(paths))
		errs := make([]error, len(paths))
		var agentRefused atomic.Bool
		var g errgroup.Group
		g.SetLimit(detailFanoutLimit)
		for i, arg := range paths {
			if agentRefused.Load() {
				break
			}
			g.Go(func() error {
				if agentRefused.Load() {
					return nil
				}
				file, err := r.file(arg)
				if err == nil {
					err = change(r, file)
				}
				files[i], errs[i] = file, err
				if errors.Is(err, errReviewByAgent) {
					agentRefused.Store(true)
				}
				return nil
			})
		}
		_ = g.Wait()
		for i := range paths {
			if errs[i] != nil {
				if errors.Is(errs[i], errReviewByAgent) {
					return errs[i] // The Worker refuses every other path for the same reason.
				}
				failures = append(failures, errs[i])
				continue
			}
			if files[i] != "" {
				result.Files = append(result.Files, gitReviewMark{Path: files[i], Viewed: viewed})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return reportEach(inv.Printer, result, failures, len(paths))
}

func runGitReviewMark(inv *cli.Invocation) (any, error) {
	var changes *leapmuxv1.ListGitBranchChangesResponse
	var changedByPath map[string]*leapmuxv1.GitBranchChange
	return eachReviewPath(inv, true, func(r *reviewCall, file string) error {
		changed, ok := changedByPath[file]
		if !ok {
			if changes.GetTruncated() {
				return cli.Newf(cli.CodeNotFound, "%s is not among the changed files that the Worker lists, and the branch has more of them", file)
			}
			return cli.Newf(cli.CodeNotFound, "%s has no change since %s", file, changes.GetBaseRef())
		}
		return r.write(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, &leapmuxv1.MarkFileReviewedRequest{
			Path: r.onWorker(file), Reviewed: true, ExpectedBlobOid: changed.GetBlobOid(),
		}, &leapmuxv1.MarkFileReviewedResponse{})
	}, func(r *reviewCall) error {
		var g errgroup.Group
		g.Go(r.locate)
		g.Go(func() (err error) { changes, err = r.changes(); return err })
		if err := g.Wait(); err != nil {
			return err
		}
		changedByPath = make(map[string]*leapmuxv1.GitBranchChange, len(changes.GetFiles()))
		for _, c := range changes.GetFiles() {
			if _, exists := changedByPath[c.GetPath()]; !exists {
				changedByPath[c.GetPath()] = c
			}
		}
		return nil
	})
}

func runGitReviewUnmark(inv *cli.Invocation) (any, error) {
	return eachReviewPath(inv, false, func(r *reviewCall, file string) error {
		return r.write(leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure,
			&leapmuxv1.MarkFileReviewedRequest{Path: r.onWorker(file)}, &leapmuxv1.MarkFileReviewedResponse{})
	}, (*reviewCall).locate)
}

// Why `git review diff` shows no diff of a file that changed.
const (
	reviewDiffTooLarge = "too_large"
	reviewDiffBinary   = "binary"
)

// gitReviewDiff is the result of `git review diff`.
type gitReviewDiff struct {
	Files []gitReviewFileDiff `json:"files"`
}

type gitReviewFileDiff struct {
	Path string `json:"path"`
	// Diff is empty for a file that is equal to the version that the user viewed.
	Diff string `json:"diff"`
	// Omitted says why a changed file has no diff: "too_large" or "binary".
	Omitted string `json:"omitted,omitempty"`
}

func (d gitReviewDiff) RenderText(w io.Writer) error {
	for _, file := range d.Files {
		var text string
		switch file.Omitted {
		case reviewDiffTooLarge:
			text = termsanitize.SingleLine(file.Path) + ": too large to compare\n"
		case reviewDiffBinary:
			text = termsanitize.SingleLine(file.Path) + ": binary file changed\n"
		default:
			text = termsanitize.Text(file.Diff)
		}
		if _, err := io.WriteString(w, text); err != nil {
			return err
		}
	}
	return nil
}

func runGitReviewDiff(inv *cli.Invocation) (any, error) {
	paths := inv.Variadic("path")
	result := gitReviewDiff{Files: []gitReviewFileDiff{}}
	var failures []error
	targets := len(paths)
	err := withReview(inv, func(r *reviewCall) error {
		var marks map[string]*leapmuxv1.ReviewMark
		var g errgroup.Group
		g.Go(r.locate)
		g.Go(func() (err error) { marks, err = r.marks(); return err })
		if err := g.Wait(); err != nil {
			return err
		}
		var files []string
		for _, arg := range paths {
			file, err := r.file(arg)
			if err == nil && marks[file] == nil {
				err = cli.Newf(cli.CodeNotFound, "you did not mark %s as viewed on this branch", file).
					WithHint(`compare it with the base branch: "leapmux git diff --base <branch>"`)
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			files = append(files, file)
		}
		if len(paths) == 0 {
			var err error
			if files, err = r.changedAfterReview(marks); err != nil {
				return err
			}
			targets = len(files)
		}
		diffs := make([]gitReviewFileDiff, len(files))
		errs := make([]error, len(files))
		var reads errgroup.Group
		reads.SetLimit(detailFanoutLimit)
		for i, file := range files {
			reads.Go(func() error {
				diffs[i], errs[i] = r.diffSinceReview(file, marks[file])
				return nil
			})
		}
		_ = reads.Wait()
		for i, diff := range diffs {
			switch {
			case errs[i] != nil:
				failures = append(failures, errs[i])
			case len(paths) > 0 || diff.Diff != "" || diff.Omitted != "":
				result.Files = append(result.Files, diff)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(failures) == 0 && !slices.ContainsFunc(result.Files, func(d gitReviewFileDiff) bool { return d.Diff != "" || d.Omitted != "" }) {
		_ = inv.Printer.Notice("no file changed after you viewed it")
	}
	return reportEach(inv.Printer, result, failures, targets)
}

// changedAfterReview returns the marked files whose content can differ from the version that the
// user viewed, ordered by path. The changes of the branch hold the present blob of each file.
// A marked file that they do not hold changed back to the base, or the user marked it against
// another base, so its content decides.
func (r *reviewCall) changedAfterReview(marks map[string]*leapmuxv1.ReviewMark) ([]string, error) {
	changes, err := r.changes()
	if code := connect.CodeOf(err); err != nil && code != connect.CodeNotFound && code != connect.CodeFailedPrecondition {
		return nil, err
	}
	// Without a base branch, the Worker lists no changes, and the content of each file decides.
	for _, file := range changes.GetFiles() {
		if reviewStateOf(file, marks) == reviewViewed {
			delete(marks, file.GetPath())
		}
	}
	files := make([]string, 0, len(marks))
	for file := range marks {
		files = append(files, file)
	}
	slices.Sort(files)
	return files, nil
}

// reviewSide is one version of a file. An absent version belongs to a file that does not exist.
type reviewSide struct {
	present bool
	content []byte
	// cut reports that the Worker returned only the start of the content.
	cut bool
}

func (s reviewSide) name(prefix, file string) string {
	if !s.present {
		return "/dev/null"
	}
	return prefix + file
}

// diffSinceReview compares the version that the user viewed with the working file. The Worker has
// no call for this, so the command compares the two versions itself, as the app does.
func (r *reviewCall) diffSinceReview(file string, mark *leapmuxv1.ReviewMark) (gitReviewFileDiff, error) {
	result := gitReviewFileDiff{Path: file}
	var viewed, now reviewSide
	var g errgroup.Group
	g.Go(func() (err error) { viewed, err = r.viewedVersion(file, mark); return err })
	g.Go(func() (err error) { now, err = r.workingVersion(file); return err })
	if err := g.Wait(); err != nil {
		return result, err
	}
	switch {
	case viewed.cut || now.cut:
		// A diff of a part would show changes that do not exist.
		result.Omitted = reviewDiffTooLarge
	case viewed.present == now.present && bytes.Equal(viewed.content, now.content):
	case bytes.IndexByte(viewed.content, 0) >= 0 || bytes.IndexByte(now.content, 0) >= 0:
		result.Omitted = reviewDiffBinary
	default:
		result.Diff = unifieddiff.UnifiedDiff(viewed.name("a/", file), now.name("b/", file), string(viewed.content), string(now.content))
	}
	return result, nil
}

func (r *reviewCall) viewedVersion(file string, mark *leapmuxv1.ReviewMark) (reviewSide, error) {
	if mark.GetReviewedBlobOid() == "" {
		return reviewSide{}, nil // The user viewed the deletion of the file.
	}
	var resp leapmuxv1.ReadGitFileResponse
	if err := r.call(leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: r.onWorker(file), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_REVIEWED,
	}, &resp); err != nil {
		return reviewSide{}, err
	}
	if !resp.GetExists() {
		// Git deletes an object that no commit holds after some time.
		return reviewSide{}, cli.Newf(cli.CodeNotFound, "The version that you reviewed is no longer available: %s", file)
	}
	return reviewSide{present: true, content: resp.GetContent(), cut: resp.GetTotalSize() > int64(len(resp.GetContent()))}, nil
}

func (r *reviewCall) workingVersion(file string) (reviewSide, error) {
	var resp leapmuxv1.ReadFileResponse
	err := r.call(leapmuxv1connect.WorkerFileServiceReadFileProcedure, &leapmuxv1.ReadFileRequest{Path: r.onWorker(file)}, &resp)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return reviewSide{}, nil
	}
	if err != nil {
		return reviewSide{}, err
	}
	return reviewSide{present: true, content: resp.GetContent(), cut: resp.GetTotalSize() > int64(len(resp.GetContent()))}, nil
}

// parseReviewLocation reads "<path>:<line>" or "<path>:<line>-<line>". The last colon separates
// the lines, because a path can hold a colon.
func parseReviewLocation(location string) (file string, first, last int32, err error) {
	at := strings.LastIndexByte(location, ':')
	if at <= 0 {
		return "", 0, 0, cli.Usagef(`%q has no line; write "<path>:<line>" or "<path>:<line>-<line>"`, location)
	}
	from, to, isRange := strings.Cut(location[at+1:], "-")
	if !isRange {
		to = from
	}
	start, startErr := strconv.ParseInt(from, 10, 32)
	end, endErr := strconv.ParseInt(to, 10, 32)
	if startErr != nil || endErr != nil || start < 1 || end < start {
		return "", 0, 0, cli.Usagef(`%q gives no valid lines; write "<path>:<line>" or "<path>:<line>-<line>", and start at line 1`, location)
	}
	return location[:at], int32(start), int32(end), nil
}

// filePage returns the content of a file from offset on, and the size of the whole file.
type filePage func(offset int64) (content []byte, total int64, err error)

// quoteLines returns the lines first to last of a file, without the end of the last line.
func quoteLines(name string, read filePage, first, last int32) (string, error) {
	var data []byte
	for bytes.Count(data, []byte{'\n'}) < int(last) {
		page, total, err := read(int64(len(data)))
		if err != nil {
			return "", err
		}
		data = append(data, page...)
		if len(page) == 0 || int64(len(data)) >= total {
			break
		}
	}
	// A line ends with a line feed, so nothing follows the last one of a complete file.
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		lines = nil
	}
	if int(last) > len(lines) {
		return "", cli.Usagef("%s has %d lines, so it has no line %d", name, len(lines), last)
	}
	lines = lines[first-1 : last]
	for i, line := range lines {
		if strings.ContainsRune(line, 0) {
			return "", cli.Usagef("%s is a binary file, so a comment cannot quote its lines", name)
		}
		lines[i] = strings.ToValidUTF8(strings.TrimSuffix(line, "\r"), "\uFFFD")
	}
	return strings.Join(lines, "\n"), nil
}

func (r *reviewCall) workingPages(file string) filePage {
	return func(offset int64) ([]byte, int64, error) {
		var resp leapmuxv1.ReadFileResponse
		err := r.call(leapmuxv1connect.WorkerFileServiceReadFileProcedure, &leapmuxv1.ReadFileRequest{Path: r.onWorker(file), Offset: offset}, &resp)
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, 0, cli.Newf(cli.CodeNotFound, "%s does not exist in the checkout", file).
				WithHint("comment on the version of the merge base with --side old")
		}
		return resp.GetContent(), resp.GetTotalSize(), err
	}
}

func (r *reviewCall) mergeBasePages(file string) filePage {
	// Every page must come from the same version, although the base branch can move meanwhile.
	var blobOID string
	return func(offset int64) ([]byte, int64, error) {
		var resp leapmuxv1.ReadGitFileResponse
		if err := r.call(leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
			Path: r.onWorker(file), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_MERGE_BASE, BaseRef: r.base, Offset: offset, ExpectedBlobOid: blobOID,
		}, &resp); err != nil {
			return nil, 0, err
		}
		if !resp.GetExists() {
			return nil, 0, cli.Newf(cli.CodeNotFound, "%s does not exist in the merge base", file).
				WithHint("comment on the working file with --side new")
		}
		blobOID = resp.GetBlobOid()
		return resp.GetContent(), resp.GetTotalSize(), nil
	}
}

func runGitReviewCommentCreate(inv *cli.Invocation) (any, error) {
	arg, first, last, err := parseReviewLocation(inv.Arg("location"))
	if err != nil {
		return nil, err
	}
	var side leapmuxv1.ReviewCommentSide
	switch strings.ToLower(strings.TrimSpace(stringFlag(inv, "side"))) {
	case "old":
		side = leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD
	case "new":
		side = leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW
	default:
		return nil, cli.Usagef("--side must be one of old, new")
	}
	if side != leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD && inv.Changed("base") {
		return nil, cli.Usagef("--base applies only with --side old")
	}
	text := inv.Arg("text")
	if text == "-" {
		data, err := readStdinGuarded(inv.Stdin)
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	if text = strings.TrimSpace(strings.ToValidUTF8(text, "\uFFFD")); text == "" {
		return nil, cli.Usagef("the text of the comment is empty")
	}
	var saved leapmuxv1.SaveReviewDraftCommentResponse
	err = withReview(inv, func(r *reviewCall) error {
		if err := r.locate(); err != nil {
			return err
		}
		file, err := r.file(arg)
		if err != nil {
			return err
		}
		read := r.workingPages(file)
		if side == leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD {
			read = r.mergeBasePages(file)
		}
		quoted, err := quoteLines(file, read, first, last)
		if err != nil {
			return err
		}
		diffAnchor := &leapmuxv1.FileDiffAnchor{
			FilePath: file,
			Side:     side,
		}
		if side == leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD {
			diffAnchor.OldStartLine = first
			diffAnchor.OldEndLine = last
		} else {
			diffAnchor.NewStartLine = first
			diffAnchor.NewEndLine = last
		}
		return r.write(leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, &leapmuxv1.SaveReviewDraftCommentRequest{
			Path: r.dir,
			Comment: &leapmuxv1.ReviewDraftComment{
				Anchor: &leapmuxv1.ReviewCommentAnchor{
					Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{FileDiff: diffAnchor},
				},
				QuotedHunk: quoted,
				Body:       text,
			},
		}, &saved)
	})
	if err != nil {
		return nil, err
	}
	return gitReviewCommentOf(saved.GetComment()), nil
}

// gitReviewComment is one comment that the user did not send yet.
type gitReviewComment struct {
	ID   string `json:"id" table:"ID,short"`
	Path string `json:"path" table:"PATH"`
	// Lines is one line, such as "42", or a range, such as "42-44".
	Lines string `json:"lines" table:"LINES"`
	// Side is "new" for lines of the working file, and "old" for lines of the merge base.
	Side      string `json:"side" table:"SIDE"`
	Text      string `json:"text" table:"TEXT"`
	Quoted    string `json:"quoted,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type gitReviewComments struct {
	Comments []gitReviewComment `json:"comments"`
}

func formatLineSpan(start, end int32) string {
	if start == end {
		return strconv.Itoa(int(start))
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func reviewCommentPath(comment *leapmuxv1.ReviewDraftComment) string {
	switch target := comment.GetAnchor().GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		return target.FileDiff.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return target.FileLines.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		return target.FileQuote.GetFilePath()
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		return fmt.Sprintf("%s v%d", target.Artifact.GetArtifactTitle(), target.Artifact.GetArtifactOrdinal())
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		return fmt.Sprintf("%s #%d", target.ChatMessage.GetAgentTitle(), target.ChatMessage.GetMessageSeq())
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		return target.Terminal.GetTerminalTitle()
	default:
		return ""
	}
}

func reviewLines(comment *leapmuxv1.ReviewDraftComment) string {
	switch target := comment.GetAnchor().GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		switch a.GetSide() {
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD:
			return formatLineSpan(a.GetOldStartLine(), a.GetOldEndLine())
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH:
			return fmt.Sprintf("old %s, new %s", formatLineSpan(a.GetOldStartLine(), a.GetOldEndLine()), formatLineSpan(a.GetNewStartLine(), a.GetNewEndLine()))
		default:
			return formatLineSpan(a.GetNewStartLine(), a.GetNewEndLine())
		}
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return formatLineSpan(target.FileLines.GetStartLine(), target.FileLines.GetEndLine())
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		if target.FileQuote.GetStartLine() > 0 {
			return formatLineSpan(target.FileQuote.GetStartLine(), max(target.FileQuote.GetStartLine(), target.FileQuote.GetEndLine()))
		}
		return ""
	default:
		return ""
	}
}

func reviewCommentSide(comment *leapmuxv1.ReviewDraftComment) string {
	if diff := comment.GetAnchor().GetFileDiff(); diff != nil {
		return enumToken(diff.GetSide())
	}
	return ""
}

func gitReviewCommentOf(comment *leapmuxv1.ReviewDraftComment) gitReviewComment {
	return gitReviewComment{
		ID:        comment.GetId(),
		Path:      reviewCommentPath(comment),
		Lines:     reviewLines(comment),
		Side:      reviewCommentSide(comment),
		Text:      comment.GetBody(),
		Quoted:    comment.GetQuotedHunk(),
		CreatedAt: formatUnixMillis(comment.GetCreatedAtMs()),
	}
}

func runGitReviewCommentList(inv *cli.Invocation) (any, error) {
	result := gitReviewComments{Comments: []gitReviewComment{}}
	err := withReview(inv, func(r *reviewCall) error {
		comments, err := r.comments()
		for _, comment := range comments {
			result.Comments = append(result.Comments, gitReviewCommentOf(comment))
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// gitReviewDeletedComments is the result of `git review comment delete`.
type gitReviewDeletedComments struct {
	Deleted []string `json:"deleted"`
}

func runGitReviewCommentDelete(inv *cli.Invocation) (any, error) {
	handles := inv.Variadic("comment")
	result := gitReviewDeletedComments{Deleted: []string{}}
	var failures []error
	err := withReview(inv, func(r *reviewCall) error {
		comments, err := r.comments()
		if err != nil {
			return err
		}
		for _, handle := range handles {
			comment, err := findReviewComment(comments, handle)
			if err == nil {
				if slices.Contains(result.Deleted, comment.GetId()) {
					continue
				}
				// Each comment has its own call: the Worker refuses a whole call when another device
				// sends one of its comments.
				err = r.deleteComments("", nil, comment.GetId())
			}
			if errors.Is(err, errReviewByAgent) {
				return err // The Worker refuses every other comment for the same reason.
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			result.Deleted = append(result.Deleted, comment.GetId())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return reportEach(inv.Printer, result, failures, len(handles))
}

func findReviewComment(comments []*leapmuxv1.ReviewDraftComment, handle string) (*leapmuxv1.ReviewDraftComment, error) {
	handle, err := normalizeIDHandle(handle, "comment id")
	if err != nil {
		return nil, err
	}
	comment, matches, found := lookupByIDPrefix(comments, handle, (*leapmuxv1.ReviewDraftComment).GetId)
	if found {
		return comment, nil
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "this branch has no comment %s", handle).
			WithHint(`list the comments with "leapmux git review comment list"`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d comments", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		title := reviewCommentPath(match)
		if lines := reviewLines(match); lines != "" {
			title += ":" + lines
		}
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetId(), Kind: "comment", Title: title})
	}
	return nil, e
}

// reviewPartitionChunks partitions comments into ordered send chunks. Tests may
// replace this hook to exercise multi-chunk delivery with small payloads.
var reviewPartitionChunks = reviewmessage.PartitionChunks

// gitReviewSent is the result of `git review send`.
type gitReviewSent struct {
	// ID is the agent that got the message.
	ID       string   `json:"id"`
	InputID  string   `json:"input_id"`
	InputIDs []string `json:"input_ids,omitempty"`
	Comments int      `json:"comments"`
}

func (r gitReviewSent) QuietLines() []string {
	if len(r.InputIDs) > 1 {
		return r.InputIDs
	}
	return []string{r.InputID}
}

func reviewChunkAttachments(comments []*leapmuxv1.ReviewDraftComment) []*leapmuxv1.Attachment {
	ordered := slices.Clone(comments)
	reviewmessage.SortComments(ordered)
	var out []*leapmuxv1.Attachment
	for _, comment := range ordered {
		for _, att := range comment.GetAttachments() {
			out = append(out, &leapmuxv1.Attachment{
				Filename: att.GetFilename(),
				MimeType: att.GetMimeType(),
				Data:     att.GetData(),
			})
		}
	}
	return out
}

func runGitReviewSend(inv *cli.Invocation) (any, error) {
	var result gitReviewSent
	err := withReview(inv, func(r *reviewCall) error {
		var comments []*leapmuxv1.ReviewDraftComment
		var g errgroup.Group
		g.Go(r.locate)
		g.Go(func() (err error) { comments, err = r.comments(); return err })
		if err := g.Wait(); err != nil {
			return err
		}
		if len(comments) == 0 {
			return cli.Newf(cli.CodeNotFound, "this branch has no comment to send").
				WithHint(`write one with "leapmux git review comment create <path>:<line> <text>"`)
		}
		agent, err := r.s.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true})
		if err != nil {
			return err
		}
		if err := maybePreflightWorker(r.s.ctx, r.s.c, agent.WorkerID); err != nil {
			return err
		}

		chunks := reviewPartitionChunks(comments)
		type sentChunk struct {
			claim *leapmuxv1.ClaimReviewDraftCommentsResponse
			ids   []string
			part  reviewmessage.Part
		}
		acquired := make([]sentChunk, 0, len(chunks))
		releaseAll := func() {
			for _, sc := range acquired {
				r.releaseComments(sc.claim)
			}
		}

		// Claim every chunk upfront so a validation or concurrency failure on a later chunk aborts
		// cleanly before chunk 1 is delivered to the agent.
		partCount := len(chunks)
		for i, chunk := range chunks {
			chunkIDs := make([]string, len(chunk))
			for j, comment := range chunk {
				chunkIDs[j] = comment.GetId()
			}
			var partIdx, partCnt int32
			var part reviewmessage.Part
			if partCount > 1 {
				partIdx, partCnt = int32(i+1), int32(partCount)
				part = reviewmessage.Part{Index: i + 1, Count: partCount}
			}
			claim, err := r.claimComments(agent.ID, chunkIDs, partIdx, partCnt)
			if err != nil {
				releaseAll()
				return err
			}
			acquired = append(acquired, sentChunk{claim: claim, ids: chunkIDs, part: part})
		}

		sentInputIDs := make([]string, 0, len(acquired))
		for _, sc := range acquired {
			message := reviewmessage.FormatMessage(sc.claim.GetComments(), sc.part)
			attachments := reviewChunkAttachments(sc.claim.GetComments())
			inputID, err := r.s.sendReview(agent, sc.claim.GetInputIds(), message, attachments)
			if err != nil {
				releaseAll()
				return err
			}
			sentInputIDs = append(sentInputIDs, inputID)
		}

		// Defer deleting drafts until every chunk has been accepted into the agent's queue.
		var remainingIDs []string
		for i, sc := range acquired {
			expectedRevisions := make(map[string]int64, len(sc.claim.GetComments()))
			for _, c := range sc.claim.GetComments() {
				if rev := c.GetRevision(); rev > 0 {
					expectedRevisions[c.GetId()] = rev
				}
			}
			if err := r.deleteComments(sc.claim.GetClaimId(), expectedRevisions, sc.ids...); err != nil {
				for _, rest := range acquired[i:] {
					r.releaseComments(rest.claim)
					remainingIDs = append(remainingIDs, rest.ids...)
				}
				return cli.Newf(cli.FromError(err).Code, "The agent has the comments, but the drafts were not deleted.").
					WithHint("leapmux git review comment delete %s", strings.Join(remainingIDs, " "))
			}
		}

		result = gitReviewSent{ID: agent.ID, InputID: sentInputIDs[0], Comments: len(comments)}
		if len(sentInputIDs) > 1 {
			result.InputIDs = sentInputIDs
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// errReviewLeftQueue reports that the queue of the agent holds no message of the review, and that
// the agent never read one.
var errReviewLeftQueue = errors.New("the message left the input queue of the agent before the agent read it")

// reviewSendTimeout is shorter than the claim of a send (reviewClaimDuration of the Worker), so no
// other device can claim the comments while this command still sends them.
const reviewSendTimeout = 45 * time.Second

// reviewSendAgain holds the waits before a message goes out again whose answer was lost.
var reviewSendAgain = []time.Duration{250 * time.Millisecond, time.Second}

// lostReviewAnswerError reports that the queue of the agent can hold the message, although its
// answer did not arrive.
type lostReviewAnswerError struct{ error }

func (e *lostReviewAnswerError) Unwrap() error { return e.error }

// sendReview queues message for the agent, and asks for a delivery during the present turn. The
// message counts as sent when the queue holds it: an agent that takes no message during a turn
// reads it after the turn.
//
// The input IDs depend on the comments and the agent. So after a lost answer, the same message can
// go out again, and a second run finds the message of the first one: the agent gets it once. The
// next ID serves a message that somebody removed from the queue: the agent did not read it, and its
// Worker accepts an ID once.
func (s *session) sendReview(agent tabTarget, inputIDs []string, message string, attachments []*leapmuxv1.Attachment) (inputID string, err error) {
	ctx, cancel := context.WithTimeout(s.ctx, reviewSendTimeout)
	defer cancel()
	err = errReviewLeftQueue
	for _, inputID = range inputIDs {
		if err = s.steerReview(ctx, agent, inputID, message, attachments); !errors.Is(err, errReviewLeftQueue) {
			break
		}
	}
	if _, lost := errors.AsType[*lostReviewAnswerError](err); lost {
		return "", cli.Wrap(cli.FromError(err).Code, err, "the agent can have the comments already, because its answer did not arrive").
			WithHint("send the same comments to the same agent again, which it accepts only once: leapmux git review send %s", agent.ID)
	}
	return inputID, err
}

func (s *session) steerReview(ctx context.Context, agent tabTarget, inputID, message string, attachments []*leapmuxv1.Attachment) error {
	var lost error
	for attempt := 0; ; attempt++ {
		reached := false
		err := withWorkerChannel(ctx, s.c, agent.WorkerID, func(w workerCall) error {
			reached = true
			return s.queueReview(ctx, w, agent.ID, inputID, message, attachments)
		})
		if _, ok := errors.AsType[*lostReviewAnswerError](err); ok {
			lost = err
		} else if lost == nil || reached {
			return err
		}
		if attempt == len(reviewSendAgain) {
			return lost
		}
		timer := time.NewTimer(reviewSendAgain[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return lost
		case <-timer.C:
		}
	}
}

// queueReview sends the message once. After an acknowledgment, the queue holds the message.
func (s *session) queueReview(ctx context.Context, w workerCall, agentID, inputID, message string, attachments []*leapmuxv1.Attachment) error {
	call := func(method string, in, out proto.Message) error { return w.Call(ctx, method, in, out) }
	var ack leapmuxv1.EnqueueAgentInputResponse
	if err := call(leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, userMessage{text: message, attachments: attachments}.request(agentID, inputID), &ack); err != nil {
		if workerRefused(err) {
			return err
		}
		return &lostReviewAnswerError{err}
	}
	if ack.GetAcceptedSeq() > 0 {
		return nil
	}
	if !queueHolds(ack.GetSnapshot(), inputID) {
		return errReviewLeftQueue
	}
	_, err := deliverQueuedInput(call, agentID, inputID, sendDeliverySteer, printerNotice(s.inv))
	if err == nil {
		return nil
	}
	if _, inQueue := errors.AsType[*recordedQueuedInputFailure](err); inQueue {
		_ = s.inv.Printer.Notice("the comments are in the input queue of agent %s, but %s", cli.ShortID(agentID), cli.FromError(err).Message)
		return nil
	}
	if _, unknown := errors.AsType[*unknownInputDeliveryError](err); unknown {
		return err // The queue no longer holds the message, and nothing says that the agent read it.
	}
	_ = s.inv.Printer.Notice("agent %s did not take the comments during its turn, so they wait in its input queue: %s", cli.ShortID(agentID), cli.FromError(err).Message)
	return nil
}

// workerRefused reports that the Worker answered a call and did not do its work. After any other
// error, the work can be done, because only the answer was lost.
func workerRefused(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists, connect.CodePermissionDenied,
		connect.CodeUnauthenticated, connect.CodeFailedPrecondition, connect.CodeResourceExhausted, connect.CodeOutOfRange,
		connect.CodeUnimplemented, connect.CodeAborted:
		return true
	default:
		return false
	}
}
