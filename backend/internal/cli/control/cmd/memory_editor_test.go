//go:build !windows

package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// editWith runs a command in a terminal, with an editor that is a script of `sh`.
func editWith(t *testing.T, f clitest.SetupTerminal, script string, args ...string) (int, string) {
	t.Helper()
	// The folder has a space, and the value has an argument, as "code --wait" has.
	dir := filepath.Join(t.TempDir(), "my editor")
	require.NoError(t, os.Mkdir(dir, 0o700))
	testutil.WriteExecutable(t, filepath.Join(dir, "edit"), "#!/bin/sh\n[ \"$1\" = --wait ] || exit 9\nfile=$2\n"+script+"\n")
	t.Setenv("VISUAL", "'"+filepath.Join(dir, "edit")+"' --wait")
	return f.Run(t, func() int {
		return cli.Execute(f.Context, NewCommand(), append([]string{"memory"}, args...), f.Terminal, f.Terminal, f.Terminal)
	})
}

func TestMemoryEdit_OpensTheEditor(t *testing.T) {
	entry := portEntry()
	machine := newFakeMemory(entry)
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)

	code, text := editWith(t, f, `[ "$(cat "$file")" = "The test database needs port 5432." ] && echo "A better text." > "$file"`, "edit", "8f2k")
	require.Zero(t, code, text)
	assert.Contains(t, text, "Changed 8f2kport: Port of the test database")
	changes := machine.changes()
	require.Len(t, changes, 1)
	assert.Equal(t, "A better text.", changes[0].GetChanges()[0].GetEdit().GetFullText())
	assert.Equal(t, entryPort+"-change-3", changes[0].GetChanges()[0].GetExpectedChangeId(), "the version that the editor showed")

	code, text = editWith(t, f, "", "edit", "8f2k")
	require.Zero(t, code, text)
	assert.Contains(t, text, "The text is the same, so nothing changed.")
	code, text = editWith(t, f, `: > "$file"`, "edit", "8f2k")
	assert.Equal(t, cli.ExitUsage, code, text)
	assert.Contains(t, text, "leapmux memory delete 8f2kport")
	code, text = editWith(t, f, "exit 3", "edit", "8f2k")
	assert.Equal(t, cli.ExitFailure, code, text)
	assert.Contains(t, text, "nothing changed")
	assert.Len(t, machine.changes(), 1)

	// The file of the editor is gone, so the command shows a text that it could not save.
	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = &titleFailure{codes.InvalidArgument, "The text is too long."}
	})
	code, text = editWith(t, f, `echo "An hour of work." > "$file"`, "edit", "8f2k")
	assert.NotZero(t, code)
	assert.Contains(t, text, "An hour of work.")
	assert.Contains(t, text, "The text is too long.")
}

func TestMemoryInstructionsEdit_OpensTheEditor(t *testing.T) {
	machine := newFakeMemory()
	machine.instructions = []*leapmuxv1.MemoryInstructionsView{{Instructions: &leapmuxv1.MemoryInstructions{Level: userLevel(), Text: "Answer in English."}, Revision: 1, ChangeId: "instructions-1"}}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	code, text := editWith(t, f, `echo "Be short." >> "$file"`, "instructions", "edit", "user")
	require.Zero(t, code, text)
	edits := called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)
	require.Len(t, edits, 1)
	assert.Equal(t, "Answer in English.\nBe short.", edits[0].GetText())
	assert.Equal(t, "instructions-1", edits[0].GetExpectedChangeId())

	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure] = &titleFailure{codes.Unavailable, "The Hub is away."}
	})
	code, text = editWith(t, f, `echo "An hour of work." > "$file"`, "instructions", "edit", "user")
	assert.NotZero(t, code)
	assert.Contains(t, text, "An hour of work.")
}

func TestMemoryEdit_WithoutAnEditor(t *testing.T) {
	startMemory(t, map[string]*fakeMemory{"worker-A": newFakeMemory(portEntry())}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	code, text := f.Run(t, func() int {
		return cli.Execute(f.Context, NewCommand(), []string{"memory", "edit", "8f2k"}, f.Terminal, f.Terminal, f.Terminal)
	})
	assert.Equal(t, cli.ExitUsage, code, text)
	assert.Contains(t, text, "set $VISUAL or $EDITOR")
}

// An agent has no terminal. A command that waits for an editor would hang it.
func TestMemoryEdit_WithoutATextAndATerminalFailsAtOnce(t *testing.T) {
	machine := newFakeMemory(portEntry())
	startMemoryTab(t, machine)
	t.Setenv("VISUAL", "sleep 60 #")
	start := time.Now()
	for _, args := range [][]string{{"edit", "8f2k"}, {"instructions", "edit", "user"}} {
		f := runControl(t, append([]string{"memory"}, args...)...).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "missing [text]")
	}
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Zero(t, machine.countCalls())
}

func TestRoleEdit_OpensTheEditor(t *testing.T) {
	machine := newFakeMemory()
	machine.roles = testRoles()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	t.Setenv("VISUAL", "echo 'Read the tests too.' >>")
	code, text := f.Run(t, func() int {
		return cli.Execute(f.Context, NewCommand(), []string{"role", "edit", "rev1"}, f.Terminal, f.Terminal, f.Terminal)
	})
	require.Zero(t, code, text)
	require.Len(t, savedRoles(machine), 1)
	assert.Equal(t, "Look for races.\nRead the tests too.", savedRoles(machine)[0].GetRole().GetInstructions())
	assert.Equal(t, "gpt-5.5", savedRoles(machine)[0].GetRole().GetModel())
}
