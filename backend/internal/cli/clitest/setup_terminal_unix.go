//go:build !windows

package clitest

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// SetupTerminal supplies a terminal and a fixture account eligible for the
// setup invitation. Run drains the terminal while the command writes to it.
type SetupTerminal struct {
	Terminal *os.File
	Context  context.Context
	Host     *devtools.Host
	master   *os.File
	read     *bufio.Reader
}

func NewSetupTerminal(t *testing.T) SetupTerminal {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	exe := filepath.Join(home, "cli")
	testutil.WriteExecutable(t, exe, "#!/bin/sh\nexit 1\n")
	bin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0700))
	h := devtools.New(devtools.Config{CommandSource: exe, Account: func(context.Context) (devtools.Account, error) {
		return devtoolstest.WithDefaultDataRoot(devtools.Account{ID: "test", Name: "fixture", Home: home, LocalData: home, InstallationID: "test"}), nil
	}, Shells: func() shelldiscovery.Inventory { return shelldiscovery.Inventory{} }, Getenv: func(k string) string {
		if k == "PATH" {
			return bin
		}
		return ""
	}})
	cli.ClearNonInteractiveEnv(t)
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = slave.Close(); _ = master.Close() })
	return SetupTerminal{slave, cli.WithLocalSetupHost(t.Context(), h), h, master, bufio.NewReader(master)}
}
func (f SetupTerminal) Run(t *testing.T, run func() int) (int, string) {
	t.Helper()
	marker := uuid.NewString()
	type output struct {
		text string
		err  error
	}
	done := make(chan output, 1)
	go func() {
		var lines strings.Builder
		for {
			line, err := f.read.ReadString('\n')
			if err != nil || strings.TrimSpace(line) == marker {
				done <- output{lines.String(), err}
				return
			}
			lines.WriteString(line)
		}
	}()
	code := run()
	_, err := fmt.Fprintf(f.Terminal, "\n%s\n", marker)
	require.NoError(t, err)
	result := <-done
	require.NoError(t, result.err)
	return code, result.text
}

// Enter sends input through the terminal driver before the command starts.
func (f SetupTerminal) Enter(t *testing.T, lines string) {
	t.Helper()
	_, err := f.master.WriteString(lines)
	require.NoError(t, err)
}
