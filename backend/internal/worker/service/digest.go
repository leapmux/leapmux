package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

func (svc *Service) handleGetWorkerDigest(ctx context.Context, caller channel.Caller, req *v1.GetWorkerDigestRequest, sender channel.ResponseWriter) {
	now := svc.Clock.Now().UTC()
	since, err := workerDigestSince(req.GetSince(), now)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if !callerIsWorkerOwner(svc, caller.UserID) || svc.WorkerID == "" {
		sendPermissionDenied(sender, "the digest requires access to the registered Worker")
		return
	}
	digest, err := svc.workerDigest(ctx, caller, req.GetWorkspaceId(), since, now)
	if err != nil {
		sendInternalError(sender, "could not read the Worker digest")
		return
	}
	if !callerIsWorkerOwner(svc, caller.UserID) {
		sendPermissionDenied(sender, "the Worker registration changed while reading the digest")
		return
	}
	sendProtoResponse(sender, digest)
}

func workerDigestSince(since *timestamppb.Timestamp, now time.Time) (time.Time, error) {
	cutoff := now.Add(-24 * time.Hour)
	if since != nil {
		if err := since.CheckValid(); err != nil {
			return time.Time{}, errors.New("since must be a valid timestamp")
		}
		cutoff = since.AsTime()
		if cutoff.After(now) {
			return time.Time{}, errors.New("since cannot be in the future")
		}
		if earliest := now.Add(-30 * 24 * time.Hour); cutoff.Before(earliest) {
			cutoff = earliest
		}
	}
	// Stored timestamps have millisecond precision. Round the cutoff up so
	// an event just before a fractional cutoff stays outside the interval.
	floor := cutoff.Truncate(time.Millisecond)
	if cutoff.After(floor) {
		floor = floor.Add(time.Millisecond)
	}
	return floor, nil
}

func (svc *Service) workerDigest(ctx context.Context, caller channel.Caller, workspace string, since, now time.Time) (*v1.GetWorkerDigestResponse, error) {
	result := &v1.GetWorkerDigestResponse{Since: timestamppb.New(since), GeneratedAt: timestamppb.New(now)}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errCreationOwnerMissing
	}
	cutoff := sqltime.NewSQLiteTime(since)
	agentType := int64(v1.TabType_TAB_TYPE_AGENT)
	rows, err := svc.Queries.ListDigestAgents(ctx, db.ListDigestAgentsParams{
		OwnerUserID: owner, WorkerID: svc.WorkerID, AgentTabType: agentType, WorkspaceID: workspace,
	})
	if err != nil {
		return nil, err
	}

	entries := make(map[string]*v1.DigestAgentEntry, len(rows))
	ownedIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		entry := &v1.DigestAgentEntry{
			AgentId: row.Agent.ID, WorkspaceId: row.EffectiveWorkspace,
			Title: row.Agent.Title, Provider: row.Agent.AgentProvider, RoleId: row.Agent.RoleID,
		}
		entries[entry.AgentId] = entry
		ownedIDs = append(ownedIDs, row.Agent.ID)
	}

	var landmarks []db.ListDigestLandmarksByAgentIDsRow
	for batch := range slices.Chunk(ownedIDs, privateSnapshotBatchSize) {
		chunk, err := svc.Queries.ListDigestLandmarksByAgentIDs(ctx, db.ListDigestLandmarksByAgentIDsParams{
			Since: cutoff, AgentIds: batch,
		})
		if err != nil {
			return nil, err
		}
		landmarks = append(landmarks, chunk...)
		usage, err := svc.Queries.SumDigestUsageByAgentIDs(ctx, db.SumDigestUsageByAgentIDsParams{
			Since: cutoff, AgentIds: batch,
		})
		if err != nil {
			return nil, err
		}
		result.TotalInputTokens += uint64(usage.InputTokens)
		result.TotalOutputTokens += uint64(usage.OutputTokens)
		result.TotalCostUsdMicros += usage.CostUsdMicros
	}
	if workspace == "" {
		orphanUsage, err := svc.Queries.SumDigestOrphanUsage(ctx, db.SumDigestOrphanUsageParams{
			Since: cutoff, AgentTabType: agentType, OwnerUserID: owner, WorkerID: svc.WorkerID,
		})
		if err != nil {
			return nil, err
		}
		result.TotalInputTokens += uint64(orphanUsage.InputTokens)
		result.TotalOutputTokens += uint64(orphanUsage.OutputTokens)
		result.TotalCostUsdMicros += orphanUsage.CostUsdMicros
	}
	for _, landmark := range landmarks {
		entry := entries[landmark.AgentID]
		if entry == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, landmark.LastActivityAt)
		if err != nil {
			return nil, fmt.Errorf("read latest landmark time: %w", err)
		}
		if entry.LastActivityAt == nil || at.After(entry.LastActivityAt.AsTime()) {
			entry.LastActivityAt = timestamppb.New(at)
		}
		count := uint32(landmark.LandmarkCount)
		failed := landmark.Completion != nil && *landmark.Completion == v1.MessageCompletion_MESSAGE_COMPLETION_ERROR
		kind := v1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
		if landmark.LandmarkKind != nil {
			kind = *landmark.LandmarkKind
		}
		if failed || kind == v1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR {
			entry.ErrorsCount += count
		}
		switch kind {
		case v1.LandmarkKind_LANDMARK_KIND_TURN_END:
			if !failed {
				entry.TurnsFinished += count
			}
		case v1.LandmarkKind_LANDMARK_KIND_COMPACTION:
			entry.CompactionsCount += count
		case v1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT:
			entry.SubagentReports += count
		case v1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, v1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
			v1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, v1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR,
			v1.LandmarkKind_LANDMARK_KIND_FAILED_ROW:
		}
	}

	var openIDs, directories []string
	for _, row := range rows {
		entry := entries[row.Agent.ID]
		if row.Agent.ClosedAt.Valid {
			if entry.LastActivityAt == nil {
				continue
			}
		} else {
			openIDs = append(openIDs, row.Agent.ID)
			directories = append(directories, row.Agent.WorkingDir)
			if entry.LastActivityAt == nil {
				entry.LastActivityAt = timestamppb.New(row.Agent.CreatedAt.Time)
			}
		}
		result.Agents = append(result.Agents, entry)
		result.TotalTurnsFinished += entry.TurnsFinished
		result.TotalErrors += entry.ErrorsCount
	}
	controlsByAgent, err := svc.Output.controls.listByAgentIDs(ctx, svc.Queries, openIDs)
	if err != nil {
		return nil, err
	}
	for agentID, controls := range controlsByAgent {
		if len(controls) != 0 {
			entries[agentID].WaitingForUser = true
			entries[agentID].WaitingSummary = "Waiting for a reply or permission"
		}
	}
	for batch := range slices.Chunk(openIDs, privateSnapshotBatchSize) {
		todos, err := svc.Queries.ListTodoCountsByAgentIDs(ctx, db.ListTodoCountsByAgentIDsParams{
			DeletedStatus: v1.TodoStatus_TODO_STATUS_DELETED, SkippedStatus: v1.TodoStatus_TODO_STATUS_SKIPPED,
			CompletedStatus: v1.TodoStatus_TODO_STATUS_COMPLETED, InProgressStatus: v1.TodoStatus_TODO_STATUS_IN_PROGRESS,
			AgentIds: batch,
		})
		if err != nil {
			return nil, err
		}
		for _, todo := range todos {
			entry := entries[todo.AgentID]
			entry.TodoTotal, entry.TodoCompleted, entry.TodoCurrent = uint32(todo.Total), uint32(todo.Completed), todo.CurrentTodo
			result.TotalTodos += entry.TodoTotal
			result.TotalTodosCompleted += entry.TodoCompleted
		}
	}
	if caller.Allows(v1.Scope_SCOPE_AUTOMATION_READ) {
		runs, err := svc.Queries.ListDigestAutomationRuns(ctx, db.ListDigestAutomationRunsParams{
			OwnerUserID: owner, HubUrl: svc.sshHubScopeURL(), Since: sqltime.SQLiteNullTimeOf(since), WorkspaceID: workspace,
		})
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if run.Status > v1.AutomationRunStatus_AUTOMATION_RUN_STATUS_INTERRUPTED {
				continue
			}
			spec := &v1.AutomationSpec{}
			if err := proto.Unmarshal(run.Spec, spec); err != nil {
				return nil, err
			}
			entry := &v1.DigestAutomationEntry{
				AutomationId: run.AutomationID, RunId: run.ID, AutomationName: spec.GetName(),
				Status: run.Status, Summary: cmp.Or(run.Failure, run.LastReply, run.Title),
				StartedAt: timestamppb.New(run.StartedAt.Time),
			}
			if run.EndedAt.Valid {
				entry.EndedAt = timestamppb.New(run.EndedAt.Time)
			}
			result.AutomationRuns = append(result.AutomationRuns, entry)
			result.TotalAutomationRuns++
			if run.Status == runFailed {
				result.FailedAutomationRuns++
			}
		}
	}

	git := svc.digestGitStats(ctx, directories)
	for _, row := range rows {
		entry := entries[row.Agent.ID]
		if stats, ok := git[row.Agent.WorkingDir]; ok && !row.Agent.ClosedAt.Valid {
			entry.GitBranch, entry.GitAdded, entry.GitDeleted, entry.GitChangedFiles = stats.branch, stats.added, stats.deleted, stats.files
		}
	}
	slices.SortFunc(result.Agents, func(a, b *v1.DigestAgentEntry) int {
		return cmp.Or(b.LastActivityAt.AsTime().Compare(a.LastActivityAt.AsTime()), cmp.Compare(a.AgentId, b.AgentId))
	})
	return result, ctx.Err()
}

type digestGitStatus struct {
	branch                string
	added, deleted, files uint32
}

func (svc *Service) digestGitStats(ctx context.Context, directories []string) map[string]digestGitStatus {
	unique := deduplicateNonEmpty(directories)
	branches := svc.batchGitStatusFn(ctx, unique)
	results := make(map[string]digestGitStatus, len(unique))
	var mu sync.Mutex
	var group errgroup.Group
	group.SetLimit(4)
	for i, directory := range unique {
		branch := branches[i]
		if branch == nil {
			continue
		}
		stats := digestGitStatus{branch: branch.GetBranch()}
		if !gitStatusHasTrackedDiff(branch) {
			mu.Lock()
			results[directory] = stats
			mu.Unlock()
			continue
		}
		group.Go(func() error {
			numstat, err := gitutil.Output(ctx, directory, "diff", "--numstat", "-z", "--no-ext-diff", "--no-renames", "HEAD", "--")
			if err == nil {
				for line := range strings.SplitSeq(numstat, "\x00") {
					columns := strings.SplitN(line, "\t", 3)
					if len(columns) != 3 {
						continue
					}
					added, _ := strconv.ParseUint(columns[0], 10, 32)
					deleted, _ := strconv.ParseUint(columns[1], 10, 32)
					stats.files++
					stats.added += uint32(added)
					stats.deleted += uint32(deleted)
				}
			}
			mu.Lock()
			results[directory] = stats
			mu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	return results
}

func gitStatusHasTrackedDiff(status *v1.GitRepoStatus) bool {
	return status.GetModified() || status.GetAdded() || status.GetDeleted() ||
		status.GetRenamed() || status.GetTypeChanged() || status.GetConflicted()
}
