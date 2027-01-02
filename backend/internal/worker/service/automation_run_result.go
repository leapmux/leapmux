package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
)

// lastReplyMaxBytes limits the reply that a run stores. The list of the runs shows its start, and the tab has the rest.
const lastReplyMaxBytes = 4096

// replyPageSize is how many messages one read of the transcript gets while it looks for the last reply.
const replyPageSize = 50

// runResult is what the last turn of a run left.
type runResult struct {
	lastReply                string
	addedLines, deletedLines int64
}

// storeResult stores the result of a run whose end is stored already, after its programs are gone.
func (e *AutomationEngine) storeResult(run *db.AutomationRun) {
	if run.EndedAt.Valid {
		return // The finish of the run stored it.
	}
	result := e.svc.readRunResult(e.ctx, run)
	if err := e.svc.Queries.SetAutomationRunResult(e.ctx, db.SetAutomationRunResultParams{
		ID: run.ID, LastReply: result.lastReply, AddedLines: result.addedLines, DeletedLines: result.deletedLines,
	}); err != nil {
		if e.ctx.Err() == nil {
			slog.Error("store the result of an Automation run failed", "run_id", run.ID, "error", err)
		}
		return
	}
	e.publishRuns(run.AutomationID)
}

// readRunResult reads the last reply of the own agent and the changed lines in its folder. A fault leaves a part empty,
// because the end of a run must not wait for it.
func (svc *Service) readRunResult(ctx context.Context, run *db.AutomationRun) runResult {
	var result runResult
	var dir string
	var err error
	if run.TerminalID != "" {
		dir, err = svc.Queries.GetTerminalWorkingDir(ctx, run.TerminalID)
		if err != nil {
			return result
		}
	} else {
		own, readErr := svc.getAgentByID(ctx, run.AgentID)
		if readErr != nil {
			return result
		}
		dir = own.WorkingDir
		result.lastReply, err = svc.lastReplyOf(ctx, &own)
		if err != nil {
			slog.Warn("read the last reply of an Automation run failed", "run_id", run.ID, "error", err)
		}
	}
	result.addedLines, result.deletedLines, err = changedLinesOfRun(ctx, run, dir)
	if err != nil {
		slog.Warn("count the changed lines of an Automation run failed", "run_id", run.ID, "error", err)
	}
	return result
}

// lastReplyOf returns the start of the last reply that an agent gave since the last input that it took, or "".
func (svc *Service) lastReplyOf(ctx context.Context, own *db.Agent) (string, error) {
	page, err := svc.Queries.ListLatestMessagesByAgentID(ctx, db.ListLatestMessagesByAgentIDParams{AgentID: own.ID, Limit: replyPageSize})
	for err == nil && len(page) > 0 {
		for i := range page {
			if page[i].FromInputQueue {
				return "", nil
			}
			if page[i].Source != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
				continue
			}
			message, supplement, err := messageToProtoWithSupplement(&page[i], own.AgentProvider)
			if err != nil {
				return "", fmt.Errorf("decode a message: %w", err)
			}
			if text := svc.replyTextOf(message, supplement); text != nil && strings.TrimSpace(*text) != "" {
				return validate.TruncateToBytes(*text, lastReplyMaxBytes), nil
			}
		}
		page, err = svc.Queries.ListMessagesByAgentIDReverse(ctx, db.ListMessagesByAgentIDReverseParams{
			AgentID: own.ID, Seq: page[len(page)-1].Seq, Limit: replyPageSize,
		})
	}
	return "", err
}

// changedLinesOfRun counts the lines that the folder of a run has in another form than before the run. With a branch of
// its own, this is the difference to the commit on which LeapMux created the branch. In a shared folder, only the
// changes without a commit count, because nothing tells the commits of the run from the ones of the user.
func changedLinesOfRun(ctx context.Context, run *db.AutomationRun, workingDir string) (added, deleted int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	info, err := queryGitPathInfo(ctx, workingDir)
	if errors.Is(err, errNotGitRepo) || err == nil && info.HeadSHA == "" {
		return 0, 0, nil // Git has no commit to compare with.
	}
	if err != nil {
		return 0, 0, err
	}
	base := "HEAD"
	if run.Branch != "" {
		// The oldest entry of the reflog is the creation of the branch.
		commits, err := gitutil.Output(ctx, info.TopLevel, "rev-list", "--walk-reflogs", "refs/heads/"+run.Branch)
		if fields := strings.Fields(commits); err == nil && len(fields) > 0 {
			base = fields[len(fields)-1]
		}
	}
	diff, err := gitutil.DiffBytes(ctx, info.TopLevel, "--shortstat", "--ignore-submodules=all", base, "--")
	if err != nil {
		return 0, 0, err
	}
	addedLines, deletedLines := parseDiffShortstat(string(diff))
	return int64(addedLines), int64(deletedLines), nil
}
