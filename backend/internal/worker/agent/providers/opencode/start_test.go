package opencode

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openRootSession states the selections of a new session in its create request,
// and returns the effort selection that the request applied: a level, Auto, or
// none. A level that nobody chose never becomes the selection.
//
// A requested model that the primary agent's configuration gives the session
// anyway is left out, so the session inherits the agent's model and its
// configured variant. A chosen level pins the model with that variant. A chosen
// Auto must not run the configured variant, so it pins the model without it;
// without such a variant, the session keeps the inheritance.
func TestOpenRootSessionStatesTheEffortOfANewSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		buildVariant string
		planModel    *openCodeModelRef
		options      optionmap.Map
		model        *openCodeModelRef
		defaults     map[string]bool
		selection    string
	}{
		{
			name:         "Auto over the variant of the agent's model",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDEffort: agent.EffortAuto},
			model:        &openCodeModelRef{ProviderID: "provider", ID: "model"},
			selection:    agent.EffortAuto,
		},
		{
			name:      "Auto for an agent without a variant",
			options:   optionmap.Map{agent.OptionIDEffort: agent.EffortAuto},
			selection: agent.EffortAuto,
		},
		{
			name:         "Auto with a stored model",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDModel: "provider/model", agent.OptionIDEffort: agent.EffortAuto},
			model:        &openCodeModelRef{ProviderID: "provider", ID: "model"},
			selection:    agent.EffortAuto,
		},
		{
			name:         "no effort lets the agent's variant run",
			buildVariant: "high",
		},
		{
			name:         "a level",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDEffort: "variant:low"},
			model:        &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "low"},
			selection:    "variant:low",
		},
		{
			name:         "no effort with the agent's configured model inherits it",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDModel: "provider/model"},
		},
		{
			name:    "no effort with the default model of an agent that configures none",
			options: optionmap.Map{agent.OptionIDModel: "provider/model"},
		},
		{
			name:         "no effort with another model pins it",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDModel: "other/model/special"},
			model:        &openCodeModelRef{ProviderID: "other", ID: "model/special"},
		},
		{
			name:      "the configured model of the requested agent",
			planModel: &openCodeModelRef{ProviderID: "other", ID: "model/special"},
			options:   optionmap.Map{agent.OptionIDPrimaryAgent: "plan", agent.OptionIDModel: "other/model/special"},
		},
		{
			name:         "a level with the agent's configured model",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDModel: "provider/model", agent.OptionIDEffort: "variant:low"},
			model:        &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "low"},
			selection:    "variant:low",
		},
		{
			name:      "Auto with the default model of an agent that configures none",
			options:   optionmap.Map{agent.OptionIDModel: "provider/model", agent.OptionIDEffort: agent.EffortAuto},
			selection: agent.EffortAuto,
		},
		{
			name:         "a default level that the model lacks",
			buildVariant: "high",
			options:      optionmap.Map{agent.OptionIDEffort: "variant:max"},
			defaults:     map[string]bool{agent.OptionIDEffort: true},
		},
		{
			name:    "Auto for a model without variants",
			options: optionmap.Map{agent.OptionIDModel: "other/model/special", agent.OptionIDEffort: agent.EffortAuto},
			model:   &openCodeModelRef{ProviderID: "other", ID: "model/special"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var created openCodeSessionCreate
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "POST /api/session", r.Method+" "+r.URL.Path)
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&created))
				_, _ = w.Write([]byte(`{"data":{"id":"ses_new","agent":"build","location":{"directory":"/work"}}}`))
			})
			a := &Agent{rpc: rpc, catalog: openCodeCatalogFixture(t)}
			a.catalog.agents[0].Model = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: tc.buildVariant}
			if tc.buildVariant == "" {
				a.catalog.agents[0].Model = nil
			}
			a.catalog.agents[1].Model = tc.planModel

			info, selection, err := a.openRootSession(t.Context(), agent.Options{WorkingDir: "/work", Options: tc.options, NewSessionDefaultOptionIDs: tc.defaults})

			require.NoError(t, err)
			assert.Equal(t, "ses_new", info.ID)
			assert.Equal(t, tc.model, created.Model)
			assert.Equal(t, tc.selection, selection)
			assert.Equal(t, tc.options[agent.OptionIDPrimaryAgent], created.Agent)
		})
	}
}

// A resumed session returns no selection: Start applies the stored effort to it
// through UpdateSettings, which keeps the selection.
func TestOpenRootSessionReturnsNoSelectionForAResumedSession(t *testing.T) {
	t.Parallel()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET /api/session/ses_old", r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{"data":{"id":"ses_old","agent":"build","location":{"directory":"/work"}}}`))
	})
	a := &Agent{rpc: rpc, catalog: openCodeCatalogFixture(t)}

	info, selection, err := a.openRootSession(t.Context(), agent.Options{
		WorkingDir: "/work",
		Session:    agent.ResumeSession("ses_old"),
		Options:    optionmap.Map{agent.OptionIDEffort: agent.EffortAuto},
	})

	require.NoError(t, err)
	assert.Equal(t, "ses_old", info.ID)
	assert.Empty(t, selection)
}
