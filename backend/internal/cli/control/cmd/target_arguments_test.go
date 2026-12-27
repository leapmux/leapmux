package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
)

func TestRejectBlankTargets_PositionalAndScopeFlagsBeforeDialing(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantMsg string
	}{
		{
			name:    "blank tile-a",
			args:    []string{"tile", "swap", "", "tile-b-id"},
			wantMsg: "the tile-a is empty",
		},
		{
			name:    "whitespace tile-a",
			args:    []string{"tile", "swap", " \t ", "tile-b-id"},
			wantMsg: "the tile-a is empty",
		},
		{
			name:    "blank tile-b",
			args:    []string{"tile", "swap", "tile-a-id", ""},
			wantMsg: "the tile-b is empty",
		},
		{
			name:    "whitespace tile-b",
			args:    []string{"tile", "swap", "tile-a-id", "  "},
			wantMsg: "the tile-b is empty",
		},
		{
			name:    "blank window on move",
			args:    []string{"window", "move", "", "--x", "10"},
			wantMsg: "the window is empty",
		},
		{
			name:    "whitespace window on resize",
			args:    []string{"window", "resize", " \t ", "--width", "200"},
			wantMsg: "the window is empty",
		},
		{
			name:    "blank window on set-opacity",
			args:    []string{"window", "set-opacity", "", "0.5"},
			wantMsg: "the window is empty",
		},
		{
			name:    "blank window on close",
			args:    []string{"window", "close", ""},
			wantMsg: "the window is empty",
		},
		{
			name:    "whitespace section on move",
			args:    []string{"section", "move", "  ", "--first"},
			wantMsg: "the section is empty",
		},
		{
			name:    "blank --parent flag",
			args:    []string{"agent", "list", "--parent", ""},
			wantMsg: "--parent is empty",
		},
		{
			name:    "whitespace --parent flag",
			args:    []string{"agent", "list", "--parent", " \t "},
			wantMsg: "--parent is empty",
		},
		{
			name:    "blank --section flag on workspace move",
			args:    []string{"workspace", "move", "ws-1", "--section", ""},
			wantMsg: "--section is empty",
		},
		{
			name:    "whitespace --section flag on workspace unarchive",
			args:    []string{"workspace", "unarchive", "ws-1", "--section", "  "},
			wantMsg: "--section is empty",
		},
		{
			name:    "blank --ssh flag on worker exec",
			args:    []string{"worker", "exec", "--ssh", "", "--", "uname"},
			wantMsg: "--ssh is empty",
		},
		{
			name:    "blank agent after -- on interrupt",
			args:    []string{"agent", "interrupt", "--", ""},
			wantMsg: "the agent is empty",
		},
		{
			name:    "whitespace agent after -- on interrupt",
			args:    []string{"agent", "interrupt", "agent-1", "--", " \t "},
			wantMsg: "the agent is empty",
		},
		{
			name:    "blank workspace after -- on rename",
			args:    []string{"workspace", "rename", "--", "", "title"},
			wantMsg: "the workspace is empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := &recordingHub{}
			startSpawnIPC(t, hub, nil)
			// The flag stands first, because "--" ends the flags of some cases.
			f := runControlText(t, append([]string{"--json"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.wantMsg)
			assert.Empty(t, hub.called(), "blank target must fail locally before any RPC")
		})
	}

	t.Run("ignores blank post-dash arguments when validating positional targets", func(t *testing.T) {
		execCmd, _, err := NewCommand().Find([]string{"worker", "exec"})
		require.NoError(t, err)
		require.NoError(t, execCmd.ParseFlags([]string{"--ssh", "build", "--", " "}))
		require.NoError(t, execCmd.ValidateArgs(execCmd.Flags().Args()))

		wrapped := cli.NewLeaf(cli.Leaf{
			Use:   "run [worker] -- <arg>",
			Short: "Run a test command",
			Run:   func(*cli.Invocation) (any, error) { return nil, nil },
		})
		wrapped.Args = func(*cobra.Command, []string) error { return nil }
		configureControlTree(wrapped)
		require.NoError(t, wrapped.ParseFlags([]string{"--", " "}))
		require.NoError(t, wrapped.ValidateArgs(wrapped.Flags().Args()))
	})
}

func TestScopeTargetFlags_UnifiedCompletionRegistration(t *testing.T) {
	root := NewCommand()
	for _, tc := range []struct {
		path []string
		flag string
	}{
		{path: []string{"tab", "list"}, flag: "workspace"},
		{path: []string{"agent", "list"}, flag: "worker"},
		{path: []string{"tab", "move"}, flag: "tile"},
		{path: []string{"agent", "list"}, flag: "parent"},
		{path: []string{"workspace", "move"}, flag: "section"},
	} {
		cmd, _, err := root.Find(tc.path)
		require.NoError(t, err, "path=%v", tc.path)
		_, ok := cmd.GetFlagCompletionFunc(tc.flag)
		assert.True(t, ok, "path=%v missing completion for --%s", tc.path, tc.flag)
	}
}
