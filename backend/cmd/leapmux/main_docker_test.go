//go:build linux || darwin

// Test the portable shell logic of the image's startup scripts with /bin/sh
// on Linux and macOS. The image lifecycle tests (scripts/test-docker.mjs)
// exercise s6, environment restoration, and the switch from root to the
// leapmux account.

package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerStartupScriptSoloMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, home, suffix string }{
		{"a home directory", "home", ""},
		{"a home directory with a trailing slash", "home", "/"},
		// Each path that the script builds from HOME must stay one argument.
		{"a home directory with a space", "home dir", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), tc.home)
			command := newCapturedCommand(t)

			output, err := runDockerScript(t, "leapmux-start", nil,
				"HOME="+home+tc.suffix,
				"XDG_DATA_HOME=",
				"LEAPMUX_MODE=solo",
				"LEAPMUX_BIN="+command.path,
				command.env(),
			)
			require.NoError(t, err, output)

			// The daemon reads its default configuration file by itself.
			assert.Equal(t, "daemon\nsolo\nrun\n", command.args())
			assert.DirExists(t, filepath.Join(home, ".local", "share", "leapmux"))
			assert.NoDirExists(t, filepath.Join(home, ".config"))
		})
	}
}

// The data root follows XDG_DATA_HOME as the daemon does: an absolute path
// moves it, and a relative path does not.
func TestDockerStartupScriptFollowsXDGDataHome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, xdg, want string }{
		{"an absolute path", "xdg", filepath.Join("xdg", "leapmux")},
		{"an absolute path with a trailing slash", "xdg/", filepath.Join("xdg", "leapmux")},
		{"a relative path", "relative", filepath.Join("home", ".local", "share", "leapmux")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			xdg := tc.xdg
			if xdg != "relative" {
				xdg = filepath.Join(tmp, xdg)
				if tc.xdg[len(tc.xdg)-1] == '/' {
					xdg += "/"
				}
			}
			command := newCapturedCommand(t)

			output, err := runDockerScript(t, "leapmux-start", nil,
				"HOME="+filepath.Join(tmp, "home"),
				"XDG_DATA_HOME="+xdg,
				"LEAPMUX_MODE=hub",
				"LEAPMUX_BIN="+command.path,
				command.env(),
			)
			require.NoError(t, err, output)
			assert.DirExists(t, filepath.Join(tmp, tc.want))
			assert.Equal(t, "daemon\nhub\nrun\n", command.args())
		})
	}
}

func TestDockerStartupScriptRejectsInvalidModeBeforeCreatingFiles(t *testing.T) {
	t.Parallel()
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
func TestDockerStartupScriptExplainsAnUnwritableDataRoot(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	uid := strconv.Itoa(os.Getuid())
	for _, tc := range []struct {
		name string
		// prepare makes one directory of home read-only.
		prepare func(t *testing.T, home string)
	}{
		{
			name: "a data root that the account cannot create",
			prepare: func(t *testing.T, home string) {
				require.NoError(t, os.Mkdir(home, 0o700))
				readOnlyDirectory(t, filepath.Join(home, ".local"))
			},
		},
		{
			// A mounted directory exists already, so mkdir succeeds on it.
			name: "an existing data root that the account cannot write",
			prepare: func(t *testing.T, home string) {
				require.NoError(t, os.MkdirAll(filepath.Join(home, ".local", "share"), 0o700))
				readOnlyDirectory(t, filepath.Join(home, ".local", "share", "leapmux"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			home := filepath.Join(tmp, "home")
			tc.prepare(t, home)
			command := newCapturedCommand(t)

			output, err := runDockerScript(t, "leapmux-start", nil,
				"HOME="+home,
				"XDG_DATA_HOME=",
				"LEAPMUX_MODE=hub",
				"LEAPMUX_BIN="+command.path,
				command.env(),
			)
			require.Error(t, err)
			assert.Contains(t, output, "error: UID "+uid+" cannot write "+filepath.Join(home, ".local", "share", "leapmux")+". Make UID "+uid+" the owner of it and of each directory in it")
			command.assertNotRun()
		})
	}
}

// Docker gives a UID without an account the home directory /, where the
// account cannot create the data root. The error states that cause, not an
// owner.
func TestDockerStartupScriptExplainsTheHomeDirectoryOfAUIDWithoutAnAccount(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	uid := strconv.Itoa(os.Getuid())
	command := newCapturedCommand(t)

	output, err := runDockerScript(t, "leapmux-start", nil,
		"HOME=/",
		"XDG_DATA_HOME=",
		"LEAPMUX_MODE=hub",
		"LEAPMUX_BIN="+command.path,
		command.env(),
	)
	require.Error(t, err)
	assert.Contains(t, output, "error: UID "+uid+" cannot write /.local/share/leapmux. Its home directory is /, as Docker sets it for a UID without an account in this container.")
	assert.NotContains(t, output, "the owner of")
	command.assertNotRun()
}

func TestDockerSwitchScriptRunsTheCommandUnchangedWithoutIDs(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	command := newCapturedCommand(t)

	output, err := runDockerScript(t, "leapmux-switch", []string{command.path, "first", "second word"},
		command.env(),
		"LEAPMUX_UID=",
		"LEAPMUX_GID=",
	)
	require.NoError(t, err, output)
	assert.Equal(t, "first\nsecond word\n", command.args())
	assert.NotContains(t, output, "warning:")
}

func TestDockerSwitchScriptRejectsAMissingCommand(t *testing.T) {
	t.Parallel()
	output, err := runDockerScript(t, "leapmux-switch", nil)
	require.Error(t, err)
	assert.Contains(t, output, "error: no command to run")
}

// The script validates both IDs before it acts on them, so this test runs
// safely as root too.
func TestDockerSwitchScriptRejectsInvalidAccountIDs(t *testing.T) {
	t.Parallel()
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
			command := newCapturedCommand(t)
			output, err := runDockerScript(t, "leapmux-switch", []string{command.path},
				command.env(),
				tc.variable+"="+tc.value,
			)
			require.Error(t, err)
			assert.Contains(t, output, tc.message)
			command.assertNotRun()
		})
	}
}

func TestDockerSwitchScriptRefusesAccountChangeWithoutRoot(t *testing.T) {
	t.Parallel()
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
			command := newCapturedCommand(t)
			output, err := runDockerScript(t, "leapmux-switch", []string{command.path},
				command.env(),
				tc.variable+"="+tc.value,
			)
			require.Error(t, err)
			assert.Contains(t, output, "LEAPMUX_UID and LEAPMUX_GID can change the IDs only when the container starts as root")
			assert.Contains(t, output, "This container runs as UID "+strconv.Itoa(uid)+" and GID "+strconv.Itoa(gid))
			command.assertNotRun()
		})
	}
}

func TestDockerSwitchScriptAcceptsTheCurrentAccountIDs(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	command := newCapturedCommand(t)

	output, err := runDockerScript(t, "leapmux-switch", []string{command.path, "ran"},
		command.env(),
		"LEAPMUX_UID="+strconv.Itoa(os.Getuid()),
		"LEAPMUX_GID="+strconv.Itoa(os.Getgid()),
	)
	require.NoError(t, err, output)
	assert.Equal(t, "ran\n", command.args())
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

// capturedCommand is a stand-in for a command, which saves its arguments, one
// per line, to the file that $LEAPMUX_CAPTURE gives.
type capturedCommand struct {
	t *testing.T
	// path is the executable, and out is the file of the arguments.
	path, out string
}

func newCapturedCommand(t *testing.T) capturedCommand {
	t.Helper()
	dir := t.TempDir()
	command := capturedCommand{t: t, path: filepath.Join(dir, "leapmux"), out: filepath.Join(dir, "args.txt")}
	testutil.WriteExecutable(t, command.path, `#!/bin/sh
printf '%s\n' "$@" > "$LEAPMUX_CAPTURE"
`)
	return command
}

// env returns the environment entry that tells the command where to save its
// arguments.
func (c capturedCommand) env() string {
	return "LEAPMUX_CAPTURE=" + c.out
}

// args returns the arguments that the command saved.
func (c capturedCommand) args() string {
	c.t.Helper()
	args, err := os.ReadFile(c.out)
	require.NoError(c.t, err)
	return string(args)
}

// assertNotRun asserts that the command did not run.
func (c capturedCommand) assertNotRun() {
	c.t.Helper()
	assert.NoFileExists(c.t, c.out, "the command must not run")
}

// dockerScriptsDir is the image's script directory. go test starts this
// process in the package directory, and a parallel test can later change the
// working directory to the home directory. Reading it again would build
// /docker/rootfs/... and the script would be missing. The compiled file path
// is not a substitute: the test binary trims it to the module path.
var dockerScriptsDir = func() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return filepath.Join(wd, "..", "..", "..", "docker", "rootfs", "usr", "local", "bin")
}()

func dockerScriptPath(t *testing.T, name string) string {
	t.Helper()
	require.NotEmpty(t, dockerScriptsDir, "locate the image scripts")
	testutil.TrackRepoInput(t, "docker")
	return filepath.Join(dockerScriptsDir, name)
}

func TestDockerStartupScriptWorkerMarker(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"worker", "hub", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			script := filepath.Join(dir, "inspect")
			testutil.WriteExecutable(t, script, "#!/bin/sh\nprintf '%s %s %s' \"$*\" \"$(id -u)\" \"${LEAPMUX_CONTAINER_WORKER:-absent}\"\n")
			output, err := runDockerScript(t, "leapmux-start", nil, "LEAPMUX_BIN="+script, "LEAPMUX_MODE="+mode, "HOME="+dir, "XDG_DATA_HOME=", "XDG_STATE_HOME=", "LEAPMUX_CONTAINER_WORKER=")
			require.NoError(t, err, output)
			marker := "absent"
			if mode == "worker" {
				marker = "1"
			}
			assert.Contains(t, output, "daemon "+mode+" run "+strconv.Itoa(os.Getuid())+" "+marker)
		})
	}
}

func TestDockerStartupScriptForwardsWorkerShutdown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stub := filepath.Join(dir, "leapmux")
	testutil.WriteExecutable(t, stub, `#!/bin/sh
trap 'kill "$child" 2>/dev/null; printf "stopped\n"; exit 0' TERM
printf 'ready %s %s\n' "$$" "$LEAPMUX_CONTAINER_WORKER"
# Block in wait, not read. With stdin held open on a pipe, bash 3.2
# (macOS /bin/sh) retries the read after EINTR and never runs this trap.
sleep 3600 &
child=$!
wait "$child"
`)
	cmd := exec.CommandContext(testutil.WallClockContext(t), "/bin/sh", dockerScriptPath(t, "leapmux-start"))
	cmd.Env = append(os.Environ(), "LEAPMUX_BIN="+stub, "LEAPMUX_MODE=worker", "HOME="+dir, "XDG_DATA_HOME=", "XDG_STATE_HOME=", "LEAPMUX_CONTAINER_WORKER=")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer func() { _ = stdin.Close() }()
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	scan := bufio.NewScanner(out)
	require.True(t, scan.Scan(), scan.Err())
	require.Equal(t, "ready "+strconv.Itoa(cmd.Process.Pid)+" 1", scan.Text())
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	require.True(t, scan.Scan(), scan.Err())
	assert.Equal(t, "stopped", scan.Text())
	require.NoError(t, cmd.Wait())
}
