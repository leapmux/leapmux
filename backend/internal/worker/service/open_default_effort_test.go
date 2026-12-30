package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// openAgentAndCapture dispatches OpenAgent and returns the launch options the service
// handed startAgentFn. It fails the test when the RPC reports an error or the start never
// runs, so a caller asserts on the options alone. The service and the response writer come
// back for the cases that also read the response or the persisted row.
//
// Six tests in this file drove the same capture-and-await skeleton by hand, in two
// spellings (a buffered channel, and a mutex plus a done channel). One helper is the only
// way the timeout, the error check and the locking stay identical across them.
func openAgentAndCapture(t *testing.T, req *leapmuxv1.OpenAgentRequest) (*Service, *testResponseWriter, agent.Options) {
	t.Helper()
	svc, d, w := setupTestService(t)
	started := make(chan agent.Options, 1)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts
		return opts.Options, nil
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, req, w)
	require.Empty(t, w.errors, "OpenAgent should succeed")

	select {
	case opts := <-started:
		return svc, w, opts
	case <-time.After(5 * time.Second):
		t.Fatal("startAgentFn did not run within 5 seconds")
		return nil, nil, agent.Options{}
	}
}

func TestOpenAgentAppliesSafePermissionDefaultsToNewSessions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		provider leapmuxv1.AgentProvider
		want     map[string]string
	}{
		{
			name:     "claude auto",
			provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			want:     map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto},
		},
		{
			name:     "devin code",
			provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
			want:     map[string]string{agent.OptionIDPermissionMode: contracts.DevinDefaultMode},
		},
		{
			name:     "copilot assisted",
			provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
			want:     map[string]string{agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAssisted},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, opts := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:         t.TempDir(),
					AgentProvider:      tc.provider,
					DefaultPermissions: true,
				},
			})
			for id, value := range tc.want {
				assert.Equal(t, value, opts.Get(id))
			}
		})
	}
}

// A resumed session receives no safe default: it keeps whatever it had, and falls back to
// the PROVIDER's own default for an axis it never stored.
//
// The assertions are exact values rather than "not the safe value". Devin's provider
// default and its safe default are the same mode, so a NotEqual could not tell "the safe
// default was skipped" from "the safe default was applied", and it passed on the very
// value this change exists to avoid -- Devin's earlier fallback was `auto`, which is the
// mode Devin's own BYPASS preset selects.
//
// resolveLaunchOptions' own decision (a resumed request marks NO id) is asserted in
// options_test.go. What reaches the provider here is the launch funnel's re-derivation
// from the resulting values, which is all a later restart can read.
func TestOpenAgentDoesNotApplySafePermissionDefaultsToResumedSessions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		provider    leapmuxv1.AgentProvider
		option      string
		wantResumed string
		// wantDefaulted is what the launch funnel derives from the resulting VALUE, which
		// is the only thing a relaunch can read. It is true only where the provider's own
		// fallback happens to equal its safe default.
		wantDefaulted bool
	}{
		{"claude falls back to default", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, agent.OptionIDPermissionMode, contracts.ClaudeModeDefault, false},
		{"devin falls back to code, never its bypass mode", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, agent.OptionIDPermissionMode, contracts.DevinDefaultMode, true},
		{"copilot falls back to manual, never its assisted default", leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, agent.OptionIDPermissionMode, contracts.CopilotPermissionModeManual, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, opts := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    t.TempDir(),
					AgentProvider: tc.provider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "resume-session"},
			})
			assert.Equal(t, tc.wantResumed, opts.Get(tc.option))
			assert.Equal(t, tc.wantDefaulted, opts.NewSessionDefaultOptionIDs[tc.option])
		})
	}
}

func TestOpenAgentExplicitPermissionOptionsOverrideSafeDefaults(t *testing.T) {
	_, _, opts := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
			Options: map[string]string{
				agent.OptionIDPermissionMode: contracts.CopilotPermissionModeAllowAll,
			},
		},
	})
	assert.Equal(t, contracts.CopilotPermissionModeAllowAll, opts.Get(agent.OptionIDPermissionMode),
		"the explicit request wins over the safe default")
}

// openAgentWithoutEffort opens an agent of provider with no effort in the request and
// no operator default, and returns the effort that the launch received and the effort
// that the agent row stores.
func openAgentWithoutEffort(t *testing.T, provider leapmuxv1.AgentProvider) (launched, stored string) {
	t.Helper()
	ctx := context.Background()
	svc, w, captured := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: provider,
		},
	})
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.NotNil(t, resp.GetAgent())
	dbAgent, err := svc.Queries.GetAgentByID(ctx, resp.GetAgent().GetId())
	require.NoError(t, err)
	return captured.Effort(), loadOptions(testRegistry, dbAgent.Options, dbAgent.AgentProvider)[agent.OptionIDEffort]
}

// effortManagingOpenCases lists a provider of each kind that manages its effort, with
// the variable of its operator default: a static catalog (Claude Code, Codex, Pi) and
// a catalog that the session reports (native Copilot).
var effortManagingOpenCases = []struct {
	provider leapmuxv1.AgentProvider
	envKey   string
}{
	{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "LEAPMUX_CLAUDE_DEFAULT_EFFORT"},
	{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "LEAPMUX_CODEX_DEFAULT_EFFORT"},
	{leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, "LEAPMUX_PI_DEFAULT_EFFORT"},
	{leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, "LEAPMUX_COPILOT_DEFAULT_EFFORT"},
}

// TestOpenAgent_KeepsAnUnchosenEffortAbsent verifies that an agent that nobody chose
// an effort for stores none, also for a provider that manages its effort. The CLI then
// runs the level of its own configuration, and a stored EffortAuto always means that
// someone chose Auto.
func TestOpenAgent_KeepsAnUnchosenEffortAbsent(t *testing.T) {
	for _, tc := range effortManagingOpenCases {
		t.Run(tc.provider.String(), func(t *testing.T) {
			t.Setenv(tc.envKey, "")

			launched, stored := openAgentWithoutEffort(t, tc.provider)

			assert.Empty(t, launched, "the launch carries no effort")
			assert.Empty(t, stored, "the row stores no effort, also after a reload with provider defaults")
		})
	}
}

// TestOpenAgent_KeepsAnExplicitAutoEffort verifies that an explicit EffortAuto
// survives the defaults, so the launch runs the model's own default effort.
func TestOpenAgent_KeepsAnExplicitAutoEffort(t *testing.T) {
	for _, tc := range effortManagingOpenCases {
		t.Run(tc.provider.String(), func(t *testing.T) {
			t.Setenv(tc.envKey, "high")

			_, _, captured := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    t.TempDir(),
					AgentProvider: tc.provider,
					Options:       map[string]string{agent.OptionIDEffort: agent.EffortAuto},
				},
			})
			assert.Equal(t, agent.EffortAuto, captured.Effort(), "an explicit Auto wins over the operator default")
		})
	}
}

// TestOpenAgent_RespectsEnvOverride verifies that when
// LEAPMUX_CLAUDE_DEFAULT_EFFORT is set, the backend injects that value
// instead of leaving the effort absent. This is the documented escape hatch for
// users who want to pin a specific effort across workspaces.
func TestOpenAgent_RespectsEnvOverride(t *testing.T) {
	t.Setenv("LEAPMUX_CLAUDE_DEFAULT_EFFORT", "high")

	_, _, captured := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	})
	assert.Equal(t, "high", captured.Effort(),
		"env var LEAPMUX_CLAUDE_DEFAULT_EFFORT should fill the absent effort")
}

// TestOpenAgent_PreservesExplicitEffort verifies that an effort specified
// on the OpenAgent request passes through untouched, even when the env var
// override is set (explicit request wins).
func TestOpenAgent_PreservesExplicitEffort(t *testing.T) {
	t.Setenv("LEAPMUX_CLAUDE_DEFAULT_EFFORT", "high")

	_, _, captured := openAgentAndCapture(t, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:       map[string]string{agent.OptionIDEffort: "medium"},
		},
	})
	assert.Equal(t, "medium", captured.Effort(),
		"explicit effort in OpenAgent request should win over env var override")
}
