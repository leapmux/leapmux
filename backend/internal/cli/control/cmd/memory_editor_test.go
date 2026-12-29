//go:build !windows

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
		return cli.Execute(f.Context, NewCommand(), args, f.Terminal, f.Terminal, f.Terminal)
	})
}

func TestMemoryEdit_OpensTheEditor(t *testing.T) {
	entry := portEntry()
	machine := newFakeMemory(entry)
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)

	code, text := editWith(t, f, `[ "$(cat "$file")" = "The test database needs port 5432." ] && echo "A better text." > "$file"`, "memory", "edit", "8f2k")
	require.Zero(t, code, text)
	assert.Contains(t, text, "Changed 8f2kport: Port of the test database")
	changes := machine.changes()
	require.Len(t, changes, 1)
	assert.Equal(t, "A better text.", changes[0].GetChanges()[0].GetEdit().GetFullText())
	assert.Equal(t, entryPort+"-change-3", changes[0].GetChanges()[0].GetExpectedChangeId(), "the version that the editor showed")

	code, text = editWith(t, f, "", "memory", "edit", "8f2k")
	require.Zero(t, code, text)
	assert.Contains(t, text, "The text is the same, so nothing changed.")
	code, text = editWith(t, f, `: > "$file"`, "memory", "edit", "8f2k")
	assert.Equal(t, cli.ExitUsage, code, text)
	assert.Contains(t, text, "leapmux memory delete 8f2kport")
	code, text = editWith(t, f, "exit 3", "memory", "edit", "8f2k")
	assert.Equal(t, cli.ExitFailure, code, text)
	assert.Contains(t, text, "nothing changed")
	assert.Len(t, machine.changes(), 1)

	// The file of the editor is gone, so the command shows a text that it could not save.
	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = &titleFailure{codes.InvalidArgument, "The text is too long."}
	})
	code, text = editWith(t, f, `echo "An hour of work." > "$file"`, "memory", "edit", "8f2k")
	assert.NotZero(t, code)
	assert.Contains(t, text, "An hour of work.")
	assert.Contains(t, text, "The text is too long.")
}

func TestMemoryInstructionsEdit_OpensTheEditor(t *testing.T) {
	machine := newFakeMemory()
	machine.instructions = []*leapmuxv1.MemoryInstructionsView{{Instructions: &leapmuxv1.MemoryInstructions{Level: userLevel(), Text: "Answer in English."}, Revision: 1, ChangeId: "instructions-1"}}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	code, text := editWith(t, f, `echo "Be short." >> "$file"`, "memory", "instructions", "edit", "user")
	require.Zero(t, code, text)
	edits := called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)
	require.Len(t, edits, 1)
	assert.Equal(t, "Answer in English.\nBe short.", edits[0].GetText())
	assert.Equal(t, "instructions-1", edits[0].GetExpectedChangeId())

	machine.set(func() {
		machine.failure[leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure] = &titleFailure{codes.Unavailable, "The Hub is away."}
	})
	code, text = editWith(t, f, `echo "An hour of work." > "$file"`, "memory", "instructions", "edit", "user")
	assert.NotZero(t, code)
	assert.Contains(t, text, "An hour of work.")
}

// expireInTheEditor ends the deadline of the calls while the editor of a command runs, so that no test
// waits for the real one. It returns the start of the script of the editor.
func expireInTheEditor(t *testing.T) string {
	t.Helper()
	dir, limit := t.TempDir(), memoryDeadline
	opened, expired := filepath.Join(dir, "opened"), filepath.Join(dir, "expired")
	t.Cleanup(func() { memoryDeadline = limit })
	memoryDeadline = func(parent context.Context) (context.Context, context.CancelFunc) {
		memoryDeadline = limit // Only the deadline from before the editor ends early.
		ctx, cancel := context.WithCancelCause(parent)
		go func() {
			for ctx.Err() == nil {
				if _, err := os.Stat(opened); err == nil {
					cancel(context.DeadlineExceeded)
					assert.NoError(t, os.WriteFile(expired, nil, 0o600))
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
		return ctx, func() { cancel(nil) }
	}
	return fmt.Sprintf(": > '%s'\nwhile [ ! -e '%s' ]; do sleep 0.01; done\n", opened, expired)
}

// A user can write for an hour, and no call runs meanwhile.
func TestMemoryAndRole_TheTimeInTheEditorDoesNotCount(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.roles = testRoles()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	for _, tc := range []struct {
		args  []string
		saved func() string
	}{
		{[]string{"memory", "edit", "8f2k"}, func() string { return machine.changes()[0].GetChanges()[0].GetEdit().GetFullText() }},
		{[]string{"memory", "instructions", "edit", "user"}, func() string {
			return called[*leapmuxv1.SetMemoryInstructionsRequest](machine, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure)[0].GetText()
		}},
		{[]string{"role", "edit", "rev1"}, func() string { return savedRoles(machine)[0].GetRole().GetInstructions() }},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			f := clitest.NewSetupTerminal(t)
			code, text := editWith(t, f, expireInTheEditor(t)+`echo "An hour of work." > "$file"`, tc.args...)
			require.Zero(t, code, text)
			assert.Equal(t, "An hour of work.", tc.saved())
		})
	}
}

// Without a limit for the editor, only the user ends the command.
func TestMemoryEdit_AnInterruptEndsTheEditor(t *testing.T) {
	machine := newFakeMemory(portEntry())
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	ctx, interrupt := context.WithCancel(f.Context)
	defer interrupt()
	f.Context = ctx
	opened := filepath.Join(t.TempDir(), "opened")
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(opened); err == nil {
				interrupt()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	code, text := editWith(t, f, fmt.Sprintf(": > '%s'\nexec sleep 60", opened), "memory", "edit", "8f2k")
	assert.NotZero(t, code, text)
	assert.Empty(t, machine.changes())
}

// The user must not start a machine first, only to learn then that no editor is set.
func TestMemoryAndRole_WithoutAnEditorFailBeforeTheConnection(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.roles = testRoles()
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	f := clitest.NewSetupTerminal(t)
	t.Setenv("VISUAL", " ")
	t.Setenv("EDITOR", "")
	for _, args := range [][]string{{"memory", "edit", "8f2k"}, {"memory", "instructions", "edit", "user"}, {"role", "edit", "rev1"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, text := f.Run(t, func() int {
				return cli.Execute(f.Context, NewCommand(), args, f.Terminal, f.Terminal, f.Terminal)
			})
			assert.Equal(t, cli.ExitUsage, code, text)
			assert.Contains(t, text, "no editor is set")
			assert.Contains(t, text, "set $VISUAL or $EDITOR, or give the text with --file <path>")
			assert.Zero(t, harness.channelOpens(), "the command reaches no machine")
		})
	}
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
	assert.Equal(t, "gpt-5.5", savedRoles(machine)[0].GetRole().GetAgents()[0].GetModel())
}
