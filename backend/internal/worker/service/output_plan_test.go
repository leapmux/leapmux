package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// readAllNotifications returns every persisted LEAPMUX message body for an
// agent, decoded and unwrapped from any notification-thread envelope. Used by
// tests to assert that updatePlan emitted (or didn't emit) `plan_updated`
// notifications with the expected payload.
func readAllNotifications(t *testing.T, queries *db.Queries, agentID string) []map[string]interface{} {
	t.Helper()
	rows, err := queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{
		AgentID: agentID,
		Seq:     0,
		Limit:   100,
	})
	require.NoError(t, err)

	var out []map[string]interface{}
	for _, row := range rows {
		if row.Source != leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
			continue
		}
		body, err := msgcodec.Decompress(row.Content, row.ContentCompression)
		require.NoError(t, err)
		// notifThreadWrapper has shape {messages: [...]}; fall back to a
		// bare payload if the body doesn't match.
		var wrapper struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(body, &wrapper); err == nil && len(wrapper.Messages) > 0 {
			for _, m := range wrapper.Messages {
				var inner map[string]interface{}
				require.NoError(t, json.Unmarshal(m, &inner))
				out = append(out, inner)
			}
			continue
		}
		var inner map[string]interface{}
		require.NoError(t, json.Unmarshal(body, &inner))
		out = append(out, inner)
	}
	return out
}

// findNotificationsByType filters notifications down to ones with the given
// `type` field.
func findNotificationsByType(notifs []map[string]interface{}, kind string) []map[string]interface{} {
	var out []map[string]interface{}
	for _, n := range notifs {
		if n["type"] == kind {
			out = append(out, n)
		}
	}
	return out
}

// updatePlanHelper takes raw content bytes and forwards them through the same
// compress/decompress pipeline the production callers use.
func updatePlanHelper(t *testing.T, h *OutputHandler, agentID, title string, content []byte) {
	t.Helper()
	compressed, compression := msgcodec.Compress(content)
	h.updatePlan(agentID, compressed, compression, title)
}

// newPlanHandler returns an output handler with a fixed clock, and a working
// directory that the agents of a case share through createTestAgentIn. The
// plans of those agents land in <workDir>/.leapmux/plans.
func newPlanHandler(t *testing.T) (*OutputHandler, *db.Queries, string) {
	t.Helper()
	database, queries := setupTestDB(t)
	h := NewOutputHandler(database, queries, NewWatcherManager(), agent.NewManager(testRegistry, nil), nil, nil)
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 0, 0, 0, time.UTC) }
	return h, queries, t.TempDir()
}

// planPath is where the plan file named name of an agent in workDir lands.
func planPath(workDir, name string) string {
	return filepath.Join(workDir, ".leapmux", "plans", name)
}

// writeTestPlanFile creates a file at the given path with the given content,
// creating any missing parent directories.
func writeTestPlanFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// createTestAgent seeds an agent row whose title NOBODY CHOSE, which is what
// every plan case below needs unless it says otherwise: plan-mode auto-rename
// overwrites only such a title. A case about a title the user typed calls
// createTestAgentWithChosenTitle.
func createTestAgent(t *testing.T, queries *db.Queries, agentID, title string) {
	t.Helper()
	createAgentWithTitleProvenance(t, queries, t.TempDir(), agentID, title, true)
}

// createTestAgentIn is createTestAgent with the working directory that the
// case chooses, so two agents can share one plans directory.
func createTestAgentIn(t *testing.T, queries *db.Queries, workDir, agentID, title string) {
	t.Helper()
	createAgentWithTitleProvenance(t, queries, workDir, agentID, title, true)
}

// createTestAgentWithChosenTitle seeds an agent row whose title a USER typed.
func createTestAgentWithChosenTitle(t *testing.T, queries *db.Queries, agentID, title string) {
	t.Helper()
	createAgentWithTitleProvenance(t, queries, t.TempDir(), agentID, title, false)
}

func createAgentWithTitleProvenance(t *testing.T, queries *db.Queries, workDir, agentID, title string, auto bool) {
	t.Helper()
	autoValue := int64(0)
	if auto {
		autoValue = 1
	}
	require.NoError(t, queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:                 agentID,
		WorkingDir:         workDir,
		Title:              title,
		TitleAutoGenerated: autoValue,
		AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
}

func TestUpdatePlan_FirstWrite_StoresCanonicalPath(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	content := []byte("# Rendering fixes\n\n- item\n")
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", content)

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)

	wantPath := planPath(workDir, "rendering-fixes.md")
	assert.Equal(t, wantPath, row.PlanFilePath)
	assert.Equal(t, "Rendering fixes", row.PlanTitle)

	got, err := os.ReadFile(row.PlanFilePath)
	require.NoError(t, err)
	assert.Equal(t, string(content), string(got))
}

func TestUpdatePlan_FirstWrite_TriggersAutoRenameForPlaceholderTitle(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "Rendering fixes", row.Title, "auto-rename should overwrite the placeholder agent title")
}

func TestUpdatePlan_FirstWrite_PreservesUserSetAgentTitle(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgentWithChosenTitle(t, queries, "agent-1", "My custom title")

	updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "My custom title", row.Title, "auto-rename must not overwrite a manually set title")
}

func TestUpdatePlan_RewriteSameTitleAndContent_IsNoOp(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	content := []byte("# Rendering fixes\n\n- item\n")
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", content)
	rowBefore, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)

	// Second call with byte-identical content and the same title — must not
	// snapshot, must not write a new file, and must not emit a notification.
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", content)

	rowAfter, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, rowBefore.PlanFilePath, rowAfter.PlanFilePath)

	dirEntries, err := os.ReadDir(filepath.Dir(rowAfter.PlanFilePath))
	require.NoError(t, err)
	assert.Equal(t, 1, len(dirEntries), "no snapshot file should exist after a no-op rewrite")
}

func TestUpdatePlan_RewriteSameTitleNewContent_SnapshotsPriorAndWritesCanonical(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	v1 := []byte("# Rendering fixes\n\n- item one\n")
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", v1)

	// Advance the clock so the snapshot timestamp is distinguishable.
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 30, 0, 0, time.UTC) }
	v2 := []byte("# Rendering fixes\n\n- item one\n- item two\n")
	updatePlanHelper(t, h, "agent-1", "Rendering fixes", v2)

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	canonicalPath := planPath(workDir, "rendering-fixes.md")
	assert.Equal(t, canonicalPath, row.PlanFilePath)

	current, err := os.ReadFile(canonicalPath)
	require.NoError(t, err)
	assert.Equal(t, string(v2), string(current))

	// Exactly one snapshot file should sit beside the canonical one, carrying
	// the v1 content. Its name embeds the timestamp from the second write.
	entries, err := os.ReadDir(filepath.Dir(canonicalPath))
	require.NoError(t, err)
	require.Equal(t, 2, len(entries))
	var snapshotName string
	for _, e := range entries {
		if e.Name() != "rendering-fixes.md" {
			snapshotName = e.Name()
		}
	}
	assert.True(t, strings.HasPrefix(snapshotName, "rendering-fixes."), "snapshot name should preserve the original stem: %s", snapshotName)
	assert.True(t, strings.HasSuffix(snapshotName, ".md"), "snapshot name should end in .md: %s", snapshotName)

	snapshotContent, err := os.ReadFile(filepath.Join(filepath.Dir(canonicalPath), snapshotName))
	require.NoError(t, err)
	assert.Equal(t, string(v1), string(snapshotContent))
}

func TestUpdatePlan_RewriteWithDifferentTitle_SnapshotsUnderOldNameAndWritesNew(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "Original Title", []byte("# Original Title\n"))

	h.now = func() time.Time { return time.Date(2026, time.April, 14, 10, 0, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-1", "Renamed", []byte("# Renamed\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)

	expectedNewPath := planPath(workDir, "renamed.md")
	assert.Equal(t, expectedNewPath, row.PlanFilePath)
	assert.Equal(t, "Renamed", row.PlanTitle)

	entries, err := os.ReadDir(filepath.Dir(expectedNewPath))
	require.NoError(t, err)
	require.Equal(t, 2, len(entries))
	var snapshotName string
	for _, e := range entries {
		if e.Name() != "renamed.md" {
			snapshotName = e.Name()
		}
	}
	assert.True(t, strings.HasPrefix(snapshotName, "original-title."), "snapshot should keep the prior title in its name: %s", snapshotName)
}

// The plans of an agent go to the LeapMux directory at the Git toplevel, also
// when the agent works in a subdirectory of the repository.
func TestUpdatePlan_WritesIntoTheLeapMuxDirectoryOfTheRepository(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "pkg", "inner")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	createTestAgentIn(t, queries, sub, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, planPath(repo, "rendering-fixes.md"), row.PlanFilePath)
	_, err = os.Stat(filepath.Join(sub, ".leapmux"))
	assert.True(t, os.IsNotExist(err), "the subdirectory gets no LeapMux directory of its own")
}

// A working directory that someone deleted fails the plan write. The Worker
// creates no directory in its place, and the row keeps no plan.
func TestUpdatePlan_MissingWorkingDirectoryWritesNothing(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	parent := t.TempDir()
	workDir := filepath.Join(parent, "deleted")
	require.NoError(t, os.Mkdir(workDir, 0o755))
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")
	require.NoError(t, os.Remove(workDir))

	updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, row.PlanFilePath)
	assert.Empty(t, row.PlanTitle)
	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	assert.Empty(t, entries, "the deleted working directory must not come back")
	assert.Empty(t, findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated"))
}

// A row can point at a plan outside the LeapMux directory, such as one that an
// older Worker wrote to its data directory. The snapshot of that file stays
// beside it, and the new plan goes to the LeapMux directory.
func TestUpdatePlan_PriorPlanOutsideTheLeapMuxDirectory(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")
	other := t.TempDir()
	old := filepath.Join(other, "old.md")
	require.NoError(t, os.WriteFile(old, []byte("# Old\n"), 0o644))
	require.NoError(t, queries.UpdateAgentPlan(context.Background(), db.UpdateAgentPlanParams{
		PlanFilePath: old,
		PlanTitle:    "Old",
		ID:           "agent-1",
	}))

	updatePlanHelper(t, h, "agent-1", "New", []byte("# New\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, planPath(workDir, "new.md"), row.PlanFilePath)
	entries, err := os.ReadDir(other)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.True(t, strings.HasPrefix(entries[0].Name(), "old.") && entries[0].Name() != "old.md",
		"the old plan is snapshotted in its own directory: %s", entries[0].Name())
	snapshot, err := os.ReadFile(filepath.Join(other, entries[0].Name()))
	require.NoError(t, err)
	assert.Equal(t, "# Old\n", string(snapshot))
}

// shareTheSourcePlan gives the row of fork the plan of source, as a fork does
// (createAgentRecordForForkUsing), and returns that path.
func shareTheSourcePlan(t *testing.T, queries *db.Queries, source, fork string) string {
	t.Helper()
	row, err := queries.GetAgentByID(context.Background(), source)
	require.NoError(t, err)
	require.NotEmpty(t, row.PlanFilePath)
	require.NoError(t, queries.UpdateAgentPlan(context.Background(), db.UpdateAgentPlanParams{
		PlanFilePath: row.PlanFilePath,
		PlanTitle:    row.PlanTitle,
		ID:           fork,
	}))
	return row.PlanFilePath
}

// readPlanOf returns the plan path of agentID and the content of that file.
func readPlanOf(t *testing.T, queries *db.Queries, agentID string) (string, string) {
	t.Helper()
	row, err := queries.GetAgentByID(context.Background(), agentID)
	require.NoError(t, err)
	content, err := os.ReadFile(row.PlanFilePath)
	require.NoError(t, err)
	return row.PlanFilePath, string(content)
}

// A fork shares the plan file of its source until one of them saves a plan. The
// fork's save must leave the source's file alone: a snapshot would rename it
// away, and a rewrite at the same path would hand the source the fork's plan.
func TestUpdatePlan_ForkSharingThePlanFileWritesItsOwnFile(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "source", "Source")
	createTestAgentIn(t, queries, workDir, "fork", "Fork")
	updatePlanHelper(t, h, "source", "Ship it", []byte("v1"))
	shared := shareTheSourcePlan(t, queries, "source", "fork")

	updatePlanHelper(t, h, "fork", "Ship it", []byte("v2"))

	forkPath, forkContent := readPlanOf(t, queries, "fork")
	assert.NotEqual(t, shared, forkPath)
	assert.Equal(t, "v2", forkContent)
	sourcePath, sourceContent := readPlanOf(t, queries, "source")
	assert.Equal(t, shared, sourcePath)
	assert.Equal(t, "v1", sourceContent, "the fork's save leaves the source's plan in place")
	entries, err := os.ReadDir(filepath.Dir(shared))
	require.NoError(t, err)
	assert.Len(t, entries, 2, "no snapshot of the shared file exists")

	// The source now owns the file alone, so its next save snapshots it as
	// usual and keeps the path.
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 10, 0, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "source", "Ship it", []byte("v3"))

	sourcePath, sourceContent = readPlanOf(t, queries, "source")
	assert.Equal(t, shared, sourcePath)
	assert.Equal(t, "v3", sourceContent)
	_, forkContent = readPlanOf(t, queries, "fork")
	assert.Equal(t, "v2", forkContent)
	entries, err = os.ReadDir(filepath.Dir(shared))
	require.NoError(t, err)
	require.Len(t, entries, 3, "the source's own save snapshots v1")
	var snapshotName string
	for _, e := range entries {
		if e.Name() != filepath.Base(shared) && e.Name() != filepath.Base(forkPath) {
			snapshotName = e.Name()
		}
	}
	assert.True(t, strings.HasPrefix(snapshotName, "ship-it."), "the snapshot keeps the stem of the shared file: %s", snapshotName)
	snapshotContent, err := os.ReadFile(filepath.Join(filepath.Dir(shared), snapshotName))
	require.NoError(t, err)
	assert.Equal(t, "v1", string(snapshotContent), "the snapshot holds the source's earlier plan")
}

// While the plan is shared, the source can save first. It then gets a new file,
// and the fork keeps the shared one.
func TestUpdatePlan_SourceSavingFirstLeavesTheForkItsFile(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "source", "Source")
	createTestAgentIn(t, queries, workDir, "fork", "Fork")
	updatePlanHelper(t, h, "source", "Ship it", []byte("v1"))
	shared := shareTheSourcePlan(t, queries, "source", "fork")

	updatePlanHelper(t, h, "source", "Ship it", []byte("v2"))

	sourcePath, sourceContent := readPlanOf(t, queries, "source")
	assert.Equal(t, planPath(workDir, "ship-it.2.md"), sourcePath)
	assert.Equal(t, "v2", sourceContent)
	forkPath, forkContent := readPlanOf(t, queries, "fork")
	assert.Equal(t, shared, forkPath)
	assert.Equal(t, "v1", forkContent)
}

// A fork that opens in another worktree saves into its own LeapMux directory,
// and the source's file stays where it is.
func TestUpdatePlan_ForkInAnotherWorktreeLeavesTheSourceFile(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	forkDir := t.TempDir()
	createTestAgentIn(t, queries, workDir, "source", "Source")
	createTestAgentIn(t, queries, forkDir, "fork", "Fork")
	updatePlanHelper(t, h, "source", "Ship it", []byte("v1"))
	shared := shareTheSourcePlan(t, queries, "source", "fork")

	updatePlanHelper(t, h, "fork", "Ship it", []byte("v2"))

	forkPath, forkContent := readPlanOf(t, queries, "fork")
	assert.Equal(t, planPath(forkDir, "ship-it.md"), forkPath)
	assert.Equal(t, "v2", forkContent)
	sourcePath, sourceContent := readPlanOf(t, queries, "source")
	assert.Equal(t, shared, sourcePath)
	assert.Equal(t, "v1", sourceContent)
}

// failPlanShareCount passes every statement to the database except the count
// of the agents that share a plan file, which fails.
type failPlanShareCount struct{ db.DBTX }

func (f failPlanShareCount) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	if strings.Contains(query, "CountOtherAgentsWithPlanFilePath") {
		return f.DBTX.QueryRowContext(ctx, "SELECT no_such_column FROM agents")
	}
	return f.DBTX.QueryRowContext(ctx, query, args...)
}

// When the Worker cannot tell whether another agent shares the plan file, it
// writes nothing, so it can never rename a plan that another agent still uses.
func TestUpdatePlan_SharedCountFailureWritesNothing(t *testing.T) {
	t.Parallel()

	database, queries := setupTestDB(t)
	h := NewOutputHandler(database, db.New(failPlanShareCount{DBTX: database}), NewWatcherManager(), agent.NewManager(testRegistry, nil), nil, nil)
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 0, 0, 0, time.UTC) }
	workDir := t.TempDir()
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")
	// The first plan has no prior file, so it needs no count.
	updatePlanHelper(t, h, "agent-1", "Ship it", []byte("v1"))
	prior, _ := readPlanOf(t, queries, "agent-1")

	updatePlanHelper(t, h, "agent-1", "Ship it", []byte("v2"))

	path, content := readPlanOf(t, queries, "agent-1")
	assert.Equal(t, prior, path)
	assert.Equal(t, "v1", content)
	entries, err := os.ReadDir(filepath.Dir(prior))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no snapshot and no new file")
}

func TestUpdatePlan_EmptyTitleFallsBackToUntitled(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "", []byte("- item\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, planPath(workDir, "untitled-plan.md"), row.PlanFilePath)
}

func TestUpdatePlan_EmptyTitleWritesFileButSkipsNotification(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	// First write with no extractable title and no prior plan_title to fall
	// back to: the title stays empty. The plan file is still materialized and
	// the row updated, but a titleless plan_updated carries nothing to render
	// (the client would surface it as a raw-JSON bubble), so it must be skipped.
	updatePlanHelper(t, h, "agent-1", "", []byte("- item without a heading\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	wantPath := planPath(workDir, "untitled-plan.md")
	assert.Equal(t, wantPath, row.PlanFilePath, "the plan file must still be written")
	got, err := os.ReadFile(wantPath)
	require.NoError(t, err)
	assert.Equal(t, "- item without a heading\n", string(got))

	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	assert.Empty(t, notifs, "a titleless plan_updated must not be emitted")
}

func TestUpdatePlan_EmptyTitleStillNotifiesWhenPriorTitleExists(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	// Seed plan_title AND point the row at a stale path, so the next write lands
	// on a different canonical path (pathChanged=true) even though the resolved
	// title is unchanged.
	stale := planPath(workDir, "stale.md")
	require.NoError(t, queries.UpdateAgentPlan(context.Background(), db.UpdateAgentPlanParams{
		PlanFilePath: stale,
		PlanTitle:    "First Title",
		ID:           "agent-1",
	}))

	// An empty caller title resolves to the existing "First Title", so the
	// notification carries a real title and must still fire — only a genuinely
	// titleless plan is suppressed. The path change (stale.md -> first-title.md)
	// is what makes this a notifiable update.
	updatePlanHelper(t, h, "agent-1", "", []byte("# anything\n"))

	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	require.Equal(t, 1, len(notifs), "an empty caller title that resolves to the prior plan_title still notifies")
	assert.Equal(t, "First Title", notifs[0]["plan_title"])
}

func TestUpdatePlan_TwoAgentsSameTitleDoNotCollide(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-A", "Agent Alice")
	createTestAgentIn(t, queries, workDir, "agent-B", "Agent Bob")

	updatePlanHelper(t, h, "agent-A", "Shared Title", []byte("agent A content"))
	updatePlanHelper(t, h, "agent-B", "Shared Title", []byte("agent B content"))

	rowA, err := queries.GetAgentByID(context.Background(), "agent-A")
	require.NoError(t, err)
	rowB, err := queries.GetAgentByID(context.Background(), "agent-B")
	require.NoError(t, err)

	// First agent wins the un-suffixed name; second falls through to .2.
	assert.Equal(t, planPath(workDir, "shared-title.md"), rowA.PlanFilePath)
	assert.Equal(t, planPath(workDir, "shared-title.2.md"), rowB.PlanFilePath)

	contentA, err := os.ReadFile(rowA.PlanFilePath)
	require.NoError(t, err)
	contentB, err := os.ReadFile(rowB.PlanFilePath)
	require.NoError(t, err)
	assert.Equal(t, "agent A content", string(contentA))
	assert.Equal(t, "agent B content", string(contentB))
}

// After a same-title rewrite, the suffixed agent's canonical path should
// remain the same: the prior file is snapshotted (freeing the slot), and the
// new write claims that same slot rather than jumping to the next suffix.
func TestUpdatePlan_RewriteReclaimsOwnCanonicalSlot(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-A", "Agent Alice")
	createTestAgentIn(t, queries, workDir, "agent-B", "Agent Bob")

	updatePlanHelper(t, h, "agent-A", "Shared Title", []byte("a v1"))
	updatePlanHelper(t, h, "agent-B", "Shared Title", []byte("b v1"))

	h.now = func() time.Time { return time.Date(2026, time.April, 14, 10, 0, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-B", "Shared Title", []byte("b v2"))

	rowB, err := queries.GetAgentByID(context.Background(), "agent-B")
	require.NoError(t, err)
	assert.Equal(t, planPath(workDir, "shared-title.2.md"), rowB.PlanFilePath,
		"rewrite must reclaim the agent's prior suffix, not jump to .3")

	got, err := os.ReadFile(rowB.PlanFilePath)
	require.NoError(t, err)
	assert.Equal(t, "b v2", string(got))
}

func TestUpdatePlan_NotificationEmittedWithoutAutoRename(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgentWithChosenTitle(t, queries, "agent-1", "User Set Title")

	updatePlanHelper(t, h, "agent-1", "Plan Title", []byte("# Plan Title\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)

	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	require.Equal(t, 1, len(notifs), "exactly one plan_updated notification expected")
	assert.Equal(t, "Plan Title", notifs[0]["plan_title"])
	assert.Equal(t, row.PlanFilePath, notifs[0]["plan_file_path"])
	_, hasFlag := notifs[0]["update_agent_title"]
	assert.False(t, hasFlag, "update_agent_title must be omitted when auto-rename did not fire")
}

func TestUpdatePlan_NotificationEmittedWithUpdateAgentTitleFlag(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "Auth Refactor", []byte("# Auth Refactor\n"))

	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	require.Equal(t, 1, len(notifs))
	assert.Equal(t, "Auth Refactor", notifs[0]["plan_title"])
	assert.Equal(t, true, notifs[0]["update_agent_title"], "auto-rename branch must set update_agent_title:true")
}

func TestUpdatePlan_ContentOnlyChange_DoesNotEmitNotification(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "My Plan", []byte("# My Plan\n\n- step 1\n"))
	beforeCount := len(findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated"))

	// Same title (extracted from same first line), different body.
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 30, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-1", "My Plan", []byte("# My Plan\n\n- step 1\n- step 2\n"))

	afterCount := len(findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated"))
	assert.Equal(t, beforeCount, afterCount, "content-only changes must not emit additional plan_updated notifications")
}

func TestUpdatePlan_EmptyContentReturnsEarlyWithoutDBOrFileWrites(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	// Empty compressed payload — caller had nothing to materialize.
	h.updatePlan("agent-1", nil, 0, "Some Title")

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "", row.PlanFilePath, "row must not be updated when content is empty")
	assert.Equal(t, "", row.PlanTitle)

	_, err = os.Stat(filepath.Join(workDir, ".leapmux"))
	assert.True(t, os.IsNotExist(err), "plans directory must not be created")
	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	assert.Empty(t, notifs)
}

func TestUpdatePlan_EmptyTitlePreservesExistingPlanTitle(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	// Seed: write a plan so PlanTitle is populated.
	updatePlanHelper(t, h, "agent-1", "First Title", []byte("# First Title\n"))
	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	require.Equal(t, "First Title", row.PlanTitle)

	// Second call with title="" — preserve the prior plan_title.
	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 30, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-1", "", []byte("# Different first line\n"))

	row, err = queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "First Title", row.PlanTitle, "empty title from caller must preserve existing plan_title")
}

func TestUpdatePlan_StalePriorPathDoesNotCrashRecovery(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	// Manually point the agent at a non-existent prior path. This simulates
	// the recovery scenario where the previous write succeeded in DB but the
	// file was later deleted/corrupted out of band.
	stale := planPath(workDir, "stale.md")
	require.NoError(t, queries.UpdateAgentPlan(context.Background(), db.UpdateAgentPlanParams{
		PlanFilePath: stale,
		PlanTitle:    "stale",
		ID:           "agent-1",
	}))

	updatePlanHelper(t, h, "agent-1", "Recovered", []byte("# Recovered\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	want := planPath(workDir, "recovered.md")
	assert.Equal(t, want, row.PlanFilePath)
	got, err := os.ReadFile(want)
	require.NoError(t, err)
	assert.Equal(t, "# Recovered\n", string(got))

	// Stale path must NOT have been recreated as a snapshot — there was
	// nothing to snapshot.
	_, err = os.Stat(stale)
	assert.True(t, os.IsNotExist(err))
}

func TestUpdatePlan_SnapshotCollisionAppendsCounterSuffix(t *testing.T) {
	t.Parallel()

	h, queries, workDir := newPlanHandler(t)
	createTestAgentIn(t, queries, workDir, "agent-1", "Agent Olivia")

	// Three updates at the same second — snapshot timestamps collide, so the
	// second and third snapshots must fall back to counter suffixes.
	updatePlanHelper(t, h, "agent-1", "Plan", []byte("v1\n"))
	updatePlanHelper(t, h, "agent-1", "Plan", []byte("v2\n"))
	updatePlanHelper(t, h, "agent-1", "Plan", []byte("v3\n"))

	dir := filepath.Join(workDir, ".leapmux", "plans")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Equal(t, 3, len(entries), "one canonical + two snapshots expected")

	canonicalCount := 0
	snapshotCount := 0
	for _, e := range entries {
		if e.Name() == "plan.md" {
			canonicalCount++
		} else if strings.HasPrefix(e.Name(), "plan.") && strings.HasSuffix(e.Name(), ".md") {
			snapshotCount++
		}
	}
	assert.Equal(t, 1, canonicalCount)
	assert.Equal(t, 2, snapshotCount)
}

func TestUpdatePlan_AutoRename_TitleEqualsPlanTitle(t *testing.T) {
	t.Parallel()

	// After a prior auto-rename, agentRow.Title == agentRow.PlanTitle. The
	// next plan-title change should auto-rename again (the user has not
	// manually set the tab title since the last plan).
	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "First", []byte("# First\n"))
	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	require.Equal(t, "First", row.Title, "first call should auto-rename via placeholder branch")
	require.Equal(t, "First", row.PlanTitle)

	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 30, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-1", "Second", []byte("# Second\n"))
	row, err = queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "Second", row.Title, "second call should auto-rename via Title==PlanTitle branch")
	assert.Equal(t, "Second", row.PlanTitle)
}

func TestUpdatePlan_AutoRename_RespectsManualOverride(t *testing.T) {
	t.Parallel()

	// Once the user manually renames the tab to something other than
	// PlanTitle, subsequent plan-title changes must NOT clobber it.
	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Olivia")

	updatePlanHelper(t, h, "agent-1", "First", []byte("# First\n"))
	// Simulate manual rename.
	_, err := queries.RenameAgent(context.Background(), db.RenameAgentParams{
		Title: "User Set Title",
		ID:    "agent-1",
	})
	require.NoError(t, err)

	h.now = func() time.Time { return time.Date(2026, time.April, 14, 9, 30, 0, 0, time.UTC) }
	updatePlanHelper(t, h, "agent-1", "Second", []byte("# Second\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "User Set Title", row.Title, "manual override must survive plan-title changes")
	assert.Equal(t, "Second", row.PlanTitle)

	notifs := findNotificationsByType(readAllNotifications(t, queries, "agent-1"), "plan_updated")
	require.GreaterOrEqual(t, len(notifs), 1)
	last := notifs[len(notifs)-1]
	_, hasFlag := last["update_agent_title"]
	assert.False(t, hasFlag, "update_agent_title must be omitted when auto-rename was suppressed")
}

// TestUpdatePlan_PreservesATypedTitleThatLooksGenerated is the case the regex
// could not answer.
//
// Auto-rename used to decide "may I overwrite this?" by matching the RENDERED
// title against `^Agent [A-Z][A-Za-z]+$`. A user who typed `Agent Bob`, or who
// edited the pre-filled `Agent Gabe` to another single word -- the likely edit,
// now that the dialog pre-fills exactly that shape and sends it -- matched, and
// their title was silently replaced. The row records the answer instead.
func TestUpdatePlan_PreservesATypedTitleThatLooksGenerated(t *testing.T) {
	t.Parallel()

	for _, title := range []string{
		"Agent Bob",      // a pooled name the user happened to type
		"Agent Refactor", // the pre-fill with its name half edited
		"Agent Smith",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			h, queries, _ := newPlanHandler(t)
			createTestAgentWithChosenTitle(t, queries, "agent-1", title)

			updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

			row, err := queries.GetAgentByID(context.Background(), "agent-1")
			require.NoError(t, err)
			assert.Equal(t, title, row.Title,
				"a title the user typed must survive, whatever shape it happens to have")
			assert.Equal(t, "Rendering fixes", row.PlanTitle, "the plan itself is still recorded")
		})
	}
}

// The mirror: a title of ANY shape that nobody chose is overwritable, so the
// pool is no longer tied to the pattern a regex demanded.
func TestUpdatePlan_OverwritesAnyGeneratedTitle(t *testing.T) {
	t.Parallel()

	for _, title := range []string{
		"Agent Gabe", // the pooled shape
		"Agent 2",    // a shape the old regex refused
		"agent lowercase",
		"Prior plan title from an earlier rename",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			h, queries, _ := newPlanHandler(t)
			createTestAgent(t, queries, "agent-1", title)

			updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

			row, err := queries.GetAgentByID(context.Background(), "agent-1")
			require.NoError(t, err)
			assert.Equal(t, "Rendering fixes", row.Title)
		})
	}
}

// A plan rename leaves the row auto-generated, so a LATER plan title replaces
// it too. Losing that would freeze the tab on the first plan's name.
func TestUpdatePlan_AutoRenameKeepsTheRowOverwritable(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Gabe")

	updatePlanHelper(t, h, "agent-1", "First plan", []byte("# First plan\n"))
	updatePlanHelper(t, h, "agent-1", "Second plan", []byte("# Second plan\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "Second plan", row.Title)
	assert.NotZero(t, row.TitleAutoGenerated, "the model chose it, so it stays overwritable")
}

// RenameAgent is a user typing a title, so it must end the overwriting.
func TestRenameAgent_StopsPlanModeOverwritingTheTitle(t *testing.T) {
	t.Parallel()

	h, queries, _ := newPlanHandler(t)
	createTestAgent(t, queries, "agent-1", "Agent Gabe")

	_, err := queries.RenameAgent(context.Background(), db.RenameAgentParams{
		Title: "My custom title",
		ID:    "agent-1",
	})
	require.NoError(t, err)

	updatePlanHelper(t, h, "agent-1", "Rendering fixes", []byte("# Rendering fixes\n"))

	row, err := queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "My custom title", row.Title)
	assert.Zero(t, row.TitleAutoGenerated, "a rename records that a user chose the title")
}

func TestUpdatePlan_DatabaseRefusalPreservesTheCanonicalFile(t *testing.T) {
	t.Parallel()
	for _, prior := range []bool{false, true} {
		t.Run(fmt.Sprintf("prior plan %t", prior), func(t *testing.T) {
			t.Parallel()
			h, queries, workDir := newPlanHandler(t)
			createTestAgentIn(t, queries, workDir, "plan-owner", "Agent")
			oldPath := ""
			if prior {
				updatePlanHelper(t, h, "plan-owner", "Old", []byte("# Old"))
				row, err := queries.GetAgentByID(t.Context(), "plan-owner")
				require.NoError(t, err)
				oldPath = row.PlanFilePath
			}
			_, err := h.db.Exec(`CREATE TRIGGER refuse_plan BEFORE UPDATE OF plan_file_path ON agents WHEN NEW.id = 'plan-owner' BEGIN SELECT RAISE(ABORT, 'refused plan'); END`)
			require.NoError(t, err)
			updatePlanHelper(t, h, "plan-owner", "New", []byte("# New"))
			row, err := queries.GetAgentByID(t.Context(), "plan-owner")
			require.NoError(t, err)
			assert.Equal(t, oldPath, row.PlanFilePath)
			if prior {
				content, err := os.ReadFile(oldPath)
				require.NoError(t, err)
				assert.Equal(t, "# Old", string(content))
			}
			err = filepath.WalkDir(workDir, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !entry.IsDir() {
					content, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					assert.NotEqual(t, "# New", string(content), "a refused canonical file must not remain orphaned")
				}
				return nil
			})
			require.NoError(t, err)
		})
	}
}

type failingPlanFile struct {
	*os.File
	writeErr error
	closeErr error
	short    bool
	closed   bool
}

func (file *failingPlanFile) Write(content []byte) (int, error) {
	if file.short {
		return 0, nil
	}
	if file.writeErr != nil {
		n, err := file.File.Write(content[:min(3, len(content))])
		return n, errors.Join(err, file.writeErr)
	}
	return file.File.Write(content)
}
func (file *failingPlanFile) Close() error {
	file.closed = true
	return errors.Join(file.File.Close(), file.closeErr)
}

func TestWritePlanFile_CleansUpFailedWritesAndCloses(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"write failure", "close failure", "write and close failure", "short write"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeErr, closeErr := errors.New("write failed"), errors.New("close failed")
			var file *failingPlanFile
			create := func(path string) (io.WriteCloser, error) {
				opened, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
				if err != nil {
					return nil, err
				}
				file = &failingPlanFile{File: opened}
				if scenario == "write failure" || scenario == "write and close failure" {
					file.writeErr = writeErr
				}
				if scenario == "close failure" || scenario == "write and close failure" {
					file.closeErr = closeErr
				}
				file.short = scenario == "short write"
				return file, nil
			}
			path, err := writePlanFileWithCreate(dir, "Plan", []byte("# Full plan"), create)
			require.Error(t, err)
			assert.Empty(t, path)
			require.NotNil(t, file)
			assert.True(t, file.closed)
			if file.writeErr != nil {
				assert.ErrorIs(t, err, writeErr)
			}
			if file.closeErr != nil {
				assert.ErrorIs(t, err, closeErr)
			}
			if file.short {
				assert.ErrorIs(t, err, io.ErrShortWrite)
			}
			entries, readErr := os.ReadDir(dir)
			require.NoError(t, readErr)
			assert.Empty(t, entries, "a refused plan file must not remain on disk")
		})
	}
}
