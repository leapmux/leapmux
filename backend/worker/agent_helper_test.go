package worker

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/sshworker/sshauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunAgentHelperDispatchesTheNativeProbeBeforeProviderHelpers(t *testing.T) {
	t.Setenv(contracts.EnvAgentHelper, "/provider-spec.json")
	t.Setenv("LEAPMUX_NATIVE_PROBE_TEST", "é日本語\nvalue")
	args, err := (envprobe.Request{Variables: []string{"LEAPMUX_NATIVE_PROBE_TEST"}}).Arguments()
	require.NoError(t, err)
	var stdout, stderr bytes.Buffer
	code, handled := RunAgentHelper(args, strings.NewReader(""), &stdout, &stderr)
	require.True(t, handled)
	require.Zero(t, code, stderr.String())
	snapshot, err := envprobe.Decode(stdout.Bytes())
	require.NoError(t, err)
	assert.Equal(t, "é日本語\nvalue", snapshot.Values["LEAPMUX_NATIVE_PROBE_TEST"])
	assert.Equal(t, "/provider-spec.json", os.Getenv(contracts.EnvAgentHelper))
}

func TestRunAgentHelperRunsOnlyWithNoArgumentAndTheVariable(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args    []string
		spec    string
		handled bool
	}{
		"no argument and the variable":        {nil, "/spec.json", true},
		"an empty argument list":              {[]string{}, "/spec.json", true},
		"an argument, even with the variable": {[]string{"solo"}, "/spec.json", false},
		"no variable":                         {nil, "", false},
		"an argument and no variable":         {[]string{"worker"}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			ran := false
			getenv := func(key string) string {
				if key == contracts.EnvAgentHelper {
					return tc.spec
				}
				return ""
			}
			code, handled := runAgentHelper(tc.args, getenv, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{},
				func(_ context.Context, specPath string, _ agent.HelperInvocation) int {
					ran = true
					assert.Equal(t, tc.spec, specPath)
					return 3
				})
			assert.Equal(t, tc.handled, handled)
			assert.Equal(t, tc.handled, ran, "the helper runs exactly when the process is one")
			if tc.handled {
				assert.Equal(t, 3, code)
			} else {
				assert.Zero(t, code)
			}
		})
	}
}

func TestRunAgentHelperPassesTheStreamsAndTheEnvironment(t *testing.T) {
	t.Parallel()

	stdin := strings.NewReader("input")
	var stdout, stderr bytes.Buffer
	getenv := func(key string) string {
		if key == contracts.EnvAgentHelper {
			return "/spec.json"
		}
		return "value of " + key
	}
	var got agent.HelperInvocation
	_, handled := runAgentHelper(nil, getenv, stdin, &stdout, &stderr,
		func(ctx context.Context, _ string, invocation agent.HelperInvocation) int {
			require.NoError(t, ctx.Err(), "the context stays live until a signal arrives")
			got = invocation
			return 0
		})
	require.True(t, handled)
	assert.Same(t, stdin, got.Stdin)
	assert.Same(t, &stdout, got.Stdout)
	assert.Same(t, &stderr, got.Stderr)
	assert.Equal(t, "value of AGENT_TOOL_NAME", got.Getenv("AGENT_TOOL_NAME"))
}

// A run that is not a helper removes the variable from its own environment, so
// no child of the worker -- a terminal, a nested worker, any tool -- inherits a
// spec path that belongs to another agent. Not parallel: it changes the
// process environment.
func TestRunAgentHelperRemovesTheVariableFromANormalRun(t *testing.T) {
	t.Setenv(contracts.EnvAgentHelper, "/spec.json")
	code, handled := RunAgentHelper([]string{"solo"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	assert.False(t, handled)
	assert.Zero(t, code)
	_, present := os.LookupEnv(contracts.EnvAgentHelper)
	assert.False(t, present, "the variable is gone from the worker's environment")
}

type staticAskpassHandler struct {
	secret string
}

func (h staticAskpassHandler) PromptUser(_ context.Context, _ *desktopv1.SshAuthPromptEvent) (sshauth.PromptReply, error) {
	return sshauth.PromptReply{Secret: h.secret}, nil
}

func (staticAskpassHandler) EmitPrompt(*desktopv1.SshAuthPromptEvent)                    {}
func (staticAskpassHandler) EmitPromptClosed(string, desktopv1.SshAuthPromptCloseReason) {}

func TestRunAgentHelperDispatchesAskpassWithPromptArg(t *testing.T) {
	srv, err := sshauth.NewAskpassServer(context.Background(), sshauth.AskpassServerOptions{
		GrantID: "test-grant",
		ClassifyCtx: sshauth.PromptClassificationContext{
			Hops: []sshauth.HopExpectation{
				{
					User:                "alice",
					Hostname:            "10.0.0.42",
					Port:                22,
					HopTupleHash:        sshauth.HopTupleHash("alice", "10.0.0.42", 22),
					TrustedFingerprints: []string{"SHA256:fp1"},
				},
			},
		},
		PromptHandler: staticAskpassHandler{secret: "s3cr3t-askpass"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	t.Setenv(contracts.EnvSshAskpassHelper, "1")
	t.Setenv(sshauth.EnvAskpassEndpoint, srv.Endpoint())
	t.Setenv(sshauth.EnvAskpassToken, srv.Token())

	var stdout, stderr bytes.Buffer
	code, handled := RunAgentHelper([]string{"alice@10.0.0.42's password: "}, strings.NewReader(""), &stdout, &stderr)
	assert.True(t, handled)
	assert.Equal(t, 0, code)
	assert.Equal(t, "s3cr3t-askpass", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestRunAgentHelperUnsetsAskpassEnvOnNormalRun(t *testing.T) {
	t.Setenv(contracts.EnvSshAskpassHelper, "")
	t.Setenv(sshauth.EnvAskpassEndpoint, "unix:/tmp/stale.sock")
	t.Setenv(sshauth.EnvAskpassToken, "stale-token")

	code, handled := RunAgentHelper([]string{"solo"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	assert.False(t, handled)
	assert.Zero(t, code)

	for _, key := range []string{contracts.EnvSshAskpassHelper, sshauth.EnvAskpassEndpoint, sshauth.EnvAskpassToken} {
		_, present := os.LookupEnv(key)
		assert.False(t, present, "%s must be unset on normal runs", key)
	}
}
