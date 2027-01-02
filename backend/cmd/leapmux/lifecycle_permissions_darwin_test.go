package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/permissions"
)

func TestPermissionGuide(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		title, input                                   string
		chosen, active, files, ready, silent, failOpen bool
		wantOpen                                       []permissions.Pane
		wantChoice                                     []bool
		wantAsk                                        int
		wantText                                       string
	}{
		{title: "yes defaults and single recording request", input: "\ny\n\n", wantOpen: []permissions.Pane{permissions.Files, permissions.Control}, wantChoice: []bool{true}, wantAsk: 1, wantText: "System & App Protection Override is on"},
		{title: "decline both", input: "n\n\n", wantChoice: []bool{false}, wantText: "Full Disk Access"},
		{title: "declined earlier", chosen: true, files: true},
		{title: "already set", chosen: true, active: true, files: true, ready: true},
		{title: "silent with access and no previous choice", silent: true, files: true},
		{title: "no terminal", silent: true, wantText: "status"},
		{title: "no terminal and ready", silent: true, files: true, chosen: true, active: true, ready: true},
		{title: "open failure", input: "y\nn\n", failOpen: true, wantOpen: []permissions.Pane{permissions.Files}, wantChoice: []bool{false}, wantText: "Could not open"},
		{title: "end of input"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()
			var output bytes.Buffer
			var opened []permissions.Pane
			var changes []bool
			checks := 0
			asks := 0
			fileCalls := 0
			calls := 0
			g := permissionGuide{
				in: strings.NewReader(tc.input), out: &output,
				files: func(context.Context) (bool, error) { fileCalls++; return tc.files || fileCalls > 1, nil },
				helper: func(_ context.Context, ask bool) (permissions.Grants, error) {
					calls++
					if ask {
						asks++
					}
					require.Less(t, calls, 5)
					return permissions.Grants{Screen: tc.ready || calls >= 2, Control: tc.ready || calls >= 3}, nil
				},
				open: func(_ context.Context, pane permissions.Pane) error {
					opened = append(opened, pane)
					if tc.failOpen {
						return errors.New("failed")
					}
					return nil
				},
				change: func(_ context.Context, on bool) (bool, error) { changes = append(changes, on); return false, nil },
				verify: func(context.Context) error { checks++; return nil },
				poll:   func(context.Context) string { return "check" },
			}
			g.run(t.Context(), "/test/leapmux", permissions.Policy{Chosen: tc.chosen, Enabled: tc.active}, !tc.silent)
			require.Equal(t, tc.wantChoice, changes)
			require.Equal(t, tc.wantOpen, opened)
			require.Equal(t, tc.wantAsk, checks)
			require.Equal(t, tc.wantAsk, asks)
			if tc.wantText != "" {
				require.Contains(t, output.String(), tc.wantText)
			}
			if tc.files && (tc.chosen || tc.silent) && (!tc.active || tc.ready) {
				require.Empty(t, output.String())
			}
			if tc.silent {
				require.NotContains(t, output.String(), "[")
			}
		})
	}
}

func TestServiceSource(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bin := filepath.Join(root, "leapmux")
	testutil.WriteExecutable(t, bin, "#!/bin/sh\nexit 0\n")
	require.Equal(t, bin, serviceAppPath(bin))
	p, copyApp := selectServiceExecutable(root, bin)
	require.Nil(t, copyApp)
	require.Equal(t, bin, p)
	for _, nested := range []bool{true, false} {
		dir := root
		if nested {
			dir = filepath.Join(dir, "LeapMux Desktop.app", "Contents", "Helpers")
		}
		source := filepath.Join(dir, serviceApp)
		program := filepath.Join(source, "Contents", "MacOS", "leapmux")
		require.NoError(t, os.MkdirAll(filepath.Dir(program), 0755))
		testutil.WriteExecutable(t, program, "#!/bin/sh\nexit 0\n")
		link := filepath.Join(dir, "lmx")
		require.NoError(t, os.Symlink(program, link))
		require.Equal(t, source, serviceAppPath(link))
		installed, publish := selectServiceExecutable(root, link)
		if nested {
			require.NotNil(t, publish)
			require.NoError(t, os.MkdirAll(filepath.Join(root, "lifecycle"), 0700))
			require.NoError(t, publish())
			require.FileExists(t, installed)
			require.NotContains(t, installed, "Desktop.app")
		} else {
			require.Equal(t, link, installed)
			require.Nil(t, publish)
		}
	}
}

func TestDirectAccessFailureNeverConfirmsRecording(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	checks := 0
	reads := 0
	guide := permissionGuide{in: strings.NewReader("y\n"), out: &output,
		files: func(context.Context) (bool, error) { return true, nil },
		helper: func(_ context.Context, ask bool) (permissions.Grants, error) {
			require.False(t, ask)
			reads++
			if reads == 1 {
				return permissions.Grants{}, errHelperStarting
			}
			return permissions.Grants{Screen: true, Control: true}, nil
		},
		poll:   func(context.Context) string { return "check" },
		change: func(context.Context, bool) (bool, error) { return true, nil },
		verify: func(context.Context) error { checks++; return errors.New("denied") },
	}
	missing := guide.run(t.Context(), "/fixture", permissions.Policy{}, true)
	require.Equal(t, []string{"direct screen access"}, missing)
	require.NotContains(t, output.String(), "✓ Screen Recording")
	require.Equal(t, 1, checks)
}

func TestEnableFromDesktopWhileSoloRuns(t *testing.T) {
	t.Parallel()
	root := mustCanonicalDir(t, t.TempDir())
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(lifecycle.RoleSolo, root), lifecycle.RoleSolo, root)
	require.NoError(t, err)
	defer func() { require.NoError(t, lease.Close()) }()
	program := filepath.Join(t.TempDir(), "LeapMux Desktop.app", "Contents", "Helpers", serviceApp, "Contents", "MacOS", "leapmux")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0755))
	testutil.WriteExecutable(t, program, "#!/bin/sh\nexit 0\n")
	manager := &nativeStartRecorder{t: t}
	runners := defaultCLIRunners()
	runners.modes.controller = nativeRecorderController(manager)
	runners.modes.executable = func() (string, error) { return program, nil }
	err = runLeapmux(t.Context(), runners, "daemon", "solo", "enable", "--startup=login", "--yes", "--data-dir", root)
	require.NoError(t, err)
	require.Len(t, manager.installs, 1)
	target := manager.installs[0].Executable
	require.FileExists(t, target)
	require.NotContains(t, target, "Desktop.app")
	require.False(t, lease.Closed())
	require.Empty(t, manager.starts)
	testutil.WriteExecutable(t, target, "#!/bin/sh\nexit 17\n")
	err = runLeapmux(t.Context(), runners, "daemon", "solo", "enable", "--startup=login", "--yes", "--data-dir", root)
	require.NoError(t, err)
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Contains(t, string(content), "exit 17")
}
