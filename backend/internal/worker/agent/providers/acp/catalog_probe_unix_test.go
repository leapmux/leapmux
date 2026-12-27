//go:build unix

package acp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

func TestProbeCatalogPopulatesOptionsWithoutAfterHandshake(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "fake-acp-probe")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"probe-sess-1","models":{"currentModelId":"model-b","availableModels":[{"modelId":"model-a","name":"Model A"},{"modelId":"model-b","name":"Model B"}]},"modes":{"currentModeId":"plan","availableModes":[{"id":"default","name":"Default"},{"id":"plan","name":"Plan"}]},"configOptions":[{"id":"reasoning_effort","name":"Effort","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unexpected probe RPC"}}\n' "$id"
      ;;
  esac
done
`
	testutil.WriteExecutable(t, binPath, script)

	afterHandshakeCalled := false
	afterProbeCalled := false
	probe, err := ProbeCatalog(t.Context(), agentapi.Options{
		AgentID:        "acp-probe-test",
		WorkingDir:     t.TempDir(),
		Shell:          "/bin/sh",
		StartupTimeout: 10 * time.Second,
		ExtraEnv:       []string{"PATH=" + binDir + ":/usr/bin:/bin"},
	}, agentapi.NewProbeProviderServices(), StartSpec[Base]{
		Registration: agentapi.Registration{Locator: launch.Binaries("fake-acp-probe")},
		ProviderName: "fake-acp",
		NewAgent:     func() *Base { return &Base{} },
		Base:         func(b *Base) *Base { return b },
		Configure: func(*Base, agentapi.ProviderServices) Hooks {
			return Hooks{
				ModeChannel:    ModeChannelPermissionMode,
				EffortConfigID: "reasoning_effort",
			}
		},
		AfterHandshake: func(*Base, *SessionResult, agentapi.Options) error {
			afterHandshakeCalled = true
			return errors.New("AfterHandshake must not run during ProbeCatalog")
		},
		AfterProbeHandshake: func(*Base) error {
			afterProbeCalled = true
			return nil
		},
	}, "default")
	require.NoError(t, err)
	assert.False(t, afterHandshakeCalled)
	assert.True(t, afterProbeCalled)

	modelGroup := optionids.GroupByID(probe.OptionGroups, agentapi.OptionIDModel)
	require.NotNil(t, modelGroup)
	assert.Equal(t, "model-b", modelGroup.GetCurrentValue())
	require.Len(t, modelGroup.GetOptions(), 2)

	modeGroup := optionids.GroupByID(probe.OptionGroups, agentapi.OptionIDPermissionMode)
	require.NotNil(t, modeGroup)
	assert.Equal(t, "plan", modeGroup.GetCurrentValue())
	require.Len(t, modeGroup.GetOptions(), 2)

	effortGroup := optionids.GroupByID(probe.OptionGroups, "reasoning_effort")
	require.NotNil(t, effortGroup)
	require.Len(t, effortGroup.GetOptions(), 2)

	// Confirm canceling the parent context terminates promptly.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ProbeCatalog(ctx, agentapi.Options{WorkingDir: t.TempDir(), Shell: "/bin/sh"}, agentapi.NewProbeProviderServices(), StartSpec[Base]{
		Registration: agentapi.Registration{Locator: launch.Binaries("fake-acp-probe")},
		ProviderName: "fake-acp",
		NewAgent:     func() *Base { return &Base{} },
		Base:         func(b *Base) *Base { return b },
	}, "default")
	require.Error(t, err)
}
