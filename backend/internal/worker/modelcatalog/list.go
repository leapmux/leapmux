package modelcatalog

import (
	"cmp"
	"slices"
	"strings"
)

// Model is one model of the catalog, for a person who reads its prices.
type Model struct {
	// Key identifies the model in the catalog, such as anthropic/claude-opus-5-6.
	Key string
	// Name is the name that the vendor gives to the model, such as Claude Opus 5.6. It is empty when no source states one,
	// and for a model of a reseller.
	Name string
	// Provider is the name of the company that sells the model under this key, such as Anthropic.
	Provider string
	// ContextWindow is the size of the context window in tokens, or 0 when the catalog does not know it.
	ContextWindow int64
	// Prices holds the known prices, the oldest one first.
	Prices []Price
}

// vendorModel is a model that its own vendor sells for a conversation.
type vendorModel struct {
	key, name string
}

// conversationModes are the uses of a model that an agent can make. The price of another use, such as an embedding, says
// nothing about an agent. A model without a mode can be of any use.
var conversationModes = []string{"", "chat", "completion", "responses"}

// vendorModels lists the models of the vendors and leaves out the resellers, which repeat them. The vendors have the order
// of the catalog, and the models of one vendor follow each other, the newest first. The price override dialog shows the
// same list (vendorModels in frontend/src/lib/modelCatalog.ts).
func vendorModels(vendors []string, models map[string]modelEntry, names map[string]string) []vendorModel {
	type candidate struct {
		vendorModel
		rank    int
		release string
	}
	var found []candidate
	for name, key := range names {
		entry, ok := models[key]
		rank := slices.Index(vendors, entry.Provider)
		// The other names of a model, such as "opus", repeat the one with its ID.
		if !ok || rank < 0 || NormalizeKey(entry.ID) != NormalizeKey(name) || !slices.Contains(conversationModes, entry.Mode) {
			continue
		}
		found = append(found, candidate{vendorModel{NormalizeKey(key), entry.Name}, rank, entry.ReleaseDate})
	}
	slices.SortFunc(found, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.release, a.release), cmp.Compare(a.key, b.key))
	})
	result := make([]vendorModel, len(found))
	for i, c := range found {
		result[i] = c.vendorModel
	}
	return result
}

func (c *Catalog) describe(key, name string) Model {
	provider, _, _ := strings.Cut(key, "/")
	return Model{
		Key:           key,
		Name:          name,
		Provider:      cmp.Or(c.providerNames[provider], provider),
		ContextWindow: c.models[key].contextWindow,
		Prices:        c.models[key].prices,
	}
}

// Find returns the model whose price a cost estimate uses on a day for a name that an agent reports. See Match for the
// names. A model without a price comes back only when no other model of that name has one.
func (c *Catalog) Find(name string, day Day) (Model, bool) {
	keys := c.Match("", name)
	if len(keys) == 0 {
		return Model{}, false
	}
	key := keys[0]
	if i := slices.IndexFunc(keys, func(key string) bool { _, ok := c.Rates(key, day); return ok }); i >= 0 {
		key = keys[i]
	}
	var display string
	if i := slices.IndexFunc(c.vendorModels, func(m vendorModel) bool { return m.key == key }); i >= 0 {
		display = c.vendorModels[i].name
	}
	found := c.describe(key, display)
	found.ContextWindow = c.ContextWindow("", name)
	return found, true
}

// Search lists the models of the vendors that have a price on a day and that hold each word of the query in their key,
// their name, or the name of the vendor. The words can have any order, and case does not matter. An empty query lists all
// of them.
func (c *Catalog) Search(query string, day Day) []Model {
	words := strings.Fields(strings.ToLower(query))
	var found []Model
	for _, m := range c.vendorModels {
		if _, ok := c.Rates(m.key, day); !ok {
			continue
		}
		candidate := c.describe(m.key, m.name)
		text := strings.ToLower(candidate.Key + "\n" + candidate.Name + "\n" + candidate.Provider)
		if !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			found = append(found, candidate)
		}
	}
	return found
}
