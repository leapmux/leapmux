package browsertest_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/browser/browsertest"
)

const executableChildEnv = "LEAPMUX_TEST_BROWSER_EXECUTABLE_CHILD"

func TestHelperProcessBrowserExecutable(t *testing.T) {
	if os.Getenv(executableChildEnv) != "1" {
		return
	}
	exe := browsertest.Executable(t)
	_, _ = os.Stdout.WriteString("browser-executable=" + exe + "\n")
}

func runExecutableHelper(t *testing.T, exeEnv, requireEnv string, extraArgs ...string) (string, error) {
	t.Helper()
	args := append([]string{"-test.run=^TestHelperProcessBrowserExecutable$", "-test.v"}, extraArgs...)
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(),
		executableChildEnv+"=1",
		browsertest.ExecutableVariable+"="+exeEnv,
		browsertest.RequireVariable+"="+requireEnv,
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestExecutableRespectsShortModeAndRequireFlag(t *testing.T) {
	t.Parallel()

	t.Run("skips in -short mode when not explicitly required even if executable env is set", func(t *testing.T) {
		t.Parallel()
		out, err := runExecutableHelper(t, "/fake/chrome", "", "-test.short")
		require.NoError(t, err, out)
		assert.Contains(t, out, "--- SKIP: TestHelperProcessBrowserExecutable")
		assert.Contains(t, out, "skipping real-browser integration test in -short mode")
		assert.NotContains(t, out, "browser-executable=")
	})

	t.Run("returns explicit executable in -short mode when LEAPMUX_TEST_REQUIRE_BROWSER=1", func(t *testing.T) {
		t.Parallel()
		out, err := runExecutableHelper(t, "/fake/chrome", "1", "-test.short")
		require.NoError(t, err, out)
		assert.Contains(t, out, "--- PASS: TestHelperProcessBrowserExecutable")
		assert.Contains(t, out, "browser-executable=/fake/chrome")
	})

	t.Run("returns explicit executable in normal mode", func(t *testing.T) {
		t.Parallel()
		out, err := runExecutableHelper(t, "/fake/chrome", "")
		require.NoError(t, err, out)
		assert.Contains(t, out, "--- PASS: TestHelperProcessBrowserExecutable")
		assert.Contains(t, out, "browser-executable=/fake/chrome")
	})

	t.Run("skips in normal mode when neither env variable is set", func(t *testing.T) {
		t.Parallel()
		out, err := runExecutableHelper(t, "", "")
		require.NoError(t, err, out)
		assert.Contains(t, out, "--- SKIP: TestHelperProcessBrowserExecutable")
		assert.Contains(t, out, browsertest.ExecutableVariable)
		assert.NotContains(t, out, "browser-executable=")
	})
}
