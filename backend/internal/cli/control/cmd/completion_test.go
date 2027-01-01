package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func TestControlCompletionCompletesScopeFlagValues(t *testing.T) {
	hub, _ := startSelfRenameIPC(t)
	out := runTree(t, NewCommand(), "", "__complete", "tab", "list", "--workspace", "ws")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "ws-1\tFirst\n")
	assert.NotContains(t, out.Stdout, "self\n")
	assert.ElementsMatch(t, []string{
		leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure,
	}, hub.called())
}

func TestControlCompletionCompletesDeclaredFlagEnums(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"agent", "wait", "--until", "req"}, want: "request\n"},
		{args: []string{"agent", "wait", "--until", "wait"}, want: "waiting_for_user\n"},
		{args: []string{"events", "--kind", "agent,terminal.n"}, want: "agent,terminal.notification\n"},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, tc.args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Contains(t, out.Stdout, tc.want)
		assert.NotContains(t, out.Stdout, "working\n")
	}
}

func TestControlCompletionDoesNotQueryTheTabSocketWithABlankHub(t *testing.T) {
	for _, value := range []string{"", " \t"} {
		hub, _ := startSelfRenameIPC(t)
		out := runTree(t, NewCommand(), "", "__complete", "tab", "get", "--hub", value, "agent")
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.NotContains(t, out.Stdout, "agent-1")
		assert.Empty(t, hub.called())
	}
}

func TestControlNestedGroupHelpPointsToTheAgentGuide(t *testing.T) {
	for _, group := range [][]string{{"agent", "queue"}, {"terminal", "quake"}, {"admin", "worker", "reg-key"}} {
		out := runControlText(t, append(group, "--help")...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.True(t, strings.HasSuffix(out.Stdout, guideFooter+"\n"), "group %q", group)
	}
}

func TestControlCompletionCompletesLocalWorkerPins(t *testing.T) {
	isolateCLIEnv(t)
	const hub = "https://pins.example.invalid"
	pins, err := control.NewPinStore(hub)
	require.NoError(t, err)
	commit, err := pins.Resolve(t.Context(), "spare-worker", workerkeystest.LabeledKeyParts("p521", "mlkem", "slhdsa"))
	require.NoError(t, err)
	require.NoError(t, commit(t.Context()))
	for _, verb := range []string{"get", "remove"} {
		out := runTree(t, NewCommand(), "", "__complete", "worker", "pins", verb, "--hub", hub, "spare")
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Contains(t, out.Stdout, "spare-worker\n")
		assert.NotContains(t, out.Stdout, "self\n")
	}

	host, err := control.HubHost(hub)
	require.NoError(t, err)
	path := filepath.Join(os.Getenv("LEAPMUX_CONTROL_CONFIG_DIR"), host, "pins.json")
	require.NoError(t, os.WriteFile(path, []byte("{invalid"), 0o644))
	out := runTree(t, NewCommand(), "", "__complete", "worker", "pins", "get", "--hub", hub, "spare")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.NotContains(t, out.Stdout, "spare-worker")
}

func TestControlCompletionOmitsTheCallingAgentFromWaitTargets(t *testing.T) {
	startSelfRenameIPC(t)
	out := runTree(t, NewCommand(), "", "__complete", "agent", "wait", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.NotContains(t, out.Stdout, "agent-1")
	assert.NotContains(t, out.Stdout, "self\n")
}

type parentCompletionDispatcher struct{}

func (parentCompletionDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var listReq leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &listReq)
		var agents []*leapmuxv1.AgentInfo
		for _, id := range listReq.GetTabIds() {
			switch id {
			case "child-agent-1":
				agents = append(agents, &leapmuxv1.AgentInfo{Id: "child-agent-1", ParentAgentId: "parent-agent-1", WorkerId: "worker-A"})
			case "parent-agent-1":
				agents = append(agents, &leapmuxv1.AgentInfo{
					Id:       "parent-agent-1",
					WorkerId: "worker-A",
					OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
						Id:      "model",
						Options: []*leapmuxv1.AvailableOption{{Id: "claude-opus", Name: "Claude Opus"}},
					}},
				})
			}
		}
		payload, _ := proto.Marshal(&leapmuxv1.ListAgentsResponse{Agents: agents})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		var crReq leapmuxv1.ListControlRequestsRequest
		_ = proto.Unmarshal(req.GetPayload(), &crReq)
		var reqs []*leapmuxv1.AgentControlRequest
		if crReq.GetAgentId() == "parent-agent-1" {
			reqs = append(reqs, &leapmuxv1.AgentControlRequest{ClaimToken: "req-parent-1"})
		}
		payload, _ := proto.Marshal(&leapmuxv1.ListControlRequestsResponse{Requests: reqs})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
		var qReq leapmuxv1.ListAgentInputQueueRequest
		_ = proto.Unmarshal(req.GetPayload(), &qReq)
		var items []*leapmuxv1.QueuedAgentInput
		if qReq.GetAgentId() == "parent-agent-1" {
			items = append(items, &leapmuxv1.QueuedAgentInput{Id: "inp-parent-1", Text: "follow up"})
		}
		payload, _ := proto.Marshal(&leapmuxv1.ListAgentInputQueueResponse{
			Snapshot: &leapmuxv1.AgentInputQueueSnapshot{Items: items},
		})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	default:
		_ = w.SendError(12, req.GetMethod())
	}
}

func TestControlCompletionResolvesParentTarget(t *testing.T) {
	startSpawnIPC(t, &recordingHub{}, parentCompletionDispatcher{})
	t.Setenv(controlenv.TabIDVariable, "child-agent-1")
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	setOut := runTree(t, NewCommand(), "", "__complete", "agent", "set", "parent", "--model", "claude")
	require.Equal(t, cli.ExitOK, setOut.Code, setOut.Stderr)
	assert.Contains(t, setOut.Stdout, "claude-opus\tClaude Opus\n")

	answerOut := runTree(t, NewCommand(), "", "__complete", "agent", "answer", "parent", "req")
	require.Equal(t, cli.ExitOK, answerOut.Code, answerOut.Stderr)
	assert.Contains(t, answerOut.Stdout, "req-parent-1\t")

	queueOut := runTree(t, NewCommand(), "", "__complete", "agent", "queue", "move", "parent", "inp")
	require.Equal(t, cli.ExitOK, queueOut.Code, queueOut.Stderr)
	assert.Contains(t, queueOut.Stdout, "inp-parent-1\tfollow up\n")
}

func TestControlCompletionOffersChildrenForMultiAgentCommands(t *testing.T) {
	startSelfRenameIPC(t)

	for _, args := range [][]string{
		{"agent", "wait", ""},
		{"agent", "wait", "ch"},
		{"agent", "requests", ""},
		{"agent", "interrupt", ""},
		{"agent", "close", ""},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, "args=%v stderr=%s", args, out.Stderr)
		assert.Contains(t, out.Stdout, "children\n", "args=%v", args)
	}

	// Single-agent and non-agent commands do not offer "children".
	for _, args := range [][]string{
		{"agent", "get", ""},
		{"agent", "send", ""},
		{"agent", "approve", ""},
		{"tab", "close", ""},
		{"terminal", "close", ""},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, "args=%v stderr=%s", args, out.Stderr)
		assert.NotContains(t, out.Stdout, "children\n", "args=%v", args)
	}

	// Outside an agent tab, multi-agent commands do not offer "children".
	t.Setenv(controlenv.TabTypeVariable, "terminal")
	out := runTree(t, NewCommand(), "", "__complete", "agent", "wait", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.NotContains(t, out.Stdout, "children\n")

	// Inside an agent tab without a worker id, "children" is omitted.
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "")
	out = runTree(t, NewCommand(), "", "__complete", "agent", "wait", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.NotContains(t, out.Stdout, "children\n")
}

func TestCompletion_NilCommandContextDoesNotPanic(t *testing.T) {
	t.Run("completionContext handles nil command and nil context", func(t *testing.T) {
		ctx1, cancel1 := completionContext(nil)
		defer cancel1()
		_, hasDeadline1 := ctx1.Deadline()
		assert.True(t, hasDeadline1)

		ctx2, cancel2 := completionContext(&cobra.Command{})
		defer cancel2()
		_, hasDeadline2 := ctx2.Deadline()
		assert.True(t, hasDeadline2)
	})

	t.Run("adminCompletionClient handles nil command context", func(t *testing.T) {
		isolateCLIEnv(t)
		const hub = "https://admin-nilctx.example.invalid"
		require.NoError(t, control.SaveCredentials(hub, control.CredentialFile{
			HubURL:      hub,
			AccessToken: "tok",
			Username:    "alice",
		}))
		cmd := &cobra.Command{}
		cmd.Flags().String("hub", hub, "")
		require.NoError(t, cmd.Flags().Set("hub", hub))
		require.Nil(t, cmd.Context())

		client, ctx, cancel, ok := adminCompletionClient(cmd)
		require.True(t, ok)
		require.NotNil(t, client)
		require.NotNil(t, ctx)
		cancel()
	})

	t.Run("completeTargetsWithOptions handles nil command context", func(t *testing.T) {
		startSelfRenameIPC(t)
		cmd := &cobra.Command{}
		require.Nil(t, cmd.Context())

		cands, dir := completeTargetsWithOptions(cmd, resolve.KindWorkspace, "ws", targetCompletionOptions{})
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Contains(t, cands, "ws-1\tFirst")
	})

	t.Run("completePinnedWorkers handles nil command context", func(t *testing.T) {
		isolateCLIEnv(t)
		const hub = "https://pins-nilctx.example.invalid"
		pins, err := control.NewPinStore(hub)
		require.NoError(t, err)
		commit, err := pins.Resolve(t.Context(), "spare-worker", workerkeystest.LabeledKeyParts("p521", "mlkem", "slhdsa"))
		require.NoError(t, err)
		require.NoError(t, commit(t.Context()))

		cmd := &cobra.Command{}
		cmd.Flags().String("hub", hub, "")
		require.NoError(t, cmd.Flags().Set("hub", hub))
		require.Nil(t, cmd.Context())

		cands, dir := completePinnedWorkers(cmd, cli.ArgSpec{}, "spare")
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Equal(t, []string{"spare-worker"}, cands)
	})
}

func TestFormatCompletionCandidate_SanitizesValueAndDescription(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "value", formatCompletionCandidate("value", ""))
	assert.Equal(t, "value\tdesc", formatCompletionCandidate("value", "desc"))

	// Tabs, newlines, ANSI CSI/OSC escapes, and BiDi overrides are stripped or
	// collapsed in both value and description so only the single Cobra tab
	// separator remains.
	rawVal := "\x1b[31mval\twith\nbreak\u202e\x1b[0m"
	rawDesc := "line1\nline2\t\x1b]0;evil\x07ok\u2066"
	got := formatCompletionCandidate(rawVal, rawDesc)
	parts := strings.Split(got, "\t")
	require.Len(t, parts, 2, "candidate must contain exactly one tab separator: %q", got)
	assert.Equal(t, "val with break", parts[0])
	assert.Equal(t, "line1 line2 ok", parts[1])
	assert.NotContains(t, got, "\x1b")
	assert.NotContains(t, got, "\n")

	// When the description sanitizes to empty, omit the trailing tab.
	assert.Equal(t, "clean", formatCompletionCandidate("clean", "\x1b[31m\x1b[0m"))
}

func TestControlCompletion_RootPersistentHubFlagCompletesOnChildCommands(t *testing.T) {
	isolateCLIEnv(t)
	require.NoError(t, control.SaveCredentials("https://hub-a.example.invalid", control.CredentialFile{
		HubURL:      "https://hub-a.example.invalid",
		AccessToken: "tok-a",
		Username:    "alice",
	}))
	require.NoError(t, control.SaveCredentials("https://hub-b.example.invalid", control.CredentialFile{
		HubURL:      "https://hub-b.example.invalid",
		AccessToken: "tok-b",
		Username:    "bob",
	}))

	for _, args := range [][]string{
		{"doctor", "--hub", "https://hub-"},
		{"worker", "list", "--hub", "https://hub-"},
		{"auth", "login", "--hub", "https://hub-"},
		{"context", "use", "--hub", "https://hub-"},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, "args=%v stderr=%s", args, out.Stderr)
		assert.Contains(t, out.Stdout, "https://hub-a.example.invalid\talice\n", "args=%v", args)
		assert.Contains(t, out.Stdout, "https://hub-b.example.invalid\tbob\n", "args=%v", args)
	}
}

type optionCompletionDispatcher struct {
	listAgentsCalls atomic.Int32
}

func (d *optionCompletionDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		d.listAgentsCalls.Add(1)
		var listReq leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &listReq)
		var agents []*leapmuxv1.AgentInfo
		for _, id := range listReq.GetTabIds() {
			agents = append(agents, &leapmuxv1.AgentInfo{
				Id:       id,
				WorkerId: "worker-A",
				OptionGroups: []*leapmuxv1.AvailableOptionGroup{
					{
						Id:      optionids.Model,
						Options: []*leapmuxv1.AvailableOption{{Id: "claude-opus", Name: "Claude Opus"}},
					},
					{
						Id:      optionids.Effort,
						Options: []*leapmuxv1.AvailableOption{{Id: "high", Name: "High"}},
					},
					{
						Id: optionids.PermissionMode,
						Options: []*leapmuxv1.AvailableOption{
							{Id: "acceptEdits", Name: "Accept Edits"},
							{Id: "plan", Name: "Plan"},
						},
					},
				},
			})
		}
		payload, _ := proto.Marshal(&leapmuxv1.ListAgentsResponse{Agents: agents})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	default:
		_ = w.SendError(12, req.GetMethod())
	}
}

func TestControlCompletion_PermissionModeMatchesOptionIDsPermissionMode(t *testing.T) {
	disp := &optionCompletionDispatcher{}
	startSpawnIPC(t, &recordingHub{}, disp)
	t.Setenv(controlenv.TabIDVariable, "agent-1")
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	out := runTree(t, NewCommand(), "", "__complete", "agent", "set", "self", "--permission-mode", "acc")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "acceptEdits\tAccept Edits\n")
	assert.NotContains(t, out.Stdout, "plan\t")
}

func TestControlCompletion_AgentOpenDoesNotFallBackToSelfOptions(t *testing.T) {
	disp := &optionCompletionDispatcher{}
	startSpawnIPC(t, &recordingHub{}, disp)
	t.Setenv(controlenv.TabIDVariable, "agent-1")
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	root := NewCommand()
	openCmd, _, err := root.Find([]string{"agent", "open"})
	require.NoError(t, err)
	for _, flag := range []string{"model", "effort", "permission-mode"} {
		_, ok := openCmd.GetFlagCompletionFunc(flag)
		assert.False(t, ok, "agent open must not register flag completion for --%s", flag)
	}

	for _, flag := range []string{"--model", "--effort", "--permission-mode"} {
		out := runTree(t, NewCommand(), "", "__complete", "agent", "open", "--provider", "codex", flag, "")
		require.Equal(t, cli.ExitOK, out.Code, "flag=%s stderr=%s", flag, out.Stderr)
		assert.NotContains(t, out.Stdout, "claude-opus", "flag=%s", flag)
		assert.NotContains(t, out.Stdout, "acceptEdits", "flag=%s", flag)
	}
	assert.Zero(t, disp.listAgentsCalls.Load(), "agent open option completion must not query ListAgents for self")
}

func TestControlCompletion_AdminCaptchaProviderUsesEnumNotAgentProviders(t *testing.T) {
	for _, verb := range []string{"set", "reset"} {
		out := runTree(t, NewCommand(), "", "__complete", "admin", "captcha", verb, "--provider", "")
		require.Equal(t, cli.ExitOK, out.Code, "verb=%s stderr=%s", verb, out.Stderr)
		assert.Contains(t, out.Stdout, "altcha\n", "verb=%s", verb)
		assert.Contains(t, out.Stdout, "recaptcha_v3\n", "verb=%s", verb)
		assert.Contains(t, out.Stdout, "turnstile\n", "verb=%s", verb)
		assert.NotContains(t, out.Stdout, "claude\n", "verb=%s", verb)
		assert.NotContains(t, out.Stdout, "codex\n", "verb=%s", verb)
	}
}

func TestControlCompletionGitBranchChoices(t *testing.T) {
	response := &leapmuxv1.ListGitBranchesResponse{
		CurrentBranch: "main", AttachedBranch: "main",
		Branches: []*leapmuxv1.GitBranchEntry{
			{Name: "main"}, {Name: "feature/auth"}, {Name: "origin/literal"}, {Name: "self"},
			{Name: "origin/main", IsRemote: true, CheckoutBranch: new("main")}, {Name: "upstream/main", IsRemote: true, CheckoutBranch: new("main")},
			{Name: "origin/feature/auth", IsRemote: true, CheckoutBranch: new("feature/auth")}, {Name: "origin/literal", IsRemote: true, CheckoutBranch: new("literal")},
			{Name: "unsafe\u202eref"}, {Name: "padded\u00a0"}, {Name: "\u2003trimmed"},
			{Name: "origin/release", IsRemote: true, CheckoutBranch: new("release")},
			{Name: "mirror/safe", IsRemote: true, CheckoutBranch: new("unsafe\u202edestination")},
			{Name: "gone/topic", IsRemote: true},
		},
	}
	requests := make(chan string, 1)
	dispatcher := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		var list leapmuxv1.ListGitBranchesRequest
		if !assert.Equal(t, leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, req.GetMethod()) ||
			!assert.NoError(t, proto.Unmarshal(req.GetPayload(), &list)) {
			_ = w.SendError(int32(codes.InvalidArgument), "unexpected request")
			return
		}
		select {
		case requests <- list.Path:
		default:
			t.Error("completion requested the list twice")
		}
		switch list.Path {
		case "/repo":
			writeProtoResponse(w, response)
		case "/failed":
			_ = w.SendError(int32(codes.Internal), "list failed")
		default:
			t.Errorf("unexpected path %q", list.Path)
			_ = w.SendError(int32(codes.InvalidArgument), "unexpected path")
		}
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispatcher)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	check := func(command, dir, flag, word string, want []string) {
		t.Helper()
		t.Run(strings.Join([]string{command, dir, flag, word}, " "), func(t *testing.T) {
			args := append([]string{"__complete"}, strings.Split(command, " ")...)
			args = append(args, "--dir", dir)
			if flag != "" {
				args = append(args, flag)
			}
			out := runTree(t, NewCommand(), "", append(args, word)...)
			require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
			select {
			case path := <-requests:
				assert.Equal(t, dir, path)
			default:
				t.Fatal("missing ListGitBranches request")
			}
			lines := strings.Split(strings.TrimSuffix(out.Stdout, "\n"), "\n")
			assert.Equal(t, fmt.Sprintf(":%d", cobra.ShellCompDirectiveNoFileComp), lines[len(lines)-1])
			assert.Equal(t, want, lines[:len(lines)-1])
		})
	}
	const create = "git branch create feature-x"
	for _, command := range []string{
		create, "git diff", "worktree create feature-x", "agent open --new-branch feature-x",
		"agent fork self --new-branch feature-x", "terminal open --new-branch feature-x",
	} {
		check(command, "/repo", "--base", "origin/m", []string{"refs/remotes/origin/main"})
	}
	check(create, "/repo", "--base", "m", []string{"refs/heads/main", "refs/remotes/mirror/safe"})
	check(create, "/repo", "--base", "origin/l", []string{"refs/heads/origin/literal", "refs/remotes/origin/literal"})
	check(create, "/repo", "--base", "gone", []string{"refs/remotes/gone/topic"})
	check(create, "/repo", "--base", "upstream/m", []string{"refs/remotes/upstream/main"})
	check(create, "/repo", "--base", "origin/feature/", []string{"refs/remotes/origin/feature/auth"})
	check(create, "/repo", "--base", "unsafe", []string{})
	check(create, "/repo", "--base", "padded", []string{})
	check(create, "/repo", "--base", "missing", []string{})

	choices := []string{"refs/heads/feature/auth", "refs/heads/main", "refs/heads/origin/literal", "refs/heads/self", "refs/remotes/origin/release:refs/heads/release"}
	check("git checkout", "/repo", "", "", choices)
	check("git checkout", "/repo", "", "refs/remotes/origin/r", choices[4:])
	for _, command := range []string{"terminal open", "agent open main", "agent fork self"} {
		check(command, "/repo", "--checkout", "", choices)
	}
	check("git branch delete feature/auth", "/repo", "--switch-to", "", choices[1:])
	check("git branch delete release\u00a0", "/repo", "--switch-to", "origin/r", choices[4:])
	check("git branch delete release", "/repo", "--switch-to", "", choices[:4])
	check("git branch delete origin/release", "/repo", "--switch-to", "", choices[:4])
	check("git branch delete literal", "/repo", "--switch-to", "", choices)
	check("git branch delete", "/repo", "--switch-to", "", choices)
	check("terminal open", "/repo", "--checkout", "origin/m", []string{})
	check("terminal open", "/repo", "--checkout", "origin/l", []string{"refs/heads/origin/literal"})
	check("terminal open", "/failed", "--checkout", "", []string{})
}

func TestGitCheckoutChoicesConformance(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testutil.RepoPath(t, "testdata", "git_checkout_choices_conformance.json"))
	require.NoError(t, err)
	var fixture struct {
		Cases []struct {
			Why, Deleting   string
			Local, Expected []string
			Remote          []struct {
				Name           string
				CheckoutBranch *string
			}
		}
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, tc := range fixture.Cases {
		t.Run(tc.Why, func(t *testing.T) {
			t.Parallel()
			list := &leapmuxv1.ListGitBranchesResponse{}
			for _, name := range tc.Local {
				list.Branches = append(list.Branches, &leapmuxv1.GitBranchEntry{Name: name})
			}
			for _, remote := range tc.Remote {
				list.Branches = append(list.Branches, &leapmuxv1.GitBranchEntry{Name: remote.Name, IsRemote: true, CheckoutBranch: remote.CheckoutBranch})
			}
			choices := gitCheckoutCandidates(tc.Deleting)(list)
			got := make([]string, len(choices))
			for i, choice := range choices {
				got[i] = choice.Name
			}
			assert.Equal(t, tc.Expected, got)
		})
	}
}

func TestGitCheckoutCandidatesKeepsDistinctRemotesWithoutALocal(t *testing.T) {
	t.Parallel()
	origin := &leapmuxv1.GitBranchEntry{Name: "origin/feature/auth", IsRemote: true, CheckoutBranch: new("feature/auth")}
	fork := &leapmuxv1.GitBranchEntry{Name: "fork/feature/auth", IsRemote: true, CheckoutBranch: new("feature/auth")}
	list := &leapmuxv1.ListGitBranchesResponse{Branches: []*leapmuxv1.GitBranchEntry{origin, fork}}

	assert.Equal(t, []*leapmuxv1.GitBranchEntry{origin, fork}, gitCheckoutCandidates("")(list))
	assert.Equal(t, []*leapmuxv1.GitBranchEntry{fork}, gitCheckoutCandidates("origin/feature/auth")(list))
	assert.Empty(t, gitCheckoutCandidates("feature/auth")(list))
	assert.Empty(t, gitCheckoutCandidates("")(&leapmuxv1.ListGitBranchesResponse{}))
}

func TestControlCompletion_MigratedDomainFlagsRegistered(t *testing.T) {
	root := NewCommand()
	cases := []struct {
		path  []string
		flags []string
	}{
		{path: []string{"context", "use"}, flags: []string{"hub", "worker", "workspace", "provider"}},
		{path: []string{"workspace", "unarchive"}, flags: []string{"section"}},
		{path: []string{"workspace", "move"}, flags: []string{"section", "before", "after"}},
		{path: []string{"section", "move"}, flags: []string{"before", "after"}},
		{path: []string{"agent", "queue", "move"}, flags: []string{"before", "after", "workspace"}},
		{path: []string{"tab", "move"}, flags: []string{"before", "after", "tile", "workspace"}},
		{path: []string{"tab", "open-image"}, flags: []string{"before", "after", "tile", "workspace", "worker"}},
		{path: []string{"file", "open"}, flags: []string{"before", "after", "tile", "workspace", "worker"}},
		{path: []string{"terminal", "open"}, flags: []string{"shell", "base", "checkout", "use-worktree", "before", "after", "tile", "workspace", "worker"}},
		{path: []string{"git", "branch", "create"}, flags: []string{"base", "worker"}},
		{path: []string{"git", "diff"}, flags: []string{"base", "worker"}},
		{path: []string{"worktree", "create"}, flags: []string{"base", "worker"}},
		{path: []string{"agent", "list"}, flags: []string{"provider", "workspace", "worker", "parent"}},
		{path: []string{"agent", "open"}, flags: []string{"provider", "base", "checkout", "use-worktree", "before", "after", "tile", "workspace", "worker"}},
		{path: []string{"agent", "approve"}, flags: []string{"permission-mode", "workspace"}},
		{path: []string{"agent", "answer"}, flags: []string{"permission-mode", "workspace"}},
		{path: []string{"agent", "set"}, flags: []string{"model", "effort", "permission-mode", "workspace"}},
		{path: []string{"agent", "fork"}, flags: []string{"model", "effort", "permission-mode", "base", "checkout", "use-worktree", "before", "after", "tile", "workspace", "worker"}},
		{path: []string{"agent", "recoveries"}, flags: []string{"provider", "worker"}},
		{path: []string{"agent", "sessions"}, flags: []string{"provider", "worker"}},
		{path: []string{"agent", "search"}, flags: []string{"provider", "workspace", "worker"}},
		{path: []string{"agent", "retry-turn"}, flags: []string{"model", "workspace"}},
	}

	for _, tc := range cases {
		cmd, _, err := root.Find(tc.path)
		require.NoError(t, err, "path=%v", tc.path)
		for _, flag := range tc.flags {
			_, ok := cmd.GetFlagCompletionFunc(flag)
			assert.True(t, ok, "path=%v missing completion for --%s", tc.path, flag)
		}
	}

	// Verify live completion for provider flag and agent retry-turn / approve / answer option flags.
	provOut := runTree(t, NewCommand(), "", "__complete", "context", "use", "--provider", "clau")
	require.Equal(t, cli.ExitOK, provOut.Code, provOut.Stderr)
	assert.Contains(t, provOut.Stdout, "claude\n")

	disp := &optionCompletionDispatcher{}
	startSpawnIPC(t, &recordingHub{}, disp)
	t.Setenv(controlenv.TabIDVariable, "agent-1")
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	for _, args := range [][]string{
		{"agent", "retry-turn", "self", "--model", "claude"},
		{"agent", "fork", "self", "--model", "claude"},
		{"agent", "approve", "self", "--permission-mode", "acc"},
		{"agent", "answer", "self", "--permission-mode", "acc"},
	} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, "args=%v stderr=%s", args, out.Stderr)
		if args[len(args)-2] == "--model" {
			assert.Contains(t, out.Stdout, "claude-opus\tClaude Opus\n", "args=%v", args)
		} else {
			assert.Contains(t, out.Stdout, "acceptEdits\tAccept Edits\n", "args=%v", args)
		}
	}
}

func TestShortestUniquePrefixes_AndCompletionIDToken(t *testing.T) {
	assert.Empty(t, shortestUniquePrefixes(nil))
	assert.Equal(t, map[string]string{"short-1": "short-1"}, shortestUniquePrefixes([]string{"short-1"}))
	assert.Equal(t,
		map[string]string{"0123456789abcdef": "01234567"},
		shortestUniquePrefixes([]string{"0123456789abcdef", "0123456789abcdef"}),
	)

	// Shared prefix longer than 8 chars, short-ID collision, and full-ID prefix collision.
	ids := []string{
		"abcdefgh",
		"abcdefgh12345678",
		"sharedprefix_aaaa",
		"sharedprefix_aaab",
		"exactprefix12345",
		"exactprefix12345X",
	}
	got := shortestUniquePrefixes(ids)
	assert.Equal(t, "abcdefgh", got["abcdefgh"])
	assert.Equal(t, "abcdefgh1", got["abcdefgh12345678"])
	assert.Equal(t, "sharedprefix_aaaa", got["sharedprefix_aaaa"])
	assert.Equal(t, "sharedprefix_aaab", got["sharedprefix_aaab"])
	assert.Equal(t, "exactprefix12345", got["exactprefix12345"])
	assert.Equal(t, "exactprefix12345X", got["exactprefix12345X"])

	// completionIDToken keeps shortestTok while toComplete fits in it, and switches
	// to the full ID once toComplete exceeds shortestTok.
	const fullID = "0123456789abcdef1234"
	assert.Equal(t, "01234567", completionIDToken(fullID, "01234567", ""))
	assert.Equal(t, "01234567", completionIDToken(fullID, "01234567", "0123"))
	assert.Equal(t, "01234567", completionIDToken(fullID, "01234567", "01234567"))
	assert.Equal(t, fullID, completionIDToken(fullID, "01234567", "0123456789ab"))

	// End-to-end check on completeTargetsWithOptions with a typed prefix longer than 8 chars.
	hub := &recordingHub{
		workspaces: []*leapmuxv1.Workspace{
			{Id: fullID},
		},
		titles: map[string]string{fullID: "Main"},
	}
	startSpawnIPC(t, hub, parentCompletionDispatcher{})
	out := runTree(t, NewCommand(), "", "__complete", "workspace", "get", "0123456789ab")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, fullID+"\tMain\n")
}

type targetMetadataDispatcher struct {
	tabTitles       map[string]string
	hasWorkerName   bool
	workerName      string
	holdUntilCancel bool
	entered         chan<- struct{}
}

func (d targetMetadataDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var listReq leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &listReq)
		var agents []*leapmuxv1.AgentInfo
		for _, id := range listReq.GetTabIds() {
			title, ok := d.tabTitles[id]
			if !ok {
				title = "Title " + id
			}
			agents = append(agents, &leapmuxv1.AgentInfo{Id: id, Title: title})
		}
		payload, _ := proto.Marshal(&leapmuxv1.ListAgentsResponse{Agents: agents})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		if d.entered != nil {
			select {
			case d.entered <- struct{}{}:
			default:
			}
		}
		if d.holdUntilCancel {
			<-ctx.Done()
			return
		}
		name := "Box"
		if d.hasWorkerName {
			name = d.workerName
		}
		payload, _ := proto.Marshal(&leapmuxv1.GetWorkerSystemInfoResponse{Name: name})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	default:
		_ = w.SendError(12, req.GetMethod())
	}
}

func TestControlCompletionShellEntrypointUsesItsBudget(t *testing.T) {
	clock := testutil.NewQuartzMock(t)
	previousTimeoutContext := completionTimeoutContext
	completionTimeoutContext = func(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
		return withClockTimeout(parent, clock, timeout, completionTimeoutTimerTag)
	}
	defer func() { completionTimeoutContext = previousTimeoutContext }()

	t.Run("returns signed metadata before the frozen deadline", func(t *testing.T) {
		workerID := fullTestID("worker-alpha")
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: workerID, Online: true}}}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{hasWorkerName: true, workerName: "Box"})
		out := runTree(t, NewCommand(), "", "__complete", "worker", "get", "--hub", harness.url, "worker")
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Contains(t, out.Stdout, cli.ShortID(workerID)+"\tBox\n")
	})

	// fallsBack completes the ID and the prefix of a name while the Worker holds back its answer. At
	// the deadline, the shell still gets the ID, and it never gets the name.
	fallsBack := func(t *testing.T, entered <-chan struct{}, hubURL, noun, id, namePrefix, name string) {
		t.Helper()
		for _, test := range []struct {
			word     string
			want     string
			unwanted string
		}{
			{word: id[:3], want: cli.ShortID(id) + "\n", unwanted: "\t"},
			{word: namePrefix, unwanted: name},
		} {
			done := make(chan cliOutcome, 1)
			go func() {
				done <- runTree(t, NewCommand(), "", "__complete", noun, "get", "--hub", hubURL, test.word) //nolint:testifylint // Only a setup command reaches the assertion of runTree.
			}()
			ctx := testutil.DeadlineContext(t)
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("signed metadata request did not start")
			}
			clock.Advance(completionTimeout - time.Nanosecond).MustWait(ctx)
			select {
			case <-done:
				t.Fatal("completion expired before its 750 ms budget")
			default:
			}
			clock.Advance(time.Nanosecond).MustWait(ctx)
			out := receive(t, ctx, done)
			require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
			assert.Contains(t, out.Stdout, test.want)
			assert.NotContains(t, out.Stdout, test.unwanted)
		}
	}

	t.Run("falls back when signed metadata reaches the deadline", func(t *testing.T) {
		workerID := fullTestID("worker-alpha")
		entered := make(chan struct{}, 1)
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: workerID, Online: true}}}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{holdUntilCancel: true, entered: entered})
		fallsBack(t, entered, harness.url, "worker", workerID, "name:", "Box")
	})

	t.Run("shows the IDs of the workspaces when the titles reach the deadline", func(t *testing.T) {
		workspaceID := fullTestID("ws-alpha")
		entered := make(chan struct{}, 1)
		harness := startHubChannelHarness(t, &recordingHub{
			workers:    onlineWorkers("worker-A"),
			workspaces: []*leapmuxv1.Workspace{{Id: workspaceID, CreatedBy: hubChannelUser}},
			titles:     map[string]string{workspaceID: "Alpha"},
		}, nil)
		harness.titles.before = func(ctx context.Context, _ string) *titleFailure {
			entered <- struct{}{}
			<-ctx.Done()
			return &titleFailure{code: codes.Canceled}
		}
		fallsBack(t, entered, harness.url, "workspace", workspaceID, "title:", "Alpha")
	})
}

// completeSignedMetadata exercises the live Hub and signed Worker calls with
// the test deadline. The shell applies its shorter completion budget.
func completeSignedMetadata(t *testing.T, hubURL string, kind resolve.Kind, word string, allowSelf bool) string {
	t.Helper()
	client, err := control.NewClientFromEnv(hubURL)
	require.NoError(t, err)
	candidates := completeTargetMetadata(testutil.DeadlineContext(t), client, kind, word, completionSelfID(kind), allowSelf)
	return strings.Join(candidates, "\n") + "\n"
}

func TestControlCompletion_SkipsUnrelatedWorkersBeforeE2EEFetch(t *testing.T) {
	t.Run("tabs filter by ID prefix before TabTitles", func(t *testing.T) {
		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-alpha-1"},
					WorkerId:    "worker-alpha",
					WorkspaceId: "ws-1",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-beta-1"},
					WorkerId:    "worker-beta",
					WorkspaceId: "ws-1",
				},
			},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})

		// Non-matching ID prefix opens zero E2EE channels.
		out := completeSignedMetadata(t, harness.url, resolve.KindTab, "zzz-none", true)
		assert.Empty(t, strings.TrimSpace(out))
		assert.Equal(t, 0, harness.channelOpens())

		// Matching one tab opens only its hosting worker's channel.
		out = completeSignedMetadata(t, harness.url, resolve.KindTab, "tab-alpha", true)
		assert.Contains(t, out, "tab-alpha-1\tTitle tab-alpha-1\n")
		assert.NotContains(t, out, "tab-beta-1")
		assert.Equal(t, 1, harness.channelOpens())
	})

	t.Run("tabs fetch TabTitles for title prefix and omit empty or control-only labels", func(t *testing.T) {
		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-alpha-1"},
					WorkerId:    "worker-alpha",
					WorkspaceId: "ws-1",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-beta-1"},
					WorkerId:    "worker-beta",
					WorkspaceId: "ws-1",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-empty-1"},
					WorkerId:    "worker-alpha",
					WorkspaceId: "ws-1",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-ctrl-1"},
					WorkerId:    "worker-beta",
					WorkspaceId: "ws-1",
				},
			},
		}
		disp := targetMetadataDispatcher{
			tabTitles: map[string]string{
				"tab-alpha-1": "\x1b[31mTitle\ttab-alpha-1\x1b[0m",
				"tab-beta-1":  "Title tab-beta-1",
				"tab-empty-1": "",
				"tab-ctrl-1":  "\x1b[31m\x07\u202e\x1b[0m",
			},
		}
		harness := startHubChannelHarness(t, hub, disp)

		out := completeSignedMetadata(t, harness.url, resolve.KindTab, "ti", true)
		assert.Equal(t, 2, harness.channelOpens())
		assert.Contains(t, out, "title:Title tab-alpha-1\t"+cli.ShortID("tab-alpha-1")+"\n")
		assert.Contains(t, out, "title:Title tab-beta-1\t"+cli.ShortID("tab-beta-1")+"\n")
		assert.NotContains(t, out, cli.ShortID("tab-empty-1"))
		assert.NotContains(t, out, cli.ShortID("tab-ctrl-1"))
		assert.NotContains(t, out, "title:\t")

		out = completeSignedMetadata(t, harness.url, resolve.KindTab, "title:Title tab-alpha", true)
		assert.Equal(t, 4, harness.channelOpens())
		assert.Contains(t, out, "title:Title tab-alpha-1\t"+cli.ShortID("tab-alpha-1")+"\n")
		assert.NotContains(t, out, "title:Title tab-beta-1")
	})

	t.Run("tabs omit self when allowSelf is false with title prefix", func(t *testing.T) {
		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-alpha-1"},
					WorkerId:    "worker-alpha",
					WorkspaceId: "ws-1",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-beta-1"},
					WorkerId:    "worker-beta",
					WorkspaceId: "ws-1",
				},
			},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})
		t.Setenv(controlenv.TabIDVariable, "tab-alpha-1")
		t.Setenv(controlenv.TabTypeVariable, "agent")

		out := completeSignedMetadata(t, harness.url, resolve.KindAgent, "title:", false)
		assert.Contains(t, out, "title:Title tab-beta-1\t"+cli.ShortID("tab-beta-1")+"\n")
		assert.NotContains(t, out, "title:Title tab-alpha-1")
		assert.NotContains(t, out, "self\n")
	})

	t.Run("workspaces filter by ID prefix before the titles", func(t *testing.T) {
		hub := &recordingHub{
			workers:    []*leapmuxv1.Worker{{Id: "worker-alpha", Online: true}},
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-one"}, {Id: "ws-two"}},
			titles:     map[string]string{"ws-one": "One"},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})

		assert.Empty(t, strings.TrimSpace(completeSignedMetadata(t, harness.url, resolve.KindWorkspace, "zzz-none", true)))
		assert.Zero(t, harness.channelOpens())

		out := completeSignedMetadata(t, harness.url, resolve.KindWorkspace, "ws-", true)
		assert.Contains(t, out, "ws-one\tOne\n")
		assert.Contains(t, out, "ws-two\n", "a workspace without a title completes by its ID")
		assert.Equal(t, 1, harness.channelOpens())
		assert.Contains(t, completeSignedMetadata(t, harness.url, resolve.KindWorkspace, "title:", true), "title:One\t")
	})

	t.Run("workers filter by ID prefix before WorkerNames", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-alpha", Online: true},
				{Id: "worker-beta", Online: true},
			},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})

		// Non-matching ID prefix opens zero E2EE channels.
		out := completeSignedMetadata(t, harness.url, resolve.KindWorker, "zzz-none", true)
		assert.Empty(t, strings.TrimSpace(out))
		assert.Equal(t, 0, harness.channelOpens())

		// Matching one worker opens only that worker's channel.
		out = completeSignedMetadata(t, harness.url, resolve.KindWorker, "worker-alpha", true)
		assert.Contains(t, out, "worker-alpha\tBox\n")
		assert.NotContains(t, out, "worker-beta")
		assert.Equal(t, 1, harness.channelOpens())
	})

	t.Run("workers fetch WorkerNames for name prefix and omit empty or control-only labels", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-alpha", Online: true},
				{Id: "worker-beta", Online: true},
			},
		}
		disp := targetMetadataDispatcher{
			hasWorkerName: true,
			workerName:    "\x1b[31mBox\tOne\x1b[0m",
		}
		harness := startHubChannelHarness(t, hub, disp)

		out := completeSignedMetadata(t, harness.url, resolve.KindWorker, "na", true)
		assert.Equal(t, 2, harness.channelOpens())
		assert.Contains(t, out, "name:Box One\t"+cli.ShortID("worker-alpha")+"\n")
		assert.Contains(t, out, "name:Box One\t"+cli.ShortID("worker-beta")+"\n")

		out = completeSignedMetadata(t, harness.url, resolve.KindWorker, "name:Box", true)
		assert.Equal(t, 4, harness.channelOpens())
		assert.Contains(t, out, "name:Box One\t"+cli.ShortID("worker-alpha")+"\n")
		assert.Contains(t, out, "name:Box One\t"+cli.ShortID("worker-beta")+"\n")

		for _, tc := range []struct {
			name  string
			label string
		}{
			{name: "empty worker label", label: ""},
			{name: "control-only worker label", label: "\x1b[31m\x07\u202e\x1b[0m"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				blankHub := &recordingHub{
					workers: []*leapmuxv1.Worker{{Id: "worker-blank", Online: true}},
				}
				blankDisp := targetMetadataDispatcher{
					hasWorkerName: true,
					workerName:    tc.label,
				}
				blankHarness := startHubChannelHarness(t, blankHub, blankDisp)

				blankOut := completeSignedMetadata(t, blankHarness.url, resolve.KindWorker, "na", true)
				assert.Equal(t, 1, blankHarness.channelOpens())
				assert.NotContains(t, blankOut, "name:")
				assert.NotContains(t, blankOut, cli.ShortID("worker-blank"))
			})
		}
	})
}

func TestResolveCompletionAgent_ReusesCanonicalTabAndWorkerID(t *testing.T) {
	t.Run("prefix match reuses t.Tab WorkerId without calling LocateTab", func(t *testing.T) {
		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-prefix-123456"},
				WorkerId:    "worker-B",
				WorkspaceId: "ws-1",
			}},
		}
		startSpawnIPC(t, hub, parentCompletionDispatcher{})
		peer, err := control.NewClientFromEnv("")
		require.NoError(t, err)

		tabID, workerID, ok := resolveCompletionTab(t.Context(), &cobra.Command{}, peer, resolve.KindAgent, "agent-prefix")
		require.True(t, ok)
		assert.Equal(t, "agent-prefix-123456", tabID)
		assert.Equal(t, "worker-B", workerID)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceLocateTabProcedure)
	})

	t.Run("self via WorkerIPC Whoami reuses t.WorkerID without calling LocateTab", func(t *testing.T) {
		hub := &recordingHub{}
		startSpawnIPC(t, hub, parentCompletionDispatcher{})
		// Clear ambient tab/worker env vars so resolve.Canonical uses IPC Whoami.
		t.Setenv(controlenv.TabIDVariable, "")
		t.Setenv(controlenv.TabTypeVariable, "")
		t.Setenv(controlenv.WorkerIDVariable, "")

		peer, err := control.NewClientFromEnv("")
		require.NoError(t, err)

		tabID, workerID, ok := resolveCompletionTab(t.Context(), &cobra.Command{}, peer, resolve.KindAgent, resolve.SelfTarget)
		require.True(t, ok)
		assert.Equal(t, "agent-1", tabID)
		assert.Equal(t, "worker-A", workerID)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceLocateTabProcedure)
	})

	t.Run("blank agent arg returns false without dialing", func(t *testing.T) {
		hub := &recordingHub{}
		startSpawnIPC(t, hub, parentCompletionDispatcher{})
		t.Setenv(controlenv.TabIDVariable, "agent-1")
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		peer, err := control.NewClientFromEnv("")
		require.NoError(t, err)

		for _, blank := range []string{"", "   ", "\t"} {
			tabID, workerID, ok := resolveCompletionTab(t.Context(), &cobra.Command{}, peer, resolve.KindAgent, blank)
			assert.False(t, ok, "blank=%q must return ok=false", blank)
			assert.Empty(t, tabID)
			assert.Empty(t, workerID)
		}
		assert.Empty(t, hub.called())
	})
}

func TestCompletionWorkerID_AmbientTabFallbackAndNoAmbiguityFanout(t *testing.T) {
	t.Run("resolves ambient tab worker via LocateTab when worker env is empty", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-alpha", Online: true},
				{Id: "worker-beta", Online: true},
			},
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-ambient-1"},
				WorkerId:    "worker-beta",
				WorkspaceId: "ws-1",
			},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})
		t.Setenv(controlenv.WorkerIDVariable, "")
		t.Setenv(controlenv.TabIDVariable, "tab-ambient-1")

		peer, err := control.NewClientFromEnv(harness.url)
		require.NoError(t, err)

		workerID, err := completionWorkerID(t.Context(), &cobra.Command{}, peer)
		require.NoError(t, err)
		assert.Equal(t, "worker-beta", workerID)
		assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceLocateTabProcedure)
		assert.Equal(t, 0, harness.channelOpens())
	})

	t.Run("returns empty without E2EE fan-out when multiple workers are online", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-alpha", Online: true},
				{Id: "worker-beta", Online: true},
			},
		}
		harness := startHubChannelHarness(t, hub, targetMetadataDispatcher{})
		t.Setenv(controlenv.WorkerIDVariable, "")
		t.Setenv(controlenv.TabIDVariable, "")

		peer, err := control.NewClientFromEnv(harness.url)
		require.NoError(t, err)

		workerID, err := completionWorkerID(t.Context(), &cobra.Command{}, peer)
		require.NoError(t, err)
		assert.Equal(t, "", workerID)
		assert.Equal(t, 0, harness.channelOpens())
	})
}

func TestCompletionWorkerID_MemoizesListAllWorkers(t *testing.T) {
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{
			{Id: "worker-online", Online: true},
		},
	}
	startSpawnIPC(t, hub, parentCompletionDispatcher{})
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv(controlenv.WorkerIDVariable, "")
	require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "worker-gone"}))

	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)

	workerID, err := completionWorkerID(t.Context(), &cobra.Command{}, peer)
	require.NoError(t, err)
	assert.Equal(t, "worker-online", workerID)

	listCalls := 0
	for _, proc := range hub.called() {
		if proc == leapmuxv1connect.WorkerManagementServiceListWorkersProcedure {
			listCalls++
		}
	}
	assert.Equal(t, 1, listCalls, "stale saved worker fallback must reuse the fetched worker list")
}

func TestCompletionGitDir_SkipsCwdFallbackForRemoteWorker(t *testing.T) {
	t.Setenv(controlenv.WorkingDirVariable, "")
	cwd, err := os.Getwd()
	require.NoError(t, err)

	remoteHub := &control.HubClient{HubURL: "https://remote.example.invalid"}
	assert.Equal(t, "", completionGitDir(&cobra.Command{}, remoteHub, "worker-remote"))

	localHub := &control.HubClient{HubURL: "unix:/tmp/leapmux-local.sock"}
	assert.Equal(t, cwd, completionGitDir(&cobra.Command{}, localHub, "worker-local"))

	cmdWithWorker := &cobra.Command{}
	cmdWithWorker.Flags().String(workerFlag, "", "")
	require.NoError(t, cmdWithWorker.Flags().Set(workerFlag, "worker-other"))
	assert.Equal(t, "", completionGitDir(cmdWithWorker, localHub, "worker-other"))

	ipcPeer := &control.WorkerIPCClient{SocketURL: "unix:/tmp/ipc.sock"}
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	assert.Equal(t, cwd, completionGitDir(&cobra.Command{}, ipcPeer, "worker-A"))
	assert.Equal(t, "", completionGitDir(&cobra.Command{}, ipcPeer, "worker-B"))

	// Explicit --dir always wins, even for remote workers.
	cmdWithDir := &cobra.Command{}
	cmdWithDir.Flags().String("dir", "", "")
	require.NoError(t, cmdWithDir.Flags().Set("dir", "/srv/repo"))
	assert.Equal(t, "/srv/repo", completionGitDir(cmdWithDir, remoteHub, "worker-remote"))
}

func TestCompletionGitDir_DoesNotUseTabWorkingDirForAnotherWorker(t *testing.T) {
	ipcPeer := &control.WorkerIPCClient{SocketURL: "unix:/tmp/ipc.sock"}
	localHub := &control.HubClient{HubURL: "unix:/tmp/leapmux-local.sock"}

	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/local/tab")

	// Same worker receives the tab working directory.
	assert.Equal(t, "/local/tab", completionGitDir(&cobra.Command{}, ipcPeer, "worker-A"))

	// Targeting another worker must not leak worker-A's working directory.
	cmdWorkerB := &cobra.Command{}
	cmdWorkerB.Flags().String(workerFlag, "", "")
	require.NoError(t, cmdWorkerB.Flags().Set(workerFlag, "worker-B"))
	assert.Equal(t, "", completionGitDir(cmdWorkerB, ipcPeer, "worker-B"))
	assert.Equal(t, "", completionGitDir(&cobra.Command{}, ipcPeer, "worker-B"))
	assert.Equal(t, "", completionGitDir(cmdWorkerB, localHub, "worker-B"))

	// Explicit --dir still applies when targeting another worker.
	cmdWorkerBWithDir := &cobra.Command{}
	cmdWorkerBWithDir.Flags().String(workerFlag, "", "")
	cmdWorkerBWithDir.Flags().String("dir", "", "")
	require.NoError(t, cmdWorkerBWithDir.Flags().Set(workerFlag, "worker-B"))
	require.NoError(t, cmdWorkerBWithDir.Flags().Set("dir", "/remote/repo"))
	assert.Equal(t, "/remote/repo", completionGitDir(cmdWorkerBWithDir, ipcPeer, "worker-B"))

	// Without LEAPMUX_CONTROL_WORKER_ID, an explicit --worker also suppresses
	// the ambient tab working directory.
	t.Setenv(controlenv.WorkerIDVariable, "")
	assert.Equal(t, "/local/tab", completionGitDir(&cobra.Command{}, localHub, "worker-A"))
	assert.Equal(t, "", completionGitDir(cmdWorkerB, localHub, "worker-B"))
}

type stubAdminUserCompletionService struct {
	leapmuxv1connect.UnimplementedAdminUserServiceHandler

	users []*leapmuxv1.AdminUser
	err   error
}

func (s *stubAdminUserCompletionService) ListUsers(_ context.Context, _ *leapmuxv1.ListUsersRequest) (*leapmuxv1.ListUsersResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &leapmuxv1.ListUsersResponse{Users: s.users}, nil
}

func newAdminCompletionTestCmd(t *testing.T, hubURL string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	cmd.Flags().String("hub", hubURL, "")
	require.NoError(t, cmd.Flags().Set("hub", hubURL))
	return cmd
}

func TestAdminCompletionHelpers(t *testing.T) {
	t.Run("completeAdminItems sanitizes, filters, sorts, formats, and handles errors", func(t *testing.T) {
		isolateCLIEnv(t)
		const hub = "https://admin-items.example.invalid"
		require.NoError(t, control.SaveCredentials(hub, control.CredentialFile{
			HubURL:      hub,
			AccessToken: "tok",
			ExpiresAt:   time.Now().Add(time.Hour),
		}))
		cmd := newAdminCompletionTestCmd(t, hub)

		cands, dir := completeAdminItems(cmd, "al", func(_ context.Context, _ *control.HubClient) ([]completionItem, error) {
			return []completionItem{
				{value: "\x1b[31malpha-2\x1b[0m", desc: "second\titem\x1b[0m"},
				{value: "alpha-1", desc: "first"},
				{value: "alpha-nodescription", desc: "\x1b[31m\x1b[0m"},
				{value: "beta-1", desc: "filtered out"},
				{value: "", desc: "empty value"},
				{value: "\x1b[31m\x07\u202e\x1b[0m", desc: "control only"},
			}, nil
		})
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Equal(t, []string{
			"alpha-1\tfirst",
			"alpha-2\tsecond item",
			"alpha-nodescription",
		}, cands)

		errCands, errDir := completeAdminItems(cmd, "", func(_ context.Context, _ *control.HubClient) ([]completionItem, error) {
			return nil, errors.New("rpc failed")
		})
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, errDir)
		assert.Nil(t, errCands)
	})

	t.Run("completeAdminList maps rows, sanitizes, filters, sorts, and handles errors", func(t *testing.T) {
		isolateCLIEnv(t)
		const hub = "https://admin-list.example.invalid"
		require.NoError(t, control.SaveCredentials(hub, control.CredentialFile{
			HubURL:      hub,
			AccessToken: "tok",
			ExpiresAt:   time.Now().Add(time.Hour),
		}))
		cmd := newAdminCompletionTestCmd(t, hub)

		type row struct {
			id   string
			desc string
		}
		cands, dir := completeAdminList(cmd, "k-",
			func(_ context.Context, _ *control.HubClient) ([]row, error) {
				return []row{
					{id: "\x1b[31mk-2\x1b[0m", desc: "two\tline"},
					{id: "k-1", desc: "one"},
					{id: "other-1", desc: "skip"},
					{id: "\x1b[31m\x07\x1b[0m", desc: "drop"},
				}, nil
			},
			func(r row) (string, string) { return r.id, r.desc },
		)
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Equal(t, []string{"k-1\tone", "k-2\ttwo line"}, cands)

		errCands, errDir := completeAdminList(cmd, "",
			func(_ context.Context, _ *control.HubClient) ([]row, error) {
				return nil, errors.New("list failed")
			},
			func(r row) (string, string) { return r.id, r.desc },
		)
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, errDir)
		assert.Nil(t, errCands)
	})

	t.Run("completeAdminUsers emits username and id entries, skips blank or control-only values, and handles RPC errors", func(t *testing.T) {
		svc := &stubAdminUserCompletionService{
			users: []*leapmuxv1.AdminUser{
				{Id: "u-2", Username: "zoe", DisplayName: "Zoe\nSmith"},
				{Id: "u-1", Username: "\x1b[31malice\x1b[0m", DisplayName: "Alice\tOne"},
				{Id: "u-no-name", Username: "", DisplayName: "Nameless"},
				{Id: "", Username: "no-id-user", DisplayName: "No ID"},
				{Id: "", Username: "\x1b[31m\x07\u202e\x1b[0m", DisplayName: "Control Only"},
				{Id: "u-ctrl-name", Username: "\x1b[31m\x1b[0m", DisplayName: "Dropped"},
			},
		}
		connectServer := connect.NewServer()
		leapmuxv1connect.RegisterAdminUserServiceHandler(connectServer, svc)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
		srv := hubtransporttest.NewServer(t, mux)
		t.Cleanup(srv.Close)

		isolateCLIEnv(t)
		require.NoError(t, control.SaveCredentials(srv.URL, control.CredentialFile{
			HubURL:      srv.URL,
			AccessToken: "lmx_a_at_admin",
			ExpiresAt:   time.Now().Add(time.Hour),
		}))
		cmd := newAdminCompletionTestCmd(t, srv.URL)

		all, dir := completeAdminUsers(cmd, cli.ArgSpec{}, "")
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Equal(t, []string{
			"alice\tAlice One",
			"id:u-1\talice",
			"id:u-2\tzoe",
			"id:u-ctrl-name",
			"id:u-no-name",
			"no-id-user\tNo ID",
			"zoe\tZoe Smith",
		}, all)

		filtered, dir := completeAdminUsers(cmd, cli.ArgSpec{}, "id:u-1")
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
		assert.Equal(t, []string{"id:u-1\talice"}, filtered)

		svc.err = connect.NewError(connect.CodePermissionDenied, "admin scope required")
		errCands, errDir := completeAdminUsers(cmd, cli.ArgSpec{}, "")
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, errDir)
		assert.Nil(t, errCands)
	})
}

func TestMergeFlagCompletions(t *testing.T) {
	t.Parallel()
	fnA := func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{"a"}, cobra.ShellCompDirectiveNoFileComp
	}
	fnB := func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{"b"}, cobra.ShellCompDirectiveNoFileComp
	}

	merged := mergeFlagCompletions(
		nil,
		map[string]cobra.CompletionFunc{},
		map[string]cobra.CompletionFunc{"alpha": fnA},
		map[string]cobra.CompletionFunc{"beta": fnB},
	)
	require.Len(t, merged, 2)
	gotA, dirA := merged["alpha"](nil, nil, "")
	assert.Equal(t, []string{"a"}, gotA)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dirA)
	gotB, dirB := merged["beta"](nil, nil, "")
	assert.Equal(t, []string{"b"}, gotB)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dirB)

	assert.PanicsWithValue(t, `cmd: duplicate flag completion registration for "alpha"`, func() {
		mergeFlagCompletions(
			map[string]cobra.CompletionFunc{"alpha": fnA},
			map[string]cobra.CompletionFunc{"alpha": fnB},
		)
	})
}

func TestCompletionWorkerID_SshPrecedenceReadOnlyAndNoLocalLeak(t *testing.T) {
	gw := newDefaultGateway("local-sole-worker", "Local GW", true,
		&leapmuxv1.SshHost{
			Id:       "h-online",
			WorkerId: "ssh-worker-online",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-online"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		},
		&leapmuxv1.SshHost{
			Id:       "h-offline",
			WorkerId: "ssh-worker-offline",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-offline"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		},
	)
	h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw}, &leapmuxv1.Worker{Id: "ssh-worker-online", Online: true})

	makeCmd := func(t *testing.T, flags map[string]string) (*cobra.Command, *control.HubClient) {
		t.Helper()
		client, err := control.NewClient(h.url)
		require.NoError(t, err)
		root := NewCommand()
		cmd, _, err := root.Find([]string{"git", "status"})
		require.NoError(t, err)
		var flagArgs []string
		for k, v := range flags {
			flagArgs = append(flagArgs, "--"+k, v)
		}
		require.NoError(t, cmd.ParseFlags(flagArgs))
		return cmd, client
	}

	t.Run("explicit --ssh beats LEAPMUX_CONTROL_WORKER_ID and never triggers EnsureSshHost", func(t *testing.T) {
		t.Setenv(controlenv.WorkerIDVariable, "local-sole-worker")
		cmd, client := makeCmd(t, map[string]string{"ssh": "gpu-online"})

		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Equal(t, "ssh-worker-online", wid)
		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls)
		gw.mu.Unlock()
	})

	t.Run("offline --ssh returns empty and never leaks tab worker or sole online worker", func(t *testing.T) {
		t.Setenv(controlenv.WorkerIDVariable, "local-sole-worker")
		cmd, client := makeCmd(t, map[string]string{"ssh": "gpu-offline"})

		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Empty(t, wid)
		gw.mu.Lock()
		assert.Zero(t, gw.ensureCalls)
		gw.mu.Unlock()
		assert.False(t, isLocalCompletionWorker(cmd, client, "local-sole-worker"))
		assert.Empty(t, completionGitDir(cmd, client, "local-sole-worker"))
	})

	t.Run("LEAPMUX_SSH beats LEAPMUX_CONTROL_WORKER_ID and skips local fallback when offline", func(t *testing.T) {
		t.Setenv(controlenv.WorkerIDVariable, "local-sole-worker")
		t.Setenv("LEAPMUX_SSH", "gpu-offline")
		cmd, client := makeCmd(t, nil)

		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Empty(t, wid)

		t.Setenv("LEAPMUX_SSH", "gpu-online")
		wid, err = completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Equal(t, "ssh-worker-online", wid)
	})

	t.Run("saved context.json ssh resolves when online and blocks sole-worker fallback when offline", func(t *testing.T) {
		require.NoError(t, control.SaveContext(control.ContextConfig{SSH: "gpu-offline"}))
		t.Cleanup(func() { _ = control.ClearContext() })
		cmd, client := makeCmd(t, nil)
		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Empty(t, wid)

		require.NoError(t, control.SaveContext(control.ContextConfig{SSH: "gpu-online"}))
		wid, err = completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Equal(t, "ssh-worker-online", wid)
	})

	t.Run("explicit --worker overrides saved ssh and rejects conflict with --ssh", func(t *testing.T) {
		require.NoError(t, control.SaveContext(control.ContextConfig{SSH: "gpu-offline"}))
		t.Cleanup(func() { _ = control.ClearContext() })
		cmd, client := makeCmd(t, map[string]string{"worker": "local-sole-worker"})
		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Equal(t, "local-sole-worker", wid)

		conflictCmd, client := makeCmd(t, map[string]string{"worker": "local-sole-worker", "ssh": "gpu-online"})
		_, err = completionWorkerID(t.Context(), conflictCmd, client)
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	})

	t.Run("--worker ssh:<target> resolves read-only and skips local fallback when offline", func(t *testing.T) {
		t.Setenv(controlenv.WorkerIDVariable, "local-sole-worker")
		cmd, client := makeCmd(t, map[string]string{"worker": "ssh:gpu-online"})
		wid, err := completionWorkerID(t.Context(), cmd, client)
		require.NoError(t, err)
		assert.Equal(t, "ssh-worker-online", wid)

		offCmd, client := makeCmd(t, map[string]string{"worker": "ssh:gpu-offline"})
		wid, err = completionWorkerID(t.Context(), offCmd, client)
		require.NoError(t, err)
		assert.Empty(t, wid)
	})

	t.Run("--via-worker flag completion lists workers without self", func(t *testing.T) {
		root := NewCommand()
		cmd, _, err := root.Find([]string{"ssh", "list"})
		require.NoError(t, err)
		require.NoError(t, cmd.ParseFlags([]string{"--hub", h.url}))
		candidates, directive := completeViaWorkerFlag(cmd, nil, "")
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, directive)
		assert.NotContains(t, candidates, "self")
		joined := completeSignedMetadata(t, h.url, resolve.KindWorker, "", false)
		assert.Contains(t, joined, "local-so\tLocal GW")
		assert.Contains(t, joined, "name:Local GW")
	})
}

func TestCompletion_WorkerExecDashAndShellFlagPositionalWorker(t *testing.T) {
	var queriedShells atomic.Int32
	dispatch := funcDispatcher(func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		if req.GetMethod() != leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure {
			_ = w.SendError(int32(codes.Unimplemented), req.GetMethod())
			return
		}
		queriedShells.Add(1)
		payload, _ := proto.Marshal(&leapmuxv1.ListAvailableShellsResponse{Shells: []string{"/bin/zsh", "/bin/bash"}})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
	})
	hub := &recordingHub{workers: []*leapmuxv1.Worker{
		{Id: "worker-A", Online: true},
		{Id: "worker-B", Online: true},
	}}
	startSpawnIPC(t, hub, dispatch)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// After "--", worker exec must not complete Worker IDs.
	afterDash := runTree(t, NewCommand(), "", "__complete", "worker", "exec", "--", "")
	require.Equal(t, cli.ExitOK, afterDash.Code, afterDash.Stderr)
	assert.NotContains(t, afterDash.Stdout, "worker-A")
	assert.NotContains(t, afterDash.Stdout, "worker-B")

	// Before "--", worker exec completes Worker IDs.
	beforeDash := runTree(t, NewCommand(), "", "__complete", "worker", "exec", "worker-")
	require.Equal(t, cli.ExitOK, beforeDash.Code, beforeDash.Stderr)
	assert.Contains(t, beforeDash.Stdout, "worker-B")

	// Positional [worker] must be honored by completionWorkerIDForArgs for worker exec and worker shell.
	for _, path := range [][]string{{"worker", "exec"}, {"worker", "shell"}} {
		root := NewCommand()
		cmd, _, err := root.Find(path)
		require.NoError(t, err)
		client, err := controlClientForCompletion(cmd)
		require.NoError(t, err)
		wid, err := completionWorkerIDForArgs(t.Context(), cmd, []string{"worker-B"}, client)
		require.NoError(t, err)
		assert.Equal(t, "worker-B", wid, "path=%v", path)
	}

	// End-to-end __complete on worker exec self --shell=/bin/ queries shells.
	shellOut := runTree(t, NewCommand(), "", "__complete", "worker", "exec", "self", "--shell=/bin/")
	require.Equal(t, cli.ExitOK, shellOut.Code, shellOut.Stderr)
	assert.Contains(t, shellOut.Stdout, "/bin/zsh\n")
	assert.Positive(t, queriedShells.Load())
}
