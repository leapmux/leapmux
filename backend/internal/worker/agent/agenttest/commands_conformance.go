package agenttest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// CommandsConformanceOptions configures optional expectations for RunCommandsConformance.
type CommandsConformanceOptions struct {
	// SkipSharedAgentsSkillsRoot skips asserting that `.agents/skills` discovers a sample skill.
	SkipSharedAgentsSkillsRoot bool
}

// RunCommandsConformance verifies the neutral Provider command/skill discovery,
// formatting, command classification, and steering-gate contracts.
func RunCommandsConformance(t *testing.T, provider agent.Provider, opts ...CommandsConformanceOptions) {
	t.Helper()
	var opt CommandsConformanceOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	home := t.TempDir()
	work := t.TempDir()
	sampleSkillDir := filepath.Join(work, ".agents", "skills", "conformance-skill")
	require.NoError(t, os.MkdirAll(sampleSkillDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(sampleSkillDir, "SKILL.md"),
		[]byte("---\nname: conformance-skill\ndescription: Conformance test skill\n---\nBody.\n"),
		0o644,
	))

	q := agent.CommandDiscoveryQuery{
		WorkingDir: work,
		HomeDir:    home,
		Env:        map[string]string{},
	}
	cfg := provider.CommandDiscoveryConfig(context.Background(), q)

	t.Run("discovery config", func(t *testing.T) {
		require.NotEmpty(t, cfg.TriggerPrefixes, "provider must declare at least one command trigger prefix")
		for _, prefix := range cfg.TriggerPrefixes {
			assert.NotEmpty(t, strings.TrimSpace(prefix), "trigger prefix must be non-empty")
		}
		for _, root := range cfg.Roots {
			assert.NotEmpty(t, root.Dir, "every scan root must specify a non-empty Dir")
		}
		for _, builtin := range cfg.Builtins {
			assert.NotEmpty(t, builtin.Name, "every built-in command must specify a Name")
			protoEntry := builtin.Proto()
			assert.NotEmpty(t, protoEntry.GetLeadingText(), "built-in %q must produce non-empty LeadingText", builtin.Name)
		}

		if !opt.SkipSharedAgentsSkillsRoot {
			discovered, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
			require.NoError(t, err)
			idx := slices.IndexFunc(discovered, func(e skills.DiscoveredEntry) bool {
				return e.Name == "conformance-skill"
			})
			require.NotEqual(t, -1, idx, "provider roots must discover project .agents/skills/conformance-skill")
			entry := discovered[idx]
			if cfg.LeadingFormat != nil {
				assert.NotEmpty(t, cfg.LeadingFormat(entry), "LeadingFormat must return non-empty text")
			}
			if cfg.AvailabilityFor != nil {
				avail := cfg.AvailabilityFor(entry)
				assert.NotEqual(t, leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_UNSPECIFIED, avail)
			}
		}
	})

	t.Run("command classification", func(t *testing.T) {
		assert.False(t, provider.IsCommandText("", nil), "empty text is not a command")
		assert.False(t, provider.IsCommandText("hello world", nil), "plain prose is not a command")
		assert.False(t, provider.IsCommandText("/etc/hosts check this", nil), "POSIX path is not a command")
		assert.False(t, provider.IsCommandText("/usr/local/bin/go test ./...", nil), "multi-segment POSIX path is not a command")

		assert.True(t, provider.IsCommandText("/help", nil), "single-segment slash command must match")
		assert.True(t, provider.IsCommandText("/compact focus on tests", nil), "slash command with args must match")
		assert.True(t, provider.IsCommandText("/apps/web:deploy prod", nil), "colon-qualified slash command must match")
		assert.True(t, provider.IsCommandText("/team/review pr-42", []string{"team/review"}), "known multi-segment slash command must match")

		for _, prefix := range cfg.TriggerPrefixes {
			assert.Truef(t, provider.IsCommandText(prefix+"conformance-skill run", []string{"conformance-skill"}),
				"leading declared trigger %q must classify as command", prefix)
		}
	})

	t.Run("steering gate", func(t *testing.T) {
		assert.True(t, provider.CanSteerCommand("please run the unit tests", nil), "plain prose must remain steerable")
		nonSteerable := []agent.CommandEntry{{
			Name:        "compact",
			LeadingText: "/compact ",
			Steerable:   false,
		}}
		assert.False(t, provider.CanSteerCommand("/compact now", nonSteerable), "non-steerable command must be blocked from steering")
	})
}
