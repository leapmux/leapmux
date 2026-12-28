package muse

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLaunchArgsUsesNativeTrustByDefault(t *testing.T) {
	t.Parallel()
	for _, trust := range []string{"", contracts.MuseWorkspaceTrustNative} {
		args, err := launchArgs(agent.Options{Options: optionmap.Map{contracts.MuseOptionIDWorkspaceTrust: trust}})
		require.NoError(t, err)
		assert.Equal(t, []string{"serve"}, args)
	}
}

func TestLaunchArgsRequiresAnExplicitTrustChoice(t *testing.T) {
	t.Parallel()
	args, err := launchArgs(agent.Options{Options: optionmap.Map{contracts.MuseOptionIDWorkspaceTrust: contracts.MuseWorkspaceTrustAgent}})
	require.NoError(t, err)
	assert.Equal(t, []string{"serve", "--trust-workspace"}, args)
	_, err = launchArgs(agent.Options{Options: optionmap.Map{contracts.MuseOptionIDWorkspaceTrust: "invalid"}})
	require.Error(t, err)
}

func TestOpenSessionAcceptsAnUnselectedNativeModel(t *testing.T) {
	a, _ := testAgent(t)
	peer := &museTestPeer{agent: a, reply: func(method string, params json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSessionStart, method)
		return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"unselected","modelId":null,"activeTurnId":null,"approvalMode":{"mode":"onRequest"}},"viewCursor":"v:unselected:0"}`)}
	}}
	a.SetStdinForTest(peer)
	require.NoError(t, a.openSession(agent.FreshSession(), sessionStart{}, time.Second))
	assert.Equal(t, "unselected", a.sessionID)
	assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDModel)
}

func TestMuseProbeCatalogSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell wrapper for the fake Muse host")
	}
	executable, err := os.Executable()
	require.NoError(t, err)
	binDir := t.TempDir()
	script := "#!/bin/sh\nexec '" + strings.ReplaceAll(executable, "'", "'\\''") + "' -test.run '^TestMuseNativeHostHelper$' -- \"$@\"\n"
	testutil.WriteExecutable(t, filepath.Join(binDir, "muse"), script)

	for _, tc := range []struct {
		mode       string
		wantSignIn leapmuxv1.AgentSignInState
	}{
		{mode: "probe-signed-in", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN},
		{mode: "probe-signed-out", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT},
		{mode: "probe-malformed-account", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", tc.mode)
			probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
				AgentID:        "muse-probe-" + tc.mode,
				WorkingDir:     t.TempDir(),
				HomeDir:        t.TempDir(),
				Shell:          "/bin/sh",
				StartupTimeout: 30 * time.Second,
				APITimeout:     10 * time.Second,
			}, agent.NewProbeProviderServices())
			require.NoError(t, err)
			assert.Equal(t, tc.wantSignIn, probe.SignIn)
		})
	}
}
