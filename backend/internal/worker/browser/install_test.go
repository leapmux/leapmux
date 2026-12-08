package browser

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// The install tests use the platform linux64 on every host: Install reads
// the executable's path from the extracted tree by the platform's layout, and
// no test starts the extracted program.
const testPlatform = "linux64"

type zipEntry struct {
	name string
	body string
	mode fs.FileMode
	link string
}

func buildArchive(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		header := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		body := e.body
		if e.link != "" {
			mode = fs.ModeSymlink | 0o777
			body = e.link
		}
		header.SetMode(mode)
		fw, err := w.CreateHeader(header)
		require.NoError(t, err)
		_, err = io.WriteString(fw, body)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func chromeArchive(t *testing.T) []byte {
	t.Helper()
	return buildArchive(t, []zipEntry{
		{name: "chrome-linux64/", mode: fs.ModeDir | 0o755},
		{name: "chrome-linux64/chrome", body: "#!/bin/sh\necho fake chrome\n", mode: 0o755},
		{name: "chrome-linux64/deb.deps", body: "libnss3 (>= 2:3.35)\n"},
		{name: "chrome-linux64/locales/en-US.pak", body: "pak"},
		{name: "chrome-linux64/libvk.so", link: "locales/en-US.pak"},
	})
}

// archiveServer serves one archive over HTTPS and counts the requests.
type archiveServer struct {
	*httptest.Server
	requests atomic.Int32
	gate     chan struct{}
}

func newArchiveServer(t *testing.T, archive []byte) *archiveServer {
	t.Helper()
	s := &archiveServer{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.requests.Add(1)
		if s.gate != nil {
			<-s.gate
		}
		_, _ = w.Write(archive)
	}))
	t.Cleanup(s.Close)
	return s
}

func pinFor(server *archiveServer, archive []byte, version string) *Pin {
	sum := sha256.Sum256(archive)
	return &Pin{Platform: testPlatform, Version: version, URL: server.URL + "/chrome-linux64.zip", Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:])}
}

func noProcesses(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// installedVersion makes a directory that counts as an installed version:
// <version>-linux64 holding chrome-linux64/chrome.
func installedVersion(t *testing.T, dir, version string) string {
	t.Helper()
	path := filepath.Join(dir, version+"-"+testPlatform)
	require.NoError(t, os.MkdirAll(filepath.Join(path, "chrome-linux64"), 0o755))
	testutil.WriteExecutable(t, filepath.Join(path, "chrome-linux64", "chrome"), "old")
	return path
}

func TestInstallDownloadsExtractsAndReturnsTheExecutable(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	var progress []int32

	exe, err := Install(t.Context(), InstallOptions{
		Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(),
		OnProgress: func(p int32) { progress = append(progress, p) },
		Prune:      PruneUnused, runningExecutables: noProcesses,
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "158.0.8127.107-linux64", "chrome-linux64", "chrome"), exe.Path)
	assert.Equal(t, "158.0.8127.107", exe.Version)
	assert.True(t, exe.Managed)
	info, err := os.Stat(exe.Path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.NotZero(t, info.Mode()&0o111, "the executable keeps its mode")
	}
	link, err := os.Readlink(filepath.Join(dir, "158.0.8127.107-linux64", "chrome-linux64", "libvk.so"))
	if runtime.GOOS != "windows" {
		require.NoError(t, err)
		assert.Equal(t, "locales/en-US.pak", link)
	}
	assert.NotEmpty(t, progress)
	assert.ElementsMatch(t, []string{".install.lock", "158.0.8127.107-linux64"}, dirNames(t, dir), "no staging directory remains")

	// A second install finds it and downloads nothing.
	again, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses})
	require.NoError(t, err)
	assert.Equal(t, exe.Path, again.Path)
	assert.Equal(t, int32(1), server.requests.Load())
}

func TestInstallWritesExecutablesThroughCreateExclusive(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	var mu sync.Mutex
	var executables []string
	_, err := Install(t.Context(), InstallOptions{
		Dir: t.TempDir(), Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses,
		writeExecutable: func(path string, perm os.FileMode, fill func(io.Writer) error) error {
			mu.Lock()
			executables = append(executables, filepath.Base(path))
			mu.Unlock()
			return createFile(path, perm, fill)
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"chrome"}, executables, "only the executable entry goes through the exclusive writer")
}

func TestInstallRefusesADigestMismatch(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	pin := pinFor(server, archive, "158.0.8127.107")
	pin.SHA256 = hex.EncodeToString(make([]byte, 32))
	dir := t.TempDir()
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses})
	var install *InstallError
	require.ErrorAs(t, err, &install)
	assert.Contains(t, install.Message, "SHA-256 mismatch")
	assert.Contains(t, install.Message, testPlatform)
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
	assert.Equal(t, int32(1), server.requests.Load(), "a wrong digest is never downloaded again")
}

// A connection that drops midway leaves a partial file that the install
// finishes with a Range request after the retry delay.
func TestInstallRetriesADownloadThatDrops(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	dir := t.TempDir()
	sum := sha256.Sum256(archive)
	pin := &Pin{
		Version: "158.0.8127.107", Platform: testPlatform, URL: "https://example.invalid/archive",
		Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:]),
	}
	synctest.Test(t, func(t *testing.T) {
		var ranges []string
		client := &http.Client{Transport: archiveRoundTrip(func(req *http.Request) (*http.Response, error) {
			ranges = append(ranges, req.Header.Get("Range"))
			if len(ranges) == 1 {
				return &http.Response{
					StatusCode: http.StatusOK, ContentLength: pin.Size,
					Body: io.NopCloser(io.MultiReader(bytes.NewReader(archive[:10]), iotest.ErrReader(io.ErrUnexpectedEOF))),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusPartialContent, ContentLength: pin.Size - 10,
				Header: http.Header{"Content-Range": {fmt.Sprintf("bytes 10-%d/%d", pin.Size-1, pin.Size)}},
				Body:   io.NopCloser(bytes.NewReader(archive[10:])),
			}, nil
		})}
		exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: client, runningExecutables: noProcesses})
		require.NoError(t, err)
		assert.FileExists(t, exe.Path)
		assert.Equal(t, []string{"", "bytes=10-"}, ranges)
	})
}

type archiveRoundTrip func(*http.Request) (*http.Response, error)

func (f archiveRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestInstallRefusesAnEntryThatEscapes(t *testing.T) {
	t.Parallel()
	for name, entries := range map[string][]zipEntry{
		"a ../ entry":         {{name: "../evil", body: "x"}},
		"a nested ../ entry":  {{name: "chrome-linux64/../../evil", body: "x"}},
		"an absolute entry":   {{name: "/tmp/evil", body: "x"}},
		"a link that escapes": {{name: "chrome-linux64/chrome", body: "x", mode: 0o755}, {name: "chrome-linux64/out", link: "../../outside"}},
		"an absolute link":    {{name: "chrome-linux64/chrome", body: "x", mode: 0o755}, {name: "chrome-linux64/abs", link: "/etc/passwd"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			archive := buildArchive(t, entries)
			server := newArchiveServer(t, archive)
			root := t.TempDir()
			dir := filepath.Join(root, "chrome")
			_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "escapes")
			assert.Equal(t, []string{".install.lock"}, dirNames(t, dir), "the staging directory is removed")
			assert.Equal(t, []string{"chrome"}, dirNames(t, root), "nothing is written outside the install directory")
		})
	}
}

func TestInstallRefusesAnArchiveAboveTheCap(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{{name: "chrome-linux64/chrome", body: string(make([]byte, 4096)), mode: 0o755}})
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses, maxExtractedBytes: 1024})
	require.ErrorIs(t, err, errTooLarge)
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
}

func TestInstallTwoAtOnceDownloadOnce(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	pin := pinFor(server, archive, "158.0.8127.107")
	var wg sync.WaitGroup
	paths := make([]string, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses})
			paths[i], errs[i] = exe.Path, err
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, paths[0], paths[1])
	assert.Equal(t, int32(1), server.requests.Load(), "the second install re-checks under the lock")
}

func TestInstallKeepsAnExistingEmptyVersionDirectory(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	pin := pinFor(server, archive, "158.0.8127.107")
	target := filepath.Join(dir, pin.Version+"-"+pin.Platform)
	require.NoError(t, os.Mkdir(target, 0o755))
	before, err := os.Stat(target)
	require.NoError(t, err)

	_, err = Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses})
	assert.ErrorIs(t, err, os.ErrExist)
	after, err := os.Stat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assert.Empty(t, dirNames(t, target))
	assert.Zero(t, server.requests.Load())
}

func TestInstallKeepsADirectoryCreatedDuringExtraction(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{{name: "chrome-linux64/chrome", mode: 0o755, body: "fixture"}})
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	pin := pinFor(server, archive, "158.0.8127.107")
	target := filepath.Join(dir, pin.Version+"-"+pin.Platform)
	var before os.FileInfo

	_, err := Install(t.Context(), InstallOptions{
		Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses,
		writeExecutable: func(path string, perm os.FileMode, fill func(io.Writer) error) error {
			require.NoError(t, execfile.CreateExclusive(path, perm, fill))
			require.NoError(t, os.Mkdir(target, 0o755))
			var err error
			before, err = os.Stat(target)
			return err
		},
	})
	assert.ErrorIs(t, err, os.ErrExist)
	after, err := os.Stat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assert.Empty(t, dirNames(t, target))
	assert.ElementsMatch(t, []string{".install.lock", filepath.Base(target)}, dirNames(t, dir))
}

func TestInstallCancelledDuringTheExtractionLeavesNoStaging(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{{name: "chrome-linux64/chrome", mode: 0o755, body: "fixture"}})
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := Install(ctx, InstallOptions{
		Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses,
		writeExecutable: func(path string, perm os.FileMode, fill func(io.Writer) error) error {
			require.NoError(t, execfile.CreateExclusive(path, perm, fill))
			cancel()
			return nil
		},
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
}

func TestInstallRemovesLeftoverStagingAndNothingElse(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	leftover := filepath.Join(dir, ".leapmux-chrome-staging-abcdefghij012345")
	require.NoError(t, os.MkdirAll(filepath.Join(leftover, "tree"), 0o755))
	for _, keep := range []string{"node-v20", "foo-bar", ".staging-other", ".leapmux-chrome-staging-short", "1.2.3.4-linux64"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, keep), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644))

	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneUnused, runningExecutables: noProcesses})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		".install.lock", "158.0.8127.107-linux64",
		"node-v20", "foo-bar", ".staging-other", ".leapmux-chrome-staging-short",
		"1.2.3.4-linux64", "notes.txt",
	}, dirNames(t, dir), "only the exact staging pattern is removed, and a version without its executable is not a version")
}

func TestInstallPruneModes(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	setAge := func(t *testing.T, path string, age time.Duration) {
		t.Helper()
		require.NoError(t, os.Chtimes(path, now.Add(-age), now.Add(-age)))
	}

	t.Run("none keeps every version", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		old := installedVersion(t, dir, "157.0.1.1")
		_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneNone, runningExecutables: noProcesses})
		require.NoError(t, err)
		assert.DirExists(t, old)
	})

	t.Run("unused keeps a version that a process runs", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		used := installedVersion(t, dir, "157.0.1.1")
		unused := installedVersion(t, dir, "156.0.1.1")
		running := func(context.Context) (map[string]bool, error) {
			return map[string]bool{filepath.Join(used, "chrome-linux64", "chrome"): true}, nil
		}
		_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneUnused, runningExecutables: running})
		require.NoError(t, err)
		assert.DirExists(t, used)
		assert.NoDirExists(t, unused)
	})

	t.Run("stale keeps what an install used this week", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		oldMark := installedVersion(t, dir, "157.0.1.1")
		require.NoError(t, os.WriteFile(filepath.Join(oldMark, lastUsedName), nil, 0o644))
		setAge(t, filepath.Join(oldMark, lastUsedName), 8*24*time.Hour)
		freshMark := installedVersion(t, dir, "157.0.1.2")
		require.NoError(t, os.WriteFile(filepath.Join(freshMark, lastUsedName), nil, 0o644))
		setAge(t, filepath.Join(freshMark, lastUsedName), time.Hour)
		freshDir := installedVersion(t, dir, "157.0.1.3")
		setAge(t, freshDir, time.Hour)
		oldDir := installedVersion(t, dir, "157.0.1.4")
		setAge(t, oldDir, 8*24*time.Hour)

		exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneStale, runningExecutables: noProcesses, now: func() time.Time { return now }})
		require.NoError(t, err)
		assert.NoDirExists(t, oldMark)
		assert.DirExists(t, freshMark)
		assert.DirExists(t, freshDir)
		assert.NoDirExists(t, oldDir)
		assert.FileExists(t, filepath.Join(filepath.Dir(filepath.Dir(exe.Path)), lastUsedName))
	})
}

func TestInstallFinishesAPruneThatStoppedMidway(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	old := installedVersion(t, dir, "157.0.1.1")
	failing := func(path string) error {
		// Delete the executable, then fail, as an interrupted removal does.
		_ = os.Remove(filepath.Join(path, "chrome-linux64", "chrome"))
		return errors.New("removal stopped")
	}
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneUnused, runningExecutables: noProcesses, pruneRemoveAll: failing})
	require.NoError(t, err)
	assert.NoDirExists(t, old, "the prune renamed it first")
	var staging []string
	for _, name := range dirNames(t, dir) {
		if stagingName.MatchString(name) {
			staging = append(staging, name)
		}
	}
	require.Len(t, staging, 1, "the half-removed version waits under a staging name")

	newer := pinFor(server, archive, "158.0.8127.108")
	_, err = Install(t.Context(), InstallOptions{Dir: dir, Pin: newer, HTTPClient: server.Client(), Prune: PruneNone, runningExecutables: noProcesses})
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(dir, staging[0]), "the next install's sweep removes the rest")
}

func TestInstallUnderPruneStaleTouchesAnExistingVersion(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	pin := pinFor(server, archive, "158.0.8127.107")
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), Prune: PruneStale, runningExecutables: noProcesses, now: func() time.Time { return now.Add(-48 * time.Hour) }})
	require.NoError(t, err)
	_, err = Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), Prune: PruneStale, runningExecutables: noProcesses, now: func() time.Time { return now }})
	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(dir, "158.0.8127.107-linux64", lastUsedName))
	require.NoError(t, err)
	assert.True(t, info.ModTime().Equal(now), "the re-check writes .last-used under the lock")
}

func TestInstallRefusesAnArchiveWithoutTheBrowserExecutable(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{
		{name: "chrome-linux64/", mode: fs.ModeDir | 0o755},
		{name: "chrome-linux64/deb.deps", body: "libnss3\n"},
		// A directory where the executable belongs is no executable.
		{name: "chrome-linux64/chrome/", mode: fs.ModeDir | 0o755},
	})
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses})
	var install *InstallError
	require.ErrorAs(t, err, &install)
	assert.Equal(t, "the Chrome for Testing 158.0.8127.107 archive for linux64 holds no browser executable", install.Message)
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir), "no version and no staging directory remain")
}

// The cap applies to the total of every entry: an archive whose entries each
// fit, but whose total passes the cap, is refused, and a total equal to the
// cap is not.
func TestInstallCapCountsTheTotalOfTheEntries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		second  int
		refused bool
	}{
		{"a total equal to the cap", 512, false},
		{"a total one byte over the cap", 513, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			archive := buildArchive(t, []zipEntry{
				{name: "chrome-linux64/chrome", body: strings.Repeat("x", 512), mode: 0o755},
				{name: "chrome-linux64/resources.pak", body: strings.Repeat("y", tc.second)},
			})
			server := newArchiveServer(t, archive)
			dir := t.TempDir()
			exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses, maxExtractedBytes: 1024})
			if tc.refused {
				require.ErrorIs(t, err, errTooLarge)
				assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
				return
			}
			require.NoError(t, err)
			info, err := os.Stat(filepath.Join(filepath.Dir(exe.Path), "resources.pak"))
			require.NoError(t, err)
			assert.Equal(t, int64(tc.second), info.Size())
		})
	}
}

func TestInstallRefusesAnEntryThatIsNotAFileADirectoryOrALink(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{
		{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
		{name: "chrome-linux64/fifo", mode: fs.ModeNamedPipe | 0o644},
	})
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), runningExecutables: noProcesses})
	var install *InstallError
	require.ErrorAs(t, err, &install)
	assert.Contains(t, install.Message, `the archive entry "chrome-linux64/fifo" is not a file, a directory, or a link`)
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
}

func TestInstallReportsADirectoryThatItCannotCreate(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	pin := &Pin{Platform: testPlatform, Version: "158.0.8127.107", URL: "https://example.invalid/a.zip", Size: 1, SHA256: "a"}
	_, err := Install(t.Context(), InstallOptions{Dir: filepath.Join(file, "chrome"), Pin: pin, HTTPClient: &http.Client{Transport: failingTransport{t}}, runningExecutables: noProcesses})
	require.ErrorContains(t, err, "create the browser directory "+filepath.Join(file, "chrome"))
}

// An install waits for the lock of another install of the same directory. It
// downloads nothing while the lock is held and gives up when its context
// ends; once the lock is free, it installs.
func TestInstallWaitsForTheLockOfAnotherInstall(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	pin := pinFor(server, archive, "158.0.8127.107")
	holder, err := filelock.Open(filepath.Join(dir, installLockName), false)
	require.NoError(t, err)
	defer func() { _ = holder.Close() }()
	locked, err := filelock.TryLock(holder)
	require.NoError(t, err)
	require.True(t, locked)

	// The deadline only ends the wait. The lock stays held the whole time,
	// so the install can never take it, however long the wait runs.
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = Install(ctx, InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "wait for another browser install")
	assert.Zero(t, server.requests.Load(), "nothing downloads while another install holds the lock")
	assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))

	require.NoError(t, filelock.Unlock(holder))
	exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pin, HTTPClient: server.Client(), runningExecutables: noProcesses})
	require.NoError(t, err)
	assert.FileExists(t, exe.Path)
	assert.Equal(t, int32(1), server.requests.Load())
}

// A prune that cannot list the running processes cannot tell which version
// is in use, so it keeps every other version.
func TestInstallKeepsEveryOtherVersionWhenItCannotListTheProcesses(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	old := installedVersion(t, dir, "157.0.1.1")
	failing := func(context.Context) (map[string]bool, error) { return nil, errors.New("operation not permitted") }
	exe, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneUnused, runningExecutables: failing})
	require.NoError(t, err)
	assert.FileExists(t, exe.Path)
	assert.FileExists(t, filepath.Join(old, "chrome-linux64", "chrome"))
}

// The prune removes only a directory that holds a version of a known platform
// with that platform's executable. A version of an unknown platform, a name
// that is not a four-part version, and a file stay.
func TestInstallPruneRemovesOnlyAVersionOfAKnownPlatform(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	linux := installedVersion(t, dir, "157.0.1.1")
	mac := filepath.Join(dir, "157.0.1.2-mac-arm64")
	macApp := filepath.Join(mac, "chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(macApp, 0o755))
	testutil.WriteExecutable(t, filepath.Join(macApp, "Google Chrome for Testing"), "old")
	windows := filepath.Join(dir, "157.0.1.3-win64")
	require.NoError(t, os.MkdirAll(filepath.Join(windows, "chrome-win64"), 0o755))
	testutil.WriteExecutable(t, filepath.Join(windows, "chrome-win64", "chrome.exe"), "old")
	unknown := filepath.Join(dir, "157.0.1.4-plan9")
	threeParts := filepath.Join(dir, "157.0.1-linux64")
	for _, keep := range []string{unknown, threeParts} {
		require.NoError(t, os.MkdirAll(filepath.Join(keep, "chrome-linux64"), 0o755))
		testutil.WriteExecutable(t, filepath.Join(keep, "chrome-linux64", "chrome"), "old")
	}
	file := filepath.Join(dir, "156.0.1.1-linux64")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))

	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneUnused, runningExecutables: noProcesses})
	require.NoError(t, err)
	assert.NoDirExists(t, linux)
	assert.NoDirExists(t, mac, "the prune finds the executable of a macOS version in its app bundle")
	assert.NoDirExists(t, windows)
	assert.DirExists(t, unknown)
	assert.DirExists(t, threeParts)
	assert.FileExists(t, file)
	for _, name := range dirNames(t, dir) {
		assert.False(t, stagingName.MatchString(name), "the prune left the staging directory %s", name)
	}
}

// PruneStale removes a version whose last use is more than 7 days old, and
// keeps a version used exactly 7 days ago.
func TestInstallPruneStaleKeepsAVersionUsedExactlySevenDaysAgo(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	dir := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	markUse := func(version string, at time.Time) string {
		path := installedVersion(t, dir, version)
		mark := filepath.Join(path, lastUsedName)
		require.NoError(t, os.WriteFile(mark, nil, 0o644))
		require.NoError(t, os.Chtimes(mark, at, at))
		return path
	}
	edge := markUse("157.0.1.1", now.Add(-staleAfter))
	past := markUse("157.0.1.2", now.Add(-staleAfter-time.Second))
	_, err := Install(t.Context(), InstallOptions{Dir: dir, Pin: pinFor(server, archive, "158.0.8127.107"), HTTPClient: server.Client(), Prune: PruneStale, runningExecutables: noProcesses, now: func() time.Time { return now }})
	require.NoError(t, err)
	assert.DirExists(t, edge)
	assert.NoDirExists(t, past)
}

func TestEntryPathKeepsANameInsideTheDestination(t *testing.T) {
	t.Parallel()
	dest := filepath.Join("install", "tree")
	for name, want := range map[string]string{
		"chrome-linux64/chrome": filepath.Join(dest, "chrome-linux64", "chrome"),
		"./a":                   filepath.Join(dest, "a"),
		"a/./b":                 filepath.Join(dest, "a", "b"),
		"a/../b":                filepath.Join(dest, "b"),
		// A name that starts with two dots is not the parent directory.
		"..a/b": filepath.Join(dest, "..a", "b"),
	} {
		got, err := entryPath(dest, name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
	refused := []string{"..", "../a", "a/../../b", "/etc/passwd", "/"}
	if runtime.GOOS == "windows" {
		refused = append(refused, `C:\evil`, "C:/evil", `\\server\share\evil`)
	}
	for _, name := range refused {
		_, err := entryPath(dest, name)
		assert.ErrorContains(t, err, "escapes the install directory", name)
	}
}

// Every generated id matches the staging pattern, so the sweep of a later
// install finds each staging directory that an install left.
func TestRandomIDMatchesTheStagingPattern(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 64 {
		id := randomID()
		assert.Regexp(t, `^[a-z0-9]{16}$`, id)
		assert.True(t, stagingName.MatchString(stagingPrefix+id), id)
		seen[id] = true
	}
	assert.Len(t, seen, 64, "each id is new")

	dir := t.TempDir()
	staging, err := createStagingDir(dir)
	require.NoError(t, err)
	assert.Equal(t, dir, filepath.Dir(staging))
	assert.True(t, stagingName.MatchString(filepath.Base(staging)), staging)
	removeStagingDirs(dir)
	assert.NoDirExists(t, staging)
}

func TestInstallWithoutAPinTakesThePinOfThisHost(t *testing.T) {
	t.Parallel()
	explicit := Pin{Platform: testPlatform, Version: "158.0.8127.107"}
	got, err := InstallOptions{Pin: &explicit}.pin()
	require.NoError(t, err)
	assert.Equal(t, explicit, got)

	got, err = InstallOptions{}.pin()
	host, ok := HostPin()
	if !ok || isMuslLinux() {
		var install *InstallError
		require.ErrorAs(t, err, &install)
		var unavailable *UnavailableError
		require.ErrorAs(t, err, &unavailable, "the install error keeps the remedy of the platform")
		assert.Equal(t, unavailable.Reason, install.Message)
		return
	}
	require.NoError(t, err)
	assert.Equal(t, host, got)
}

func TestExtractLinkRejectsRootAndDriveRelativeTargets(t *testing.T) {
	t.Parallel()
	for _, linkTarget := range []string{
		"/etc/passwd",
		`\Windows\System32\cmd.exe`,
		`\\server\share\evil`,
		`C:relative`,
		`c:\absolute`,
		"../../outside",
	} {
		t.Run(linkTarget, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			hdr := &zip.FileHeader{Name: "chrome/link"}
			hdr.SetMode(fs.ModeSymlink | 0o777)
			w, err := zw.CreateHeader(hdr)
			require.NoError(t, err)
			_, err = w.Write([]byte(linkTarget))
			require.NoError(t, err)
			require.NoError(t, zw.Close())

			zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			require.NoError(t, err)
			_, err = extractLink(t.TempDir(), zr.File[0])
			require.ErrorContains(t, err, "escapes the install directory")
		})
	}
}

func TestPruneNormalizesSymlinkAndWindowsExecutablePaths(t *testing.T) {
	t.Parallel()
	assert.Equal(t, strings.ToLower(filepath.Clean(`C:\Users\Chrome\chrome.exe`)), normalizeExecutablePathForOS(`C:\Users\Chrome\chrome.exe`, "windows"))

	if runtime.GOOS == "windows" {
		return
	}
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	linkDir := filepath.Join(base, "link")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	require.NoError(t, os.Symlink(realDir, linkDir))

	oldDir := installedVersion(t, realDir, "157.0.0.1")
	keepDir := installedVersion(t, realDir, "158.0.0.1")
	oldExe, ok := executableIn(oldDir, testPlatform)
	require.True(t, ok)

	// Report the running executable through the symlinked path; prune must still keep oldDir.
	relExe, err := filepath.Rel(realDir, oldExe)
	require.NoError(t, err)
	symlinkedExe := filepath.Join(linkDir, relExe)
	InstallOptions{
		Dir:   realDir,
		Prune: PruneUnused,
		runningExecutables: func(context.Context) (map[string]bool, error) {
			return map[string]bool{symlinkedExe: true}, nil
		},
	}.prune(t.Context(), keepDir)
	assert.DirExists(t, oldDir, "running executable reported via symlink must not be pruned")
}

// executableIn must find the browser even when the parent directory contains
// filepath.Glob metacharacters such as '[', ']', '*', or '?'.
func TestExecutableInHandlesGlobMetacharactersInDir(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "a[1]")
	exePath := filepath.Join(dir, "chrome-linux64", "chrome")
	require.NoError(t, os.MkdirAll(filepath.Dir(exePath), 0o755))
	testutil.WriteExecutable(t, exePath, "browser")

	got, ok := executableIn(dir, "linux64")
	require.True(t, ok, "executableIn must not fail on glob metacharacters in dir")
	assert.Equal(t, exePath, got)
}

// writeEntry must reject an entry whose UncompressedSize64 >= 1<<63 upfront
// without wrapping negative to int64 or creating the output file.
func TestWriteEntryRejectsUint64SizeOverflowUpfront(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []zipEntry{{name: "chrome-linux64/data", body: "small"}})
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	entry := zr.File[0]
	entry.UncompressedSize64 = 1<<63 + 100

	dest := filepath.Join(t.TempDir(), "data")
	_, err = writeEntry(t.Context(), entry, dest, 1024, execfile.CreateExclusive)
	require.ErrorIs(t, err, errTooLarge)
	assert.NoFileExists(t, dest)
}

// Chained symlinks that escape dest in any archive entry order, and symlink
// targets longer than 4096 bytes, must be rejected.
func TestInstallRefusesChainedSymlinkEscapeAndOversizedLinkTarget(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	for name, entries := range map[string][]zipEntry{
		"chained escape forward order": {
			{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
			{name: "chrome-linux64/up", link: ".."},
			{name: "chrome-linux64/escape", link: "up/.."},
		},
		"chained escape reverse order": {
			{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
			{name: "chrome-linux64/escape", link: "up/.."},
			{name: "chrome-linux64/up", link: ".."},
		},
		"link created through symlink parent": {
			{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
			{name: "chrome-linux64/up", link: ".."},
			{name: "chrome-linux64/up/out", link: "../outside"},
		},
		"link target over 4096 bytes": {
			{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
			{name: "chrome-linux64/long", link: strings.Repeat("a/", 2100) + "target"},
		},
		"symlink loop": {
			{name: "chrome-linux64/chrome", body: "x", mode: 0o755},
			{name: "chrome-linux64/a", link: "b"},
			{name: "chrome-linux64/b", link: "a"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			archive := buildArchive(t, entries)
			server := newArchiveServer(t, archive)
			dir := t.TempDir()
			_, err := Install(t.Context(), InstallOptions{
				Dir:                dir,
				Pin:                pinFor(server, archive, "158.0.8127.107"),
				HTTPClient:         server.Client(),
				runningExecutables: noProcesses,
			})
			require.Error(t, err)
			if name == "link target over 4096 bytes" {
				assert.Contains(t, err.Error(), "longer than 4096 bytes")
			}
			assert.Equal(t, []string{".install.lock"}, dirNames(t, dir))
		})
	}
}
