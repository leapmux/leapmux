//go:build windows

package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualWindowsHardlinkVerifiesTheReviewedExecutableAndNativeFileID(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "installation")
	commands := filepath.Join(dir, "system-bin")
	require.NoError(t, os.Mkdir(bundle, 0700))
	require.NoError(t, os.Mkdir(commands, 0700))
	source := filepath.Join(bundle, "bundle.exe")
	target := filepath.Join(commands, "lmx.exe")
	content := "fixture native CLI"
	testutil.WriteExecutable(t, source, content)
	before, err := observeRegular(t.Context(), source, false)
	require.NoError(t, err)
	destination, err := observeRegular(t.Context(), target, false)
	require.NoError(t, err)
	step := &pb.SetupJournalStep{StableSource: source, Path: target, ParentIdentity: destination.ancestor, SourceRevision: before.commandSourceRevision()}
	item := &pb.SetupResultItem{ExpectedRevision: manualLinkRevision(target, step.ParentIdentity, source, step.SourceRevision)}
	require.NoError(t, os.Link(source, target))
	require.NoError(t, os.Link(source, filepath.Join(commands, "leapmux.exe")))
	after, err := observeRegular(t.Context(), source, false)
	require.NoError(t, err)
	assert.Equal(t, before.identity.links+2, after.identity.links)
	assert.NotEqual(t, before.revision(), after.revision(), "a reviewed write target still checks every hard link")
	require.Equal(t, before.ancestor, after.ancestor)
	require.Equal(t, before.identity.object, after.identity.object)
	require.Equal(t, before.commandSourceRevision(), after.commandSourceRevision())
	require.NoError(t, confirmManualEntry(t.Context(), step, item), "the expected new links preserve the source evidence")
	require.NoError(t, os.Remove(target))
	testutil.WriteExecutable(t, target, content)
	require.ErrorContains(t, confirmManualEntry(t.Context(), step, item), "expected native hard link")
	require.NoError(t, os.Remove(target))
	require.NoError(t, os.Link(source, target))
	originalInfo, err := testutil.StatByHandle(source)
	require.NoError(t, err)
	testutil.WriteExecutable(t, source, "different executable bytes")
	changedInfo, err := os.Stat(source)
	require.NoError(t, err)
	require.True(t, os.SameFile(originalInfo, changedInfo), "changed the existing executable in place")
	require.ErrorIs(t, confirmManualEntry(t.Context(), step, item), ErrReviewChanged)

	require.NoError(t, os.Rename(commands, commands+".reviewed"))
	require.NoError(t, os.Mkdir(commands, 0o700))
	require.NoError(t, os.Link(source, target))
	reviewedSource, err := observeRegular(t.Context(), source, false)
	require.NoError(t, err)
	step.SourceRevision = reviewedSource.commandSourceRevision()
	item.ExpectedRevision = manualLinkRevision(target, step.ParentIdentity, source, step.SourceRevision)
	require.ErrorIs(t, confirmManualEntry(t.Context(), step, item), ErrReviewChanged)
}
