//go:build linux || darwin

// Test the portable shell logic of the image's startup scripts with /bin/sh
// on Linux and macOS. The image lifecycle tests (scripts/test-docker.mjs)
// exercise s6, environment restoration, and the switch from root to the
// leapmux account.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerStartupScriptSoloMode(t *testing.T) {
	for _, tc := range []struct{ name, suffix string }{
		{"a home directory", ""},
		{"a home directory with a trailing slash", "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			home := filepath.Join(tmp, "home")
			capturePath := filepath.Join(tmp, "args.txt")

			output, err := runDockerScript(t, "leapmux-start", nil,
				"HOME="+home+tc.suffix,
				"LEAPMUX_MODE=solo",
				"LEAPMUX_BIN="+captureArgsExecutable(t, tmp),
				"LEAPMUX_CAPTURE="+capturePath,
			)
			require.NoError(t, err, output)

			config := filepath.Join(home, ".config", "leapmux", "solo", "solo.yaml")
			args, err := os.ReadFile(capturePath)
			require.NoError(t, err)
			assert.Equal(t, "daemon\nsolo\nrun\n--config\n"+config+"\n", string(args))
			assert.FileExists(t, config)
			assert.DirExists(t, filepath.Join(home, ".local", "share", "leapmux"))
		})
	}
}

func TestDockerStartupScriptRejectsInvalidModeBeforeCreatingConfig(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")

	output, err := runDockerScript(t, "leapmux-start", nil,
		"HOME="+home,
		"LEAPMUX_MODE=bogus",
	)
	require.Error(t, err)
	assert.Contains(t, output, "LEAPMUX_MODE must be one of: hub, worker, dev, solo")
	assert.NoDirExists(t, home)
}

// Root can write a directory whatever its mode, so this test needs a non-root
// account.
func TestDockerStartupScriptExplainsAnUnwritableRoot(t *testing.T) {
	skipAsRoot(t)
	uid := strconv.Itoa(os.Getuid())
	for _, tc := range []struct {
		name string
		// prepare makes one directory of home read-only.
		prepare func(t *testing.T, home string)
		// failed and root are relative to home.
		failed, root string
	}{
		{
			name:    "configuration directory",
			prepare: func(t *testing.T, home string) { readOnlyDirectory(t, home) },
			failed:  ".config/leapmux/hub",
			root:    ".config/leapmux",
		},
		{
			name: "data root",
			prepare: func(t *testing.T, home string) {
				require.NoError(t, os.Mkdir(home, 0o700))
				readOnlyDirectory(t, filepath.Join(home, ".local"))
			},
			failed: ".local/share/leapmux",
			root:   ".local/share/leapmux",
		},
		{
			// A volume that another account wrote holds a mode directory that
			// this account can enter but not write.
			name: "configuration file",
			prepare: func(t *testing.T, home string) {
				require.NoError(t, os.MkdirAll(filepath.Join(home, ".config", "leapmux"), 0o700))
				readOnlyDirectory(t, filepath.Join(home, ".config", "leapmux", "hub"))
			},
			failed: ".config/leapmux/hub/hub.yaml",
			root:   ".config/leapmux",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			home := filepath.Join(tmp, "home")
			tc.prepare(t, home)

			output, err := runDockerScript(t, "leapmux-start", nil,
				"HOME="+home,
				"LEAPMUX_MODE=hub",
				"LEAPMUX_BIN="+filepath.Join(tmp, "missing-leapmux"),
			)
			require.Error(t, err)
			assert.Contains(t, output, "error: UID "+uid+" cannot write "+filepath.Join(home, tc.failed)+".")
			assert.Contains(t, output, "Make UID "+uid+" the owner of "+filepath.Join(home, tc.root)+" and everything in it")
		})
	}
}

func TestDockerSwitchScriptRunsTheCommandUnchangedWithoutIDs(t *testing.T) {
	skipAsRoot(t)
	tmp := t.TempDir()
	capturePath := filepath.Join(tmp, "args.txt")

	output, err := runDockerScript(t, "leapmux-switch", []string{captureArgsExecutable(t, tmp), "first", "second word"},
		"LEAPMUX_CAPTURE="+capturePath,
		"LEAPMUX_UID=",
		"LEAPMUX_GID=",
	)
	require.NoError(t, err, output)
	args, err := os.ReadFile(capturePath)
	require.NoError(t, err)
	assert.Equal(t, "first\nsecond word\n", string(args))
	assert.NotContains(t, output, "warning:")
}

func TestDockerSwitchScriptRejectsAMissingCommand(t *testing.T) {
	output, err := runDockerScript(t, "leapmux-switch", nil)
	require.Error(t, err)
	assert.Contains(t, output, "error: no command to run")
}

// The script validates both IDs before it acts on them, so this test runs
// safely as root too.
func TestDockerSwitchScriptRejectsInvalidAccountIDs(t *testing.T) {
	const uidRange = "LEAPMUX_UID must be a decimal number from 1 to 4294967294"
	const gidRange = "LEAPMUX_GID must be a decimal number from 0 to 4294967294"
	for _, tc := range []struct {
		name, variable, value, message string
	}{
		{"root UID", "LEAPMUX_UID", "0", "LEAPMUX_UID must not be 0"},
		{"account name as UID", "LEAPMUX_UID", "leapmux", uidRange},
		{"negative UID", "LEAPMUX_UID", "-1", uidRange},
		{"UID with a leading zero", "LEAPMUX_UID", "01000", uidRange},
		{"UID with a sign", "LEAPMUX_UID", "+1000", uidRange},
		{"UID with a space", "LEAPMUX_UID", "1000 ", uidRange},
		{"UID of (uid_t)-1", "LEAPMUX_UID", "4294967295", uidRange},
		{"UID longer than ten digits", "LEAPMUX_UID", "100000000000", uidRange},
		{"group name as GID", "LEAPMUX_GID", "staff", gidRange},
		{"GID with a leading zero", "LEAPMUX_GID", "020", gidRange},
		{"GID of (gid_t)-1", "LEAPMUX_GID", "4294967295", gidRange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			capturePath := filepath.Join(tmp, "args.txt")
			output, err := runDockerScript(t, "leapmux-switch", []string{captureArgsExecutable(t, tmp)},
				"LEAPMUX_CAPTURE="+capturePath,
				tc.variable+"="+tc.value,
			)
			require.Error(t, err)
			assert.Contains(t, output, tc.message)
			assert.NoFileExists(t, capturePath, "the command must not run")
		})
	}
}

func TestDockerSwitchScriptRefusesAccountChangeWithoutRoot(t *testing.T) {
	skipAsRoot(t)
	uid, gid := os.Getuid(), os.Getgid()
	cases := []struct{ name, variable, value string }{
		{"another UID", "LEAPMUX_UID", strconv.Itoa(uid + 1)},
		{"another GID", "LEAPMUX_GID", strconv.Itoa(gid + 1)},
	}
	// GID 0 passes the validation, so only the account check can refuse it.
	if gid != 0 {
		cases = append(cases, struct{ name, variable, value string }{"GID 0", "LEAPMUX_GID", "0"})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			capturePath := filepath.Join(tmp, "args.txt")
			output, err := runDockerScript(t, "leapmux-switch", []string{captureArgsExecutable(t, tmp)},
				"LEAPMUX_CAPTURE="+capturePath,
				tc.variable+"="+tc.value,
			)
			require.Error(t, err)
			assert.Contains(t, output, "LEAPMUX_UID and LEAPMUX_GID can change the IDs only when the container starts as root")
			assert.Contains(t, output, "This container runs as UID "+strconv.Itoa(uid)+" and GID "+strconv.Itoa(gid))
			assert.NoFileExists(t, capturePath, "the command must not run")
		})
	}
}

func TestDockerSwitchScriptAcceptsTheCurrentAccountIDs(t *testing.T) {
	skipAsRoot(t)
	tmp := t.TempDir()
	capturePath := filepath.Join(tmp, "args.txt")

	output, err := runDockerScript(t, "leapmux-switch", []string{captureArgsExecutable(t, tmp), "ran"},
		"LEAPMUX_CAPTURE="+capturePath,
		"LEAPMUX_UID="+strconv.Itoa(os.Getuid()),
		"LEAPMUX_GID="+strconv.Itoa(os.Getgid()),
	)
	require.NoError(t, err, output)
	args, err := os.ReadFile(capturePath)
	require.NoError(t, err)
	assert.Equal(t, "ran\n", string(args))
}

// skipAsRoot skips a test that runs leapmux-switch with valid IDs, or that
// needs a directory that its account cannot write. As root, the switch would
// give those IDs to an account of this machine.
func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("as root, the startup scripts change the account files of this machine")
	}
}

// readOnlyDirectory creates a directory that its owner can enter but not
// write, and makes it writable again for the cleanup of t.TempDir.
func readOnlyDirectory(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.Mkdir(path, 0o500))
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
}

// runDockerScript runs one of the image's scripts with /bin/sh, the given
// arguments, and the test's environment plus env.
func runDockerScript(t *testing.T, name string, args []string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{dockerScriptPath(t, name)}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// captureArgsExecutable writes a stand-in for a command that saves its
// arguments, one per line, to $LEAPMUX_CAPTURE.
func captureArgsExecutable(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "leapmux")
	testutil.WriteExecutable(t, path, `#!/bin/sh
printf '%s\n' "$@" > "$LEAPMUX_CAPTURE"
`)
	return path
}

func dockerScriptPath(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "docker", "rootfs", "usr", "local", "bin", name)
}
