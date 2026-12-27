package modelcatalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFormsRemoveWhatAnAgentAdds(t *testing.T) {
	t.Parallel()

	catalog := parse(t, `{"openai/gpt-5.1-codex-max":{},"openai/gpt-5.1-codex":{},"host/qwen9-max":{}}`,
		`{"gpt-5.1-codex-max":"openai/gpt-5.1-codex-max","gpt-5.1-codex":"openai/gpt-5.1-codex"}`)
	for name, want := range map[string][]string{
		"":                         nil,
		" / ":                      {"/"},
		"-high":                    {"-high"},
		" Claude-Opus-4-6 ":        {"claude-opus-4-6"},
		"claude-opus-4-5-20251101": {"claude-opus-4-5-20251101", "claude-opus-4-5"},
		"gpt-4o-2024-05-13":        {"gpt-4o-2024-05-13", "gpt-4o"},
		"claude-opus-4-5@20251101": {"claude-opus-4-5@20251101", "claude-opus-4-5"},
		"claude-opus-5-6[1m]":      {"claude-opus-5-6[1m]", "claude-opus-5-6"},
		"claude-3-5-haiku-latest":  {"claude-3-5-haiku-latest", "claude-3-5-haiku"},
		"gpt-5-6-terra-medium":     {"gpt-5-6-terra-medium", "gpt-5-6-terra"},
		"claude-opus-4-6-thinking-1m": {
			"claude-opus-4-6-thinking-1m", "claude-opus-4-6-thinking", "claude-opus-4-6",
		},
		"openrouter/anthropic/claude-sonnet-4-6": {"openrouter/anthropic/claude-sonnet-4-6", "claude-sonnet-4-6"},
		"anthropic:claude-sonnet-4-6:high": {
			"anthropic:claude-sonnet-4-6:high", "anthropic:claude-sonnet-4-6", "high", "claude-sonnet-4-6:high", "claude-sonnet-4-6",
		},
		"account:plan/GLM-5.4": {"account:plan/glm-5.4", "glm-5.4", "plan/glm-5.4"},
		// A free model of a gateway has no price of its vendor, so the tag stays.
		"meta/llama-9:free": {"meta/llama-9:free", "llama-9:free", "free"},
		// These words are a part of the name here.
		"high-model": {"high-model"},
		"gpt-4-0613": {"gpt-4-0613"},
		// The catalog lists these models with the suffix, also in another spelling.
		"gpt-5.1-codex-max":         {"gpt-5.1-codex-max"},
		"gpt-5-1-codex-max-high":    {"gpt-5-1-codex-max-high", "gpt-5-1-codex-max"},
		"gateway/gpt-5.1-codex-max": {"gateway/gpt-5.1-codex-max", "gateway/gpt-5.1-codex", "gpt-5.1-codex-max"},
	} {
		assert.Equal(t, want, catalog.Forms("", name), name)
	}
	assert.Equal(t, []string{"qwen9-max", "qwen9"}, catalog.Forms("", "qwen9-max"))
	assert.Equal(t, []string{"qwen9-max"}, catalog.Forms("host", "qwen9-max"), "the provider of the agent lists the model")
}

func TestFingerprintJoinsTheSpellingsOfOneID(t *testing.T) {
	t.Parallel()

	for _, same := range [][]string{
		{"claude-opus-4.6", "claude-opus-4-6", "claude-4-6-opus", "claude_opus_4.6", "claude-opus-4p6"},
		{"gpt-5.6-terra", "gpt-5-6-terra"},
		{"kimi-k3.1-pro", "kimi-k3-1-pro"},
		{"deepseek-v4.1-flash", "deepseek-v4-1-flash"},
		{"gpt-5.4-2026-03-05", "gpt-5-4-2026-03-05"},
		{"grok-4.20-0309", "grok-4-20-0309"},
	} {
		for _, id := range same[1:] {
			assert.Equal(t, fingerprint(same[0]), fingerprint(id), id)
		}
	}
	for _, different := range [][2]string{
		{"claude-opus-4-6", "claude-opus-4-5"},
		{"claude-opus-4-6", "claude-opus-46"},
		{"gpt-4-0613", "gpt-4.0613"},
		{"gemma-3-27b", "gemma-3.27b"},
		{"gpt-4o-2024-05-13", "gpt-4o-2024-05.13"},
		{"grok-1-2-3", "grok-1.2-3"},
	} {
		assert.NotEqual(t, fingerprint(different[0]), fingerprint(different[1]), different[0])
	}
	assert.Empty(t, fingerprint(""))
	assert.Empty(t, fingerprint("--"))
}

func TestMatchOrder(t *testing.T) {
	t.Parallel()

	catalog := parse(t, `{
		"anthropic/claude-opus-4-6":{},
		"github-copilot/claude-opus-4.6":{},
		"google/claude-opus-4.6":{},
		"alibaba/qwen3-max":{},
		"alibaba/qwen3":{},
		"a/twin-1.2":{},
		"b/1-2-twin":{}
	}`, `{
		"claude-opus-4-6":"anthropic/claude-opus-4-6",
		"claude-opus-4-6-20260205":"anthropic/claude-opus-4-6",
		"vertex_ai/claude-opus-4-6":"google/claude-opus-4.6",
		"opus":"anthropic/claude-opus-4-6",
		"qwen3-max":"alibaba/qwen3-max",
		"qwen3":"alibaba/qwen3",
		"twin-1.2":"a/twin-1.2",
		"1-2-twin":"b/1-2-twin",
		"stale":"gone/model"
	}`)
	const vendor = "anthropic/claude-opus-4-6"
	for name, tc := range map[string]struct {
		provider, reported string
		want               []string
	}{
		"the ID of the vendor":            {"", "claude-opus-4-6", []string{vendor}},
		"the provider of the agent first": {"github-copilot", "claude-opus-4.6", []string{"github-copilot/claude-opus-4.6", vendor}},
		"a model that it does not sell":   {"github-copilot", "qwen3", []string{"alibaba/qwen3"}},
		"the provider in the name":        {"", "github-copilot/claude-opus-4.6", []string{"github-copilot/claude-opus-4.6", vendor}},
		"the name of a reseller":          {"", "vertex_ai/claude-opus-4-6", []string{"google/claude-opus-4.6", vendor}},
		"an unknown gateway":              {"", "gateway/claude-opus-4-6", []string{vendor}},
		"a family":                        {"", "opus", []string{vendor}},
		"another spelling":                {"", "claude-4.6-opus-high", []string{vendor}},
		"a listed suffix":                 {"", "qwen3-max", []string{"alibaba/qwen3-max"}},
		"an exact ID with a twin":         {"", "twin-1.2", []string{"a/twin-1.2"}},
		"a spelling of two models":        {"", "twin-1-2", nil},
		"a name without a model":          {"", "stale", nil},
		"a placeholder":                   {"", "default", nil},
		"no name":                         {"github-copilot", "", nil},
	} {
		assert.Equal(t, tc.want, catalog.Match(tc.provider, tc.reported), name)
	}
}

func TestContextWindow(t *testing.T) {
	t.Parallel()

	catalog := parse(t, `{
		"anthropic/claude-opus-4-6":{"limits":{"context":1000000}},
		"github-copilot/claude-opus-4.6":{"limits":{"context":200000}},
		"github-copilot/claude-sonnet-4.6":{},
		"anthropic/claude-sonnet-4-6":{"limits":{"context":500000}},
		"openai/negative":{"limits":{"context":-5}},
		"host-a/open-model":{"limits":{"context":128000}},
		"host-b/open-model":{"limits":{"context":128000}},
		"host-c/open-model":{"limits":{"context":32000}},
		"host-a/disputed":{"limits":{"context":128000}},
		"host-b/disputed":{"limits":{"context":32000}}
	}`, `{"claude-opus-4-6":"anthropic/claude-opus-4-6","claude-sonnet-4-6":"anthropic/claude-sonnet-4-6"}`)

	for name, tc := range map[string]struct {
		provider, reported string
		want               int64
	}{
		"the vendor":                          {"", "claude-opus-4-6[1m]", 1_000_000},
		"the provider of the agent":           {"github-copilot", "claude-opus-4.6", 200_000},
		"the vendor for a gap":                {"github-copilot", "claude-sonnet-4.6", 500_000},
		"the providers of a model that agree": {"", "open-model-high", 128_000},
		"providers that do not agree":         {"", "disputed", 0},
		"one of them":                         {"", "host-b/disputed", 32_000},
		"an impossible window":                {"", "openai/negative", 0},
		"an unknown model":                    {"", "default", 0},
	} {
		assert.Equal(t, tc.want, catalog.ContextWindow(tc.provider, tc.reported), name)
	}
}

func TestVendor(t *testing.T) {
	t.Parallel()

	doc := `{
		"schemaVersion": 1,
		"version": "v-test",
		"updatedAt": "` + testUpdatedAt + `",
		"vendors": ["anthropic", "openai"],
		"providers": {},
		"models": {
			"anthropic/claude-opus-4-6": {},
			"anthropic/claude-sonnet-4-6": {},
			"openrouter/anthropic/claude-sonnet-4-6": {},
			"openai/gpt-5.6-terra": {},
			"host-only/custom-model": {}
		},
		"names": {
			"opus": "anthropic/claude-opus-4-6",
			"claude-sonnet-4-6": "anthropic/claude-sonnet-4-6",
			"gpt-5.6-terra": "openai/gpt-5.6-terra"
		}
	}`
	catalog, err := Parse(compress(t, doc))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	for name, want := range map[string]string{
		"opus":                                   "anthropic",
		"openrouter/anthropic/claude-sonnet-4-6": "anthropic",
		"gpt-5-6-terra-medium":                   "openai",
		"host-only/custom-model":                 "",
		"my-custom-model":                        "",
	} {
		assert.Equal(t, want, catalog.Vendor(name), name)
		// Second call exercises the sync.Map cache.
		assert.Equal(t, want, catalog.Vendor(name), name+" (cached)")
	}
}
