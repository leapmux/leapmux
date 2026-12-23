package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// observedDir is an open directory that records how readDirNWithTimeout uses it.
type observedDir struct {
	*os.File
	// beforeRead runs inside ReadDir, before the real read. Its error replaces
	// the result of the read.
	beforeRead func() error

	reading         atomic.Bool
	reads           atomic.Int32
	readErr         atomic.Pointer[error]
	closes          atomic.Int32
	closedDuringUse atomic.Bool
}

func (d *observedDir) ReadDir(n int) ([]fs.DirEntry, error) {
	d.reading.Store(true)
	defer d.reading.Store(false)
	d.reads.Add(1)
	entries, err := func() ([]fs.DirEntry, error) {
		if d.beforeRead != nil {
			if err := d.beforeRead(); err != nil {
				return nil, err
			}
		}
		return d.File.ReadDir(n)
	}()
	d.readErr.Store(&err)
	return entries, err
}

func (d *observedDir) Close() error {
	d.closes.Add(1)
	if d.reading.Load() {
		d.closedDuringUse.Store(true)
	}
	return d.File.Close()
}

// newObservedDir opens a directory that holds three files.
func newObservedDir(t *testing.T) *observedDir {
	t.Helper()
	path := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		require.NoError(t, os.WriteFile(filepath.Join(path, name), nil, 0o600))
	}
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return &observedDir{File: f}
}

// A read can outlast the timeout on a slow drive. os.File.Close discards the
// buffer of a ReadDir that is still in progress, and that ReadDir then panics in
// a goroutine that nothing recovers, which ends the Worker. The timeout must
// therefore leave the file to the goroutine that reads it.
func TestReadDirNWithTimeout_ReadOutlastsTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := newObservedDir(t)
		release := make(chan struct{})
		dir.beforeRead = func() error { <-release; return nil }

		began := time.Now()
		entries, err := readDirNWithTimeout(dir.Name(), 2, mergeReadTimeout, func(string) (fs.ReadDirFile, error) { return dir, nil })
		require.ErrorContains(t, err, "timed out")
		assert.Nil(t, entries)
		assert.Equal(t, mergeReadTimeout, time.Since(began))
		require.True(t, dir.reading.Load(), "the read must still be in progress")
		assert.Zero(t, dir.closes.Load(), "the timeout must not close a file that is being read")

		close(release)
		synctest.Wait()
		assert.False(t, dir.closedDuringUse.Load())
		assert.NoError(t, *dir.readErr.Load(), "the late read must still have an open file")
		assert.Equal(t, int32(1), dir.closes.Load(), "the late read must release its file")
	})
}

func TestReadDirNWithTimeout_OpenOutlastsTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := newObservedDir(t)
		release := make(chan struct{})
		entries, err := readDirNWithTimeout(dir.Name(), 2, mergeReadTimeout, func(string) (fs.ReadDirFile, error) {
			<-release
			return dir, nil
		})
		require.ErrorContains(t, err, "timed out")
		assert.Nil(t, entries)

		close(release)
		synctest.Wait()
		assert.False(t, dir.closedDuringUse.Load())
		assert.Equal(t, int32(1), dir.closes.Load(), "the late open must release its file")
	})
}

func TestReadDirNWithTimeout_ReturnsTheResultInTime(t *testing.T) {
	t.Parallel()
	errRead := errors.New("read failed")
	for _, tc := range []struct {
		label       string
		n           int
		readErr     error
		wantEntries int
	}{
		{"fewer entries than the directory holds", 2, nil, 2},
		{"more entries than the directory holds", 10, nil, 3},
		{"read failure", 2, errRead, 0},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				dir := newObservedDir(t)
				dir.beforeRead = func() error { return tc.readErr }
				entries, err := readDirNWithTimeout(dir.Name(), tc.n, mergeReadTimeout, func(string) (fs.ReadDirFile, error) { return dir, nil })
				require.ErrorIs(t, err, tc.readErr)
				assert.Len(t, entries, tc.wantEntries)
				assert.Equal(t, int32(1), dir.reads.Load())
				assert.Equal(t, int32(1), dir.closes.Load())
				assert.False(t, dir.closedDuringUse.Load())
			})
		})
	}
}

func TestReadDirN_ReportsAnOpenFailure(t *testing.T) {
	t.Parallel()
	entries, err := readDirN(filepath.Join(t.TempDir(), "missing"), 2)
	require.ErrorIs(t, err, fs.ErrNotExist)
	assert.Nil(t, entries)
}
