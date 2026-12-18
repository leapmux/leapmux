package hermes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const goodVerdict = `{"url":"ws://127.0.0.1:18700/api/ws","protocols":["hermes-gateway-v1","hermes-gateway-ticket.secret"],` +
	`"endpoint":{"profile_id":"/home/u/.hermes","instance_id":"i1","code_sha":"aaa"},"client_code_sha":"bbb"}`

func TestAttachRunsTheCommandOfHermes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		timeout time.Duration
		seconds string
	}{
		"whole seconds": {30 * time.Second, "30"},
		"a fraction":    {100 * time.Millisecond, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var ran providerkit.CLIRun
			cli := newHermesCLI(agent.Options{Shell: "/bin/zsh", LoginShell: true, WorkingDir: "/w", ExtraEnv: []string{"LEAPMUX_CONTROL_TOKEN=secret"}}, launch.Locator{})
			cli.run = func(_ context.Context, run providerkit.CLIRun) ([]byte, error) {
				ran = run
				return []byte(goodVerdict), nil
			}
			verdict, err := cli.attach(t.Context(), tc.timeout)
			require.NoError(t, err)
			assert.Equal(t, "i1", verdict.Endpoint.InstanceID)
			assert.Equal(t, []string{"gateway", "attach", "--json", "--start", "--timeout", tc.seconds}, ran.Args)
			assert.Greater(t, ran.Timeout, tc.timeout, "Hermes states the reason before the command ends")
			assert.Equal(t, "/bin/zsh", ran.Shell)
			assert.True(t, ran.LoginShell)
			assert.Equal(t, "/w", ran.WorkingDir)
		})
	}
}

func TestAttachReportsTheReasonOfHermes(t *testing.T) {
	t.Parallel()
	cli := hermesCLI{run: func(context.Context, providerkit.CLIRun) ([]byte, error) {
		return nil, errors.New("exit status 1: gateway stopped: the port is in use")
	}}
	_, err := cli.attach(t.Context(), time.Second)
	assert.ErrorContains(t, err, "the port is in use")
}

func TestParseAttachment(t *testing.T) {
	t.Parallel()
	verdict, err := parseAttachment([]byte("warning: a notice\n{not json}\n  " + goodVerdict + "\n"))
	require.NoError(t, err)
	assert.Equal(t, "/home/u/.hermes", verdict.Endpoint.ProfileID)
	address, err := verdict.endpoint()
	require.NoError(t, err)
	assert.Equal(t, gatewayAddress{origin: "http://127.0.0.1:18700", path: "/api/ws"}, address)

	for name, tc := range map[string]struct{ output, want string }{
		"nothing":               {"", "no verdict"},
		"only a notice":         {"starting\n", "no verdict"},
		"no address":            {`{"protocols":["hermes-gateway-v1","t.secret"]}`, "invalid address"},
		"another scheme":        {`{"url":"http://127.0.0.1:1/x","protocols":["hermes-gateway-v1","t.secret"]}`, "invalid address"},
		"credentials in it":     {`{"url":"ws://secret@127.0.0.1:1/x","protocols":["hermes-gateway-v1","t.secret"]}`, "invalid address"},
		"a query in it":         {`{"url":"ws://127.0.0.1:1/x?token=secret","protocols":["hermes-gateway-v1","t.secret"]}`, "invalid address"},
		"another machine":       {`{"url":"ws://192.0.2.1:1/x","protocols":["hermes-gateway-v1","t.secret"]}`, "outside this machine"},
		"no port":               {`{"url":"ws://127.0.0.1/x","protocols":["hermes-gateway-v1","t.secret"]}`, "outside this machine"},
		"another protocol":      {`{"url":"ws://127.0.0.1:1/x","protocols":["hermes-gateway-v2","t.secret"]}`, "no ticket"},
		"a protocol, no ticket": {`{"url":"ws://127.0.0.1:1/x","protocols":["hermes-gateway-v1"]}`, "no ticket"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseAttachment([]byte(tc.output))
			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "secret", "the error must not quote the verdict")
		})
	}
}
