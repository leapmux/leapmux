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
// none. A level that nobody chose never becomes the selection. A chosen Auto must
// not run the
// variant that the agent's configuration sets, so the request then pins the
// agent's configured model without its variant. Without such a variant, the
// session keeps the native inheritance of the agent's model.
func TestOpenRootSessionStatesTheEffortOfANewSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		buildVariant string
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

			info, selection, err := a.openRootSession(t.Context(), agent.Options{WorkingDir: "/work", Options: tc.options, NewSessionDefaultOptionIDs: tc.defaults})

			require.NoError(t, err)
			assert.Equal(t, "ses_new", info.ID)
			assert.Equal(t, tc.model, created.Model)
			assert.Equal(t, tc.selection, selection)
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
