package browser

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestProfileNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"a", "a-1", "work", "0", strings.Repeat("a", 32)} {
		assert.True(t, ValidProfileName(name), "%q is a profile name", name)
		assert.NoError(t, CheckProfileName(name))
	}
	for _, name := range []string{"", "-a", "A", "a/b", "..", ".", "a b", "a_b", "é", strings.Repeat("a", 33)} {
		assert.False(t, ValidProfileName(name), "%q is no profile name", name)
		var argument *ArgumentError
		assert.ErrorAs(t, CheckProfileName(name), &argument, "%q", name)
		_, err := ProfileDir(t.TempDir(), name)
		assert.ErrorAs(t, err, &argument, "ProfileDir refuses %q before it joins it", name)
	}
	dir, err := ProfileDir("/data", "work")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/data", "browser", "profiles", "work"), dir)
	_, err = ProfileDir("", "work")
	var refused *RefusedError
	assert.ErrorAs(t, err, &refused, "a Worker with no data directory keeps no profile")
}

// profileProcessOf is the process of a profile that runs, or nil.
func profileProcessOf(m *Manager, name string) *profileReservation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.profiles[name]
}

// flagValue is the value of --name=<value> in args, or "".
func flagValue(args []string, name string) string {
	for _, arg := range args {
		if v, ok := strings.CutPrefix(arg, "--"+name+"="); ok {
			return v
		}
	}
	return ""
}

// A profile's session runs in a process of its own, with the profile's
// directory and the session's egress proxy as its browser-wide proxy. The
// shared browser does not start for it.
func TestProfileSessionRunsInItsOwnProcess(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	s := f.profileSession("tab-profile", "work")
	f.open(s)

	runs := f.runs()
	require.Len(t, runs, 1, "only the profile's browser starts")
	args := runs[0].Args
	profileDir := filepath.Join(f.dataDir, "browser", "profiles", "work")
	assert.Equal(t, profileDir, flagValue(args, "user-data-dir"))
	require.NotNil(t, s.Proxy())
	proxy := flagValue(args, "proxy-server")
	assert.True(t, strings.HasPrefix(proxy, "socks5://127.0.0.1:"), proxy)
	assert.Equal(t, s.Proxy().listener.Addr().String(), strings.TrimPrefix(proxy, "socks5://"), "the browser-wide proxy is the session's")
	assert.Equal(t, "<-loopback>", flagValue(args, "proxy-bypass-list"))
	assert.Contains(t, args, "--disable-features="+disabledFeatures)
	assert.Nil(t, f.process(), "the shared browser does not run")
	pp := profileProcessOf(f.m, "work")
	require.NotNil(t, pp)
	assert.Nil(t, pp.proc.refuse, "a profile's process has no refusing listener")
	assert.Empty(t, pp.proc.runDir, "a profile's process has no run directory to remove")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.DirExists(t, profileDir)

	// A session without a profile runs in the shared browser beside it.
	f.open(f.session("tab-shared"))
	assert.Len(t, f.runs(), 2)
	assert.NotNil(t, f.process())
}

// A profile backs one tab at a time: a second tab's session is refused, and
// so is a delete of the profile.
func TestProfileBacksOneTabAtATime(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	f.profileSession("tab-first", "work")

	_, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-second", Profile: "work"})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "the profile work is in use by another browser tab", err.Error())

	again, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-first", Profile: "work"})
	require.NoError(t, err, "the same tab gets its own session back")
	assert.Equal(t, "tab-first", again.TabID())

	err = f.m.DeleteProfile("work", func() (bool, error) { return false, nil })
	require.ErrorAs(t, err, &refused, "a registered session uses the profile")

	// After the first tab closes, another tab may use the profile.
	f.m.CloseSession(userid.MustNew("user-1"), "tab-first")
	f.open(f.profileSession("tab-second", "work"))
}

// The session's key states a profile name that the manager checks before it
// joins a path.
func TestProfileSessionRefusesAnInvalidName(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	_, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-bad", Profile: "../x"})
	var argument *ArgumentError
	require.ErrorAs(t, err, &argument)
	assert.NoDirExists(t, filepath.Join(f.dataDir, "browser", "x"))
}

// A stop, an idle stop, and a crash of a profile's process each keep the
// profile's directory; the stop and the idle stop end it with Browser.close.
func TestProfileDirectoryOutlivesItsProcess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, f *managerFixture, s *Session)
	}{
		{"shutdown", func(_ *testing.T, f *managerFixture, _ *Session) { f.m.Shutdown(5 * time.Second) }},
		{"close of the tab", func(_ *testing.T, f *managerFixture, _ *Session) {
			f.m.CloseSession(userid.MustNew("user-1"), "tab-keep")
		}},
		{"suspension", func(_ *testing.T, f *managerFixture, _ *Session) { f.m.SuspendSession("tab-keep") }},
		{"crash", func(t *testing.T, f *managerFixture, s *Session) {
			pp := profileProcessOf(f.m, "work")
			require.NotNil(t, pp)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			_ = pp.proc.conn.Call(ctx, "", "Fake.crash", nil, nil)
			eventually(t, "the crash to suspend the session", func() bool {
				return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
			})
			assert.Contains(t, s.State().GetStatusMessage(), "The browser of the profile work stopped unexpectedly")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newManagerFixture(t, fakeBehavior{}, nil, nil)
			s := f.profileSession("tab-keep", "work")
			f.open(s)
			profileDir := filepath.Join(f.dataDir, "browser", "profiles", "work")
			marker := filepath.Join(profileDir, "Cookies")
			require.NoError(t, os.WriteFile(marker, []byte("signed in"), 0o600))
			pid := f.runs()[0].PID

			tc.end(t, f, s)
			eventually(t, "the profile's process to end", func() bool { return profileProcessOf(f.m, "work") == nil })
			eventually(t, "the profile's process to exit", func() bool { return !procutil.ProcessRuns(pid) })
			assert.FileExists(t, marker, "the profile's directory and its files stay")
		})
	}
}

// Each profile's process has its own idle stop: a hold of the shared
// browser's session does not keep it running, and its idle stop suspends its
// session only.
func TestProfileIdleStopIsItsOwn(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newManagerFixture(t, fakeBehavior{}, clock, nil)
	shared := f.session("tab-shared")
	releaseShared := f.m.Hold("tab-shared")
	defer releaseShared()
	f.open(shared)

	profiled := f.profileSession("tab-profile", "work")
	releaseProfile := f.m.Hold("tab-profile")
	f.open(profiled)
	clock.Advance(time.Minute).MustWait(ctx)
	assert.NotNil(t, profileProcessOf(f.m, "work"), "a held profile session keeps its browser running")

	releaseProfile()
	clock.Advance(59 * time.Second).MustWait(ctx)
	assert.NotNil(t, profileProcessOf(f.m, "work"), "the idle stop waits the whole timeout")
	clock.Advance(time.Second).MustWait(ctx)
	eventually(t, "the profile's idle stop", func() bool { return profileProcessOf(f.m, "work") == nil })
	eventually(t, "the profile's session to suspend", func() bool {
		return profiled.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.DirExists(t, filepath.Join(f.dataDir, "browser", "profiles", "work"))
	assert.NotNil(t, f.process(), "the held shared browser keeps running")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, shared.State().GetStatus())

	f.open(profiled)
	assert.Len(t, f.runs(), 3, "the next use starts the profile's browser again")
}

// A hold of a profile's tab, taken before its process starts, holds the
// profile's browser only: the shared browser's idle stop still runs.
func TestSharedIdleStopIgnoresAProfileHold(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newManagerFixture(t, fakeBehavior{}, clock, nil)
	shared := f.session("tab-shared")
	f.open(shared)
	profiled := f.profileSession("tab-profile", "work")
	releaseProfile := f.m.Hold("tab-profile")
	defer releaseProfile()
	f.open(profiled)

	clock.Advance(time.Minute).MustWait(ctx)
	eventually(t, "the shared browser's idle stop", func() bool { return f.process() == nil })
	eventually(t, "the shared session to suspend", func() bool {
		return shared.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.NotNil(t, profileProcessOf(f.m, "work"), "the held profile keeps its browser")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, profiled.State().GetStatus())
}

// A crashed process leaves Chromium's SingletonLock in the directory; the
// next start removes it, because no process of the manager owns the
// directory then.
func TestProfileStartRemovesAStaleSingletonLock(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	profileDir := filepath.Join(f.dataDir, "browser", "profiles", "work")
	require.NoError(t, os.MkdirAll(profileDir, 0o700))
	lock := filepath.Join(profileDir, singletonLockName)
	require.NoError(t, os.WriteFile(lock, []byte("host-1234"), 0o600))
	keep := filepath.Join(profileDir, "Preferences")
	require.NoError(t, os.WriteFile(keep, []byte("{}"), 0o600))

	f.open(f.profileSession("tab-lock", "work"))
	assert.NoFileExists(t, lock)
	assert.FileExists(t, keep)
}

func TestListProfiles(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	names, err := f.m.ListProfiles()
	require.NoError(t, err)
	assert.Empty(t, names, "a Worker with no profiles directory lists none")

	root := ProfilesDir(f.dataDir)
	for _, dir := range []string{"work", "a-1", "Not-A-Profile", "has space"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "file"), nil, 0o600))
	names, err = f.m.ListProfiles()
	require.NoError(t, err)
	assert.Equal(t, []string{"a-1", "work"}, names)

	m := NewManager(ManagerConfig{})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	names, err = m.ListProfiles()
	require.NoError(t, err)
	assert.Empty(t, names, "a Worker with no data directory has no profiles")
}

// makeProfiles creates a directory with one file for each profile name.
func makeProfiles(t *testing.T, dataDir string, names ...string) {
	t.Helper()
	for _, name := range names {
		dir := filepath.Join(ProfilesDir(dataDir), name)
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Cookies"), []byte(name), 0o600))
	}
}

func TestDeleteProfile(t *testing.T) {
	t.Parallel()
	notUsed := func() (bool, error) { return false, nil }

	t.Run("an unused profile, and no sibling", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		makeProfiles(t, f.dataDir, "work", "work-2", "home")
		require.NoError(t, f.m.DeleteProfile("work", notUsed))
		assert.NoDirExists(t, filepath.Join(ProfilesDir(f.dataDir), "work"))
		names, err := f.m.ListProfiles()
		require.NoError(t, err)
		assert.Equal(t, []string{"home", "work-2"}, names)
	})

	t.Run("a name that is no profile name", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		makeProfiles(t, f.dataDir, "work", "a", "b")
		// A sibling of the profiles directory that a climbing name would reach.
		outside := filepath.Join(f.dataDir, "browser", "keep")
		require.NoError(t, os.MkdirAll(outside, 0o700))
		inUseCalled := false
		for _, name := range []string{"..", "a/../b", "A", "", "../keep", "/abs"} {
			err := f.m.DeleteProfile(name, func() (bool, error) {
				inUseCalled = true
				return false, nil
			})
			var argument *ArgumentError
			require.ErrorAs(t, err, &argument, "%q", name)
		}
		assert.False(t, inUseCalled, "a refused name is refused before anything else")
		names, err := f.m.ListProfiles()
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b", "work"}, names, "nothing was deleted")
		assert.DirExists(t, outside)
	})

	t.Run("a profile that a tab's payload specifies", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		makeProfiles(t, f.dataDir, "work")
		err := f.m.DeleteProfile("work", func() (bool, error) { return true, nil })
		var refused *RefusedError
		require.ErrorAs(t, err, &refused)
		assert.Equal(t, "the profile work is in use by a browser tab. Close the tab first", err.Error())
		assert.DirExists(t, filepath.Join(ProfilesDir(f.dataDir), "work"))
	})

	t.Run("a read of the payloads that fails", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		makeProfiles(t, f.dataDir, "work")
		require.EqualError(t, f.m.DeleteProfile("work", func() (bool, error) { return false, errors.New("disk I/O error") }), "disk I/O error")
		assert.DirExists(t, filepath.Join(ProfilesDir(f.dataDir), "work"))
	})

	t.Run("a profile whose process runs", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		f.open(f.profileSession("tab-running", "work"))
		var refused *RefusedError
		require.ErrorAs(t, f.m.DeleteProfile("work", notUsed), &refused)
		assert.DirExists(t, filepath.Join(ProfilesDir(f.dataDir), "work"))
	})

	t.Run("a profile that does not exist", func(t *testing.T) {
		t.Parallel()
		f := newManagerFixture(t, fakeBehavior{}, nil, nil)
		var notFound *NotFoundError
		require.ErrorAs(t, f.m.DeleteProfile("missing", notUsed), &notFound)
	})
}

// A delete and a start of one profile never overlap: the profile's lock
// covers both, so either the delete is refused or the start comes after a
// whole removal, and the directory is never half removed while a process
// starts in it.
func TestDeleteProfileNeverRacesItsStart(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	makeProfiles(t, f.m.cfg.Locate.DataDir, "work")
	dir := filepath.Join(ProfilesDir(f.m.cfg.Locate.DataDir), "work")
	marker := filepath.Join(dir, "Cookies")
	s := newSession(f.m, SessionKey{TabID: "tab-race", Profile: "work"})
	launching, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.m.startProfileFn = func(string, string) (*browserProcess, error) {
		close(launching)
		<-proceed
		return inProcessBrowser(t, newFakeCDPServer(), nil), nil
	}
	started := make(chan error, 1)
	go func() {
		_, err := f.m.startProfile(t.Context(), s, "socks5://127.0.0.1:1")
		started <- err
	}()
	<-launching
	deleted := make(chan error, 1)
	go func() {
		deleted <- f.m.DeleteProfile("work", func() (bool, error) { return false, nil })
	}()
	assert.FileExists(t, marker)
	var refused *RefusedError
	require.ErrorAs(t, testutil.Receive(t, deleted, "deletion to see the launch reservation"), &refused)
	release()
	require.NoError(t, testutil.Receive(t, started, "the reserved profile to finish launching"))
	assert.FileExists(t, marker, "the launch kept the whole profile directory")
}

func TestDeleteProfileRefusesWhileTheCrashedProcessIsStillReaping(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	makeProfiles(t, f.m.cfg.Locate.DataDir, "work")
	dir := filepath.Join(ProfilesDir(f.m.cfg.Locate.DataDir), "work")
	proc := inProcessBrowser(t, newFakeCDPServer(), nil)
	reaped := make(chan struct{})
	release := sync.OnceFunc(func() { close(reaped) })
	defer release()
	proc.exited = reaped
	p := &profileReservation{name: "work", tabID: "retired-tab", proc: proc, released: make(chan struct{})}
	f.m.mu.Lock()
	f.m.profiles["work"] = p
	f.m.loops.Go(func() { f.m.watchProfile(p) })
	f.m.mu.Unlock()

	require.NoError(t, proc.conn.Close())
	refusingAddress := "socks5://" + proc.refuse.Addr().String()
	eventually(t, "the crash watcher to close the refusing listener for the process", func() bool {
		conn, err := net.Dial("tcp", strings.TrimPrefix(refusingAddress, "socks5://"))
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	})
	var refused *RefusedError
	require.ErrorAs(t, f.m.DeleteProfile("work", func() (bool, error) { return false, nil }), &refused)
	assert.FileExists(t, filepath.Join(dir, "Cookies"))
	release()
	eventually(t, "the process reservation to be released", func() bool {
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		return f.m.profiles["work"] == nil
	})
	require.NoError(t, f.m.DeleteProfile("work", func() (bool, error) { return false, nil }))
	assert.NoDirExists(t, dir)
}

// The shutdown stops every profile's process, and after it no profile starts.
func TestProfileAfterShutdown(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	for _, name := range []string{"work", "home"} {
		f.open(f.profileSession("tab-"+name, name))
	}
	pids := f.m.BrowserPIDs()
	require.Len(t, pids, 2)
	f.m.Shutdown(5 * time.Second)
	assert.Empty(t, f.m.BrowserPIDs())
	for _, pid := range pids {
		assert.False(t, procutil.ProcessRuns(pid), "the shutdown stopped the profile's process %d", pid)
	}
	_, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-late", Profile: "late"})
	require.ErrorIs(t, err, ErrShutdown)
	assert.True(t, slices.Equal([]string{"home", "work"}, mustList(t, f.m)), "the shutdown keeps every profile")
}

func mustList(t *testing.T, m *Manager) []string {
	t.Helper()
	names, err := m.ListProfiles()
	require.NoError(t, err)
	return names
}

func TestListProfilesReportsADirectoryThatItCannotRead(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	// A file where the profiles directory belongs.
	require.NoError(t, os.WriteFile(ProfilesDir(f.dataDir), []byte("x"), 0o600))
	names, err := f.m.ListProfiles()
	require.ErrorContains(t, err, "list the browser profiles")
	assert.Nil(t, names)
}

// A Worker with no data directory has no place for a profile: the session of
// a profile is refused when it opens, and starts no browser.
func TestProfileSessionOfAWorkerWithNoDataDirectoryIsRefused(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, func(cfg *ManagerConfig) { cfg.Locate.DataDir = "" })
	s := f.profileSession("tab-no-data", "work")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	err := s.EnsureOpen(ctx)
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "this Worker has no data directory to keep browser profiles in", refused.Message)
	assert.Nil(t, s.Proxy(), "the refused open closes the session's proxy")
	assert.Nil(t, profileProcessOf(f.m, "work"))
	assert.Empty(t, f.runs(), "no browser starts")
	assert.Empty(t, f.m.BrowserPIDs())

	err = f.m.DeleteProfile("other", func() (bool, error) { return false, nil })
	require.ErrorAs(t, err, &refused, "nor is there a profile to delete")
}

func TestProfileCanReopenWhileTheCrashNotificationIsRunning(t *testing.T) {
	t.Parallel()
	var session atomic.Pointer[Session]
	var reported atomic.Bool
	callbackStarted, releaseCallback := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseCallback) })
	defer release()
	f := newManagerFixture(t, fakeBehavior{}, nil, func(cfg *ManagerConfig) {
		cfg.OnSessionChange = func(string) {
			s := session.Load()
			if s != nil && s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED && reported.CompareAndSwap(false, true) {
				close(callbackStarted)
				<-releaseCallback
			}
		}
	})
	s := f.profileSession("tab-profile-restart", "work")
	session.Store(s)
	f.open(s)
	old := profileProcessOf(f.m, "work")
	require.NoError(t, old.proc.conn.Close())
	testutil.Receive(t, callbackStarted, "the suspension notification to start")
	require.NoError(t, s.EnsureOpen(testutil.DeadlineContext(t)))
	assert.NotSame(t, old, profileProcessOf(f.m, "work"))
}

func TestProfileStartDoesNotBlockOtherProfiles(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	launching, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	f.m.startProfileFn = func(name, _ string) (*browserProcess, error) {
		if name == "first" {
			close(launching)
			<-gate
		}
		return inProcessBrowser(t, newFakeCDPServer(), nil), nil
	}
	first, err := f.m.Session(t.Context(), SessionKey{TabID: "first", Profile: "first"})
	require.NoError(t, err)
	second, err := f.m.Session(t.Context(), SessionKey{TabID: "second", Profile: "second"})
	require.NoError(t, err)
	openCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstResult := make(chan error, 1)
	go func() { firstResult <- first.EnsureOpen(openCtx) }()
	testutil.Receive(t, launching, "the first profile to start launching")
	cancel()
	secondResult := make(chan error, 1)
	go func() { secondResult <- second.EnsureOpen(testutil.DeadlineContext(t)) }()
	require.ErrorIs(t, testutil.Receive(t, firstResult, "the canceled caller to leave while Chromium starts"), context.Canceled)
	require.NoError(t, testutil.Receive(t, secondResult, "the other profile to open independently"))
	release()
}

func TestProfileUsesAnOrdinaryDirectoryForReservedWindowsNames(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	for _, name := range []string{"con", "prn", "aux", "nul", "com1", "com9", "lpt1", "lpt9"} {
		dir, err := ProfileDir(f.dataDir, name)
		require.NoError(t, err)
		assert.NotEqual(t, name, filepath.Base(dir))
		require.NoError(t, os.MkdirAll(dir, 0o700))
		assert.Contains(t, mustList(t, f.m), name)
		require.NoError(t, f.m.DeleteProfile(name, func() (bool, error) { return false, nil }))
		assert.NoDirExists(t, dir)
	}
}

func TestProfileRequiresARealDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks can require Windows developer mode")
	}
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	dir, err := ProfileDir(f.dataDir, "work")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
	require.NoError(t, os.Symlink(t.TempDir(), dir))
	assert.Empty(t, mustList(t, f.m))
	s := f.profileSession("tab-symlink", "work")
	var refused *RefusedError
	require.ErrorAs(t, s.EnsureOpen(testutil.DeadlineContext(t)), &refused)
}

func TestProfileRefusesLinkedStorageBeforeCreatingItsDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks can require Windows developer mode")
	}
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	storage := ProfilesDir(f.dataDir)
	other := t.TempDir()
	require.NoError(t, os.Symlink(other, storage))
	s := f.profileSession("tab-linked-profile-storage", "work")
	var refused *RefusedError
	require.ErrorAs(t, s.EnsureOpen(testutil.DeadlineContext(t)), &refused)
	assert.NoDirExists(t, filepath.Join(other, "work"))
}
