package execfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeString(text string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, text)
		return err
	}
}

func TestCreateExclusive_CreatesTheProgramWithItsContentAndMode(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	require.NoError(t, CreateExclusive(path, 0o700, writeString("#!/bin/sh\necho hi\n")))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "#!/bin/sh\necho hi\n", string(data))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}
}

// CreateExclusive holds the read side of syscall.ForkLock while the file is open
// for writing, so no fork of this process can inherit the descriptor. The write
// side that each fork takes therefore waits until CreateExclusive returns.
//
// Not parallel: a parallel write of another test would hold the read side as
// well, and the test could then pass without the lock of this call.
func TestCreateExclusive_KeepsEveryForkOutWhileTheFileIsOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program")
	forkWaited := false
	require.NoError(t, CreateExclusive(path, 0o700, func(w io.Writer) error {
		if syscall.ForkLock.TryLock() {
			syscall.ForkLock.Unlock()
		} else {
			forkWaited = true
		}
		_, err := io.WriteString(w, "#!/bin/sh\n")
		return err
	}))
	assert.True(t, forkWaited, "a fork could start while the file was open for writing")
	require.True(t, syscall.ForkLock.TryLock(), "CreateExclusive releases the lock when it returns")
	syscall.ForkLock.Unlock()
}

func TestCreateExclusive_RefusesAnExistingFileAndKeepsIt(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))

	err := CreateExclusive(path, 0o700, writeString("replacement"))
	require.ErrorIs(t, err, os.ErrExist)
	data, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Equal(t, "original", string(data), "a refused write leaves the existing file as it was")
}

func TestOverwrite_TruncatesAnExistingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	require.NoError(t, os.WriteFile(path, []byte("a much longer original"), 0o600))

	require.NoError(t, Overwrite(path, 0o755, writeString("short")))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "short", string(data))
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(path)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "overwrite applies perm")
	}
}

func TestCreateExclusive_APanickingFillRemovesTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	assert.Panics(t, func() {
		_ = CreateExclusive(path, 0o700, func(w io.Writer) error {
			_, _ = io.WriteString(w, "partial")
			panic("boom")
		})
	})
	_, statErr := os.Stat(path)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "a panic in fill must remove the partial exclusive file")
}

func TestCreateExclusive_AFailedFillRemovesTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	failure := errors.New("the source ended early")

	err := CreateExclusive(path, 0o700, func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return failure
	})
	require.ErrorIs(t, err, failure)
	_, statErr := os.Stat(path)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "no partial program stays behind")
}

func TestOverwrite_AFailedFillKeepsTheFile(t *testing.T) {
	t.Parallel()
	// Overwrite did not create the file exclusively, so it never removes it.
	path := filepath.Join(t.TempDir(), "program")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))
	failure := errors.New("no content")

	require.ErrorIs(t, Overwrite(path, 0o755, func(io.Writer) error { return failure }), failure)
	_, err := os.Stat(path)
	assert.NoError(t, err)
}

// onlyFile checks that dir holds the file name and nothing else, such as a
// staged file.
func onlyFile(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, name, entries[0].Name())
}

func TestReplace_PutsTheProgramInPlaceWithItsMode(t *testing.T) {
	t.Parallel()
	for name, existing := range map[string]bool{"new file": false, "existing file": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "program")
			if existing {
				require.NoError(t, os.WriteFile(path, []byte("a much longer original"), 0o600))
			}
			require.NoError(t, Replace(path, 0o700, writeString("short")))
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "short", string(data))
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			}
			onlyFile(t, dir, "program")
		})
	}
}

// Not parallel, for the reason of the same test of CreateExclusive.
//
// The old program also stays whole at its path until the new one is complete.
func TestReplace_KeepsEveryForkOutAndTheOldProgramInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))
	forkWaited := false
	require.NoError(t, Replace(path, 0o700, func(w io.Writer) error {
		if syscall.ForkLock.TryLock() {
			syscall.ForkLock.Unlock()
		} else {
			forkWaited = true
		}
		data, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.Equal(t, "original", string(data))
		_, err = io.WriteString(w, "replacement")
		return err
	}))
	assert.True(t, forkWaited, "a fork could start while the file was open for writing")
}

func TestReplace_AFailureKeepsTheOldProgramAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "program")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))
	failure := errors.New("the source ended early")
	require.ErrorIs(t, Replace(path, 0o700, func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return failure
	}), failure)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "original", string(data))
	onlyFile(t, dir, "program")
}

func TestReplace_AFailedRenameLeavesNoStagedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// A file cannot take the place of a directory.
	path := filepath.Join(dir, "program")
	require.NoError(t, os.Mkdir(path, 0o700))
	require.Error(t, Replace(path, 0o700, writeString("x")))
	onlyFile(t, dir, "program")
}

func TestCreateExclusive_RefusesAPathInAMissingDirectory(t *testing.T) {
	t.Parallel()
	err := CreateExclusive(filepath.Join(t.TempDir(), "missing", "program"), 0o700, writeString("x"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCreateExclusive_ALargeProgramArrivesWhole(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "program")
	content := strings.Repeat("0123456789abcdef", 1<<16)
	require.NoError(t, CreateExclusive(path, 0o700, func(w io.Writer) error {
		_, err := io.Copy(w, strings.NewReader(content))
		return err
	}))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Len(t, data, len(content))
}
