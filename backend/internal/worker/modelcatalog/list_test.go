package modelcatalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	listProviders = `{"anthropic":{"name":"Anthropic"},"google":{"name":"Google"},"openrouter":{"name":"OpenRouter"}}`
	listModels    = `{
		"anthropic/claude-opus-5-6": {"provider":"anthropic","id":"claude-opus-5-6","name":"Claude Opus 5.6","mode":"chat","releaseDate":"2026-12-21","limits":{"context":1000000},"prices":[{"usdPerMtok":{"input":4,"output":20}}]},
		"anthropic/claude-opus-4-6": {"provider":"anthropic","id":"claude-opus-4-6","name":"Claude Opus 4.6","releaseDate":"2026-02","prices":[{"usdPerMtok":{"input":5,"output":25}}]},
		"anthropic/claude-free": {"provider":"anthropic","id":"claude-free","name":"Claude Free","limits":{"context":1000}},
		"google/gemini-3.8-flash": {"provider":"google","id":"Gemini-3.8-Flash","name":"Gemini 3.8 Flash","prices":[{"from":"2026-01-01","usdPerMtok":{"input":0.75,"output":3.75}},{"from":"2027-01-01","usdPerMtok":{"input":1.5,"output":7.5}}]},
		"google/embedding-1": {"provider":"google","id":"embedding-1","mode":"embedding","prices":[{"usdPerMtok":{"input":1,"output":1}}]},
		"openrouter/claude-opus-5-6": {"provider":"openrouter","id":"claude-opus-5-6","prices":[{"usdPerMtok":{"input":9,"output":9}}]},
		"openrouter/claude-free": {"provider":"openrouter","id":"claude-free","prices":[{"usdPerMtok":{"input":1,"output":2}}]}
	}`
	listNames = `{"claude-opus-5-6":"anthropic/claude-opus-5-6","opus":"anthropic/claude-opus-5-6","claude-opus-4-6":"anthropic/claude-opus-4-6","claude-free":"anthropic/claude-free","gemini-3.8-flash":"google/gemini-3.8-flash","embedding-1":"google/embedding-1","openrouter-free":"openrouter/claude-free"}`
)

func listCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := Parse(compress(t, `{"schemaVersion":1,"version":"v","updatedAt":"`+testUpdatedAt+`","vendors":["google","anthropic"],"providers":`+listProviders+`,"models":`+listModels+`,"names":`+listNames+`}`))
	require.NoError(t, err)
	return catalog
}

func TestFindReturnsTheModelWhosePriceAnEstimateUses(t *testing.T) {
	t.Parallel()
	catalog := listCatalog(t)
	for _, name := range []string{"claude-opus-5-6", " Opus ", "claude-opus-5.6", "claude-opus-5-6-high", "anthropic/claude-opus-5-6"} {
		found, ok := catalog.Find(name, "2026-12-24")
		require.True(t, ok, name)
		assert.Equal(t, Model{
			Key: "anthropic/claude-opus-5-6", Name: "Claude Opus 5.6", Provider: "Anthropic", ContextWindow: 1_000_000,
			Prices: []Price{{Rates: rateDollars{Input: 4, Output: 20}.rates()}},
		}, found, name)
	}

	reseller, ok := catalog.Find("openrouter/claude-opus-5-6", "2026-12-24")
	require.True(t, ok)
	assert.Equal(t, "openrouter/claude-opus-5-6", reseller.Key)
	assert.Equal(t, "OpenRouter", reseller.Provider)
	assert.Empty(t, reseller.Name)

	unpriced, ok := catalog.Find("claude-free", "2026-12-24")
	require.True(t, ok, "a known model without a price still has a context window")
	assert.Equal(t, "anthropic/claude-free", unpriced.Key)
	assert.Empty(t, unpriced.Prices)
	assert.EqualValues(t, 1000, unpriced.ContextWindow)

	for _, name := range []string{"", "gemini", "no-such-model"} {
		_, ok := catalog.Find(name, "2026-12-24")
		assert.False(t, ok, name)
	}
}

func TestSearchListsTheModelsOfTheVendors(t *testing.T) {
	t.Parallel()
	catalog := listCatalog(t)
	keys := func(query string, day Day) []string {
		var found []string
		for _, m := range catalog.Search(query, day) {
			found = append(found, m.Key)
		}
		return found
	}
	all := []string{"google/gemini-3.8-flash", "anthropic/claude-opus-5-6", "anthropic/claude-opus-4-6"}
	assert.Equal(t, all, keys("", "2026-12-24"), "no reseller, no embedding, and no model without a price")
	assert.Equal(t, all[1:], keys("", "2025-12-31"), "the price of Gemini starts later")
	assert.Equal(t, all[1:], keys("OPUS claude", "2026-12-24"))
	assert.Equal(t, all[2:], keys(" 4.6  opus ", "2026-12-24"), "the words can have any order")
	assert.Equal(t, all[:1], keys("google flash", "2026-12-24"), "the name of the vendor counts too")
	assert.Empty(t, keys("opus gemini", "2026-12-24"))
}

// The embedded catalog is a real one, so this test finds a change of its format.
func TestTheEmbeddedCatalogHasAList(t *testing.T) {
	t.Parallel()
	catalog := embeddedCatalog()
	models := catalog.Search("", DayOf(catalog.UpdatedAt()))
	assert.Greater(t, len(models), 100)
	found := catalog.Search("anthropic opus 4.6", DayOf(catalog.UpdatedAt()))
	require.NotEmpty(t, found)
	assert.Equal(t, "anthropic/claude-opus-4-6", found[0].Key)
	assert.Equal(t, "Claude Opus 4.6", found[0].Name)
	assert.Equal(t, "Anthropic", found[0].Provider)
}
