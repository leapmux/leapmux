//go:build unix

package shellwrap

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildShellWrappedCommandStartsANewSession(t *testing.T) {
	for _, loginShell := range []bool{true, false} {
		t.Run("loginShell="+strconv.FormatBool(loginShell), func(t *testing.T) {
			cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
				Shell:      "/bin/bash",
				LoginShell: loginShell,
				Launch:     Spec{Program: "claude"},
				WorkingDir: t.TempDir(),
			})
			require.NotNil(t, cmd.SysProcAttr, "LoginShell=%v: SysProcAttr must be set", loginShell)
			assert.True(t, cmd.SysProcAttr.Setsid, "LoginShell=%v: child must start in a new session", loginShell)
		})
	}
}

func TestBuildShellWrappedCommandTcshLoginUsesIc(t *testing.T) {
	cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell:      "/bin/tcsh",
		LoginShell: true,
		Launch:     Spec{Program: "claude"},
		WorkingDir: t.TempDir(),
	})
	require.GreaterOrEqual(t, len(cmd.Args), 2)
	assert.Equal(t, "-ic", cmd.Args[1], "tcsh rejects -l combined with -c")
}
