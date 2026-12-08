package kimi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func effortIDs(efforts []*agent.EffortInfo) []string {
	return agenttest.OptionIDs(efforts)
}

func TestKimiModelEfforts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		item kimiModelItem
		want []string
	}{
		// Kimi Code refuses `off` for a model with a ladder that declares no off
		// effort ("off-needs-offeffort"), so such a model offers no Off.
		{"an effort ladder, strongest first", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high", "medium"}},
			[]string{agent.EffortAuto, "high", "medium", "low"}},
		{"a ladder with a declared off effort", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, OffEffort: "none"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"a model that thinks with no ladder", kimiModelItem{Capabilities: []string{"thinking"}},
			[]string{agent.EffortAuto, "on", "off"}},
		{"a model that always thinks", kimiModelItem{Capabilities: []string{"always_thinking"}, SupportEfforts: []string{"high"}, OffEffort: "none"},
			[]string{agent.EffortAuto, "high"}},
		{"a model that always thinks with no ladder", kimiModelItem{Capabilities: []string{"always_thinking"}},
			[]string{agent.EffortAuto, "on"}},
		{"on and off in the ladder are not levels", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"on", " ", "off", "low"}},
			[]string{agent.EffortAuto, "low"}},
		{"a ladder with no capability", kimiModelItem{SupportEfforts: []string{"high"}},
			[]string{agent.EffortAuto, "high"}},
		{"a blank off effort is none", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"high"}, OffEffort: " "},
			[]string{agent.EffortAuto, "high"}},
		// Kimi's own provider and the Anthropic wire turn thinking off natively.
		{"Kimi's own provider", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "kimi"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"Kimi's own provider on its OpenAI protocol", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "kimi", Protocol: "openai"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"Kimi's own provider on its Anthropic protocol", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "kimi", Protocol: "anthropic"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"Kimi's own provider on its Responses protocol", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "kimi", Protocol: "openai_responses"},
			[]string{agent.EffortAuto, "high", "low"}},
		{"an Anthropic provider", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "anthropic"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"a record on the Anthropic protocol", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "openai", Protocol: "anthropic"},
			[]string{agent.EffortAuto, "high", "low", "off"}},
		{"a generic OpenAI provider", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "openai"},
			[]string{agent.EffortAuto, "high", "low"}},
		{"an OpenAI Responses provider", kimiModelItem{Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, ProviderType: "openai_responses"},
			[]string{agent.EffortAuto, "high", "low"}},
		{"a model that always thinks on Kimi's own provider", kimiModelItem{Capabilities: []string{"always_thinking"}, SupportEfforts: []string{"high"}, ProviderType: "kimi"},
			[]string{agent.EffortAuto, "high"}},
		{"a model that cannot think", kimiModelItem{Capabilities: []string{"image_in"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			efforts := kimiModelEfforts(tc.item)
			if tc.want == nil {
				assert.Nil(t, efforts, "a model that cannot think takes no level at all")
				return
			}
			assert.Equal(t, tc.want, effortIDs(efforts))
		})
	}
}

// The default of a model is the level that it declares, when it offers that level.
func TestBuildKimiCatalogMarksTheDeclaredDefaultEffort(t *testing.T) {
	t.Parallel()

	catalog := buildKimiCatalog([]kimiModelItem{
		{Model: "declared", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, DefaultEffort: "high"},
		{Model: "unoffered", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, DefaultEffort: "max"},
	}, "declared")
	require.Len(t, catalog.models, 2)
	assert.Equal(t, "high", catalog.models[0].DefaultEffort)
	assert.Empty(t, catalog.models[1].DefaultEffort, "a declared level that the model does not offer is no default")
}

func TestBuildKimiCatalog(t *testing.T) {
	t.Parallel()

	catalog := buildKimiCatalog([]kimiModelItem{
		{Model: "kimi-k2", DisplayName: "Kimi K2", MaxContextSize: 262144, Capabilities: []string{"thinking", "image_in"}},
		{Model: " kimi-text ", Capabilities: nil},
		{Model: "  "},
	}, "kimi-text")
	require.Len(t, catalog.models, 2, "an entry with no id is skipped")
	assert.Equal(t, "kimi-k2", catalog.models[0].Id)
	assert.Equal(t, "Kimi K2", catalog.models[0].DisplayName)
	assert.EqualValues(t, 262144, catalog.models[0].ContextWindow)
	assert.Empty(t, catalog.models[0].DefaultEffort, "a model that declares no default has none; Auto is a choice")
	assert.False(t, catalog.models[0].IsDefault)
	assert.Equal(t, "kimi-text", catalog.models[1].Id)
	assert.Equal(t, "kimi-text", catalog.models[1].DisplayName, "a model with no name shows its id")
	assert.True(t, catalog.models[1].IsDefault)
	assert.Equal(t, "kimi-text", catalog.defaultModel)
	assert.True(t, catalog.takesImages("kimi-k2"))
	assert.False(t, catalog.takesImages("kimi-text"))
	assert.False(t, catalog.takesImages("unknown"))
	assert.True(t, catalog.has("kimi-k2"))
	assert.False(t, catalog.has(""))
	assert.Nil(t, catalog.model("unknown"))

	unlisted := buildKimiCatalog([]kimiModelItem{{Model: "kimi-k2"}}, "gone-model")
	assert.Empty(t, unlisted.defaultModel, "a configured default the catalog does not list is no default")
}

func TestKimiLaunchModel(t *testing.T) {
	t.Parallel()

	catalog := buildKimiCatalog([]kimiModelItem{{Model: "a"}, {Model: "b"}}, "b")
	assert.Equal(t, "a", catalog.launchModel("a"), "the launch's own model wins")
	assert.Equal(t, "b", catalog.launchModel("missing"), "an unlisted request falls back to the default")
	assert.Equal(t, "b", catalog.launchModel(""))

	noDefault := buildKimiCatalog([]kimiModelItem{{Model: "a"}, {Model: "b"}}, "")
	assert.Equal(t, "a", noDefault.launchModel(""), "with no default the first model runs")

	assert.Empty(t, kimiCatalog{}.launchModel("a"), "an empty catalog binds nothing")
}

func TestLoadKimiCatalog(t *testing.T) {
	t.Parallel()

	t.Run("reads the thinking defaults", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		catalog, err := rig.agent.loadKimiCatalog(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "kimi-k2", catalog.defaultModel)
		require.NotNil(t, catalog.thinking.Enabled)
		assert.True(t, *catalog.thinking.Enabled)
		assert.Equal(t, "medium", catalog.thinking.Effort)
	})

	t.Run("ignores a thinking table it cannot read", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.mu.Lock()
		fake.config = map[string]any{"default_model": "kimi-k2", "thinking": "sometimes"}
		fake.mu.Unlock()
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		rig.agent.Mu.Lock()
		thinking := rig.agent.catalog.thinking
		rig.agent.Mu.Unlock()
		assert.Equal(t, kimiThinkingDefaults{}, thinking)
	})

	t.Run("a configuration with no thinking table leaves the model's default as the configured level", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.mu.Lock()
		fake.config = map[string]any{"default_model": " kimi-text "}
		fake.mu.Unlock()
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		rig.agent.Mu.Lock()
		catalog := rig.agent.catalog
		rig.agent.Mu.Unlock()
		assert.Equal(t, kimiThinkingDefaults{}, catalog.thinking)
		assert.Equal(t, "kimi-text", catalog.defaultModel, "the configured default is read without its blanks")
		assert.Equal(t, "kimi-text", agent.CurrentOptions(rig.agent.OptionGroups())[agent.OptionIDModel])
	})

	// GET /models carries no off effort. GET /config keeps each model record as Kimi
	// stores it, keyed by the id that GET /models reports, and an override wins.
	t.Run("offers Off for a laddered model only with an off effort from its record", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.models = append(fake.models,
			map[string]any{"model": "kimi-k3", "capabilities": []string{"thinking"}, "support_efforts": []string{"low", "high"}},
			map[string]any{"model": "kimi-k4", "capabilities": []string{"thinking"}, "support_efforts": []string{"low", "high"}},
			map[string]any{"model": "kimi-k5", "capabilities": []string{"thinking"}, "support_efforts": []string{"low", "high"}},
		)
		fake.mu.Lock()
		fake.config["models"] = map[string]any{
			"kimi-k3": map[string]any{"provider": "kimi", "offEffort": "none"},
			"kimi-k4": map[string]any{"provider": "kimi", "offEffort": " ", "overrides": map[string]any{"offEffort": "minimal"}},
			"kimi-k5": "unreadable",
		}
		fake.mu.Unlock()
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		rig.agent.Mu.Lock()
		catalog := rig.agent.catalog
		rig.agent.Mu.Unlock()
		offers := func(model string) []string { return effortIDs(catalog.model(model).SupportedEfforts) }
		assert.Equal(t, []string{agent.EffortAuto, "high", "medium", "low"}, offers("kimi-k2"), "a record with no off effort hides Off")
		assert.Contains(t, offers("kimi-k3"), "off", "the record declares an off effort")
		assert.Contains(t, offers("kimi-k4"), "off", "the override declares an off effort")
		assert.NotContains(t, offers("kimi-k5"), "off", "a record that the worker cannot read declares nothing")
		assert.Nil(t, catalog.model("kimi-text").SupportedEfforts, "a model that cannot think takes no level")
	})

	// GET /config states each provider's type, and a record's provider and protocol.
	// Kimi writes the models of a Kimi account there, with no off effort, under the
	// provider `managed:kimi-code` of type `kimi`.
	t.Run("offers Off for a laddered model on a wire that turns thinking off", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		ladder := func(model, provider string) map[string]any {
			return map[string]any{"model": model, "provider": provider, "capabilities": []string{"thinking"}, "support_efforts": []string{"low", "high"}}
		}
		fake.models = append(fake.models,
			ladder("kimi-code/account", kimiManagedProvider),
			ladder("kimi-code/responses", kimiManagedProvider),
			ladder("claude-proxy", "anthropic-proxy"),
			ladder("generic", "openai-proxy"),
		)
		fake.mu.Lock()
		fake.config["providers"] = map[string]any{
			kimiManagedProvider: map[string]any{"type": "kimi"},
			"anthropic-proxy":   map[string]any{"type": "anthropic"},
			"openai-proxy":      map[string]any{"type": "openai"},
		}
		fake.config["models"] = map[string]any{
			"kimi-code/account":   map[string]any{"provider": kimiManagedProvider, "protocol": "openai"},
			"kimi-code/responses": map[string]any{"provider": kimiManagedProvider, "protocol": "openai_responses"},
			"claude-proxy":        map[string]any{"provider": "anthropic-proxy"},
			"generic":             map[string]any{"provider": "openai-proxy"},
		}
		fake.mu.Unlock()
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		rig.agent.Mu.Lock()
		catalog := rig.agent.catalog
		rig.agent.Mu.Unlock()
		offers := func(model string) []string { return effortIDs(catalog.model(model).SupportedEfforts) }
		assert.Contains(t, offers("kimi-code/account"), "off", "Kimi's own wire turns thinking off")
		assert.NotContains(t, offers("kimi-code/responses"), "off", "Kimi's Responses wire needs an off effort")
		assert.Contains(t, offers("claude-proxy"), "off", "the Anthropic wire turns thinking off")
		assert.NotContains(t, offers("generic"), "off", "the OpenAI wire needs an off effort")
	})

	t.Run("a configuration with no default runs the first model", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.mu.Lock()
		fake.config = map[string]any{}
		fake.mu.Unlock()
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		assert.Equal(t, "kimi-k2", lastProfile(t, rig)["model"], "the server binds no model by itself, so the first one is bound")
	})

	t.Run("reports a model list the server refuses", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.fake.reply("GET "+kimiRouteModels, fakeKapReply{Code: 50000, Msg: "catalog down"})
		_, err := rig.agent.loadKimiCatalog(context.Background())
		require.ErrorContains(t, err, "catalog down")
	})

	t.Run("reports a configuration the server refuses", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.fake.reply("GET "+kimiRouteConfig, fakeKapReply{Code: 50000, Msg: "config down"})
		_, err := rig.agent.loadKimiCatalog(context.Background())
		require.ErrorContains(t, err, "config down")
	})
}
