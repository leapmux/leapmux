package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
)

func TestRunCLIExplicitRouting(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name: "bare command prints the root help",
			// Cobra reads the test binary's own flags when SetArgs receives nil.
			args:       []string{},
			wantCode:   cli.ExitOK,
			wantStdout: rootHelpGolden,
		},
		{
			name:       "top-level help flag prints help",
			args:       []string{"--help"},
			wantCode:   cli.ExitOK,
			wantStdout: rootHelpGolden,
		},
		{
			name:       "top-level help command prints help",
			args:       []string{"help"},
			wantCode:   cli.ExitOK,
			wantStdout: rootHelpGolden,
		},
		{
			name:       "a single-dash long flag states the two-dash form",
			args:       []string{"-dev-frontend", "http://localhost:4328"},
			wantCode:   cli.ExitUsage,
			wantStderr: `hint: a long flag takes two dashes, as in "--version"`,
		},
		{
			name:       "a mode command parses with the parser of every command",
			args:       []string{"daemon", "solo", "run", "-dev-frontend", "http://localhost:4328"},
			wantCode:   cli.ExitUsage,
			wantStderr: `hint: a long flag takes two dashes, as in "--version"`,
		},
		{
			name:       "a flag before the mode command states where the flag goes",
			args:       []string{"daemon", "solo", "--dev-frontend", "http://localhost:4328"},
			wantCode:   cli.ExitUsage,
			wantStderr: `hint: a flag goes after the command that takes it, as in "leapmux daemon solo <command> [flags]"`,
		},
		{
			name:       "the version flag belongs to the root alone",
			args:       []string{"daemon", "solo", "--version"},
			wantCode:   cli.ExitUsage,
			wantStderr: "unknown flag: --version",
		},
		{
			name:       "daemon rejects --via-worker",
			args:       []string{"daemon", "solo", "run", "--via-worker", "gw-1"},
			wantCode:   cli.ExitUsage,
			wantStderr: "--via-worker",
		},
		{
			name:       "hub run resolves to the lifecycle command",
			args:       []string{"daemon", "hub", "run", "--help"},
			wantCode:   cli.ExitOK,
			wantStdout: lifecycleSummary("hub", "run") + "\n\nUsage:\n  leapmux daemon hub run [flags]\n",
		},
		{
			name:       "worker register checks its required flags before it runs",
			args:       []string{"daemon", "worker", "register", "--timeout", "1m"},
			wantCode:   cli.ExitUsage,
			wantStderr: "missing required flag --hub",
		},
		{
			name:       "recover help prints the recover usage",
			args:       []string{"recover", "--help"},
			wantCode:   cli.ExitOK,
			wantStdout: "Repair a Hub without signing in (opens its database directly).\n",
		},
		{
			name:       "a recover group alone prints its help",
			args:       []string{"recover", "db"},
			wantCode:   cli.ExitOK,
			wantStdout: "Database utilities\n\nUsage:\n  leapmux recover db <command>\n",
		},
		{
			name:       "unknown recover group is refused",
			args:       []string{"recover", "bogus"},
			wantCode:   cli.ExitUsage,
			wantStderr: `unknown command "bogus" for "leapmux recover"`,
		},
		{
			name:       "unknown recover group command is refused",
			args:       []string{"recover", "db", "bogus"},
			wantCode:   cli.ExitUsage,
			wantStderr: `unknown command "bogus" for "leapmux recover db"`,
		},
		{
			name:       "the old control prefix is gone",
			args:       []string{"control", "agent", "list"},
			wantCode:   cli.ExitUsage,
			wantStderr: `unknown command "control" for "leapmux"`,
		},
		{
			name:       "help of a nested group goes through the help command",
			args:       []string{"help", "recover", "encryption-key"},
			wantCode:   cli.ExitOK,
			wantStdout: "Manage encryption keys\n\nUsage:\n  leapmux recover encryption-key <command>\n",
		},
		{
			name:       "unknown command is rejected",
			args:       []string{"bogus"},
			wantCode:   cli.ExitUsage,
			wantStderr: `unknown command "bogus" for "leapmux"`,
		},
		{
			name:       "version command prints version",
			args:       []string{"version"},
			wantCode:   0,
			wantStdout: "test-version\n",
		},
		{
			name:       "top-level long version flag prints version",
			args:       []string{"--version"},
			wantCode:   0,
			wantStdout: "test-version\n",
		},
		{
			name:       "top-level short version flag prints version",
			args:       []string{"-v"},
			wantCode:   0,
			wantStdout: "test-version\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := runTestCLI(t, tt.args...)

			assert.Equal(t, tt.wantCode, o.code, "stderr: %s", o.stderr)
			assert.True(t, strings.HasPrefix(o.stdout, tt.wantStdout), "stdout: %s", o.stdout)
			if tt.wantStdout == "" {
				assert.Empty(t, o.stdout)
			}
			assert.Contains(t, o.stderr, tt.wantStderr)
		})
	}
}

func TestRunCLIBareModePrintsItsHelp(t *testing.T) {
	// A mode alone is a group: it prints its commands and starts nothing.
	o := runTestCLI(t, "daemon", "hub")

	assert.Equal(t, cli.ExitOK, o.code)
	assert.Empty(t, o.stderr)
	assert.Contains(t, o.stdout, "Usage:\n  leapmux daemon hub <command>\n")
}

func TestRunCLISubcommandHelpReturnsSuccess(t *testing.T) {
	// The mode group's help prints its verbs without starting anything.
	o := runTestCLI(t, "daemon", "hub", "--help")

	assert.Equal(t, 0, o.code)
	assert.Contains(t, o.stdout, "run")
	assert.Contains(t, o.stdout, "enable")
}

// TestRunCLI_TopLevelAbbreviation verifies the top-level command dispatch
// resolves unambiguous prefixes.
func TestRunCLI_TopLevelAbbreviation(t *testing.T) {
	t.Run("abbreviated daemon solo resolves its run verb", func(t *testing.T) {
		o := runTestCLI(t, "da", "sol", "run", "--help")
		assert.Equal(t, 0, o.code, o.stderr)
		assert.Contains(t, o.stdout, "Usage:\n  leapmux daemon solo run [flags]\n")
	})

	t.Run("abbreviated version dispatches", func(t *testing.T) {
		o := runTestCLI(t, "ver")
		assert.Equal(t, 0, o.code)
		assert.Equal(t, "test-version\n", o.stdout)
	})

	t.Run("abbreviated recover dispatches", func(t *testing.T) {
		dataDir := t.TempDir()
		o := runTestCLI(t, "rec", "db", "path", "--data-dir", dataDir)
		assert.Equal(t, 0, o.code, o.stderr)
		assert.Equal(t, filepath.Join(dataDir, "hub.db")+"\n", o.stdout)
	})

	t.Run("recover supports structured --json output", func(t *testing.T) {
		dataDir := t.TempDir()
		o := runTestCLI(t, "recover", "db", "path", "--data-dir", dataDir, "--json")
		assert.Equal(t, 0, o.code, o.stderr)
		var env struct {
			Data struct {
				Path string `json:"path"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &env), "stdout: %s", o.stdout)
		assert.Equal(t, filepath.Join(dataDir, "hub.db"), env.Data.Path)
	})

	t.Run("abbreviated guide dispatches", func(t *testing.T) {
		o := runTestCLI(t, "gu")
		assert.Equal(t, 0, o.code, "stderr: %s", o.stderr)
		assert.Contains(t, o.stdout, "leapmux agent")
	})

	t.Run("abbreviated daemon dev resolves its run verb", func(t *testing.T) {
		o := runTestCLI(t, "da", "d", "run", "--help")
		assert.Equal(t, 0, o.code, o.stderr)
		assert.Contains(t, o.stdout, "Usage:\n  leapmux daemon dev run [flags]\n")
	})
}

// TestRunCLI_TopLevelAmbiguity verifies that an ambiguous top-level prefix
// fails with every candidate, and that a token that matches nothing fails
// as an unknown command.
func TestRunCLI_TopLevelAmbiguity(t *testing.T) {
	t.Run("an ambiguous prefix lists the candidates", func(t *testing.T) {
		o := runTestCLI(t, "c")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, `ambiguous command "c" for "leapmux"`)
		for _, name := range []string{"commands", "completion"} {
			assert.Contains(t, o.stderr, name)
		}
	})

	t.Run("unknown command reports error", func(t *testing.T) {
		o := runTestCLI(t, "xyz")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, `unknown command "xyz" for "leapmux"`)
	})

	t.Run("an unknown flag is a usage error", func(t *testing.T) {
		o := runTestCLI(t, "-x")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, "unknown shorthand flag")
	})

	t.Run("a failure prints its envelope on stdout with --json", func(t *testing.T) {
		o := runTestCLI(t, "xyz", "--json")
		assert.Equal(t, cli.ExitUsage, o.code)
		var env struct {
			Error map[string]any `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &env), "stdout: %s", o.stdout)
		assert.Equal(t, "usage", env.Error["code"])
	})
}

// rootHelpGolden is the top-level help, byte for byte.
//
// This is the first text a new operator reads, so the column width, the
// blank lines and the order of the rows are pinned here, independently of
// the renderer that prints them.
const rootHelpGolden = "LeapMux runs coding agents and terminals on your machines and shows them in\n" +
	"your browser.\n" +
	"\n" +
	"Start a local instance with \"leapmux up\" (or \"leapmux daemon solo start\").\n" +
	"Drive workspaces, agents, terminals, files, and layouts directly with\n" +
	"\"leapmux <command>\" (or the short \"lmx\" alias).\n" +
	"\n" +
	"Usage:\n" +
	"  leapmux <command>\n" +
	"\n" +
	"Daily Work:\n" +
	"  tree          Show a hierarchical overview of sections, workspaces, tiles, agents, terminals and files\n" +
	"  digest        Summarize recent agent work from online Workers\n" +
	"  search        Search chats, code, artifacts, memory, reviews, and automations over E2EE\n" +
	"  show          Inspect a leapmux: mention address (read-only)\n" +
	"  workspace     List, create, organize, export, apply, and delete workspaces\n" +
	"  section       List and move built-in sidebar sections\n" +
	"  tab           List, close, pin, rename, move, reveal and snooze tabs of every type, and set their status\n" +
	"  agent         Start, message, watch and configure coding agents\n" +
	"  memory        Read and change the memory that your agents share\n" +
	"  role          Give agents a role with its own instructions and memory\n" +
	"  automation    Run agents or terminal commands on a schedule, a failed check, or a webhook\n" +
	"  artifact      Publish, download, and manage saved artifacts\n" +
	"  terminal      Open, type into, read and resize terminals\n" +
	"  browser       Open, read, and act on web pages in browser tabs that a Worker runs\n" +
	"  computer      Open, observe, and control authorized desktop sessions in Computer tabs on a Worker\n" +
	"  events        Print what happens in your workspaces as it happens, one event per line\n" +
	"  notify        Show a notification in every LeapMux window that you have open\n" +
	"  notification  Send, list and clear recent Worker notifications\n" +
	"  usage         Inspect AI agent token usage, estimated costs, model prices, subscription quotas, and sessions\n" +
	"\n" +
	"Files & Git:\n" +
	"  file          List, read, search, glob, and open files on a Worker\n" +
	"  git           Read and change the git state of a directory on a Worker\n" +
	"  worktree      Compare, verify and manage Git worktrees on a Worker\n" +
	"\n" +
	"Layout & Windows:\n" +
	"  tile          Split, close and arrange the tiles of a workspace\n" +
	"  window        List, create, position, resize, and close floating windows\n" +
	"  layout        Read, replace and watch the whole tile tree of a workspace\n" +
	"\n" +
	"Fleet & Auth:\n" +
	"  whoami        Show the identity and tab context that this CLI acts as\n" +
	"  doctor        Check local daemons, Hub connectivity, auth, pins, and online Workers\n" +
	"  auth          Sign this CLI in to a Hub, and manage its credentials\n" +
	"  context       Show, set, or clear persistent default Hub, Worker, SSH host, workspace, and provider outside a tab\n" +
	"  settings      Read and change your account preferences on the Hub\n" +
	"  worker        List Workers, open shells, read what they report, and register new ones\n" +
	"  ssh           Connect and manage machines over SSH, without a LeapMux installation on them\n" +
	"  tunnel        Forward TCP ports or connect stdio to a host on a Worker over E2EE\n" +
	"  setup         Set up CLI commands, shell completion, and Agent Skills\n" +
	"\n" +
	"Admin & Recovery:\n" +
	"  admin         Administer the Hub; needs an administrator's login (offline repair: \"leapmux recover\")\n" +
	"  rpc           Call one procedure of the Hub or of a Worker with a request in protobuf JSON\n" +
	"  recover       Repair a Hub without signing in (opens its database directly)\n" +
	"\n" +
	"Meta:\n" +
	"  guide         Print the guide for an agent that drives LeapMux\n" +
	"  skill         Inspect and install LeapMux agent skills locally or on a Worker\n" +
	"  version       Print the version of this CLI, and of the Hub and the Worker when connected\n" +
	"  commands      List commands; with --json, include arguments, flags and examples\n" +
	"  completion    Print the shell completion script\n" +
	"  help          Print the help of a command\n" +
	"\n" +
	"Local Daemon:\n" +
	"  daemon        Manage local LeapMux services (solo, hub, worker, dev)\n" +
	"  up            Start LeapMux on this computer in the background (same as daemon solo start)\n" +
	"  down          Stop LeapMux on this computer, with its agents and terminals (same as daemon solo stop)\n" +
	"\n" +
	"Flags:\n" +
	"      --color string       when to emit ANSI colors on TTY output (one of: auto, always, never; default: auto)\n" +
	"      --fields string      comma-separated columns or fields to print\n" +
	"      --format string      output format (one of: text, json, ndjson, tsv; default: text)\n" +
	"      --hub string         Hub URL (default: the socket of the tab, else $LEAPMUX_HUB, else the saved Hub, else the only stored credential, else a running local Hub)\n" +
	"      --json               print the result as one JSON envelope per line\n" +
	"      --no-header          omit the header row from table and TSV output\n" +
	"  -q, --quiet              print only the ids of the result, one per line\n" +
	"      --ssh string         use the Worker of this SSH host: a saved host, an alias of ~/.ssh/config, user@host[:port], or ssh://...; LeapMux starts one there when none runs\n" +
	"  -v, --version            print the version of this binary\n" +
	"      --via-worker string  SSH gateway Worker (id, unique prefix, or name:<name>) used to manage or reach SSH hosts\n" +
	"  -w, --wide               do not truncate table columns\n" +
	"\n" +
	"Run \"leapmux <command> --help\" for the help of a command.\n" +
	"Any command name can be shortened as far as it stays unambiguous. A later\n" +
	"release can make an ad-hoc prefix ambiguous, so scripts use full names or\n" +
	"documented aliases (such as ag, term, ws, ls, rm, mv).\n"

// TestRootHelp_MatchesTheReferenceDoc proves the reference page lists every
// top-level command group, command, and global flag that the binary defines.
func TestRootHelp_MatchesTheReferenceDoc(t *testing.T) {
	page, err := os.ReadFile(testutil.RepoPath(t, "site", "content", "docs", "reference", "cli-reference.md"))
	require.NoError(t, err, "the reference page has to be readable from this package")

	sectionStart := strings.Index(string(page), "## Top-level command groups and global flags\n")
	require.GreaterOrEqual(t, sectionStart, 0, "the reference page must hold the top-level command groups and global flags section")
	section := string(page)[sectionStart:]
	if next := strings.Index(section[1:], "\n## "); next >= 0 {
		section = section[:next+1]
	}

	root := newRootCommand(testCLIRunners(t))
	for _, g := range root.Groups() {
		assert.Contains(t, section, "| "+g.Title+" |", "reference page must document group %q", g.Title)
	}
	for _, cmd := range root.Commands() {
		if cmd.Hidden {
			continue
		}
		assert.Contains(t, section, "`"+cmd.Name()+"`", "reference page must document top-level command %q", cmd.Name())
	}
	assert.Contains(t, section, "`help`", "reference page must document the built-in help command")

	checkFlag := func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		assert.Contains(t, section, "`--"+f.Name, "reference page must document global flag --%s", f.Name)
		if f.Shorthand != "" {
			assert.Contains(t, section, "`-"+f.Shorthand+"`", "reference page must document shorthand -%s for --%s", f.Shorthand, f.Name)
		}
	}
	root.PersistentFlags().VisitAll(checkFlag)
	root.Flags().VisitAll(checkFlag)
}

// TestRootCommands_EveryCommandRuns proves that every top-level command does
// something when it runs alone: a group prints its help, and a leaf prints
// its result or its refusal.
func TestRootCommands_EveryCommandRuns(t *testing.T) {
	for _, cmd := range newRootCommand(testCLIRunners(t)).Commands() {
		t.Run(cmd.Name(), func(t *testing.T) {
			args := []string{cmd.Name()}
			if cmd.Name() == "up" || cmd.Name() == "down" {
				// up and down touch the host service manager when invoked without --help.
				args = append(args, "--help")
			}
			o := runTestCLI(t, args...)
			assert.NotContains(t, o.stderr, "unknown command",
				"the abbreviation must resolve every command to itself")
			assert.True(t, o.stdout != "" || o.stderr != "", "a command prints something")
		})
	}
}

// `leapmux completion <shell>` prints a script for each supported shell, and
// refuses any other shell with the list of supported ones.
func TestCompletion_PrintsAScriptForEachShell(t *testing.T) {
	marks := map[string]string{
		"bash":       "__start_leapmux",
		"zsh":        "#compdef leapmux",
		"fish":       "complete -c leapmux",
		"powershell": "Register-ArgumentCompleter",
		"elvish":     "set edit:completion:arg-completer[leapmux]",
		"nushell":    "export extern leapmux",
	}
	require.Len(t, marks, len(shells), "every supported shell has a mark here")
	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			o := runTestCLI(t, "completion", shell)
			assert.Equal(t, 0, o.code, "stderr: %s", o.stderr)
			assert.Contains(t, o.stdout, marks[shell])
		})
	}

	o := runTestCLI(t, "completion", "tcsh")
	assert.Equal(t, cli.ExitUsage, o.code)
	assert.Contains(t, o.stderr, `unknown shell "tcsh"`)
	assert.Contains(t, o.stderr, "bash, zsh, fish, powershell, elvish, nushell")

	t.Run("structured json output returns valid json envelope", func(t *testing.T) {
		o := runTestCLI(t, "completion", "bash", "--json")
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		var env struct {
			Data completionScript `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &env), o.stdout)
		assert.Equal(t, "bash", env.Data.Shell)
		assert.Contains(t, env.Data.Script, "__start_leapmux")
		assert.Equal(t, version.CurrentIdentity(), env.Data.BuildIdentity)
	})

	t.Run("structured json output encodes every source build identity field", func(t *testing.T) {
		want := version.Identity{
			Version:    "0.0.1-dev",
			CommitHash: "73fa65655",
			CommitTime: "2026-12-23T16:20:45Z",
			Branch:     "feature/x",
			IsDirty:    true,
		}
		runners := testCLIRunners(t)
		runners.buildIdentity = func() version.Identity { return want }
		var stdout, stderr bytes.Buffer
		code := runCLI(t.Context(), []string{"completion", "bash", "--json"}, strings.NewReader(""), &stdout, &stderr, runners)
		require.Equal(t, cli.ExitOK, code, stderr.String())
		var env struct {
			Data completionScript `json:"data"`
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), stdout.String())
		assert.Equal(t, want, env.Data.BuildIdentity)

		runners.buildIdentity = nil
		stdout.Reset()
		stderr.Reset()
		code = runCLI(t.Context(), []string{"completion", "bash", "--json"}, strings.NewReader(""), &stdout, &stderr, runners)
		require.Equal(t, cli.ExitOK, code, stderr.String())
		var fallbackEnv struct {
			Data completionScript `json:"data"`
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &fallbackEnv), stdout.String())
		assert.Equal(t, version.CurrentIdentity(), fallbackEnv.Data.BuildIdentity)
	})

	t.Run("ndjson output emits an unwrapped script object", func(t *testing.T) {
		o := runTestCLI(t, "completion", "zsh", "--format", "ndjson")
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		var script completionScript
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &script), o.stdout)
		assert.Equal(t, "zsh", script.Shell)
		assert.Contains(t, script.Script, "#compdef leapmux")
	})

	t.Run("unknown shell with --json emits a usage error envelope", func(t *testing.T) {
		o := runTestCLI(t, "completion", "tcsh", "--json")
		assert.Equal(t, cli.ExitUsage, o.code)
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &env), o.stdout)
		assert.Equal(t, string(cli.CodeUsage), env.Error.Code)
		assert.Contains(t, env.Error.Message, `unknown shell "tcsh"`)
	})

	t.Run("quiet flag is rejected", func(t *testing.T) {
		o := runTestCLI(t, "completion", "bash", "-q")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, "--quiet")
	})
}

// The completion asks the binary for its candidates, so a prefix completes
// to the command names it can still become.
func TestCompletion_CompletesCommandNames(t *testing.T) {
	o := runTestCLI(t, "__complete", "wo")
	assert.Equal(t, 0, o.code, "stderr: %s", o.stderr)
	assert.Contains(t, o.stdout, "workspace")
	assert.Contains(t, o.stdout, "worktree")
	assert.Contains(t, o.stdout, "worker")
	assert.NotContains(t, o.stdout, "agent", "a candidate must start with the typed prefix")
}

func TestCompletionElvishUsesTheLiveResolver(t *testing.T) {
	generated := runTestCLI(t, "completion", "elvish")
	require.Equal(t, 0, generated.code, generated.stderr)
	assert.Contains(t, generated.stdout, "set edit:completion:arg-completer[leapmux]")
	assert.Contains(t, generated.stdout, "__complete")
	assert.Contains(t, generated.stdout, "edit:complex-candidate")

	completed := runTestCLI(t, "__complete", "completion", "el")
	require.Equal(t, 0, completed.code, completed.stderr)
	assert.Equal(t, "elvish\n:4\n", completed.stdout)
}

func TestCompletionElvishRejectsUnsupportedDirectives(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub completer uses a POSIX shell script")
	}
	elvishBin, err := exec.LookPath("elvish")
	if err != nil {
		t.Skip("elvish is unavailable")
	}
	generated := runTestCLI(t, "completion", "elvish")
	require.Equal(t, cli.ExitOK, generated.code, generated.stderr)

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "completion.elv")
	require.NoError(t, os.WriteFile(scriptPath, []byte(generated.stdout), 0o600))

	// Stub executable prints canned __complete responses keyed by the first arg.
	stubPath := filepath.Join(dir, "stub-leapmux")
	testutil.WriteExecutable(t, stubPath, `#!/bin/sh
case "$2" in
  err)        printf 'bad\n:1\n' ;;
  ext)        printf 'go\n:8\n' ;;
  dir)        printf 'subdir\n:16\n' ;;
  extdir)     printf 'go\n:24\n' ;;
  overflow)   printf 'bad\n:64\n' ;;
  malformed)  printf 'bad\n:nope\n' ;;
  exitfail)   printf 'bad\n:0\n'; exit 1 ;;
  ok)         printf 'alpha\tFirst\nbeta\n:0\n' ;;
  nospace)    printf 'item\tDesc\n:2\n' ;;
  flagval)    printf 'ready\tReady state\n:4\n' ;;
  empty_nof)  printf ':4\n' ;;
  empty_file) printf ':0\n' ;;
esac
`)

	harness := `
use str
var edit: = (ns [
  &completion:=(ns [&arg-completer=[&]])
  &complex-candidate~={|stem &display='' &code-suffix=''| put [&stem=$stem &display=$display &suffix=$code-suffix] }
  &complete-filename~={|seed| put [&stem='FILE:'$seed &display='FILE:'$seed &code-suffix=' '] }
])
eval &ns=(ns [&edit:=$edit:]) (slurp < $args[0])
var stub = $args[1]
var fn = $edit:completion:arg-completer[leapmux]
var lmx-registered = (has-key $edit:completion:arg-completer lmx)
put [
  &lmx_registered=$lmx-registered
  &err=[($fn $stub err '')]
  &ext=[($fn $stub ext '')]
  &dir=[($fn $stub dir '')]
  &extdir=[($fn $stub extdir '')]
  &overflow=[($fn $stub overflow '')]
  &malformed=[($fn $stub malformed '')]
  &exitfail=[($fn $stub exitfail '')]
  &ok=[($fn $stub ok '')]
  &nospace=[($fn $stub nospace '')]
  &flagval=[($fn $stub flagval '--until=re')]
  &empty_nof=[($fn $stub empty_nof '')]
  &empty_file=[($fn $stub empty_file 'foo')]
] | to-json
`
	cmd := exec.CommandContext(testutil.WallClockContext(t), elvishBin, "-c", harness, scriptPath, stubPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	type candidate struct {
		Stem    string `json:"stem"`
		Display string `json:"display"`
		Suffix  string `json:"suffix"`
	}
	var got struct {
		LmxRegistered bool        `json:"lmx_registered"`
		Err           []candidate `json:"err"`
		Ext           []candidate `json:"ext"`
		Dir           []candidate `json:"dir"`
		ExtDir        []candidate `json:"extdir"`
		Overflow      []candidate `json:"overflow"`
		Malformed     []candidate `json:"malformed"`
		ExitFail      []candidate `json:"exitfail"`
		OK            []candidate `json:"ok"`
		NoSpace       []candidate `json:"nospace"`
		FlagVal       []candidate `json:"flagval"`
		EmptyNoF      []candidate `json:"empty_nof"`
		EmptyFile     []candidate `json:"empty_file"`
	}
	require.NoError(t, json.Unmarshal(out, &got), "%s", out)
	assert.True(t, got.LmxRegistered)
	assert.Empty(t, got.Err, "error directive :1 must produce no candidates")
	assert.Empty(t, got.Ext, "file-extension filter directive :8 must produce no candidates")
	assert.Empty(t, got.Dir, "directory filter directive :16 must produce no candidates")
	assert.Empty(t, got.ExtDir, "combined filter directive :24 must produce no candidates")
	assert.Empty(t, got.Overflow, "directive > 63 must produce no candidates")
	assert.Empty(t, got.Malformed, "non-numeric directive must produce no candidates")
	assert.Empty(t, got.ExitFail, "failing __complete command must produce no candidates")
	assert.Equal(t, []candidate{
		{Stem: "alpha", Display: "alpha  First", Suffix: " "},
		{Stem: "beta", Display: "beta", Suffix: " "},
	}, got.OK)
	assert.Equal(t, []candidate{
		{Stem: "item", Display: "item  Desc", Suffix: ""},
	}, got.NoSpace)
	assert.Equal(t, []candidate{
		{Stem: "--until=ready", Display: "--until=ready  Ready state", Suffix: " "},
	}, got.FlagVal)
	assert.Empty(t, got.EmptyNoF, "directive :4 must suppress filename completion")
	assert.Len(t, got.EmptyFile, 1, "directive :0 with no candidates falls back to filename completion")
}

func TestCommandsFlagValidationAndQuietRejection(t *testing.T) {
	t.Run("quiet flag is rejected", func(t *testing.T) {
		o := runTestCLI(t, "commands", "-q")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, "--quiet")
	})

	t.Run("negative depth is rejected", func(t *testing.T) {
		o := runTestCLI(t, "commands", "--depth", "-1")
		assert.Equal(t, cli.ExitUsage, o.code)
		assert.Contains(t, o.stderr, "--depth must be >= 0")
	})

	t.Run("compact json omits descriptions and examples", func(t *testing.T) {
		o := runTestCLI(t, "commands", "agent", "send", "--compact", "--json")
		require.Equal(t, cli.ExitOK, o.code, o.stderr)
		var env struct {
			Data cli.CommandTree `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(o.stdout), &env), o.stdout)
		require.Len(t, env.Data.Commands, 1)
		send := env.Data.Commands[0]
		assert.Equal(t, "agent send", send.Path)
		assert.Empty(t, send.Examples)
		for _, f := range send.Flags {
			assert.True(t, f.Required, "compact mode omits optional flags, got %q", f.Name)
		}
	})
}

func TestCompletionListsGuideTopicIDsAndTitles(t *testing.T) {
	completed := runTestCLI(t, "__complete", "guide", "sel")
	require.Equal(t, cli.ExitOK, completed.code, completed.stderr)
	assert.Equal(t, "select-a-target\tSelect a target\n:4\n", completed.stdout)

	completed = runTestCLI(t, "__complete", "guide", "--topics", "")
	require.Equal(t, cli.ExitOK, completed.code, completed.stderr)
	assert.Equal(t, ":4\n", completed.stdout)
}

// `leapmux commands --json` lists every command of the tree with its
// arguments and flags, so a caller learns the grammar without parsing help.
func TestCommands_DescribesTheWholeTree(t *testing.T) {
	o := runTestCLI(t, "commands", "--json")
	require.Equal(t, 0, o.code, "stderr: %s", o.stderr)
	var env struct {
		Data cli.CommandTree `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(o.stdout), &env))

	byPath := map[string]cli.CommandInfo{}
	for _, c := range env.Data.Commands {
		byPath[c.Path] = c
	}
	for _, path := range []string{"daemon", "daemon solo", "up", "down", "recover", "agent send", "admin user get", "worktree list", "version", "completion"} {
		assert.Contains(t, byPath, path)
	}
	send := byPath["agent send"]
	assert.True(t, send.Mutates)
	require.Len(t, send.Args, 2)
	assert.Equal(t, "agent", send.Args[0].Name)
	assert.True(t, send.Args[0].Required)
	assert.NotEmpty(t, send.Args[0].Help, "a target argument states its forms")
	assert.NotEmpty(t, send.Examples)
	assert.NotContains(t, byPath, "help", "the help command is not part of the grammar")
}

// Each top-level control group alone prints the help of the group on stdout
// and exits 0: the caller asked what the group holds.
func TestControlGroups_PrintTheirHelp(t *testing.T) {
	o := runTestCLI(t, "admin")
	assert.Equal(t, 0, o.code)
	assert.Contains(t, o.stdout, "Usage:\n  leapmux admin <command>\n")
	assert.Contains(t, o.stdout, "\n  user ")
	assert.Empty(t, o.stderr)

	o = runTestCLI(t, "worker", "pins")
	assert.Equal(t, 0, o.code)
	for _, verb := range []string{"list", "get", "remove"} {
		assert.Contains(t, o.stdout, "\n  "+verb+" ")
	}
}

// A token that resolves to nothing under a group is refused with the path of
// the group, at every depth.
func TestControlGroups_RefuseAnUnknownCommand(t *testing.T) {
	o := runTestCLI(t, "worker", "xyz")
	assert.Equal(t, cli.ExitUsage, o.code)
	assert.Contains(t, o.stderr, `unknown command "xyz" for "leapmux worker"`)

	o = runTestCLI(t, "admin", "xyz")
	assert.Equal(t, cli.ExitUsage, o.code)
	assert.Contains(t, o.stderr, `unknown command "xyz" for "leapmux admin"`)
}

// TestCommandTree_KeepsTheRulesOfEveryLeaf runs the checks of every leaf of
// the binary: a summary, examples that parse against the grammar, flag help
// written one way, and no optional target on a command that changes state,
// except the targets in OptionalMutatingTargets.
func TestCommandTree_KeepsTheRulesOfEveryLeaf(t *testing.T) {
	t.Parallel()
	var targets []string
	for kind := resolve.KindTab; kind <= resolve.KindWorker; kind++ {
		targets = append(targets, kind.ArgName())
	}
	require.Contains(t, targets, "worker", "the loop must reach the last kind")
	clitest.CheckTree(t, newRootCommand(testCLIRunners(t)), clitest.TreeRules{
		Targets:                targets,
		RequireCompleteTargets: true,
		RequireFlagGroupsAt:    8,
		OptionalMutatingTargets: map[string][]string{
			"leapmux worker exec":  {"worker"},
			"leapmux worker shell": {"worker"},
		},
	})
}

// TestRootCommandTree_Snapshot verifies that every command in the full binary
// tree parses cleanly via cli.Describe without duplicate paths, empty summaries,
// or missing usage lines, and covers all expected top-level command groups.
func TestRootCommandTree_Snapshot(t *testing.T) {
	t.Parallel()
	tree := cli.Describe(newRootCommand(testCLIRunners(t)))
	require.NotEmpty(t, tree.Commands)
	seen := map[string]bool{}
	topLevel := map[string]bool{}
	for _, c := range tree.Commands {
		assert.NotEmpty(t, c.Path)
		assert.False(t, seen[c.Path], "duplicate command path %q", c.Path)
		seen[c.Path] = true
		assert.NotEmpty(t, c.Summary, "missing summary on %q", c.Path)
		assert.NotEmpty(t, c.Usage, "missing usage on %q", c.Path)
		top, _, _ := strings.Cut(c.Path, " ")
		topLevel[top] = true
	}
	for _, wantTop := range []string{
		"tree", "digest", "search", "show", "agent", "memory", "role", "automation", "artifact", "terminal", "browser", "computer", "tab", "workspace", "section", "events",
		"notify", "notification", "usage", "file", "git", "worktree", "tile", "window",
		"layout", "worker", "ssh", "tunnel", "whoami", "auth", "context", "settings",
		"doctor", "up", "down", "daemon", "admin", "recover", "rpc", "guide",
		"skill", "version", "commands", "completion",
	} {
		assert.True(t, topLevel[wantTop], "expected top-level command %q in binary tree", wantTop)
	}
	for _, path := range []string{
		"publish", "revise", "get", "list", "search", "hide", "close-view", "group",
		"group publish", "group revise", "group create", "group get", "group list", "group hide",
	} {
		assert.True(t, seen["artifact "+path], "expected artifact command %q in binary tree", path)
	}
	// Verify relative depth filtering on commands [prefix...] --depth.
	agentDepth1 := cli.DescribeFiltered(newRootCommand(testCLIRunners(t)), cli.DescribeOptions{
		Prefix: "agent",
		Depth:  1,
	})
	var paths []string
	for _, c := range agentDepth1.Commands {
		paths = append(paths, c.Path)
	}
	assert.Contains(t, paths, "agent")
	assert.Contains(t, paths, "agent list")
	assert.Contains(t, paths, "agent queue")
	assert.NotContains(t, paths, "agent queue list", "--depth 1 relative to prefix 'agent' must exclude depth-2 leaves")
}

var updateGolden = flag.Bool("update-golden", false, "rewrite the reference pages of the docs site that the command tree generates")

const controlReferenceBanner = `<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->
`

type controlReferenceGroup struct {
	slug        string
	title       string
	description string
	icon        string
	subtitle    string
	// intro is the first paragraph of the page: which shared flags the commands
	// take, and where their guide is. Empty means controlReferenceIntro.
	intro    string
	weight   int
	commands []string
}

// controlReferenceIntro is the first paragraph of the page of a group whose
// commands take every shared flag.
const controlReferenceIntro = "The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output."

var controlReferenceGroups = []controlReferenceGroup{
	{
		slug:        "agents",
		title:       "Agents",
		description: "Reference for leapmux agent commands: start, message, queue, watch, and configure coding agents.",
		icon:        "cube",
		subtitle:    "Start, message, queue, watch, and configure coding agents.",
		weight:      1,
		commands:    []string{"agent"},
	},
	{
		slug:        "terminals",
		title:       "Terminals",
		description: "Reference for leapmux terminal commands: open, type into, read, resize, and manage terminals.",
		icon:        "terminal",
		subtitle:    "Open, type into, read, resize, and manage shell terminals.",
		weight:      2,
		commands:    []string{"terminal"},
	},
	{
		slug:        "browser",
		title:       "Browser",
		description: "Reference for leapmux browser commands: open, read, and act on web pages in browser tabs.",
		icon:        "globe-alt",
		subtitle:    "Open, read, and act on web pages in browser tabs that a Worker runs.",
		intro:       "[Browser Tabs](/docs/workspace/browser/) explains the tab in the app, and how you take control and hand it back. [Let an Agent Use the Browser](/docs/cli/agent-browser/) shows how an agent uses these commands. They take the [flags of every command](/docs/reference/commands/#flags-of-every-command), but refuse `--hub` inside a tab in LeapMux, because they act as that tab.",
		weight:      3,
		commands:    []string{"browser"},
	},
	{
		slug:        "workspaces-and-tabs",
		title:       "Workspaces & Tabs",
		description: "Reference for leapmux workspace, section, tab, and tree commands.",
		icon:        "collection",
		subtitle:    "Manage workspaces, sidebar sections, tabs, and the tree overview.",
		weight:      4,
		commands:    []string{"workspace", "section", "tab", "tree", "digest", "show"},
	},
	{
		slug:        "layout-and-windows",
		title:       "Layout & Windows",
		description: "Reference for leapmux tile, window, and layout commands.",
		icon:        "view-grid",
		subtitle:    "Split tiles, arrange layouts, and manage floating windows.",
		weight:      5,
		commands:    []string{"tile", "window", "layout"},
	},
	{
		slug:        "git-and-files",
		title:       "Git & Files",
		description: "Reference for leapmux git, worktree, and file commands.",
		icon:        "code",
		subtitle:    "Inspect git state, manage worktrees, and browse or search files on a Worker.",
		weight:      6,
		commands:    []string{"git", "worktree", "file"},
	},
	{
		slug:        "workers-and-events",
		title:       "Workers & Events",
		description: "Reference for leapmux worker, ssh, tunnel, events, notify, and notification commands.",
		icon:        "chip",
		subtitle:    "Manage Workers, SSH hosts, TCP/stdio tunnels, live event streams, and notifications.",
		weight:      7,
		commands:    []string{"worker", "ssh", "tunnel", "events", "notify", "notification"},
	},
	{
		slug:        "auth-and-session",
		title:       "Auth & Session",
		description: "Reference for leapmux auth, context, settings, whoami, doctor, guide, commands, version, and rpc: sign in, set defaults, and check the CLI.",
		icon:        "key",
		subtitle:    "Sign in, set CLI context and preferences, run diagnostics, and call RPCs.",
		intro:       "The commands that contact a Hub also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). `guide`, `commands`, `context show`, and `context clear` contact no Hub and refuse `--hub`, `--ssh`, and `--via-worker`. `context use` refuses `--via-worker`. [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.",
		weight:      8,
		commands:    []string{"auth", "context", "settings", "whoami", "doctor", "guide", "commands", "version", "rpc"},
	},
	{
		slug:        "devtools",
		title:       "Developer tools",
		description: "Reference for leapmux setup, completion, and skill commands.",
		icon:        "code",
		subtitle:    "Install CLI commands, shell completion, and Agent Skills.",
		intro:       "These commands set up this computer, or a Worker that you own. The setup of this computer needs no sign-in. [Use the Command Line](/docs/cli/cli-guide/) gives the steps. The commands also take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command).",
		weight:      9,
		commands:    []string{"setup", "completion", "skill"},
	},
	{
		slug:        "admin",
		title:       "Admin",
		description: "Reference for leapmux admin commands: administer Hub users, sessions, settings, and tokens.",
		icon:        "shield-check",
		subtitle:    "Administer Hub users, sessions, settings, OAuth apps, and Workers.",
		weight:      10,
		commands:    []string{"admin"},
	},
	{
		slug:        "artifacts",
		title:       "Artifacts",
		description: "Reference for leapmux artifact commands for publication, revisions, downloads, and saved tabs.",
		icon:        "chart-bar",
		subtitle:    "Publish reports and files, download an exact revision, or close a saved view.",
		weight:      11,
		commands:    []string{"artifact"},
	},
	{
		slug:        "usage",
		title:       "Usage",
		description: "Reference for leapmux usage commands: inspect token usage, estimated costs, model prices, subscription quotas, and sessions.",
		icon:        "chart-bar",
		subtitle:    "Inspect AI agent token usage, estimated costs, model prices, subscription quotas, and sessions.",
		weight:      12,
		commands:    []string{"usage"},
	},
	{
		slug:        "memory",
		title:       "Shared Memory",
		description: "Reference for the leapmux memory and leapmux role commands: read, save, and review what your agents share, and give them roles.",
		icon:        "book-open",
		subtitle:    "Read, save, and review what your agents share, export or import it, and give your agents roles.",
		intro:       "These commands take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. In a tab, they act as this tab, so the rules for an agent hold.",
		weight:      13,
		commands:    []string{"memory", "role"},
	},
	{
		slug:        "automations",
		title:       "Automations",
		description: "Use leapmux automation to create, test, run, pause, and restore Automations that start agents or terminal commands.",
		icon:        "clock",
		subtitle:    "Start agents or terminal commands on a schedule, a failed check, or a webhook.",
		intro:       "These commands take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. In a tab, they act as this tab, so the rules for an agent hold.",
		weight:      14,
		commands:    []string{"automation"},
	},
	{
		slug:        "daemon",
		title:       "Daemon",
		description: "Reference for leapmux up, down, and daemon: start, stop, and configure LeapMux as a service on this computer, with every flag.",
		icon:        "server",
		subtitle:    "Start, stop, and configure LeapMux as a service on this computer.",
		intro:       controlLocalIntro + " Only `daemon worker register` has a `--hub` flag, for the Hub to register with. [Run as a Service](/docs/self-hosting/services/) explains how to start LeapMux at login or at boot. The [Configuration Reference](/docs/self-hosting/configuration-reference/) gives the YAML key and the environment variable of each flag.",
		weight:      15,
		commands:    []string{"up", "down", "daemon"},
	},
	{
		slug:        "recover",
		title:       "Recover",
		description: "Reference for leapmux recover: create an administrator, reset a password, rotate encryption keys, and migrate the Hub database offline.",
		icon:        "shield-check",
		subtitle:    "Repair a Hub that nobody can sign in to, and manage its keys and database.",
		intro:       controlLocalIntro + " They open the database and the key file of the Hub directly. Read [Recover Access](/docs/self-hosting/recover/) first. It states which commands need a stopped Hub.",
		weight:      16,
		commands:    []string{"recover"},
	},
	{
		slug:        "search",
		title:       "Search",
		description: "Reference for leapmux search commands: search across chats, code, artifacts, shared memory, draft review comments, and automations.",
		icon:        "search",
		subtitle:    "Search across chats, code, artifacts, shared memory, reviews, and automations over E2EE.",
		weight:      17,
		commands:    []string{"search"},
	},
	{
		slug:        "computer",
		title:       "Computer",
		description: "Reference for leapmux computer commands: inspect, act on, record, and manage authorized Computer Use tabs on opted-in Workers.",
		icon:        "desktop-computer",
		subtitle:    "Inspect, control, record, and manage authorized Computer Use tabs on opted-in Workers.",
		weight:      18,
		commands:    []string{"computer"},
	},
}

// controlLocalIntro starts the page of a group that acts on this computer, not
// on a Hub that a flag selects.
const controlLocalIntro = "Run these commands on the computer that runs LeapMux, because they act on that computer only. They take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`."

// controlSharedFlagsIntro returns the text above the table of the shared flags.
// The command tree supplies the commands that refuse an output flag.
func controlSharedFlagsIntro(root *cobra.Command) string {
	return "Every command takes the output flags in this table, with these exceptions:\n\n" +
		outputFlagExceptions(root) + controlSharedFlagsRules
}

const controlSharedFlagsRules = `- A command whose section states "Does not support ` + "`-q` / `--quiet`" + `" refuses that flag with exit code 2.

A command that contacts a Hub also takes ` + "`--hub`, `--ssh`, and `--via-worker`" + `, with these exceptions:

- ` + "`browser`" + ` commands inside a tab in LeapMux refuse ` + "`--hub`" + `. ` + "`artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise`, and `artifact group create`" + ` refuse all three. They act as the tab that runs them.
- The ` + "`ssh`" + ` commands take the host as an argument, so they refuse ` + "`--ssh`" + `.
- ` + "`memory`, `role`, and `automation` commands, and `worker set`," + ` refuse all three. In a tab, they act as this tab, so the rules for an agent hold.
- ` + "`setup`" + ` selects a Worker with ` + "`--worker`" + `, so it refuses ` + "`--ssh`" + ` and ` + "`--via-worker`" + `.
- ` + "`context use` and `ssh bridge`" + ` refuse ` + "`--via-worker`" + `.

Commands that act on this computer only, such as ` + "`guide`, `context show`, `daemon`, and `recover`" + `, take none of the three.`

// outputFlagExceptions lists the commands that refuse some of the output flags,
// as one bullet for each set of refused flags. DisallowInheritedFlags declares
// them.
func outputFlagExceptions(root *cobra.Command) string {
	probe := &cobra.Command{}
	cli.AddOutputFlags(probe)
	refusing := map[string][]string{}
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		if cmd.Hidden {
			return
		}
		var refused []string
		probe.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			if cmd.Runnable() && cli.IsInheritedFlagDisallowed(cmd, f.Name) {
				refused = append(refused, "`--"+f.Name+"`")
			}
		})
		if len(refused) > 0 {
			flags := joinList(refused, "or")
			refusing[flags] = append(refusing[flags], "`"+strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")+"`")
		}
		for _, child := range cmd.Commands() {
			visit(child)
		}
	}
	visit(root)
	var b strings.Builder
	for _, flags := range slices.Sorted(maps.Keys(refusing)) {
		fmt.Fprintf(&b, "- No %s for %s.\n", flags, joinList(refusing[flags], "and"))
	}
	return b.String()
}

// joinList writes items as a series in a sentence: "a", "a or b", or
// "a, b, or c".
func joinList(items []string, conjunction string) string {
	last := len(items) - 1
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " " + conjunction + " " + items[1]
	default:
		return strings.Join(items[:last], ", ") + ", " + conjunction + " " + items[last]
	}
}

func renderControlReferenceIndex(root *cobra.Command, globalFlags []cli.FlagInfo) (string, error) {
	var out bytes.Buffer
	out.WriteString(`---
title: "Command Reference"
description: "Every leapmux command with its arguments, flags, and examples, generated from the binary: agents, terminals, Git, Workers, and services."
type: docs
weight: 2
llms_full: false
sidebar:
  open: false
---

`)
	out.WriteString(controlReferenceBanner)
	out.WriteString("\nThese pages list every `leapmux` command with its arguments, flags, and examples. The binary generates them, so they hold the same text as `leapmux <command> --help`. A program can read it with `leapmux commands <prefix> --json`.\n\n[Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output. The [CLI Reference](/docs/reference/cli-reference/) lists the exit codes, the environment variables, and the files.\n\n")
	out.WriteString(`## Common tasks

| Task | Command |
|---|---|
| Open an agent in a new worktree | ` + "`leapmux agent open --provider claude --worktree feat/name --base main`" + ` |
| Send a prompt and wait for the reply | ` + "`leapmux agent send <agent> \"...\" --wait`" + ` |
| Request structured JSON from an agent | ` + "`leapmux agent send <agent> \"...\" --wait --output-schema schema.json`" + ` |
| Wait for any agent to finish or ask for input | ` + "`leapmux agent wait <a1> <a2> --any`" + ` |
| Answer a pending permission or question prompt | ` + "`leapmux agent approve <agent> [request]` / `leapmux agent deny <agent> [request]` / `leapmux agent answer <agent> [request]`" + ` |
| Run a command on a Worker and get its exit code | ` + "`leapmux worker exec [worker] -- make test`" + ` |
| Open an interactive shell on a Worker | ` + "`leapmux worker shell [worker]`" + ` |
| Inspect git status and diffs on a Worker | ` + "`leapmux git status`" + ` |
| Print each event, and continue after an interruption | ` + "`leapmux events --checkpoint \"$LEAPMUX_DIR/tmp/events.ckpt\"`" + ` |
| Forward a TCP port to a remote Worker | ` + "`leapmux tunnel forward 8888:127.0.0.1:8888 --worker name:<worker>`" + ` |
| Start LeapMux on this computer | ` + "`leapmux up`" + ` |

`)
	if err := cli.WriteSharedFlags(&out, globalFlags, controlSharedFlagsIntro(root)); err != nil {
		return "", err
	}
	out.WriteString("## Command groups\n\n{{< cards >}}\n")
	for _, g := range controlReferenceGroups {
		fmt.Fprintf(&out, "  {{< card link=\"/docs/reference/commands/%s/\" title=%q icon=%q subtitle=%q >}}\n",
			g.slug, g.title, g.icon, g.subtitle)
	}
	out.WriteString("{{< /cards >}}\n")
	return out.String(), nil
}

func renderControlReferenceGroup(tree cli.CommandTree, g controlReferenceGroup, globalFlags []cli.FlagInfo) (string, error) {
	var body bytes.Buffer
	if err := cli.WriteReferenceForGroups(&body, tree, g.commands, globalFlags); err != nil {
		return "", err
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "---\ntitle: %q\ndescription: %q\ntype: docs\nweight: %d\n---\n\n",
		g.title, g.description, g.weight)
	out.WriteString(controlReferenceBanner)
	intro := g.intro
	if intro == "" {
		intro = controlReferenceIntro
	}
	fmt.Fprintf(&out, "\n%s\n\n", intro)
	out.WriteString(strings.TrimRight(body.String(), "\n"))
	out.WriteString("\n")
	return out.String(), nil
}

// TestControlReference_IsCurrent keeps the generated per-group command
// reference pages equal to the command tree. The pages are also the reviewed
// record of the grammar: a change to a command shows in their diff.
func TestControlReference_IsCurrent(t *testing.T) {
	// The pages print the default paths, which follow these variables. Without
	// them, each system gives the same ~/.config/leapmux.
	testutil.ClearXDGBaseDirectories(t)
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	root := newRootCommand(testCLIRunners(t))
	tree := cli.Describe(root)

	// Every top-level command of the binary belongs to exactly one group, so
	// every command and every flag has a page.
	topLevel := map[string]bool{}
	for _, c := range tree.Commands {
		top, _, _ := strings.Cut(c.Path, " ")
		topLevel[top] = true
	}
	assigned := map[string]string{}
	seenSlugs := map[string]bool{}
	seenWeights := map[int]string{}
	for _, g := range controlReferenceGroups {
		require.NotEmpty(t, g.slug)
		require.False(t, seenSlugs[g.slug], "duplicate controlReferenceGroups slug %q", g.slug)
		seenSlugs[g.slug] = true
		require.Positive(t, g.weight, "controlReferenceGroups %q must have a positive weight", g.slug)
		prevSlug, dupWeight := seenWeights[g.weight]
		require.False(t, dupWeight, "duplicate controlReferenceGroups weight %d for %q and %q", g.weight, prevSlug, g.slug)
		seenWeights[g.weight] = g.slug
		for _, cmd := range g.commands {
			require.True(t, topLevel[cmd], "group %q lists unknown top-level command %q", g.slug, cmd)
			prev, dup := assigned[cmd]
			require.False(t, dup, "top-level command %q is assigned to both %q and %q", cmd, prev, g.slug)
			assigned[cmd] = g.slug
		}
	}
	for top := range topLevel {
		require.Contains(t, assigned, top, "top-level command %q is not assigned to any group in controlReferenceGroups", top)
	}

	globalFlags := cli.SharedGlobalFlags(root, nil)

	type generatedFile struct {
		name    string
		content string
	}
	indexContent, err := renderControlReferenceIndex(root, globalFlags)
	require.NoError(t, err)
	files := []generatedFile{{name: "_index.md", content: indexContent}}
	expectedNames := map[string]bool{"_index.md": true}
	for _, g := range controlReferenceGroups {
		content, err := renderControlReferenceGroup(tree, g, globalFlags)
		require.NoError(t, err)
		name := g.slug + ".md"
		files = append(files, generatedFile{name: name, content: content})
		expectedNames[name] = true
	}

	// The pages are published, so a value that a flag reads from this machine
	// must never reach any of them. Check concrete home paths and path-scoped
	// usernames/hostnames so common words such as "admin", "user", "worker",
	// "hub", "git", "dev", or "root" do not trigger false positives.
	var localMarkers []string
	if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" {
		localMarkers = append(localMarkers, home)
		if slash := filepath.ToSlash(home); slash != home {
			localMarkers = append(localMarkers, slash)
		}
		if base := filepath.Base(home); len(base) >= 2 {
			localMarkers = append(localMarkers,
				"/Users/"+base,
				"/home/"+base,
				`C:\Users\`+base,
				"C:/Users/"+base,
			)
		}
	}
	for _, u := range []string{os.Getenv("USER"), os.Getenv("USERNAME")} {
		if len(u) >= 2 {
			localMarkers = append(localMarkers,
				"/Users/"+u,
				"/home/"+u,
				`C:\Users\`+u,
				"C:/Users/"+u,
			)
		}
	}
	if host := hostname(t); len(host) >= 3 {
		localMarkers = append(localMarkers, "://"+host+"/", "://"+host+":", "@"+host)
		if strings.ContainsAny(host, ".-0123456789") {
			localMarkers = append(localMarkers, host)
		}
	}
	for _, f := range files {
		for _, local := range localMarkers {
			require.NotContains(t, f.content, local, "generated page %s holds a value of this machine", f.name)
		}
	}

	// The generated reference pages, one for each command group, and the single
	// page that they replaced.
	controlReferenceDir := testutil.RepoPath(t, "site", "content", "docs", "reference", "commands")
	legacyControlReferencePath := testutil.RepoPath(t, "site", "content", "docs", "reference", "control-commands.md")
	if *updateGolden {
		require.NoError(t, os.MkdirAll(controlReferenceDir, 0o755))
		entries, err := os.ReadDir(controlReferenceDir)
		require.NoError(t, err)
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") && !expectedNames[entry.Name()] {
				require.NoError(t, os.Remove(filepath.Join(controlReferenceDir, entry.Name())))
			}
		}
		for _, f := range files {
			require.NoError(t, os.WriteFile(filepath.Join(controlReferenceDir, f.name), []byte(f.content), 0o644))
		}
		if err := os.Remove(legacyControlReferencePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			require.NoError(t, err)
		}
		return
	}

	_, err = os.Stat(legacyControlReferencePath)
	assert.ErrorIs(t, err, os.ErrNotExist,
		"legacy single-page reference %s still exists; run: go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden",
		legacyControlReferencePath)

	entries, err := os.ReadDir(controlReferenceDir)
	require.NoError(t, err, "run: go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden")
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			assert.True(t, expectedNames[entry.Name()],
				"stale reference file %q in %s; run: go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden",
				entry.Name(), controlReferenceDir)
		}
	}
	for _, f := range files {
		want, err := os.ReadFile(filepath.Join(controlReferenceDir, f.name))
		require.NoError(t, err, "missing %s; run: go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden", f.name)
		assert.Equal(t, string(want), f.content,
			"%s differs from the command tree; run: go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden", f.name)
	}
}

// hostname returns the host name of this machine, or "" when it is unknown.
func hostname(t *testing.T) string {
	t.Helper()
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

func TestZshCompletionAutoloadsEachSpellingFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX zsh fixture")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is unavailable")
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, name := range []string{"lmx", "leapmux"} {
		require.NoError(t, os.Symlink(exe, filepath.Join(dir, name)))
	}
	generated := runTestCLI(t, "completion", "zsh")
	require.Equal(t, cli.ExitOK, generated.code, generated.stderr)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "_leapmux"), []byte(generated.stdout), 0o600))

	// compinit discovers the file in fpath. Capture the candidates at _describe,
	// where an interactive zsh would present them to the user.
	const probe = `
fpath=("$1" $fpath)
autoload -Uz compinit
compinit -D -i
words=("$2" completi)
CURRENT=2
[[ -n ${_comps[$2]} ]] || { print -u2 "No completion registered for $2"; exit 1; }
_describe() { print -rl -- "${completions[@]}"; }
"${_comps[$2]}"
`
	for _, name := range []string{"lmx", "leapmux"} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), zsh, "-f", "-c", probe, "zsh", dir, name)
			cmd.Dir = dir
			cmd.Env = []string{"HOME=" + dir, "ZDOTDIR=" + dir, "PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), runMainEnv + "=1"}
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
			assert.Contains(t, string(output), "completion:")
		})
	}
}

func TestSetupTerminalInstallsIntoAFreshHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX Bash fixture")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("requires Bash")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	raw := runTestCLI(t, "completion", "bash")
	require.Equal(t, cli.ExitOK, raw.code, raw.stderr)
	generator := filepath.Join(home, "completion-generator")
	testutil.WriteCompletionGenerator(t, generator, version.CurrentIdentity(), raw.stdout)
	source := filepath.Join(home, "leapmux-bin")
	testutil.WriteExecutable(t, source, "#!/bin/sh\nexit 0\n")
	host := devtools.New(devtools.Config{
		Account: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{ID: "fixture", Name: "fixture", Home: home, InstallationID: "bash-example"}), nil
		},
		CommandSource: source,
		Generator:     generator,
		Getenv:        func(string) string { return "" },
		Shells: func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{bash}, Default: bash}
		},
	})
	var out, stderr bytes.Buffer
	ctx := cli.WithLocalSetupHost(t.Context(), host)
	code := runCLI(ctx, []string{"setup", "terminal", "--yes"}, strings.NewReader(""), &out, &stderr, testCLIRunners(t))
	require.Equal(t, cli.ExitOK, code, "%s%s", stderr.String(), out.String())
	installed, err := os.ReadFile(filepath.Join(home, ".local", "share", "leapmux", "shell", "completions", "leapmux.bash"))
	require.NoError(t, err)
	assert.Equal(t, raw.stdout, string(installed))
	assert.FileExists(t, filepath.Join(home, ".local", "share", "leapmux", "shell", "init.bash"))
	rc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	require.NoError(t, err)
	assert.Contains(t, string(rc), "init.bash")
}

func TestBashCompletionFindsStaticCandidatesForEachSpelling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses native POSIX shell autoload")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, name := range []string{"lmx", "leapmux"} {
		require.NoError(t, os.Symlink(exe, filepath.Join(dir, name)))
	}
	const candidate = `
n=$1
COMP_WORDS=("$n" completi)
COMP_CWORD=1
COMP_LINE="$n completi"
COMP_POINT=${#COMP_LINE}
__start_leapmux "$n" completi "$n"
for reply in "${COMPREPLY[@]}"; do
    if [[ "${reply% }" == completion ]]; then
        printf '%s\n' candidate-found
        exit 0
    fi
done
exit 1
`
	var dependency string
	for _, path := range []string{
		"/usr/share/bash-completion/bash_completion",
		"/usr/local/share/bash-completion/bash_completion",
		"/opt/homebrew/share/bash-completion/bash_completion",
	} {
		if _, err := os.Stat(path); err == nil {
			dependency = path
			break
		}
	}
	probe := func(t *testing.T, name, check string, extra ...string) string {
		t.Helper()
		args := append([]string{"--noprofile", "--norc", "-c", check, "bash", name}, extra...)
		cmd := exec.CommandContext(t.Context(), bash, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "BASH_COMPLETION_USER_DIR=" + dir, "PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), runMainEnv + "=1"}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return string(output)
	}
	const loadStdout = `
generated=$("$2" completion bash) || exit
source /dev/stdin <<< "$generated" || exit
complete -p "$1" || exit
`
	t.Run("source stdout", func(t *testing.T) {
		for _, name := range []string{"lmx", "leapmux"} {
			t.Run(name, func(t *testing.T) {
				result := probe(t, name, loadStdout, exe)
				assert.Contains(t, result, "-F __start_leapmux "+name)
			})
		}
	})
	t.Run("candidates from sourced stdout", func(t *testing.T) {
		if dependency == "" {
			t.Skip("bash-completion is unavailable")
		}
		for _, name := range []string{"lmx", "leapmux"} {
			t.Run(name, func(t *testing.T) {
				result := probe(t, name, `source "$3" || exit`+"\n"+loadStdout+candidate, exe, dependency)
				assert.Contains(t, strings.Split(result, "\n"), "candidate-found")
			})
		}
	})
	t.Run("native bash completion", func(t *testing.T) {
		if dependency == "" {
			t.Skip("bash-completion is unavailable")
		}
		script := runTestCLI(t, "completion", "bash")
		require.Equal(t, cli.ExitOK, script.code, script.stderr)
		completions := filepath.Join(dir, "completions")
		require.NoError(t, os.Mkdir(completions, 0o700))
		for _, name := range []string{"lmx", "leapmux"} {
			require.NoError(t, os.WriteFile(filepath.Join(completions, name), []byte(script.stdout), 0o600))
		}
		const load = `
source "$2"
if complete -p "$1" >/dev/null 2>&1; then exit 1; fi
if declare -F _comp_load >/dev/null; then _comp_load "$1"
elif declare -F _completion_loader >/dev/null; then _completion_loader "$1"
else exit 1
fi
complete -p "$1" >/dev/null || exit 1
`
		for _, name := range []string{"lmx", "leapmux"} {
			t.Run(name, func(t *testing.T) {
				result := probe(t, name, load+candidate, dependency)
				assert.Contains(t, strings.Split(result, "\n"), "candidate-found")
			})
		}
	})
}
