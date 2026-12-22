package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func savedPayloadCancellation(t *testing.T, svc *Service, directory string) db.TabCreation {
	t.Helper()
	return savedPinnedPayloadCancellation(t, svc, directory, sql.NullString{})
}

// savedPinnedPayloadCancellation saves a REMOVE cancellation of a FILE tab in
// directory, with the HEAD pin pin.
func savedPinnedPayloadCancellation(t *testing.T, svc *Service, directory string, pin sql.NullString) db.TabCreation {
	t.Helper()
	const id = "saved-cancel"
	payload := &leapmuxv1.TabPayload{WorkingDir: directory, Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(directory, "file.txt")}}}
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: id, Payload: payload}))
	publication, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: creationIntent(id), TabType: leapmuxv1.TabType_TAB_TYPE_FILE})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id, TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE), RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: publication, RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationPending}))
	changed, err := svc.Queries.RequestTabCreationCancel(t.Context(), db.RequestTabCreationCancelParams{State: creationCancelRequested, CancelAction: sql.NullInt64{Int64: int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE), Valid: true}, CancelMode: sql.NullInt64{Int64: int64(cancelUnpublished), Valid: true}, CancelExpectedHeadCommit: pin, UserID: "user-1", WorkerID: svc.WorkerID, TabID: id, State_2: creationPending})
	require.NoError(t, err)
	require.Equal(t, int64(1), changed)
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id})
	require.NoError(t, err)
	return row
}

func TestCreationCancellation_RecoversAfterDirectoryRemoval(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"record removal", "delete tracking"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := createWorktreeForTest(t, svc, repo, "recover-removal")
			row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
			trigger := `CREATE TRIGGER fail_cancel_checkpoint BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_extract(CAST(NEW.cancel_progress_payload AS TEXT), '$.Removal.DirectoryRemoved') = 1 BEGIN SELECT RAISE(ABORT, 'record removal failed'); END`
			if boundary == "delete tracking" {
				trigger = `CREATE TRIGGER fail_cancel_checkpoint BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'delete tracking failed'); END`
			}
			_, err := svc.DB.ExecContext(t.Context(), trigger)
			require.NoError(t, err)
			_, err = svc.runCreationCancellation(t.Context(), row)
			require.Error(t, err)
			_, err = os.Stat(worktree.WorkingDir)
			require.ErrorIs(t, err, os.ErrNotExist, "Git must finish before the injected storage failure")
			_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_cancel_checkpoint`)
			require.NoError(t, err)
			result, err := svc.runCreationCancellation(t.Context(), row)
			require.NoError(t, err, "a reloaded journal must finish after its directory disappears")
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
			completed, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
			require.NoError(t, err)
			assert.Equal(t, creationCanceled, completed.State)
			replayed, err := recordedCreationCloseResponse(completed)
			require.NoError(t, err)
			assert.True(t, proto.Equal(result, replayed))
		})
	}
}

func TestCreationCancellation_RollsBackRetirementWhenProgressWriteFails(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := savedPayloadCancellation(t, svc, t.TempDir())
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_retirement BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_type(CAST(NEW.cancel_progress_payload AS TEXT), '$.Retirement') = 'object' BEGIN SELECT RAISE(ABORT, 'record retirement failed'); END`)
	require.NoError(t, err)
	require.Error(t, journal.retire(t.Context()))
	_, err = svc.TabPayloads.Get(t.Context(), row.UserID, row.TabID)
	require.NoError(t, err, "the payload deletion and retirement proof must roll back together")
	assert.Nil(t, journal.progress.Retirement)
}

func TestCreationCancellation_PreservesRecreatedWorktreeWithSameBranchAndCommit(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "recreated-removal")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_removed BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_extract(CAST(NEW.cancel_progress_payload AS TEXT), '$.Removal.DirectoryRemoved') = 1 BEGIN SELECT RAISE(ABORT, 'record removal failed'); END`)
	require.NoError(t, err)
	_, err = svc.runCreationCancellation(t.Context(), row)
	require.Error(t, err)
	_, err = os.Stat(worktree.WorkingDir)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_removed`)
	require.NoError(t, err)
	run(t, repo, "git", "worktree", "add", worktree.WorkingDir, "recreated-removal")
	marker := filepath.Join(worktree.WorkingDir, "preserve.txt")
	require.NoError(t, os.WriteFile(marker, []byte("preserve replacement\n"), 0o600))
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err, "the completed cancellation records the refused removal")
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "preserve replacement\n", string(data))
	assert.True(t, localBranchExists(t, repo, "recreated-removal"))
}

type failRemovalIntentJournal struct{ memoryWorktreeRemovalJournal }

func (j *failRemovalIntentJournal) SaveIntent(ctx context.Context, checkpoint worktreeRemovalCheckpoint) error {
	_ = j.memoryWorktreeRemovalJournal.SaveIntent(ctx, checkpoint)
	return context.Canceled
}

func TestCreationCancellation_PreservesChangedWorktreeAfterRemovalIntent(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "original-intent")
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_FILE, "intent-test", "user-1"))
	require.NoError(t, err)
	journal := &failRemovalIntentJournal{memoryWorktreeRemovalJournal{identity: identity}}
	_, err = svc.removeWorktreeFromDiskRecorded(t.Context(), tracked, journal)
	require.ErrorIs(t, err, context.Canceled)
	run(t, worktree.WorkingDir, "git", "checkout", "-b", "replacement-intent")
	marker := filepath.Join(worktree.WorkingDir, "preserve.txt")
	require.NoError(t, os.WriteFile(marker, []byte("preserve replacement\n"), 0o600))
	_, err = svc.removeWorktreeFromDiskRecorded(t.Context(), tracked, &journal.memoryWorktreeRemovalJournal)
	require.Error(t, err, "a saved intent must not authorize removing a different live branch")
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "preserve replacement\n", string(data))
}

func TestCreationCancellation_UsesConfiguredPayloadEvents(t *testing.T) {
	t.Parallel()
	for _, configured := range []bool{true, false} {
		t.Run(map[bool]string{true: "distinct bus", false: "no bus"}[configured], func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			bus := NewPrivateEventsBus()
			t.Cleanup(bus.Stop)
			owner := userid.MustNew("user-1")
			configuredEvents := subscribeTestPrivateEvents(t, bus, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
			otherEvents := subscribeTestPrivateEvents(t, svc.PrivateEvents, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
			if configured {
				svc.TabPayloads.events = bus
			} else {
				svc.TabPayloads.events = nil
			}
			require.NoError(t, svc.applyTabCloseEffects(t.Context(), newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_FILE, "payload", "user-1"), tabCloseRetirement{PayloadRevoked: true}))
			svc.PrivateEvents.PublishTabPayloadRevoked(owner, "sentinel", leapmuxv1.TabType_TAB_TYPE_FILE)
			otherSentinel := testutil.Receive(t, otherEvents, "the sentinel on the Service bus")
			assert.Equal(t, "sentinel", otherSentinel.GetStateUpdate().GetTabPayloadRevoked().GetTabId(), "the Service bus must not replace the payload store's dependency")
			if configured {
				evt := testutil.Receive(t, configuredEvents, "the revocation on the configured payload bus")
				assert.Equal(t, "payload", evt.GetStateUpdate().GetTabPayloadRevoked().GetTabId())
			} else {
				bus.PublishTabPayloadRevoked(owner, "sentinel", leapmuxv1.TabType_TAB_TYPE_FILE)
				cfgSentinel := testutil.Receive(t, configuredEvents, "the sentinel on the unconfigured bus")
				assert.Equal(t, "sentinel", cfgSentinel.GetStateUpdate().GetTabPayloadRevoked().GetTabId())
			}
		})
	}
}

func TestCreationCancellation_RejectsWrongTypeBeforeResultReplay(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := savedPayloadCancellation(t, svc, t.TempDir())
	response, err := proto.Marshal(&leapmuxv1.TabCloseOutcome{DescendantAgentIds: []string{"private-child"}})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET tab_type = ?, state = ?, close_response_payload = ? WHERE tab_id = ?`, int64(leapmuxv1.TabType_TAB_TYPE_AGENT), creationCanceled, response, row.TabID)
	require.NoError(t, err)
	w := newTestWriter()
	caller := channel.NewCaller(userid.MustNew(row.UserID), mustScopes("worker:read file:read git:write"))
	svc.handleCloseTab(t.Context(), caller, &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabId: row.TabID, TabType: leapmuxv1.TabType_TAB_TYPE_FILE}, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, w)
	assert.Empty(t, w.responsesSnapshot())
	require.Len(t, w.rejections(), 1)
	assert.Equal(t, codeInvalidArgument, w.rejections()[0].code)
}

func TestCreationCancellation_RepeatsTeardownFromPreparedCheckpoint(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	directory := t.TempDir()
	_ = savedAgentCreation(t, svc, creationStartupIntent{Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: directory, PlannedWorkingDir: directory}})
	changed, err := svc.Queries.RequestTabCreationCancel(t.Context(), db.RequestTabCreationCancelParams{State: creationCancelRequested, CancelAction: sql.NullInt64{Int64: int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), Valid: true}, CancelMode: sql.NullInt64{Int64: int64(cancelRetired), Valid: true}, UserID: "user-1", WorkerID: svc.WorkerID, TabID: "saved", State_2: creationPublished})
	require.NoError(t, err)
	require.Equal(t, int64(1), changed)
	stops := 0
	require.True(t, svc.agentCleanups.register("saved", func() { stops++ }))
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "saved"}
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.Equal(t, 1, stops)
	svc.agentCleanups = cleanupRegistry{} // A restarted Worker has a fresh runtime registry.
	require.True(t, svc.agentCleanups.register("saved", func() { stops++ }))
	row, err = svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	recovered, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, recovered.prepare(t.Context(), row))
	assert.Equal(t, 2, stops, "PREPARED proves context capture, not process teardown after a restart")
}

func TestCreationCancellation_OrdinaryCloseKeepsSuccessfulRemovalAfterTrackingFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "ordinary-tracking-failure")
	const tabID = "ordinary-file"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: &leapmuxv1.TabPayload{WorkingDir: worktree.WorkingDir, Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(worktree.WorkingDir, "file.txt")}}}}))
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_tracking_cleanup BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'tracking cleanup failed'); END`)
	require.NoError(t, err)
	result := svc.closePayloadTabCommon("user-1", tabID, leapmuxv1.TabType_TAB_TYPE_FILE, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
	_, err = os.Stat(worktree.WorkingDir)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
	assert.Empty(t, result.GetFailureMessage(), "the directory removal succeeded; ordinary tracking cleanup remains best effort")
}

func TestCreationCancellation_IgnoresAnUncommittedPartialMarker(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "partial-marker")
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	key := newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_FILE, "partial-marker", "user-1")
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, key)
	require.NoError(t, err)
	marker := filepath.Join(identity.GitDir, identity.MarkerName)
	// No PREPARED record exists. Model an interrupted first publication.
	require.NoError(t, os.WriteFile(marker, []byte("partial"), 0o600))
	recovered, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, key)
	require.NoError(t, err, "an incomplete marker cannot permanently poison an unprepared close")
	assert.NotEqual(t, identity.Token, recovered.Token)
	_, err = readVerifiedRemovalWorktree(t.Context(), tracked, recovered)
	require.NoError(t, err)
}

func TestCreationCancellation_ReleasesMarkerAfterRefusedRemoval(t *testing.T) {
	t.Parallel()
	for _, durable := range []bool{true, false} {
		t.Run(map[bool]string{true: "durable cancellation", false: "ordinary close"}[durable], func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := createWorktreeForTest(t, svc, repo, "kept-marker")
			tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
			require.NoError(t, err)
			info, err := readRemovalWorktree(t.Context(), tracked)
			require.NoError(t, err)
			run(t, repo, "git", "worktree", "lock", worktree.WorkingDir)
			row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
			if durable {
				_, err = svc.runCreationCancellation(t.Context(), row)
				require.NoError(t, err)
			} else {
				result := svc.closePayloadTabCommon(row.UserID, row.TabID, leapmuxv1.TabType_TAB_TYPE_FILE, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
				assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
			}
			files, err := filepath.Glob(filepath.Join(info.GitDir, "leapmux-removal-*"))
			require.NoError(t, err)
			assert.Empty(t, files, "a completed close that keeps the worktree must release its marker")
			assert.DirExists(t, worktree.WorkingDir)
		})
	}
}

func TestCreationCancellation_RecoversMarkerCleanupAfterResultCommit(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "completed-marker")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	identity := journal.TargetIdentity()
	marker := filepath.Join(identity.GitDir, identity.MarkerName)
	response, err := proto.Marshal(&leapmuxv1.TabCloseOutcome{WorktreeRemoval: leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED})
	require.NoError(t, err)
	// Model the committed-result boundary before its marker cleanup runs.
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET state = ?, close_response_payload = ? WHERE tab_id = ?`, creationCanceled, response, row.TabID)
	require.NoError(t, err)
	require.NoError(t, svc.ResolvePendingTabCreations(t.Context()))
	_, err = os.Stat(marker)
	assert.ErrorIs(t, err, os.ErrNotExist)
	completed, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
	require.NoError(t, err)
	assert.True(t, completed.CancelProgressPayload == nil, "cleanup must clear its saved progress")
	replayed, err := recordedCreationCloseResponse(completed)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED, replayed.GetWorktreeRemoval())
	assert.DirExists(t, worktree.WorkingDir, "cleanup after result commit must never repeat destructive removal")
}

func TestCreationCancellation_NeverRepairsASavedMarker(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "saved-marker")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	identity := journal.progress.Snapshot.RemovalIdentity
	require.NotNil(t, identity)
	marker := filepath.Join(identity.GitDir, identity.MarkerName)
	require.NoError(t, os.WriteFile(marker, []byte("changed"), 0o600))
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "changed", string(data), "a saved identity is evidence to validate, never permission to replace its marker")
	assert.DirExists(t, worktree.WorkingDir)
}

func TestCreationCancellation_CommittedPayloadCloseRequiresTheStoredKind(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := savedPayloadCancellation(t, svc, t.TempDir())
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET state = ?, cancel_action = NULL, cancel_mode = NULL WHERE tab_id = ?`, creationCommitted, row.TabID)
	require.NoError(t, err)
	w := newTestWriter()
	caller := channel.NewCaller(userid.MustNew(row.UserID), mustScopes("worker:read file:read"))
	svc.handleCloseTab(t.Context(), caller, &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabId: row.TabID, TabType: leapmuxv1.TabType_TAB_TYPE_IMAGE}}, w)
	require.Len(t, w.rejections(), 1)
	_, err = svc.TabPayloads.Get(t.Context(), row.UserID, row.TabID)
	require.NoError(t, err)
	w = newTestWriter()
	closeID := uuid.NewString()
	svc.handleCloseTab(t.Context(), caller, &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabId: row.TabID, TabType: leapmuxv1.TabType_TAB_TYPE_FILE}, CloseId: closeID}, w)

	assert.Empty(t, w.rejections())
	require.Len(t, w.responsesSnapshot(), 1)
	_, err = svc.closeOutcomes.wait(testutil.DeadlineContext(t), closeID)
	require.NoError(t, err, "the Worker did not report the outcome of the close")
	_, err = svc.TabPayloads.Get(t.Context(), row.UserID, row.TabID)
	assert.ErrorIs(t, err, ErrTabPayloadNotFound)
}

func TestCreationCancellation_ReleasesUnpublishedMarkerAfterPrepareWriteFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "prepare-write-failure")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	info, err := readRemovalWorktree(t.Context(), tracked)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_prepared BEFORE UPDATE OF cancel_progress_payload ON tab_creations BEGIN SELECT RAISE(ABORT, 'save prepared failed'); END`)
	require.NoError(t, err)
	_, err = svc.runCreationCancellation(t.Context(), row)
	require.ErrorContains(t, err, "save prepared failed")
	markers, err := filepath.Glob(filepath.Join(info.GitDir, "leapmux-removal-*"))
	require.NoError(t, err)
	assert.Empty(t, markers, "a failed PREPARED write owns no persisted marker")
	_, err = svc.TabPayloads.Get(t.Context(), row.UserID, row.TabID)
	assert.NoError(t, err, "preparation failure must precede payload retirement")
}

func TestCreationCancellation_RetainsMarkerUntilTheResultCommits(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "result-write-failure")
	run(t, repo, "git", "worktree", "lock", worktree.WorkingDir)
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	_, err := svc.DB.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER fail_cancel_result BEFORE UPDATE OF state ON tab_creations WHEN NEW.state = %d BEGIN SELECT RAISE(ABORT, 'save result failed'); END`, creationCanceled))
	require.NoError(t, err)
	_, err = svc.runCreationCancellation(t.Context(), row)
	require.ErrorContains(t, err, "save result failed")
	key := db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID}
	current, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, creationCancelRequested, current.State)
	journal, err := loadCreationCancelJournal(svc, current)
	require.NoError(t, err)
	marker := filepath.Join(journal.TargetIdentity().GitDir, journal.TargetIdentity().MarkerName)
	_, err = os.Stat(marker)
	require.NoError(t, err, "retryable cancellation must retain its identity")
	_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_cancel_result`)
	require.NoError(t, err)
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	_, err = os.Stat(marker)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestCreationCancellation_OverlappingCapturesOwnDistinctMarkers(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "overlapping-markers")
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	key := newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_FILE, "same-tab", "user-1")
	first, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, key)
	require.NoError(t, err)
	second, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, key)
	require.NoError(t, err)
	require.NotEqual(t, first.MarkerName, second.MarkerName)
	require.NoError(t, releaseWorktreeRemovalIdentity(first))
	_, err = readVerifiedRemovalWorktree(t.Context(), tracked, second)
	require.NoError(t, err, "releasing one close must preserve another close's authority")
	require.NoError(t, releaseWorktreeRemovalIdentity(second))
}

func TestCreationCancellation_ResumedRemovalPreservesANewLiveSibling(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "new-live-sibling")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: row.UserID, TabID: "new-sibling", Payload: &leapmuxv1.TabPayload{WorkingDir: worktree.WorkingDir, Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(worktree.WorkingDir, "sibling.txt")}}}}))
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED, result.GetWorktreeRemoval())
	assert.DirExists(t, worktree.WorkingDir)
	_, err = svc.TabPayloads.Get(t.Context(), row.UserID, "new-sibling")
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(journal.TargetIdentity().GitDir, journal.TargetIdentity().MarkerName))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestCreationCancellation_RefusesALockedMissingRegistration(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "locked-missing-cancel")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	run(t, repo, "git", "worktree", "lock", worktree.WorkingDir)
	require.NoError(t, os.RemoveAll(worktree.WorkingDir))
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err, "a confirmed refusal must not keep cancellation pending forever")
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	assert.False(t, tracked.DeletedAt.Valid)
	assert.True(t, svc.gitStillListsWorktree(t.Context(), tracked))
	assert.True(t, localBranchExists(t, repo, "locked-missing-cancel"))
}

func TestCreationCancellation_PreservesAReplacementTrackingRecord(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "replacement-tracking")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	run(t, repo, "git", "worktree", "remove", "--force", worktree.WorkingDir)
	require.NoError(t, svc.Queries.DeleteWorktree(t.Context(), worktree.WorktreeID))
	run(t, repo, "git", "worktree", "add", worktree.WorkingDir, "replacement-tracking")
	replacement, err := svc.ensureTrackedWorktree(t.Context(), worktree.WorkingDir)
	require.NoError(t, err)
	require.NotEqual(t, worktree.WorktreeID, replacement)
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), replacement)
	require.NoError(t, err)
	assert.False(t, tracked.DeletedAt.Valid)
	assert.DirExists(t, worktree.WorkingDir)
}

func TestCreationCancellation_PreservesABranchAdvancedAfterRemoval(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "advanced-after-removal")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_removed_checkpoint BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_extract(CAST(NEW.cancel_progress_payload AS TEXT), '$.Removal.DirectoryRemoved') = 1 BEGIN SELECT RAISE(ABORT, 'save removal failed'); END`)
	require.NoError(t, err)
	_, err = svc.runCreationCancellation(t.Context(), row)
	require.ErrorContains(t, err, "save removal failed")
	run(t, repo, "git", "commit", "--allow-empty", "-m", "advance the retained branch")
	run(t, repo, "git", "branch", "-f", "advanced-after-removal", "HEAD")
	_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_removed_checkpoint`)
	require.NoError(t, err)
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
	assert.True(t, localBranchExists(t, repo, "advanced-after-removal"), "expected-ref deletion must preserve an advanced branch")
}

func TestCreationCancellation_DistinguishesEmptyAndAbsentRecordedResults(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := savedPayloadCancellation(t, svc, t.TempDir())
	_, err := recordedCreationCloseResponse(row)
	require.ErrorContains(t, err, "no recorded result")
	changed, err := svc.Queries.FinishTabCreationCancel(t.Context(), db.FinishTabCreationCancelParams{State: creationCanceled, CloseResponsePayload: sql.Null[[]byte]{V: []byte{}, Valid: true}, UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationCancelRequested})
	require.NoError(t, err)
	require.Equal(t, int64(1), changed)
	completed, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
	require.NoError(t, err)
	result, err := recordedCreationCloseResponse(completed)
	require.NoError(t, err)
	assert.True(t, proto.Equal(&leapmuxv1.TabCloseOutcome{}, result))
}

func TestCreationCancellation_RetriesMarkerDeletionDurabilityBeforeClearingProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "marker-sync-retry")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	_, err = svc.Queries.FinishTabCreationCancel(t.Context(), db.FinishTabCreationCancelParams{State: creationCanceled, CloseResponsePayload: sql.Null[[]byte]{V: []byte{}, Valid: true}, UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationCancelRequested})
	require.NoError(t, err)
	key := db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID}
	calls := 0
	syncFailure := errors.New("the directory sync failed")
	release := func(identity *worktreeRemovalIdentity) error {
		return releaseRemovalIdentity(identity, func(string) error {
			calls++
			if calls == 1 {
				return syncFailure
			}
			return nil
		})
	}
	require.ErrorIs(t, journal.cleanupAfterResult(t.Context(), release), syncFailure)
	_, err = os.Stat(filepath.Join(journal.TargetIdentity().GitDir, journal.TargetIdentity().MarkerName))
	require.ErrorIs(t, err, os.ErrNotExist, "the file removal precedes the injected sync failure")
	current, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.True(t, current.CancelProgressPayload != nil, "a failed durability step must retain progress")
	require.NoError(t, journal.cleanupAfterResult(t.Context(), release))
	assert.Equal(t, 2, calls, "an absent marker still needs its existing directory synchronized")
	current, err = svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.True(t, current.CancelProgressPayload == nil)
	result, err := recordedCreationCloseResponse(current)
	require.NoError(t, err)
	assert.True(t, proto.Equal(&leapmuxv1.TabCloseOutcome{}, result))
}

func TestCreationCancellation_ConcurrentCompletedCleanupPreservesTheResult(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "concurrent-marker-cleanup")
	row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.NoError(t, journal.retire(t.Context()))
	_, err = svc.Queries.FinishTabCreationCancel(t.Context(), db.FinishTabCreationCancelParams{State: creationCanceled, CloseResponsePayload: sql.Null[[]byte]{V: []byte{}, Valid: true}, UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID, State_2: creationCancelRequested})
	require.NoError(t, err)
	row, err = svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
	require.NoError(t, err)
	var calls sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		calls.Go(func() { results <- svc.cleanupCompletedCreationCancellation(t.Context(), row) })
	}
	calls.Wait()
	for range 2 {
		assert.NoError(t, <-results)
	}
	completed, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
	require.NoError(t, err)
	assert.True(t, completed.CancelProgressPayload == nil)
	_, err = recordedCreationCloseResponse(completed)
	assert.NoError(t, err)
	assert.DirExists(t, worktree.WorkingDir)
}

// A REMOVE cancellation whose selected checkout cannot be verified saves a
// snapshot that keeps the worktree. Its reload compares the admitted action,
// not the downgraded one, so the cancellation still finishes.
func TestCreationCancellation_ReloadsADowngradedSnapshot(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const id = "downgraded-cancel"
	// No terminal row gives the tab a directory, so the Worker cannot prove the
	// selected checkout and keeps it.
	selection, err := json.Marshal(selectedWorktreeIdentity{Path: t.TempDir(), CommonDir: t.TempDir(), GitDir: t.TempDir()})
	require.NoError(t, err)
	publication, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: creationIntent(id), TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id, TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL), RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: publication, RuntimePayload: []byte{}, SelectedWorktreeIdentity: selection, PublicationResult: []byte{}, State: creationPending}))
	changed, err := svc.Queries.RequestTabCreationCancel(t.Context(), db.RequestTabCreationCancelParams{State: creationCancelRequested, CancelAction: sql.NullInt64{Int64: int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE), Valid: true}, CancelMode: sql.NullInt64{Int64: int64(cancelUnpublished), Valid: true}, UserID: "user-1", WorkerID: svc.WorkerID, TabID: id, State_2: creationPending})
	require.NoError(t, err)
	require.Equal(t, int64(1), changed)
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id}
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	journal, err := loadCreationCancelJournal(svc, row)
	require.NoError(t, err)
	require.NoError(t, journal.prepare(t.Context(), row))
	require.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, journal.progress.Snapshot.Action, "the unproved selection keeps the worktree")

	row, err = svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	_, err = loadCreationCancelJournal(svc, row)
	require.NoError(t, err, "the saved snapshot matches its admitted close")
	result, err := svc.runCreationCancellation(t.Context(), row)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	assert.Equal(t, "The Worker kept the worktree because it could not verify the selected checkout", result.GetFailureMessage())
	completed, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, completed.State)
}

// The recovery of a saved REMOVE cancellation reads the stored pin, so a HEAD
// that moved after the review keeps the worktree and its branch.
func TestCreationCancellation_RecoveryHonorsTheHeadPin(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "recover-pin")
	reviewed := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD"))
	run(t, worktree.WorkingDir, "git", "commit", "--allow-empty", "-m", "late")
	moved := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD"))
	row := savedPinnedPayloadCancellation(t, svc, worktree.WorkingDir, sql.NullString{String: reviewed, Valid: true})

	result, err := svc.runCreationCancellation(t.Context(), row)

	require.NoError(t, err)
	assert.DirExists(t, worktree.WorkingDir)
	assert.True(t, localBranchExists(t, repo, "recover-pin"))
	completed, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, completed.State)
	recorded, err := recordedCreationCloseResponse(completed)
	require.NoError(t, err)
	assert.True(t, proto.Equal(result, recorded))
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, recorded.GetWorktreeRemoval())
	assert.Equal(t, "Worktree kept: it changed after the review", recorded.GetFailureMessage())
	assert.Equal(t, "HEAD moved from "+reviewed[:shortSHALen]+" to "+moved[:shortSHALen]+" after the Close Last Tab dialog read it.", recorded.GetFailureDetail())
}
