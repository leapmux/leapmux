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

func TestWindowsManualHardLinkRequiresTheSameVolume(t *testing.T) {
	for _, volume := range []string{"source-volume", "other-volume", ""} {
		step := &pb.SetupJournalStep{Path: `C:\Program Files\LeapMux\bin\lmx.exe`, StableSource: `D:\program\leapmux.exe`}
		change := &plannedChange{review: &pb.SetupChange{Actionable: true}, step: step}
		source := observedFile{identity: fileIdentity{object: "source-volume/1/2/3/4"}}
		planSystemCommand(change, source, systemDirectoryReview{volume: volume}, nil)
		if volume == "source-volume" {
			assert.True(t, change.review.Actionable)
			assert.Contains(t, change.manual, "New-Item -ItemType HardLink")
		} else {
			assert.False(t, change.review.Actionable)
			assert.Empty(t, change.manual)
			assert.Contains(t, change.review.Summary, "same volume")
		}
	}
}

func TestWindowsManualHardLinkUsesObservedVolumes(t *testing.T) {
	sourceDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "leapmux.exe")
	testutil.WriteExecutable(t, sourcePath, "fixture CLI")
	source, err := observeRegular(t.Context(), sourcePath, false)
	require.NoError(t, err)

	check := func(t *testing.T, commandDir string, sameVolume bool) {
		t.Helper()
		path := filepath.Join(commandDir, "lmx.exe")
		directory, err := inspectSystemCommandDirectory(path, func(string) bool { return true })
		require.NoError(t, err)
		require.NotEmpty(t, directory.volume)
		if !sameVolume && directory.volume == filesystemVolume(source.identity.object) {
			t.Skip("the temporary directory and checkout share one native volume")
		}
		assert.Equal(t, sameVolume, directory.volume == filesystemVolume(source.identity.object))
		// Exercise the manual, elevated path without changing the runner's
		// access rules. The volume identities came from the real handles.
		directory.writable = false
		change := &plannedChange{
			review: &pb.SetupChange{Actionable: true},
			step:   &pb.SetupJournalStep{Path: path, StableSource: sourcePath},
		}
		planSystemCommand(change, source, directory, nil)
		assert.Equal(t, sameVolume, change.review.Actionable)
		if sameVolume {
			assert.Contains(t, change.manual, "New-Item -ItemType HardLink")
		} else {
			assert.Empty(t, change.manual)
			assert.Contains(t, change.review.Summary, "same volume")
		}
	}
	t.Run("same native volume", func(t *testing.T) { check(t, sourceDir, true) })
	t.Run("separate native volumes", func(t *testing.T) {
		checkout, err := filepath.Abs("../..")
		require.NoError(t, err)
		if _, err := os.Stat(filepath.Join(checkout, "Taskfile.yaml")); err != nil {
			t.Skip("the test package is running outside its checkout")
		}
		scratch := filepath.Join(checkout, ".tmp")
		require.NoError(t, os.MkdirAll(scratch, 0o700))
		dir, err := os.MkdirTemp(scratch, "shell-volume-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.Remove(dir) })
		check(t, dir, false)
	})
}
