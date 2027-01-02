package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestAgentRequestStatusResult_RenderTextFormatting(t *testing.T) {
	var buf bytes.Buffer
	res := agentRequestStatusResult{
		AgentID:        "ag-1234",
		RequestID:      "req-1",
		InputID:        "in-1",
		Status:         "completed",
		TurnOutcome:    "completed",
		AcceptedSeq:    42,
		WaitingForUser: true,
		QueueError:     "retry failed",
		Replies:        []string{"first \x1b[31mreply\x1b[0m", "second reply"},
	}
	require.NoError(t, res.RenderText(&buf))
	out := buf.String()
	assert.Contains(t, out, "status:      completed\n")
	assert.Contains(t, out, "outcome:     completed\n")
	assert.Contains(t, out, "accepted_seq: 42\n")
	assert.Contains(t, out, "waiting:     waiting_for_user\n")
	assert.Contains(t, out, "queue_error: retry failed\n")
	assert.Contains(t, out, "\nfirst reply\n\nsecond reply\n")
}

func TestWrapRetryReceipt_PreservesHubHintsAndAvoidsDuplicateHints(t *testing.T) {
	peer := &control.HubClient{HubURL: "https://hub.example.test"}

	t.Run("does not block withHubHintForPeer on Connect unauthenticated error", func(t *testing.T) {
		unauth := connect.NewError(connect.CodeUnauthenticated, "token expired")
		wrapped := wrapRetryReceipt(unauth, retryStageDuringSend, retryReceipt{
			RequestID:    "req-auth",
			QueryCommand: "leapmux agent request-status ag-1 req-auth",
		})

		var eager *cli.Error
		assert.NotErrorAs(t, wrapped, &eager, "wrapRetryReceipt must not eagerly convert to *cli.Error")

		withHint := withHubHintForPeer(peer, wrapped)
		e := cli.FromError(withHint)
		assert.Equal(t, cli.CodeNotLoggedIn, e.Code)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionNotSent, e.Receipt.Disposition)
		assert.Equal(t, "req-auth", e.Receipt.RequestID)
		assert.Contains(t, strings.Join(e.Hints, "\n"), `leapmux auth login --hub https://hub.example.test`)
		assert.Contains(t, strings.Join(e.Hints, "\n"), "disposition: not_sent (request_id: req-auth)")
	})

	t.Run("does not block withHubHintForPeer on Connect version mismatch error", func(t *testing.T) {
		unimpl := connect.NewError(connect.CodeUnimplemented, "method unknown")
		wrapped := wrapRetryReceipt(unimpl, retryStageDuringSend, retryReceipt{
			RequestID: "req-ver",
		})
		assert.True(t, needsVersionDiagnostic(wrapped))

		e := cli.FromError(withHubHintForPeer(peer, wrapped))
		assert.Equal(t, cli.CodeVersionMismatch, e.Code)
		require.NotNil(t, e.Receipt)
		assert.Contains(t, strings.Join(e.Hints, "\n"), `leapmux version --hub https://hub.example.test`)
	})

	t.Run("does not duplicate HintProvider hints when classified", func(t *testing.T) {
		inner := &stubHintedErr{
			err:   connect.NewError(connect.CodeUnavailable, "worker down"),
			hints: []string{"re-pair worker credential"},
		}
		wrapped := wrapRetryReceipt(inner, retryStageDuringSend, retryReceipt{
			RequestID:    "req-hp",
			RetryCommand: "leapmux agent send ag-1 hi --request-id req-hp",
		})
		e := cli.FromError(wrapped)
		assert.Equal(t, cli.CodeUnavailable, e.Code)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionOutcomeUnknown, e.Receipt.Disposition)
		assert.Equal(t, 1, countStrings(e.Hints, "re-pair worker credential"))
	})

	t.Run("does not mutate an underlying *cli.Error", func(t *testing.T) {
		orig := cli.Newf(cli.CodeUnavailable, "channel dropped").WithHint("orig hint")
		wrapped := wrapRetryReceipt(orig, retryStageDuringSend, retryReceipt{RequestID: "req-immut"})
		e := cli.FromError(wrapped)
		require.NotNil(t, e.Receipt)
		assert.Nil(t, orig.Receipt)
		assert.Equal(t, []string{"orig hint"}, orig.Hints)
	})
}

func TestWrapRetryReceipt_ConflictStageHandling(t *testing.T) {
	conflict := cli.Newf(cli.CodeConflict, "conflict occurred")

	t.Run("during send with explicit request-id attaches request-id collision hint", func(t *testing.T) {
		wrapped := wrapRetryReceipt(conflict, retryStageDuringSend, retryReceipt{
			RequestID:    "req-1",
			Explicit:     true,
			QueryCommand: "leapmux agent request-status ag-1 req-1",
		})
		e := cli.FromError(wrapped)
		assert.Equal(t, cli.CodeConflict, e.Code)
		assert.Nil(t, e.Receipt)
		assert.Contains(t, strings.Join(e.Hints, "\n"), `--request-id "req-1"`)
	})

	t.Run("before send does not attach misleading request-id collision hint", func(t *testing.T) {
		noProviders := cli.Newf(cli.CodeConflict, "no agent providers are installed")
		wrapped := wrapRetryReceipt(noProviders, retryStageBeforeSend, retryReceipt{
			RequestID:    "req-2",
			Explicit:     true,
			RetryCommand: "leapmux agent open --request-id req-2",
		})
		e := cli.FromError(wrapped)
		assert.Equal(t, cli.CodeConflict, e.Code)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionNotSent, e.Receipt.Disposition)
		assert.NotContains(t, strings.Join(e.Hints, "\n"), "belongs to a request with other arguments")
	})

	t.Run("during wait preserves receipt and query_command without collision hint", func(t *testing.T) {
		schemaErr := cli.Newf(cli.CodeConflict, "agent ag-1 did not return output matching --output-schema").
			WithExitCode(cli.ExitWaitEnded)
		wrapped := wrapRetryReceipt(schemaErr, retryStageDuringWait, retryReceipt{
			RequestID:    "req-3",
			Explicit:     true,
			QueryCommand: "leapmux agent request-status ag-1 req-3",
			RetryCommand: "leapmux agent send ag-1 --wait --request-id req-3 hi",
		})
		e := cli.FromError(wrapped)
		assert.Equal(t, cli.CodeConflict, e.Code)
		assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionInProgress, e.Receipt.Disposition)
		assert.Equal(t, "leapmux agent request-status ag-1 req-3", e.Receipt.QueryCommand)
		assert.NotContains(t, strings.Join(e.Hints, "\n"), "belongs to a request with other arguments")
		assert.Contains(t, strings.Join(e.Hints, "\n"), "check status: leapmux agent request-status ag-1 req-3")
	})

	t.Run("during send with auto-generated request-id and no created agent returns raw error", func(t *testing.T) {
		wrapped := wrapRetryReceipt(conflict, retryStageDuringSend, retryReceipt{
			RequestID: "req-auto",
			Explicit:  false,
		})
		assert.Same(t, conflict, wrapped)
	})

	t.Run("during send with auto-generated request-id and created agent preserves receipt", func(t *testing.T) {
		wrapped := wrapRetryReceipt(conflict, retryStageDuringSend, retryReceipt{
			RequestID:      "req-auto-created",
			Explicit:       false,
			CreatedAgentID: "ag-created",
			QueryCommand:   "leapmux agent request-status ag-created req-auto-created",
		})
		e := cli.FromError(wrapped)
		assert.Equal(t, cli.CodeConflict, e.Code)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionOutcomeUnknown, e.Receipt.Disposition)
		assert.Contains(t, strings.Join(e.Hints, "\n"), "agent ag-created was already created")
		assert.NotContains(t, strings.Join(e.Hints, "\n"), "belongs to a request with other arguments")
	})
}

func TestWrapRetryReceipt_ExitStatusPassesThroughUnwrapped(t *testing.T) {
	exitErr := &cli.ExitStatus{Code: cli.ExitWaitEnded}
	wrapped := wrapRetryReceipt(exitErr, retryStageDuringWait, retryReceipt{
		RequestID:    "req-exit",
		RetryCommand: "leapmux terminal run tm-1 --wait --exit --request-id req-exit ls",
	})
	assert.Same(t, exitErr, wrapped)
}

func TestWrapRetryReceipt_CreatedAgentIDNeverReportsNotSent(t *testing.T) {
	t.Run("before-send failure after tab creation reports in_progress", func(t *testing.T) {
		wrapped := wrapRetryReceipt(cli.Newf(cli.CodeNotFound, "agent closed"), retryStageBeforeSend, retryReceipt{
			RequestID:      "req-open-1",
			CreatedAgentID: "ag-created",
			QueryCommand:   "leapmux agent request-status ag-created req-open-1",
			RetryCommand:   "leapmux agent open --message hi --wait --request-id req-open-1",
		})
		e := cli.FromError(wrapped)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionInProgress, e.Receipt.Disposition)
		hints := strings.Join(e.Hints, "\n")
		assert.Contains(t, hints, "agent ag-created was already created")
		assert.Contains(t, hints, "safe retry:")
	})

	t.Run("invalid_argument during send after tab creation reports in_progress", func(t *testing.T) {
		wrapped := wrapRetryReceipt(cli.Newf(cli.CodeInvalidArgument, "unsupported attachment"), retryStageDuringSend, retryReceipt{
			RequestID:      "req-open-2",
			CreatedAgentID: "ag-created",
			QueryCommand:   "leapmux agent request-status ag-created req-open-2",
			RetryCommand:   "leapmux agent fork ag-src --attach bad.bin --request-id req-open-2",
		})
		e := cli.FromError(wrapped)
		require.NotNil(t, e.Receipt)
		assert.Equal(t, dispositionInProgress, e.Receipt.Disposition)
		assert.Contains(t, strings.Join(e.Hints, "\n"), "agent ag-created was already created")
	})

	t.Run("explicit conflict during send after tab creation still gives request-id collision hint", func(t *testing.T) {
		wrapped := wrapRetryReceipt(cli.Newf(cli.CodeConflict, "input conflict"), retryStageDuringSend, retryReceipt{
			RequestID:      "req-open-3",
			Explicit:       true,
			CreatedAgentID: "ag-created",
			QueryCommand:   "leapmux agent request-status ag-created req-open-3",
		})
		e := cli.FromError(wrapped)
		assert.Nil(t, e.Receipt)
		assert.Contains(t, strings.Join(e.Hints, "\n"), `--request-id "req-open-3"`)
	})
}

func captureTestInvocation(t *testing.T, use string, flags func(*pflag.FlagSet), args ...string) *cli.Invocation {
	t.Helper()
	var captured *cli.Invocation
	leaf := cli.NewLeaf(cli.Leaf{
		Use:   use,
		Short: "test",
		Flags: flags,
		Run: func(inv *cli.Invocation) (any, error) {
			captured = inv
			return nil, nil
		},
	})
	root := cli.Group("leapmux", "test", leaf)
	var out, errOut bytes.Buffer
	err := cli.Run(context.Background(), root, append([]string{strings.Fields(use)[0]}, args...), strings.NewReader(""), &out, &errOut)
	require.NoError(t, err)
	require.NotNil(t, captured)
	return captured
}

func TestRetryCommandBuilders_IncludeAllSchemaWorkspaceAndTerminalWaitFlags(t *testing.T) {
	t.Run("agent send includes output-schema, schema-retries, and native shell quoting", func(t *testing.T) {
		inv := captureTestInvocation(t, "send <agent> [text]", func(fs *pflag.FlagSet) {
			fs.StringArray("attach", nil, "")
			fs.String("at", "", "")
			fs.Bool("queue", false, "")
			fs.Bool("steer", false, "")
			fs.Bool("preempt", false, "")
			fs.Bool("all", false, "")
			fs.Duration("timeout", 0, "")
			addOutputSchemaFlags(fs)
		}, "ag-1", "--output-schema", "my schema.json", "--schema-retries", "4", "--timeout", "30s", "--", "-leading dash 'quote'")

		got := buildAgentSendRetryCmd(inv, "ag-1", "-leading dash 'quote'", true, "req-1")
		quoted := `'-leading dash '\''quote'\'''`
		if runtime.GOOS == "windows" {
			quoted = `'-leading dash ''quote'''`
		}
		assert.Equal(t, "leapmux agent send ag-1 --timeout 30s --output-schema 'my schema.json' --schema-retries 4 --wait --exact-attempt --request-id req-1 -- "+quoted, got)
	})

	t.Run("agent send repeats the delivery option", func(t *testing.T) {
		for _, flag := range []string{"--queue", "--steer", "--preempt", ""} {
			args := []string{"ag-1"}
			want := "leapmux agent send ag-1 "
			if flag != "" {
				args, want = append(args, flag), want+flag+" "
			}
			inv := captureTestInvocation(t, "send <agent> [text]", func(fs *pflag.FlagSet) {
				for _, name := range []string{"queue", "steer", "preempt", "all"} {
					fs.Bool(name, false, "")
				}
				fs.StringArray("attach", nil, "")
				fs.String("at", "", "")
				fs.Duration("timeout", 0, "")
				addOutputSchemaFlags(fs)
			}, args...)
			assert.Equal(t, want+"--exact-attempt --request-id req-1 hi", buildAgentSendRetryCmd(inv, "ag-1", "hi", false, "req-1"))
		}
	})

	t.Run("agent open and fork include frozen placement, schema-retries, fresh, and prompt", func(t *testing.T) {
		openInv := captureTestInvocation(t, "open [prompt]", func(fs *pflag.FlagSet) {
			for _, name := range []string{
				"provider", "model", "effort", "permission-mode", "permissions", "title",
				"message", "resume", "dir", "worktree", "use-worktree",
				"checkout", "new-branch", "base", "workspace", "tile", "worker",
				"before", "after", "parent",
			} {
				fs.String(name, "", "")
			}
			fs.StringArray("option", nil, "")
			for _, name := range []string{"first", "last", "focus", "no-focus", "wait", "all"} {
				fs.Bool(name, false, "")
			}
			fs.Duration("timeout", 0, "")
			addOutputSchemaFlags(fs)
		}, "--wait", "--schema-retries", "3", "--", "-audit this")

		frozenOpen := &launchReplayPlacement{
			placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1", TileID: "tile-1", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED},
			dir:       "/repo",
			provider:  "claude",
			hash:      "deadbeef",
		}
		openCmd := formatAgentOpenRetryCmd(openInv, "req-open", frozenOpen)
		assert.Contains(t, openCmd, "--provider claude")
		assert.Contains(t, openCmd, "--workspace id:ws-1")
		assert.Contains(t, openCmd, "--worker id:worker-1")
		assert.Contains(t, openCmd, "--tile id:tile-1")
		assert.Contains(t, openCmd, "--top-level")
		assert.Contains(t, openCmd, "--attention muted")
		assert.Contains(t, openCmd, "--dir /repo")
		assert.Contains(t, openCmd, "--"+launchReplayHashFlag+" deadbeef")
		assert.Contains(t, openCmd, "--schema-retries 3")
		assert.Contains(t, openCmd, "--request-id req-open")
		assert.True(t, strings.HasSuffix(openCmd, `-- '-audit this'`), "got: %s", openCmd)

		forkInv := captureTestInvocation(t, "fork <agent> [prompt]", func(fs *pflag.FlagSet) {
			for _, name := range []string{
				"model", "effort", "permission-mode", "permissions", "title",
				"message", "dir", "worktree", "use-worktree",
				"checkout", "new-branch", "base", "workspace", "tile", "worker",
				"before", "after", "parent",
			} {
				fs.String(name, "", "")
			}
			fs.StringArray("option", nil, "")
			for _, name := range []string{"first", "last", "focus", "no-focus", "wait", "all", "fresh"} {
				fs.Bool(name, false, "")
			}
			fs.Duration("timeout", 0, "")
			addOutputSchemaFlags(fs)
		}, "ag-src", "continue plan", "--fresh", "--wait", "--schema-retries", "1")

		frozenFork := &launchReplayPlacement{
			placement: placement{WorkspaceID: "ws-2", WorkerID: "worker-2", ParentTabID: "parent-1"},
			sourceID:  "ag-src",
			dir:       "/repo",
			hash:      "cafebabe",
		}
		forkCmd := formatAgentForkRetryCmd(forkInv, "req-fork", frozenFork)
		assert.Contains(t, forkCmd, "leapmux agent fork id:ag-src")
		assert.Contains(t, forkCmd, "--workspace id:ws-2")
		assert.Contains(t, forkCmd, "--parent id:parent-1")
		assert.Contains(t, forkCmd, "--fresh")
		assert.Contains(t, forkCmd, "--schema-retries 1")
		assert.Contains(t, forkCmd, "--request-id req-fork")
		assert.True(t, strings.HasSuffix(forkCmd, `'continue plan'`), "got: %s", forkCmd)
	})

	t.Run("nil invocation does not panic for open or fork retry builders", func(t *testing.T) {
		assert.Equal(t, "leapmux agent open --request-id req-open", formatAgentOpenRetryCmd(nil, "req-open", nil))
		assert.Equal(t, "leapmux agent fork --request-id req-fork", formatAgentForkRetryCmd(nil, "req-fork", nil))
	})

	t.Run("terminal run includes change and after-offset", func(t *testing.T) {
		inv := captureTestInvocation(t, "run <terminal> [command]", terminalRunWaitFlags.register, "tm-1", "make test", "--change", "--after-offset", "1024", "--timeout", "1m")

		got := buildTerminalRunRetryCmd(inv, "tm-1", "make test", true, "req-tm")
		assert.Equal(t,
			"leapmux terminal run tm-1 --wait --change --after-offset 1024 --timeout 1m0s --request-id req-tm 'make test'",
			got,
		)
	})
}

func findSubcommand(t *testing.T, parent *cobra.Command, name string) *cobra.Command {
	t.Helper()
	for _, sub := range parent.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	t.Fatalf("subcommand %q not found under %q", name, parent.Name())
	return nil
}

func captureInvocationFromRealLeaf(t *testing.T, realLeaf *cobra.Command, args ...string) *cli.Invocation {
	t.Helper()
	var captured *cli.Invocation
	leaf := cli.NewLeaf(cli.Leaf{
		Use:   realLeaf.Use,
		Short: realLeaf.Short,
		Flags: func(fs *pflag.FlagSet) {
			realLeaf.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
				// A copy, because cobra keys the completion of an enum flag
				// by the *pflag.Flag itself: the real leaf already registered
				// it, and a second registration of the same flag panics.
				copied := *f
				fs.AddFlag(&copied)
			})
		},
		Run: func(inv *cli.Invocation) (any, error) {
			captured = inv
			return nil, nil
		},
	})
	root := cli.Group("leapmux", "test", leaf)
	var out, errOut bytes.Buffer
	err := cli.Run(context.Background(), root, append([]string{realLeaf.Name()}, args...), strings.NewReader(""), &out, &errOut)
	require.NoError(t, err)
	require.NotNil(t, captured)
	return captured
}

// TestRetryCommandBuilders_CoverEveryCommandFlag verifies that every local
// non-persistent flag on each retryable command is either emitted by its retry
// builder or explicitly documented as excluded. Adding a new flag to one of
// these commands without updating its builder (or exclusion table) fails here.
func TestRetryCommandBuilders_CoverEveryCommandFlag(t *testing.T) {
	type commandCase struct {
		name           string
		leaf           func() *cobra.Command
		positionalArgs []string
		// excluded lists local flags intentionally omitted from the flag loop,
		// mapped to the reason they are excluded.
		excluded map[string]string
		build    func(inv *cli.Invocation) string
	}

	cases := []commandCase{
		{
			name:           "agent send",
			leaf:           func() *cobra.Command { return findSubcommand(t, newAgentCommand(), "send") },
			positionalArgs: []string{"ag-1", "hello"},
			excluded: map[string]string{
				requestIDFlag:        "emitted from the requestID parameter rather than the flag value",
				"file":               "message content is already read and inlined as the positional text argument",
				"workspace":          "agentID is already resolved to its canonical tab ID before building the retry command",
				sendExactAttemptFlag: "every generated retry pins the original attempt",
			},
			build: func(inv *cli.Invocation) string {
				return buildAgentSendRetryCmd(inv, "ag-1", "hello", boolFlag(inv, "wait"), "req-send")
			},
		},
		{
			name: "agent open",
			leaf: func() *cobra.Command { return findSubcommand(t, newAgentCommand(), "open") },
			excluded: map[string]string{
				requestIDFlag:        "emitted from the requestID parameter rather than the flag value",
				launchReplayHashFlag: "calculated from the resolved request before dispatch",
				"file":               "non-replayable input rejected by agentLaunchCanReplay",
				"attach":             "non-replayable input rejected by agentLaunchCanReplay",
				outputSchemaFlag:     "non-replayable input rejected by agentLaunchCanReplay",
				"provider":           "emitted from the frozen resolved provider",
				roleFlag:             "emitted from the frozen resolved role",
				"workspace":          "emitted from the frozen resolved placement",
				"worker":             "emitted from the frozen resolved placement",
				"tile":               "emitted from the frozen resolved placement",
				"dir":                "emitted from the frozen resolved working directory",
				"scratch":            "exclusive with the frozen directory, covered by TestAgentOpenReceiptFreezesResolvedPlacementAndProvider",
				"before":             "emitted from the frozen resolved anchor position",
				"after":              "emitted from the frozen resolved anchor position",
				"parent":             "emitted from the frozen resolved parent",
				"child":              "resolved into frozen --parent or --top-level",
				"top-level":          "emitted from the frozen resolved parent",
				"attention":          "emitted from the frozen resolved placement",
			},
			build: func(inv *cli.Invocation) string {
				return formatAgentOpenRetryCmd(inv, "req-open", &launchReplayPlacement{
					roleID:    "role-1",
					placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1", TileID: "tile-1", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL},
					dir:       "/repo", additionalDirs: inv.StringArray("add-dir"), provider: "claude",
					hash: "hash-open",
				})
			},
		},
		{
			name:           "agent fork",
			leaf:           func() *cobra.Command { return findSubcommand(t, newAgentCommand(), "fork") },
			positionalArgs: []string{"ag-src"},
			excluded: map[string]string{
				requestIDFlag:        "emitted from the requestID parameter rather than the flag value",
				launchReplayHashFlag: "calculated from the resolved request before dispatch",
				"file":               "non-replayable input rejected by agentLaunchCanReplay",
				"attach":             "non-replayable input rejected by agentLaunchCanReplay",
				outputSchemaFlag:     "non-replayable input rejected by agentLaunchCanReplay",
				roleFlag:             "emitted from the frozen resolved role",
				"workspace":          "emitted from the frozen resolved placement",
				"worker":             "emitted from the frozen resolved placement",
				"tile":               "emitted from the frozen resolved placement",
				"dir":                "emitted from the frozen resolved working directory",
				"scratch":            "exclusive with the frozen directory, covered by TestAgentOpenReceiptFreezesResolvedPlacementAndProvider",
				"before":             "emitted from the frozen resolved anchor position",
				"after":              "emitted from the frozen resolved anchor position",
				"parent":             "emitted from the frozen resolved parent",
				"child":              "resolved into frozen --parent or --top-level",
				"top-level":          "emitted from the frozen resolved parent",
				"attention":          "emitted from the frozen resolved placement",
			},
			build: func(inv *cli.Invocation) string {
				return formatAgentForkRetryCmd(inv, "req-fork", &launchReplayPlacement{
					placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1", TileID: "tile-1", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL},
					sourceID:  "ag-src",
					dir:       "/repo", additionalDirs: inv.StringArray("add-dir"), hash: "hash-fork",
				})
			},
		},
		{
			name:           "terminal run",
			leaf:           func() *cobra.Command { return findSubcommand(t, newTerminalCommand(), "run") },
			positionalArgs: []string{"tm-1", "echo ok"},
			excluded: map[string]string{
				requestIDFlag: "emitted from the requestID parameter rather than the flag value",
				"file":        "command text is already read and inlined as the positional command argument",
			},
			build: func(inv *cli.Invocation) string {
				return buildTerminalRunRetryCmd(inv, "tm-1", "echo ok", boolFlag(inv, "wait"), "req-run")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leaf := tc.leaf()
			localFlags := leaf.LocalNonPersistentFlags()

			// Guard against stale entries in the exclusion map.
			for name := range tc.excluded {
				require.NotNil(t, localFlags.Lookup(name), "excluded flag --%s no longer exists on %s", name, tc.name)
			}

			args := append([]string(nil), tc.positionalArgs...)
			type expectedFlag struct {
				name  string
				value string // empty for bool flags
			}
			var expected []expectedFlag

			localFlags.VisitAll(func(f *pflag.Flag) {
				if f.Name == "help" {
					return
				}
				if _, skip := tc.excluded[f.Name]; skip {
					return
				}
				switch f.Value.Type() {
				case "bool":
					args = append(args, "--"+f.Name)
					expected = append(expected, expectedFlag{name: f.Name})
				case "string", "stringArray", "stringSlice":
					val := "val-" + f.Name
					args = append(args, "--"+f.Name, val)
					expected = append(expected, expectedFlag{name: f.Name, value: val})
				case "duration":
					args = append(args, "--"+f.Name, "42s")
					expected = append(expected, expectedFlag{name: f.Name, value: "42s"})
				case "int", "int64", "uint", "uint32", "uint64":
					args = append(args, "--"+f.Name, "7")
					expected = append(expected, expectedFlag{name: f.Name, value: "7"})
				default:
					t.Fatalf("unhandled flag type %q for --%s on %s", f.Value.Type(), f.Name, tc.name)
				}
			})

			require.NotEmpty(t, expected, "%s must have non-excluded flags to verify", tc.name)
			inv := captureInvocationFromRealLeaf(t, leaf, args...)
			got := tc.build(inv)
			tokens := strings.Fields(got)

			assert.Contains(t, tokens, "--"+requestIDFlag, "retry command must emit --%s: %s", requestIDFlag, got)
			for _, exp := range expected {
				flagTok := "--" + exp.name
				idx := slices.Index(tokens, flagTok)
				require.NotEqual(t, -1, idx, "retry command for %s missed flag %s:\n  %s", tc.name, flagTok, got)
				if exp.value != "" {
					require.Less(t, idx+1, len(tokens), "flag %s had no value in: %s", flagTok, got)
					assert.Equal(t, exp.value, tokens[idx+1], "flag %s value mismatch in: %s", flagTok, got)
				}
			}
		})
	}
}

func TestAgentLaunchReceipt_RoutesRecoveryCommandsThroughTheOwningSession(t *testing.T) {
	const command = "leapmux agent launch-status id:attempt-1 --worker id:worker-1"
	for name, tc := range map[string]struct {
		session *session
		want    string
	}{
		"gives no route for a temporary Hub": {
			session: &session{c: &control.HubClient{HubURL: "unix:/tmp/lmx-ephemeral/h.sock"}, ephemeral: true},
		},
		"keeps the route of a persistent Hub": {
			session: &session{c: &control.HubClient{HubURL: "unix:/tmp/lmx-persistent/h.sock"}},
			want:    "leapmux --hub unix:/tmp/lmx-persistent/h.sock agent launch-status id:attempt-1 --worker id:worker-1",
		},
		"keeps the route of a tab socket": {
			session: &session{c: &control.WorkerIPCClient{SocketURL: "unix:/tmp/tab.sock"}},
			want:    controlenv.SocketVariable + "=" + shellquote.POSIX.Arg("unix:/tmp/tab.sock") + " " + command,
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, newAgentLaunchReceipt(tc.session).routeCommand(command))
		})
	}
}

func TestAgentLaunchReceipt_FreezeOfATemporaryHubGivesNoCommand(t *testing.T) {
	p := placement{WorkspaceID: "ws-1", TileID: "root-1", WorkerID: "worker-1"}
	request := &leapmuxv1.OpenAgentRequest{Creation: &leapmuxv1.TabCreation{
		TabId:     "attempt-1",
		Placement: &leapmuxv1.TabPlacement{WorkspaceId: "ws-1", Destination: &leapmuxv1.TabPlacement_TileId{TileId: "root-1"}},
	},
		Launch: &leapmuxv1.AgentLaunch{},
	}
	flags := &agentLaunchFlags{requestID: "request-1"}
	temporary := func() agentLaunchReceipt {
		return newAgentLaunchReceipt(&session{c: &control.HubClient{HubURL: "unix:/tmp/expired.sock"}, ephemeral: true})
	}
	freeze := func(t *testing.T, receipt *agentLaunchReceipt, args ...string) error {
		inv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"), args...)
		return receipt.freeze(inv, request, p, flags, "")
	}

	t.Run("records the attempt and gives no retry command", func(t *testing.T) {
		receipt := temporary()
		require.NoError(t, freeze(t, &receipt, "--provider", "claude", "--message", "Run tests"))
		assert.Equal(t, "attempt-1", receipt.attemptID)
		assert.Equal(t, "worker-1", receipt.workerID)
		assert.Empty(t, receipt.retryCommand)
	})

	t.Run("states why a refused replay gives no status command", func(t *testing.T) {
		receipt := temporary()
		err := freeze(t, &receipt, "--provider", "claude", "--file", "prompt.md", "--"+launchReplayHashFlag, "abc")
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		assert.Equal(t, []string{launchRouteEnded}, cli.FromError(err).Hints)
	})

	t.Run("states why a changed replay gives no status command", func(t *testing.T) {
		receipt := temporary()
		err := freeze(t, &receipt, "--provider", "claude", "--message", "Run tests", "--"+launchReplayHashFlag, "abc")
		assert.Equal(t, cli.CodeConflict, cli.FromError(err).Code)
		assert.Equal(t, []string{launchRouteEnded}, cli.FromError(err).Hints)
	})

	t.Run("keeps the status hint of a persistent Hub", func(t *testing.T) {
		persistent := newAgentLaunchReceipt(&session{c: &control.HubClient{HubURL: "unix:/tmp/live.sock"}})
		err := freeze(t, &persistent, "--provider", "claude", "--message", "Run tests", "--"+launchReplayHashFlag, "abc")
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeConflict, e.Code)
		assert.Equal(t, []string{"check status: leapmux --hub unix:/tmp/live.sock agent launch-status id:attempt-1 --worker id:worker-1"}, e.Hints)
		assert.Empty(t, persistent.attemptID, "a refused replay sends no attempt")
	})

	t.Run("renders the retry command of a persistent Hub", func(t *testing.T) {
		persistent := newAgentLaunchReceipt(&session{c: &control.HubClient{HubURL: "unix:/tmp/live.sock"}})
		require.NoError(t, freeze(t, &persistent, "--provider", "claude", "--message", "Run tests"))
		assert.Equal(t, "attempt-1", persistent.attemptID)
		assert.True(t, strings.HasPrefix(persistent.retryCommand, "leapmux --hub unix:/tmp/live.sock agent open "), persistent.retryCommand)
		assert.Contains(t, persistent.retryCommand, "--"+launchReplayHashFlag+" ")
	})
}

func TestAgentLaunchReceipt_FinishErrorExplainsATemporaryHub(t *testing.T) {
	lost := connect.NewError(connect.CodeUnavailable, "the launch reply was lost")
	uncertain := wrapRetryReceipt(lost, retryStageDuringSend, retryReceipt{RequestID: "request-1"})
	temporary := agentLaunchReceipt{attemptID: "attempt-1", ephemeral: true}
	hintsOf := func(t *testing.T, err error) []string {
		var status *cli.ExitStatus
		require.NotErrorAs(t, err, &status, "the error must keep its envelope")
		return cli.FromError(err).Hints
	}

	t.Run("returns the error of another session as it is", func(t *testing.T) {
		assert.Same(t, uncertain, (agentLaunchReceipt{attemptID: "attempt-1"}).finishError(uncertain, false))
	})

	t.Run("reports the attempt of a launch that the Worker did not confirm", func(t *testing.T) {
		err := temporary.finishError(uncertain, false)
		assert.Equal(t, []string{
			"disposition: outcome_unknown (request_id: request-1)",
			"the attempted agent ID was attempt-1",
			launchRouteEnded,
		}, hintsOf(t, err))
	})

	t.Run("omits the attempt after the Worker confirmed the agent", func(t *testing.T) {
		err := temporary.finishError(uncertain, true)
		assert.Equal(t, []string{
			"disposition: outcome_unknown (request_id: request-1)",
			launchRouteEnded,
		}, hintsOf(t, err))
	})

	t.Run("returns a launch that was not sent as it is", func(t *testing.T) {
		notSent := wrapRetryReceipt(cli.Usagef("a launch replay requires the original inline inputs"), retryStageBeforeSend, retryReceipt{RequestID: "request-1"})
		require.Equal(t, dispositionNotSent, cli.FromError(notSent).Receipt.Disposition)
		assert.Same(t, notSent, temporary.finishError(notSent, false))
	})

	t.Run("keeps the cause, the receipt and the hints of the error", func(t *testing.T) {
		refused := wrapRetryReceipt(&forkHintError{err: lost, hint: "wait for the source agent to finish"}, retryStageDuringSend, retryReceipt{RequestID: "request-1"})
		err := temporary.finishError(refused, true)
		var connectErr *connect.Error
		assert.ErrorAs(t, err, &connectErr)
		var failed *retryReceiptError
		require.ErrorAs(t, err, &failed)
		assert.Same(t, cli.FromError(refused).Receipt, failed.receipt)
		assert.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code)
		assert.Equal(t, []string{
			"disposition: outcome_unknown (request_id: request-1)",
			launchRouteEnded,
			"wait for the source agent to finish",
		}, hintsOf(t, err))
	})
}

// TestAgentLaunchOfATemporaryHubGivesNoRecoveryCommand drives the launch of
// `agent open` against a Hub on a local socket, which is the transport of a
// temporary Hub. The Worker records the launch and loses the reply. A session
// that closes that Hub with the command gives no recovery command, and a
// session that keeps it gives two commands that reach the attempt.
func TestAgentLaunchOfATemporaryHubGivesNoRecoveryCommand(t *testing.T) {
	for name, ephemeral := range map[string]bool{"temporary Hub": true, "persistent Hub": false} {
		t.Run(name, func(t *testing.T) {
			state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
			worker := &launchRecoveryWorker{}
			harness := startLocalHubChannelHarness(t, &recordingHub{layout: state, workers: workerRows("worker-A"), canonicalPlacement: true}, worker)
			t.Setenv(controlenv.AgentProviderVariable, "claude")

			inv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"),
				"--provider", "claude", "--workspace", "id:ws-1", "--tile", "id:root-1", "--worker", "id:worker-A",
				"--dir", "/repo", "--request-id", "original-attempt")
			flags, err := parseAgentLaunchFlags(inv)
			require.NoError(t, err)
			client, err := control.NewClient(harness.url)
			require.NoError(t, err)
			configurePeer(client, inv)
			ctx, cancel := rpcDeadline(t.Context())
			s := &session{inv: inv, c: client, ctx: ctx, cancel: cancel, located: newLocatedTabCache(), ephemeral: ephemeral}

			_, _, err = launchAgent(inv, s, s, placement{WorkspaceID: "ws-1", TileID: "root-1", WorkerID: "worker-A"}, "/repo", flags)
			opens, _ := worker.recorded()
			require.Len(t, opens, 1, "exactly one launch must reach the Worker")
			attempt := opens[0].GetCreation().GetTabId()
			failed := cli.FromError(err)
			require.Equal(t, cli.CodeUnavailable, failed.Code)
			require.NotNil(t, failed.Receipt)
			assert.Equal(t, "original-attempt", failed.Receipt.RequestID)
			assert.Equal(t, dispositionOutcomeUnknown, failed.Receipt.Disposition)

			var out, errOut, text bytes.Buffer
			(&cli.Printer{Out: &out, Err: &errOut, Format: cli.FormatJSON}).Failure(failed)
			(&cli.Printer{Out: &text, Err: &text, Format: cli.FormatText}).Failure(failed)

			if ephemeral {
				assert.Empty(t, failed.Receipt.QueryCommand)
				assert.Empty(t, failed.Receipt.RetryCommand)
				assert.Equal(t, []string{
					"disposition: outcome_unknown (request_id: original-attempt)",
					"the attempted agent ID was " + attempt,
					launchRouteEnded,
				}, failed.Hints)
				assert.NotContains(t, out.String(), "query_command")
				assert.NotContains(t, out.String(), "retry_command")
				assert.NotContains(t, text.String(), "leapmux")
				assert.Contains(t, text.String(), "hint: "+launchRouteEnded)
				return
			}

			route := "leapmux --hub " + shellquote.POSIX.Arg(harness.url) + " "
			assert.Equal(t, route+"agent launch-status id:"+attempt+" --worker id:worker-A", failed.Receipt.QueryCommand)
			assert.True(t, strings.HasPrefix(failed.Receipt.RetryCommand, route+"agent open "), failed.Receipt.RetryCommand)
			status := runControl(t, strings.Fields(failed.Receipt.QueryCommand)[1:]...).Data(t)
			assert.Equal(t, "unknown", status["status"])
			assert.Equal(t, attempt, status["attempt_id"])
		})
	}
}

// launchSessionOf returns a session of the tab-socket harness, with the
// invocation and the launch flags of `agent open args...`. ephemeral states
// that the session started a temporary Hub which closes with the command. Call
// it after startAgentWorker set the socket of the harness.
func launchSessionOf(t *testing.T, ephemeral bool, args ...string) (*session, *cli.Invocation, *agentLaunchFlags) {
	t.Helper()
	inv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"), args...)
	flags, err := parseAgentLaunchFlags(inv)
	require.NoError(t, err)
	client, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	configurePeer(client, inv)
	ctx, cancel := context.WithCancel(t.Context())
	s := &session{inv: inv, c: client, ctx: ctx, cancel: cancel, located: newLocatedTabCache(), ephemeral: ephemeral}
	t.Cleanup(s.Close)
	return s, inv, flags
}

// waitedLaunch finishes the launch of agentID, which the Worker confirmed on
// worker-A in ws-1 below parentID, by sending the message that the launch waits
// for. The receipt is the one the launch froze before the Worker answered.
func waitedLaunch(t *testing.T, s *session, inv *cli.Invocation, flags *agentLaunchFlags, agentID, parentID string) error {
	t.Helper()
	p := placement{WorkspaceID: "ws-1", TileID: "root-1", WorkerID: "worker-A", ParentTabID: parentID}
	receipt := newAgentLaunchReceipt(s)
	require.NoError(t, receipt.freeze(inv, &leapmuxv1.OpenAgentRequest{Creation: &leapmuxv1.TabCreation{
		TabId:     agentID,
		Placement: &leapmuxv1.TabPlacement{WorkspaceId: p.WorkspaceID, ParentTabId: parentID, Destination: &leapmuxv1.TabPlacement_TileId{TileId: p.TileID}},
	},
		Launch: &leapmuxv1.AgentLaunch{},
	}, p, flags, ""))
	_, err := finishAgentLaunch(inv, s, p, &openAgentResult{
		Agent: &leapmuxv1.AgentInfo{Id: agentID, WorkerId: "worker-A"}, TileID: p.TileID, Position: "a1",
	}, flags, agentLaunchMeta{verb: "opened", receipt: receipt})
	return err
}

// unreadableQueueWorker is the activityWorker whose queue cannot be read once
// the Worker received its second message. The second turn of a wait then fails.
type unreadableQueueWorker struct {
	*activityWorker
	received int
}

func (w *unreadableQueueWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() == leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
		w.mu.Lock()
		w.received++
		if w.received == 2 {
			w.queueReadCode = codes.Unavailable
		}
		w.mu.Unlock()
	}
	w.activityWorker.DispatchWith(ctx, caller, req, rw)
}

// TestWaitedLaunchOfATemporaryHubGivesNoRecoveryCommand runs the waited
// message of `agent open --wait` against the tab-socket harness, in a session
// that closes its Hub with the command and in one that keeps it.
func TestWaitedLaunchOfATemporaryHubGivesNoRecoveryCommand(t *testing.T) {
	const schema = `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`
	for name, ephemeral := range map[string]bool{"temporary Hub": true, "persistent Hub": false} {
		t.Run(name, func(t *testing.T) {
			launchArgs := func(extra ...string) []string {
				return append([]string{"--provider", "claude", "--workspace", "ws-1", "--worker", "id:worker-A", "--wait", "--timeout", "30s", "--no-focus"}, extra...)
			}
			// socketRoute is the prefix that routes a command to the harness.
			socketRoute := func() string {
				return expectedSocketPrefix()
			}

			t.Run("reports a reply that fails the output schema", func(t *testing.T) {
				id := fullTestID("ag-launch-schema")
				w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
				startAgentWorker(t, id, w)
				s, inv, flags := launchSessionOf(t, ephemeral, launchArgs("--message", "Check build",
					"--output-schema", schema, "--schema-retries", "0", "--request-id", "schema-zero")...)
				route := socketRoute()
				ctx := testutil.DeadlineContext(t)
				settled := make(chan error, 1)
				go func() {
					select {
					case in := <-w.enqueued:
						w.setState(id, working)
						w.deliver(in.GetInputId(), false, replyRow(0, "not valid json"))
						w.setState(id, idle)
						settled <- nil
					case <-ctx.Done():
						settled <- ctx.Err()
					}
				}()

				failed := cli.FromError(waitedLaunch(t, s, inv, flags, id, ""))
				require.NoError(t, receive(t, ctx, settled))
				assert.Equal(t, cli.CodeConflict, failed.Code)
				assert.Equal(t, cli.ExitWaitEnded, failed.ExitCode())
				require.NotNil(t, failed.Receipt)
				assert.Equal(t, "schema-zero", failed.Receipt.RequestID)
				assert.Equal(t, dispositionInProgress, failed.Receipt.Disposition)
				assert.Empty(t, failed.Receipt.RetryCommand)
				if ephemeral {
					assert.Empty(t, failed.Receipt.QueryCommand)
					assert.Equal(t, []string{
						"increase --schema-retries",
						"disposition: in_progress (request_id: schema-zero)",
						"agent " + id + " was already created",
						launchRouteEnded,
					}, failed.Hints)
					return
				}
				assert.Equal(t, route+"leapmux agent request-status "+id+" schema-zero", failed.Receipt.QueryCommand)
				assert.Contains(t, failed.Hints, "check status: "+route+"leapmux agent request-status "+id+" schema-zero")
				assert.Contains(t, failed.Hints, "inspect the transcript with `leapmux agent messages "+cli.ShortID(id)+"` or increase --schema-retries")
				assert.NotContains(t, failed.Hints, launchRouteEnded)
			})

			t.Run("reports an agent that waits for an answer after a corrective turn", func(t *testing.T) {
				id := fullTestID("ag-launch-wait")
				w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
				startAgentWorker(t, id, w)
				s, inv, flags := launchSessionOf(t, ephemeral, launchArgs("--message", "Check build",
					"--output-schema", schema, "--schema-retries", "1", "--request-id", "schema-wait")...)
				route := socketRoute()
				var out, errOut bytes.Buffer
				inv.Printer = &cli.Printer{Out: &out, Err: &errOut, Format: cli.FormatJSON}
				ctx := testutil.DeadlineContext(t)
				answered := make(chan error, 1)
				go func() {
					for _, turn := range []struct {
						reply string
						state leapmuxv1.AgentActivityState
					}{{"not valid json", idle}, {"May I run the tool?", waiting}} {
						select {
						case in := <-w.enqueued:
							w.setState(id, working)
							w.deliver(in.GetInputId(), turn.state == waiting, replyRow(0, turn.reply))
							w.setState(id, turn.state)
						case <-ctx.Done():
							answered <- ctx.Err()
							return
						}
					}
					answered <- nil
				}()

				var status *cli.ExitStatus
				require.ErrorAs(t, waitedLaunch(t, s, inv, flags, id, "parent-1"), &status)
				require.NoError(t, receive(t, ctx, answered))
				assert.Equal(t, cli.ExitWaitEnded, status.Code)
				data := envelopeData(t, out.Bytes())
				assert.Equal(t, id, data["id"])
				assert.Equal(t, "parent-1", data["parent_tab_id"])
				receipt, ok := data["receipt"].(map[string]any)
				require.True(t, ok, "a wait that did not settle prints its receipt: %s", out.String())
				assert.Equal(t, "schema-wait:schema-retry:1", receipt["request_id"])
				assert.Equal(t, dispositionInProgress, receipt["disposition"])
				if ephemeral {
					assert.NotContains(t, receipt, "query_command")
					assert.Equal(t, "reply failed --output-schema validation (attempt 1/2); requesting correction\n"+
						"agent "+id+" waits for an answer to a permission prompt\n"+
						"disposition: in_progress (request_id: schema-wait:schema-retry:1)\n"+launchRouteEnded+"\n", errOut.String())
					return
				}
				assert.Equal(t, route+"leapmux agent request-status "+id+" schema-wait:schema-retry:1", receipt["query_command"])
				assert.Contains(t, errOut.String(), `list it with "`+route+`leapmux agent requests `+id+`"`)
				assert.Contains(t, errOut.String(), "check status: "+route+"leapmux agent request-status "+id+" schema-wait:schema-retry:1")
			})

			t.Run("refuses a message to an agent that already waits", func(t *testing.T) {
				id := fullTestID("ag-launch-busy")
				w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: waiting})
				startAgentWorker(t, id, w)
				s, inv, flags := launchSessionOf(t, ephemeral, launchArgs("--message", "Run tests")...)
				route := socketRoute()

				failed := cli.FromError(waitedLaunch(t, s, inv, flags, id, ""))
				assert.Equal(t, cli.CodeAgentWaiting, failed.Code)
				assert.Equal(t, cli.ExitRefused, failed.ExitCode())
				require.NotNil(t, failed.Receipt)
				assert.Equal(t, flags.requestID, failed.Receipt.RequestID)
				assert.Equal(t, dispositionInProgress, failed.Receipt.Disposition)
				if ephemeral {
					assert.Empty(t, failed.Receipt.QueryCommand)
					assert.Empty(t, failed.Receipt.RetryCommand)
					assert.Equal(t, []string{
						"disposition: in_progress (request_id: " + flags.requestID + ")",
						"agent " + id + " was already created",
						launchRouteEnded,
					}, failed.Hints)
					return
				}
				assert.Equal(t, route+"leapmux agent request-status "+id+" "+flags.requestID, failed.Receipt.QueryCommand)
				assert.True(t, strings.HasPrefix(failed.Receipt.RetryCommand, route+"leapmux agent open "), failed.Receipt.RetryCommand)
				assert.Contains(t, failed.Hints, `list the prompt with "leapmux agent requests `+id+`", answer it, then send the message again`)
			})

			t.Run("reports a message that someone removed", func(t *testing.T) {
				id := fullTestID("ag-launch-removed")
				w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: waiting})}
				startAgentWorker(t, id, &removedInputWorker{w})
				route := socketRoute()
				s, inv, flags := launchSessionOf(t, ephemeral, launchArgs("--message", "Run tests", "--request-id", "removed-1")...)

				failed := cli.FromError(waitedLaunch(t, s, inv, flags, id, ""))
				assert.Equal(t, cli.CodeNotFound, failed.Code)
				assert.Equal(t, cli.ExitWaitEnded, failed.ExitCode())
				require.NotNil(t, failed.Receipt)
				assert.Equal(t, "removed-1", failed.Receipt.RequestID)
				assert.Equal(t, dispositionInProgress, failed.Receipt.Disposition)
				if ephemeral {
					assert.Equal(t, []string{
						"disposition: in_progress (request_id: removed-1)",
						"agent " + id + " was already created",
						launchRouteEnded,
					}, failed.Hints)
					return
				}
				assert.Equal(t, route+"leapmux agent request-status "+id+" removed-1", failed.Receipt.QueryCommand)
				assert.Contains(t, failed.Hints, "send the message again with a new --request-id")
			})

			t.Run("reports a failed corrective turn", func(t *testing.T) {
				id := fullTestID("ag-launch-failed")
				w := &unreadableQueueWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})}
				startAgentWorker(t, id, w)
				s, inv, flags := launchSessionOf(t, ephemeral, launchArgs("--message", "Check build",
					"--output-schema", schema, "--schema-retries", "1", "--request-id", "schema-fail")...)
				route := socketRoute()
				ctx := testutil.DeadlineContext(t)
				settled := make(chan error, 1)
				go func() {
					select {
					case in := <-w.enqueued:
						w.setState(id, working)
						w.deliver(in.GetInputId(), false, replyRow(0, "not valid json"))
						w.setState(id, idle)
						settled <- nil
					case <-ctx.Done():
						settled <- ctx.Err()
					}
				}()

				failed := cli.FromError(waitedLaunch(t, s, inv, flags, id, ""))
				require.NoError(t, receive(t, ctx, settled))
				require.NotNil(t, failed.Receipt)
				assert.Equal(t, "schema-fail", failed.Receipt.RequestID)
				assert.Equal(t, dispositionInProgress, failed.Receipt.Disposition)
				if ephemeral {
					assert.Equal(t, []string{
						"disposition: in_progress (request_id: schema-fail)",
						"agent " + id + " was already created",
						launchRouteEnded,
					}, failed.Hints)
					return
				}
				assert.Equal(t, route+"leapmux agent request-status "+id+" schema-fail", failed.Receipt.QueryCommand)
				assert.Contains(t, failed.Hints, "check active schema retry status: leapmux agent request-status "+id+" schema-fail:schema-retry:1")
			})
		})
	}
}

func TestAgentRequestStatus_SkipsListMessagesWhenQueued(t *testing.T) {
	agID := fullTestID("ag-queued")
	reqID := "queued-req-1"
	inputID := requestScopedID(reqID, requestScopeAgentSend, agID)
	listMessagesCalls := 0

	startPhase3BIPC(t,
		func(method string, _ []byte) (proto.Message, error) {
			tab := &leapmuxv1.WorkspaceTab{
				Tab:      &leapmuxv1.TabIdent{TabId: agID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
				WorkerId: "worker-A",
			}
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "worker-A", Online: true}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			}
		},
		func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				var req leapmuxv1.ListAgentInputQueueRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				assert.Equal(t, inputID, req.GetReplyInputId())
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot: &leapmuxv1.AgentInputQueueSnapshot{
						Items: []*leapmuxv1.QueuedAgentInput{{
							Id:    inputID,
							State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
						}},
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				listMessagesCalls++
				return nil, assert.AnError
			default:
				return nil, assert.AnError
			}
		},
	)

	// Pass whitespace around request-id to verify trimming derives the exact same inputID.
	status := runControl(t, "agent", "request-status", agID, "  "+reqID+"  ").Data(t)
	assert.Equal(t, "queued", status["status"])
	assert.Equal(t, reqID, status["request_id"])
	assert.Equal(t, inputID, status["input_id"])
	assert.Equal(t, 0, listMessagesCalls, "ListAgentMessages must be skipped while input is still in queue")
}

func TestAgentRequestStatus_CanonicalTransitionAndUserMessageRowPreservesReplies(t *testing.T) {
	agID := fullTestID("ag-canon")
	reqID := "canon-req-1"
	inputID := requestScopedID(reqID, requestScopeAgentSend, agID)
	pageCalls := 0
	var seenCanonical []*bool

	startPhase3BIPC(t,
		func(method string, _ []byte) (proto.Message, error) {
			tab := &leapmuxv1.WorkspaceTab{
				Tab:      &leapmuxv1.TabIdent{TabId: agID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
				WorkerId: "worker-A",
			}
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "worker-A", Online: true}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			}
		},
		func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot: &leapmuxv1.AgentInputQueueSnapshot{},
					InputReply: &leapmuxv1.AgentInputTurnReply{
						AcceptedSeq: 20,
						Outcome:     leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				var req leapmuxv1.ListAgentMessagesRequest
				require.NoError(t, proto.Unmarshal(body, &req))
				assert.Equal(t, inputID, req.GetReplyInputId())
				assert.True(t, req.GetIncludeReplyText())
				seenCanonical = append(seenCanonical, req.ReplyCursorCanonical)
				pageCalls++
				if pageCalls == 1 {
					// Pre-canonical page 1 with HasMore=true.
					stale := "stale pre-canonical"
					return &leapmuxv1.ListAgentMessagesResponse{
						ReplyCanonical:  false,
						HasMore:         true,
						NextReplyCursor: 21,
						Messages: []*leapmuxv1.AgentChatMessage{{
							Seq:       21,
							Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
							ReplyText: &stale,
						}},
					}, nil
				}
				// Page 2 transitions to canonical=true, restarting from canonical rows
				// including the user message row (LANDMARK_KIND_USER_MESSAGE) followed by two agent replies.
				r1 := "first canonical reply"
				r2 := "final canonical reply"
				return &leapmuxv1.ListAgentMessagesResponse{
					ReplyCanonical: true,
					HasMore:        false,
					Messages: []*leapmuxv1.AgentChatMessage{
						{
							Seq:          20,
							Source:       leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
							LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
						},
						{
							Seq:       21,
							Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
							ReplyText: &r1,
						},
						{
							Seq:       22,
							Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
							ReplyText: &r2,
						},
					},
				}, nil
			default:
				return nil, assert.AnError
			}
		},
	)

	status := runControl(t, "agent", "request-status", agID, reqID, "--all").Data(t)
	assert.Equal(t, "completed", status["status"])
	assert.Equal(t, []any{"first canonical reply", "final canonical reply"}, status["replies"])
	require.Len(t, seenCanonical, 2)
	assert.Nil(t, seenCanonical[0], "first page sends nil ReplyCursorCanonical")
	require.NotNil(t, seenCanonical[1])
	assert.False(t, *seenCanonical[1], "second page echoes previous ReplyCanonical=false")
}

func TestTerminalRunWaitOverIPC_ExitStatusPrintsReceiptNoticesAndKeepsExitSix(t *testing.T) {
	t.Run("timeout prints in_progress receipt and keeps exit six", func(t *testing.T) {
		id := fullTestID("term-wait-to")
		w := &terminalWorker{
			info: &leapmuxv1.TerminalInfo{
				TerminalId: id,
				Status:     leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY,
				Cols:       80,
				Rows:       24,
			},
		}
		startTerminalWorker(t, w, id)

		o := runControl(t, "terminal", "run", id, "make test", "--wait", "--text", "PASS", "--timeout", "1ms", "--request-id", "term-req-1")
		assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
		assert.Contains(t, o.Stdout, `"reached":false`)
		assert.Contains(t, o.Stdout, `"request_id":"term-req-1"`)
		assert.Contains(t, o.Stdout, `"disposition":"in_progress"`)
		assert.Contains(t, o.Stderr, "disposition: in_progress (request_id: term-req-1)")
		assert.Contains(t, o.Stderr, "safe retry: leapmux terminal run "+id+" --wait --text PASS --timeout 1ms --request-id term-req-1 'make test'")

		inputs := w.recordedInputs()
		require.Len(t, inputs, 1)
		assert.Equal(t, "term-req-1", inputs[0].GetRequestId())
	})

	t.Run("exited shell keeps exit six without in_progress receipt", func(t *testing.T) {
		id := fullTestID("term-wait-rec")
		w := &terminalWorker{
			info: &leapmuxv1.TerminalInfo{
				TerminalId: id,
				Status:     leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED,
				Cols:       80,
				Rows:       24,
			},
		}
		startTerminalWorker(t, w, id)

		o := runControl(t, "terminal", "run", id, "make test", "--wait", "--text", "PASS", "--request-id", "term-req-exited")
		assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
		assert.Contains(t, o.Stdout, `"reached":false`)
		assert.Contains(t, o.Stdout, `"request_id":"term-req-exited"`)
		assert.NotContains(t, o.Stderr, "disposition: in_progress")
		assert.NotContains(t, o.Stderr, "safe retry:")

		inputs := w.recordedInputs()
		require.Len(t, inputs, 1)
		assert.Equal(t, "term-req-exited", inputs[0].GetRequestId())
	})
}

func TestAgentRequestStatus_NotFoundFailedAndCompletedEmptyReplies(t *testing.T) {
	hubHandler := func(agID string) func(string, []byte) (proto.Message, error) {
		return func(method string, _ []byte) (proto.Message, error) {
			tab := &leapmuxv1.WorkspaceTab{
				Tab:      &leapmuxv1.TabIdent{TabId: agID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
				WorkerId: "worker-A",
			}
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: "worker-A", Online: true}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			}
		}
	}

	t.Run("not_found when absent from queue and transcript", func(t *testing.T) {
		agID := fullTestID("ag-rs-nf")
		startPhase3BIPC(t, hubHandler(agID), func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{Snapshot: &leapmuxv1.AgentInputQueueSnapshot{}}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				return &leapmuxv1.ListAgentMessagesResponse{}, nil
			default:
				return nil, assert.AnError
			}
		})

		data := runControl(t, "agent", "request-status", agID, "missing-req").Data(t)
		assert.Equal(t, "not_found", data["status"])
		assert.Equal(t, "missing-req", data["request_id"])
		_, hasReplies := data["replies"]
		assert.False(t, hasReplies)

		q := runControlText(t, "agent", "request-status", agID, "missing-req", "-q")
		require.Equal(t, cli.ExitOK, q.Code, "stderr: %s", q.Stderr)
		assert.Equal(t, "not_found\n", q.Stdout)
	})

	t.Run("failed from queued item skips ListAgentMessages", func(t *testing.T) {
		agID := fullTestID("ag-rs-qf")
		reqID := "failed-queue-req"
		inputID := requestScopedID(reqID, requestScopeAgentSend, agID)
		listMessagesCalls := 0
		startPhase3BIPC(t, hubHandler(agID), func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot: &leapmuxv1.AgentInputQueueSnapshot{
						Items: []*leapmuxv1.QueuedAgentInput{{
							Id:    inputID,
							State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
							Error: "provider crashed",
						}},
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				listMessagesCalls++
				return nil, assert.AnError
			default:
				return nil, assert.AnError
			}
		})

		data := runControl(t, "agent", "request-status", agID, reqID).Data(t)
		assert.Equal(t, "failed", data["status"])
		assert.Equal(t, "failed", data["queue_state"])
		assert.Equal(t, "provider crashed", data["queue_error"])
		assert.Equal(t, 0, listMessagesCalls)
	})

	t.Run("unproved when an accepted input has no native receipt", func(t *testing.T) {
		agID := fullTestID("ag-rs-legacy")
		const requestID = "accepted-req"
		startPhase3BIPC(t, hubHandler(agID), func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot:    queuedAlone(requestScopedID(requestID, requestScopeAgentSend, agID), false),
					AcceptedSeq: 12,
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				return &leapmuxv1.ListAgentMessagesResponse{}, nil
			default:
				return nil, assert.AnError
			}
		})

		data := runControl(t, "agent", "request-status", agID, requestID).Data(t)
		assert.Equal(t, "unproved", data["status"])
		assert.EqualValues(t, 12, data["accepted_seq"])
		assert.NotContains(t, data, "turn_outcome")
	})

	t.Run("failed from exact turn outcome", func(t *testing.T) {
		agID := fullTestID("ag-rs-tf")
		startPhase3BIPC(t, hubHandler(agID), func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot: &leapmuxv1.AgentInputQueueSnapshot{},
					InputReply: &leapmuxv1.AgentInputTurnReply{
						AcceptedSeq: 12,
						Outcome:     leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				return &leapmuxv1.ListAgentMessagesResponse{}, nil
			default:
				return nil, assert.AnError
			}
		})

		data := runControl(t, "agent", "request-status", agID, "failed-turn-req").Data(t)
		assert.Equal(t, "failed", data["status"])
		assert.Equal(t, "failed", data["turn_outcome"])
		assert.EqualValues(t, 12, data["accepted_seq"])
		_, hasReplies := data["replies"]
		assert.False(t, hasReplies)
	})

	t.Run("completed with empty replies omits replies field", func(t *testing.T) {
		agID := fullTestID("ag-rs-ce")
		startPhase3BIPC(t, hubHandler(agID), func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
				return &leapmuxv1.ListAgentInputQueueResponse{
					Snapshot: &leapmuxv1.AgentInputQueueSnapshot{},
					InputReply: &leapmuxv1.AgentInputTurnReply{
						AcceptedSeq: 15,
						Outcome:     leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
				return &leapmuxv1.ListAgentMessagesResponse{ReplyCanonical: true}, nil
			default:
				return nil, assert.AnError
			}
		})

		data := runControl(t, "agent", "request-status", agID, "empty-reply-req").Data(t)
		assert.Equal(t, "completed", data["status"])
		assert.Equal(t, "completed", data["turn_outcome"])
		assert.EqualValues(t, 15, data["accepted_seq"])
		_, hasReplies := data["replies"]
		assert.False(t, hasReplies)

		text := runControlText(t, "agent", "request-status", agID, "empty-reply-req")
		require.Equal(t, cli.ExitOK, text.Code, "stderr: %s", text.Stderr)
		assert.Contains(t, text.Stdout, "status:      completed\n")
		assert.Contains(t, text.Stdout, "accepted_seq: 15\n")
		assert.NotContains(t, text.Stdout, "\n\n", "empty replies must not emit a trailing blank separator")
	})

	t.Run("whitespace-only request-id fails with usage error", func(t *testing.T) {
		clearRemoteEnv(t)
		f := runControl(t, "agent", "request-status", fullTestID("ag-rs-ws"), "   ", "--hub", "https://stub.invalid").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "request-id is empty")
	})
}

func TestAgentOpenReceiptFreezesResolvedPlacementAndProvider(t *testing.T) {
	anchor := fullTestID("anchor")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(anchor, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
	worker := &creationPublicationDispatcher{failOpen: true}
	startSpawnIPC(t, hub, worker)
	t.Setenv(controlenv.AgentProviderVariable, "claude")

	args := []string{"agent", "open", "--workspace", "id:ws-1", "--worker", "id:worker-A", "--before", "id:" + anchor, "--dir", "/repo"}
	failed := runControl(t, args...).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failed.Receipt)
	assert.Contains(t, failed.Receipt.RetryCommand, "--provider claude")
	assert.Contains(t, failed.Receipt.RetryCommand, "--tile id:root-1")
	assert.Contains(t, failed.Receipt.RetryCommand, "--before id:"+anchor)
	assert.Contains(t, failed.Receipt.RetryCommand, "--attention normal")
	assert.Contains(t, failed.Receipt.QueryCommand, "--worker id:worker-A")
	socket := expectedSocketPrefix()
	assert.True(t, strings.HasPrefix(failed.Receipt.QueryCommand, socket+"leapmux agent launch-status "))
	assert.True(t, strings.HasPrefix(failed.Receipt.RetryCommand, socket+"leapmux agent open "))
	assert.NotContains(t, failed.Receipt.QueryCommand, os.Getenv(controlenv.TokenVariable))
	assert.NotContains(t, failed.Receipt.RetryCommand, os.Getenv(controlenv.TokenVariable))

	extra := []string{"/src/ui kit", "/src/it’s,here "}
	failed = runControl(t, append(args, "--add-dir", extra[0], "--add-dir", extra[1])...).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failed.Receipt)
	require.Contains(t, failed.Receipt.RetryCommand, "--dir /repo --add-dir "+shellquote.POSIX.Arg(extra[0])+" --add-dir "+shellquote.POSIX.Arg(extra[1]))
	failed = runControl(t, append(args[:len(args)-2:len(args)-2], "--scratch")...).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failed.Receipt)
	require.Contains(t, failed.Receipt.RetryCommand, "--scratch")
	require.NotContains(t, failed.Receipt.RetryCommand, "--dir")

	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	require.NoError(t, os.WriteFile(promptFile, []byte("original input"), 0600))
	failed = runControl(t, append(args, "--file", promptFile)...).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failed.Receipt)
	assert.Empty(t, failed.Receipt.RetryCommand)
	assert.NotEmpty(t, failed.Receipt.QueryCommand)
}

type launchRecoveryWorker struct {
	mu      sync.Mutex
	sources []*leapmuxv1.AgentInfo
	opens   []*leapmuxv1.OpenAgentRequest
	queries []string
	admit   bool
}

func (w *launchRecoveryWorker) DispatchWith(_ context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, sender channel.ResponseWriter) {
	if caller.UserID.String() != hubChannelUser {
		_ = sender.SendError(int32(codes.PermissionDenied), "unexpected caller")
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(sender, &leapmuxv1.ListAgentsResponse{Agents: w.sources})
	case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
		var open leapmuxv1.OpenAgentRequest
		if err := proto.Unmarshal(req.GetPayload(), &open); err != nil {
			_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.opens = append(w.opens, &open)
		if len(w.opens) == 1 {
			_ = sender.SendError(int32(codes.Unavailable), "the launch reply was lost")
			return
		}
		writeProtoResponse(sender, &leapmuxv1.OpenAgentResponse{
			Agent:       &leapmuxv1.AgentInfo{Id: open.GetCreation().GetTabId(), WorkerId: "worker-A"},
			Publication: launchRecoveryPublication(&open),
		})
	case leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure:
		var status leapmuxv1.GetAgentLaunchStatusRequest
		if err := proto.Unmarshal(req.GetPayload(), &status); err != nil {
			_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.queries = append(w.queries, status.GetAttemptedAgentId())
		response := &leapmuxv1.GetAgentLaunchStatusResponse{Status: leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN}
		if len(w.opens) > 0 && (w.admit || len(w.opens) > 1) && status.GetAttemptedAgentId() == w.opens[0].GetCreation().GetTabId() {
			response.Status = leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_READY
			response.Publication = launchRecoveryPublication(w.opens[0])
		}
		writeProtoResponse(sender, response)
	default:
		_ = sender.SendError(int32(codes.Unimplemented), req.GetMethod())
	}
}

func (w *launchRecoveryWorker) recorded() ([]*leapmuxv1.OpenAgentRequest, []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.opens), slices.Clone(w.queries)
}

func launchRecoveryPublication(open *leapmuxv1.OpenAgentRequest) *leapmuxv1.PublishedTab {
	creation := open.GetCreation()
	placement := creation.GetPlacement()
	return &leapmuxv1.PublishedTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: creation.GetTabId()},
		WorkspaceId: placement.GetWorkspaceId(), TileId: placement.GetTileId(), ParentTabId: placement.GetParentTabId(), Position: "m",
	}
}

func TestLaunchReceipt_UsesTheSameAttemptAcrossAmbientAndSourceChanges(t *testing.T) {
	for _, verb := range []string{"open", "fork"} {
		for _, test := range []struct {
			name  string
			admit bool
		}{
			{"before admission", false},
			{"after admission", true},
		} {
			t.Run(verb+"/"+test.name, func(t *testing.T) {
				source, parent := fullTestID("receipt-source"), fullTestID("receipt-parent")
				b := newStateBuilder().workspace("ws-1", "root-1").splitNode("root-1", "", "m").
					leafNode("source-tile", "root-1", "a").leafNode("parent-tile", "root-1", "b").
					tabOnWorker(source, "source-tile", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
					tabOnWorker(parent, "parent-tile", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
				state := b.st
				rows := []*leapmuxv1.WorkspaceTab{
					{Tab: identForTab(refForTab(b.tabRecord(source))), WorkspaceId: "ws-1", TileId: "source-tile", WorkerId: "worker-A"},
					{Tab: identForTab(refForTab(b.tabRecord(parent))), WorkspaceId: "ws-1", TileId: "parent-tile", WorkerId: "worker-A"},
				}
				hub := &recordingHub{layout: state, tabs: rows, workers: workerRows("worker-A"), canonicalPlacement: true}
				worker := &launchRecoveryWorker{admit: test.admit, sources: []*leapmuxv1.AgentInfo{
					{Id: source, Title: "review", WorkerId: "worker-A", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
					{Id: parent, Title: "review", WorkerId: "worker-A", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
				}}
				otherWorker := &launchRecoveryWorker{sources: []*leapmuxv1.AgentInfo{
					proto.CloneOf(worker.sources[0]), proto.CloneOf(worker.sources[1]),
				}}
				otherHub := startHubChannelHarness(t, &recordingHub{
					layout: proto.CloneOf(state), tabs: rows, workers: workerRows("worker-A"), canonicalPlacement: true,
				}, otherWorker)
				harness := startHubChannelHarness(t, hub, worker)
				require.NoError(t, control.SaveCredentials(otherHub.url, control.CredentialFile{
					HubURL: otherHub.url, AccessToken: "lmx_test_secret", UserID: hubChannelUser,
				}))
				t.Setenv("LEAPMUX_HUB", otherHub.url)
				run := func(args ...string) cliOutcome {
					return runControl(t, append(args, testHubArgs(harness.url)...)...)
				}
				run("agent", "open", "--provider", "claude", "--parent", "title:review", "--worker", "worker-A").
					requireFailure(t, cli.CodeAmbiguousTarget)
				opens, _ := worker.recorded()
				require.Empty(t, opens)
				args := []string{"agent", verb}
				if verb == "fork" {
					args = append(args, "id:"+source)
				}
				t.Setenv(controlenv.AgentProviderVariable, "claude")
				args = append(args, "--workspace", "id:ws-1", "--worker", "id:worker-A",
					"--parent", "id:"+parent, "--before", "id:"+parent, "--dir", "/repo", "--request-id", "original-attempt")
				receipt := run(args...).requireFailure(t, cli.CodeUnavailable).Receipt
				require.NotNil(t, receipt)
				opens, _ = worker.recorded()
				require.Len(t, opens, 1)
				original := opens[0]
				assert.Equal(t, parent, original.GetCreation().GetPlacement().GetParentTabId())
				assert.Equal(t, "parent-tile", original.GetCreation().GetPlacement().GetTileId())
				if verb == "fork" {
					assert.Equal(t, source, original.GetForkSource().GetSourceAgentId())
				}
				statusArgs := strings.Fields(receipt.QueryCommand)
				require.NotEmpty(t, statusArgs)
				require.Equal(t, "leapmux", statusArgs[0])
				status := runControl(t, statusArgs[1:]...).Data(t)
				if test.admit {
					assert.Equal(t, "ready", status["status"])
				} else {
					assert.Equal(t, "unknown", status["status"])
					t.Setenv(controlenv.TabIDVariable, source)
					t.Setenv(controlenv.AgentProviderVariable, "codex")
					retryArgs := strings.Fields(receipt.RetryCommand)
					require.NotEmpty(t, retryArgs)
					require.Equal(t, "leapmux", retryArgs[0])
					if verb == "fork" {
						worker.mu.Lock()
						worker.sources[0].Title = "changed"
						worker.mu.Unlock()
						runControl(t, slices.Clone(retryArgs[1:])...).requireFailure(t, cli.CodeConflict)
						opens, _ = worker.recorded()
						require.Len(t, opens, 1, "changed source settings must not reach creation")
						worker.mu.Lock()
						worker.sources[0].Title = "review"
						worker.mu.Unlock()
					}
					created := runControl(t, slices.Clone(retryArgs[1:])...).Data(t)
					assert.Equal(t, original.GetCreation().GetTabId(), created["id"])
					opens, _ = worker.recorded()
					require.Len(t, opens, 2)
					assert.True(t, proto.Equal(original, opens[1]), "replayed Worker request differs")
				}
				b.tabRecord(parent).TileId = "source-tile"
				state.Tabs = slices.DeleteFunc(state.Tabs, func(rec *leapmuxv1.LayoutTabRecord) bool {
					return rec.GetTab().GetTabId() == source
				})
				status = runControl(t, statusArgs[1:]...).Data(t)
				require.Equal(t, "ready", status["status"])
				assert.Equal(t, original.GetCreation().GetTabId(), status["attempt_id"])
				assert.Equal(t, parent, status["publication"].(map[string]any)["parent_tab_id"])
				_, queries := worker.recorded()
				assert.Equal(t, []string{original.GetCreation().GetTabId(), original.GetCreation().GetTabId()}, queries)
				otherOpens, otherQueries := otherWorker.recorded()
				assert.Empty(t, otherOpens)
				assert.Empty(t, otherQueries)
			})
		}
	}
}

func TestLaunchReceipt_RefusesChangedWaitedPromptBeforeOpening(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{layout: state, workers: workerRows("worker-A"), canonicalPlacement: true}
	worker := &launchRecoveryWorker{}
	harness := startHubChannelHarness(t, hub, worker)
	failure := runControl(t, "agent", "open", "--workspace", "id:ws-1", "--tile", "id:root-1",
		"--provider", "claude", "--worker", "id:worker-A", "--dir", "/repo",
		"--message", "original", "--wait", "--hub", harness.url).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failure.Receipt)
	args := strings.Fields(failure.Receipt.RetryCommand)
	require.NotEmpty(t, args)
	runControl(t, append(args[1:], "--message", "changed")...).
		requireFailure(t, cli.CodeConflict)
	opens, _ := worker.recorded()
	require.Len(t, opens, 1)
}

func TestLaunchReceipt_ReplaysAnEmptyDirectoryFromInsideATab(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	hub := &recordingHub{layout: state, workers: workerRows("worker-A"), canonicalPlacement: true}
	worker := &launchRecoveryWorker{}
	harness := startLocalHubChannelHarness(t, hub, worker)
	t.Setenv(controlenv.WorkerIDVariable, "")
	t.Setenv(controlenv.WorkingDirVariable, "")
	failure := runControl(t, "agent", "open", "--workspace", "id:ws-1", "--tile", "id:root-1",
		"--provider", "claude", "--worker", "id:worker-A", "--request-id", "same-attempt",
		"--hub", harness.url).requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failure.Receipt)
	opens, _ := worker.recorded()
	require.Len(t, opens, 1)
	require.Empty(t, opens[0].GetLaunch().GetWorkingDir())

	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/ambient")
	args := strings.Fields(failure.Receipt.RetryCommand)
	require.NotEmpty(t, args)
	require.Equal(t, "leapmux", args[0])
	replayed := runControl(t, args[1:]...).Data(t)
	assert.Equal(t, opens[0].GetCreation().GetTabId(), replayed["id"])
	opens, _ = worker.recorded()
	require.Len(t, opens, 2)
	require.True(t, proto.Equal(opens[0], opens[1]), "replay changed the published request")
}

func expectedSocketPrefix() string {
	socket := os.Getenv(controlenv.SocketVariable)
	if strings.HasPrefix(socket, "npipe:") {
		return "if ($env:" + controlenv.SocketVariable + " -cne " + shellquote.PowerShell.Quote(socket) + ") { throw 'Run this command in the original LeapMux tab' }; "
	}
	return controlenv.SocketVariable + "=" + shellquote.POSIX.Arg(socket) + " "
}
