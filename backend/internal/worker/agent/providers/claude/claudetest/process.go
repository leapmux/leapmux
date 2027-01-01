package claudetest

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// mockProcessEnv selects the mock process that a run of the test binary stands in for.
const mockProcessEnv = "LEAPMUX_CLAUDETEST_PROCESS"

// mockProcessRole is a value of mockProcessEnv.
type mockProcessRole string

const (
	// echoProcess writes each byte of its stdin to its stdout.
	echoProcess mockProcessRole = "echo"
	// silentProcess reads its stdin and writes nothing.
	silentProcess mockProcessRole = "silent"
)

// init turns this run of the test binary into a mock process when mockCommand started it. An init does this, and not
// each TestMain, because a test binary without that call would run its whole test suite again in place of the mock.
func init() {
	role := mockProcessRole(os.Getenv(mockProcessEnv))
	if role == "" {
		return
	}
	os.Exit(runMockProcess(role, os.Stdin, os.Stdout, os.Stderr))
}

// runMockProcess runs until stdin closes, and returns the exit code.
func runMockProcess(role mockProcessRole, stdin io.Reader, stdout, stderr io.Writer) int {
	var output io.Writer
	switch role {
	case echoProcess:
		output = stdout
	case silentProcess:
		output = io.Discard
	default:
		_, _ = fmt.Fprintf(stderr, "unknown mock process %q\n", role)
		return 2
	}
	if _, err := io.Copy(output, stdin); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// mockCommand returns a command that runs the test binary as the mock process of role.
//
// It does not run `cat` or `sh`: on Windows both come from Git for Windows, and the start of its MSYS2 runtime can
// stall on a busy machine. The process then accepts input and answers nothing until the wait of the test ends.
func mockCommand(ctx context.Context, role mockProcessRole) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the test binary: %w", err)
	}
	cmd := exec.CommandContext(ctx, executable)
	cmd.Env = append(os.Environ(), mockProcessEnv+"="+string(role))
	return cmd, nil
}
