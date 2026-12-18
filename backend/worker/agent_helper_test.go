package worker

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/sshworker/sshauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunAgentHelperDispatchesTheNativeProbe(t *testing.T) {
	t.Setenv("LEAPMUX_NATIVE_PROBE_TEST", "é日本語\nvalue")
	args, err := (envprobe.Request{Variables: []string{"LEAPMUX_NATIVE_PROBE_TEST"}}).Arguments()
	require.NoError(t, err)
	var stdout, stderr bytes.Buffer
	code, handled := RunAgentHelper(args, &stdout, &stderr)
	require.True(t, handled)
	require.Zero(t, code, stderr.String())
	snapshot, err := envprobe.Decode(stdout.Bytes())
	require.NoError(t, err)
	assert.Equal(t, "é日本語\nvalue", snapshot.Values["LEAPMUX_NATIVE_PROBE_TEST"])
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
	code, handled := RunAgentHelper([]string{"alice@10.0.0.42's password: "}, &stdout, &stderr)
	assert.True(t, handled)
	assert.Equal(t, 0, code)
	assert.Equal(t, "s3cr3t-askpass", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestRunAgentHelperUnsetsAskpassEnvOnNormalRun(t *testing.T) {
	t.Setenv(contracts.EnvSshAskpassHelper, "")
	t.Setenv(sshauth.EnvAskpassEndpoint, "unix:/tmp/stale.sock")
	t.Setenv(sshauth.EnvAskpassToken, "stale-token")

	code, handled := RunAgentHelper([]string{"solo"}, &bytes.Buffer{}, &bytes.Buffer{})
	assert.False(t, handled)
	assert.Zero(t, code)

	for _, key := range []string{contracts.EnvSshAskpassHelper, sshauth.EnvAskpassEndpoint, sshauth.EnvAskpassToken} {
		_, present := os.LookupEnv(key)
		assert.False(t, present, "%s must be unset on normal runs", key)
	}
}
