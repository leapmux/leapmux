package modelcatalog

import (
	"bytes"
	"compress/gzip"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testUpdatedAt = "2026-12-23T06:00:00Z"

// compress returns the catalog file of a JSON document.
func compress(t *testing.T, document string) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	_, err := writer.Write([]byte(document))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return out.Bytes()
}

// catalogOf returns the catalog file with these models and names.
func catalogOf(t *testing.T, updatedAt, models, names string) []byte {
	t.Helper()
	return compress(t, `{"schemaVersion":1,"version":"v-`+updatedAt+`","updatedAt":"`+updatedAt+`","sources":{"a":{"b":[1]}},"providers":{},"models":`+models+`,"names":`+names+`}`)
}

func parse(t *testing.T, models, names string) *Catalog {
	t.Helper()
	catalog, err := Parse(catalogOf(t, testUpdatedAt, models, names))
	require.NoError(t, err)
	return catalog
}

func TestEmbeddedCatalogKnowsTheModelsOfTheVendors(t *testing.T) {
	t.Parallel()

	catalog := embeddedCatalog()
	assert.NotEmpty(t, catalog.Version())
	at, err := updateTime(embedded)
	require.NoError(t, err)
	assert.Equal(t, catalog.UpdatedAt(), at)
	assert.False(t, at.IsZero())

	// Each name is one that an agent reports.
	for _, tc := range []struct{ provider, name, want string }{
		{"", "claude-opus-4-6", "anthropic/claude-opus-4-6"},
		{"", "opus[1m]", "anthropic/claude-opus-5-6"},
		{"", "gpt-6.2-astra", "openai/gpt-6.2-astra"},
		{"", "gpt-5-6-terra-medium", "openai/gpt-5.6-terra"},
		{"", "claude-5-fable-medium", "anthropic/claude-fable-5"},
		{"", "kimi-k3-1-pro-max", "moonshotai/kimi-k3.1-pro"},
		{"", "swe-1-7-medium", "cognition/swe-1.7"},
		{"commandcode", "deepseek/deepseek-v4-flash", "commandcode/deepseek/deepseek-v4-flash"},
		{"", "glm-5p3-flash", "zai/glm-5.3-flash"},
		{"", "account:zai-individual-coding-plan/GLM-5.4", "zai/glm-5.4"},
	} {
		keys := catalog.Match(tc.provider, tc.name)
		require.NotEmpty(t, keys, tc.name)
		assert.Equal(t, tc.want, keys[0], tc.name)
	}
	assert.Positive(t, catalog.ContextWindow("", "gpt-5-6-terra-medium"))
	rates, ok := catalog.Rates("anthropic/claude-opus-4-6", "2026-12-23")
	require.True(t, ok)
	assert.Positive(t, rates.InputUSDPerMtokMicros)
	// Two models work together here, so the usage has no single price.
	assert.Empty(t, catalog.Match("", "fusion-claude-opus-5-5-medium-sidekick-gpt-6-luna-high"))
}

func TestParseRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()

	const models = `{"a/b":{}}`
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"no compressed file":   {[]byte("<html>"), "unpack the model catalog"},
		"no JSON":              {compress(t, "<html>"), "parse the model catalog"},
		"a truncated file":     {compress(t, `{"schemaVersion":1,"version":"v","updatedAt":"`+testUpdatedAt+`","models":{"a/b":{`), "parse the model catalog"},
		"a later schema":       {compress(t, `{"schemaVersion":2,"version":"v","updatedAt":"`+testUpdatedAt+`","models":`+models+`}`), "schema version 2"},
		"no schema version":    {compress(t, `{"version":"v","updatedAt":"`+testUpdatedAt+`","models":`+models+`}`), "schema version 0"},
		"no version":           {compress(t, `{"schemaVersion":1,"updatedAt":"`+testUpdatedAt+`","models":`+models+`}`), "no version or no models"},
		"no models":            {compress(t, `{"schemaVersion":1,"version":"v","updatedAt":"`+testUpdatedAt+`","models":{}}`), "no version or no models"},
		"no time":              {compress(t, `{"schemaVersion":1,"version":"v","models":`+models+`}`), "parse the time"},
		"an empty compression": {compress(t, ""), "parse the model catalog"},
	} {
		_, err := Parse(tc.data)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}

func TestUpdateTimeReadsOnlyTheStart(t *testing.T) {
	t.Parallel()

	at, err := updateTime(compress(t, `{"version":"v","nested":{"updatedAt":"2001-01-01T00:00:00Z"},"updatedAt":"`+testUpdatedAt+`","models":<not read>`))
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC), at)

	for name, document := range map[string]string{
		"no field":     `{"version":"v"}`,
		"no time":      `{"updatedAt":"today"}`,
		"no object":    `<html>`,
		"an empty one": ``,
	} {
		_, err := updateTime(compress(t, document))
		assert.Error(t, err, name)
	}
}

func TestRatesFollowTheDay(t *testing.T) {
	t.Parallel()

	catalog := parse(t, `{
		"google/flash":{"prices":[
			{"usdPerMtok":{"input":0.75,"output":3.75}},
			{"from":"2027-01-01","usdPerMtok":{"input":1.5,"output":7.5}},
			{"from":"2027-06-01","usdPerMtok":{"input":1,"output":5}}
		]},
		"google/later":{"prices":[{"from":"2027-01-01","usdPerMtok":{"input":1,"output":1}}]},
		"google/free":{}
	}`, `{}`)

	for day, want := range map[Day]int64{
		"2020-01-01": 750_000,
		"2026-12-31": 750_000,
		"2027-01-01": 1_500_000,
		"2027-05-31": 1_500_000,
		"2027-06-01": 1_000_000,
		"2030-01-01": 1_000_000,
	} {
		rates, ok := catalog.Rates("google/flash", day)
		require.True(t, ok, day)
		assert.Equal(t, want, rates.InputUSDPerMtokMicros, day)
	}
	_, ok := catalog.Rates("google/later", "2026-12-31")
	assert.False(t, ok, "the price does not apply yet")
	for _, key := range []string{"google/free", "google/unknown", ""} {
		_, ok := catalog.Rates(key, "2027-01-01")
		assert.False(t, ok, key)
	}
}

func TestDayOfUsesUTC(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Day("2026-12-31"), DayOf(time.Date(2027, 1, 1, 8, 59, 0, 0, time.FixedZone("KST", 9*3600))))
	assert.Equal(t, Day("2027-01-01"), DayOf(time.Date(2027, 1, 1, 9, 0, 0, 0, time.FixedZone("KST", 9*3600))))
}

func TestRatesFillInWhatNoSourceStates(t *testing.T) {
	t.Parallel()

	catalog := parse(t, `{
		"a/bare":{"prices":[{"usdPerMtok":{"input":3,"output":15}}]},
		"a/full":{"prices":[{"usdPerMtok":{"input":3,"output":15,"cacheRead":0,"cacheWrite":3.75,"reasoning":20}}]},
		"a/tiny":{"prices":[{"usdPerMtok":{"input":0.0000004,"output":0.0000006}}]},
		"a/wrong":{"prices":[{"usdPerMtok":{"input":-1,"output":1e300}}]}
	}`, `{}`)
	rates := func(key string) Rates {
		got, ok := catalog.Rates(key, "2026-12-23")
		require.True(t, ok, key)
		return got
	}
	assert.Equal(t, Rates{
		InputUSDPerMtokMicros: 3_000_000, CacheReadUSDPerMtokMicros: 3_000_000, CacheWriteUSDPerMtokMicros: 3_000_000,
		OutputUSDPerMtokMicros: 15_000_000, ReasoningUSDPerMtokMicros: 15_000_000,
	}, rates("a/bare"))
	assert.Equal(t, Rates{
		InputUSDPerMtokMicros: 3_000_000, CacheReadUSDPerMtokMicros: 0, CacheWriteUSDPerMtokMicros: 3_750_000,
		OutputUSDPerMtokMicros: 15_000_000, ReasoningUSDPerMtokMicros: 20_000_000,
	}, rates("a/full"), "a stated price of zero is a price")
	assert.Equal(t, int64(0), rates("a/tiny").InputUSDPerMtokMicros)
	assert.Equal(t, int64(1), rates("a/tiny").OutputUSDPerMtokMicros)
	assert.Equal(t, int64(0), rates("a/wrong").InputUSDPerMtokMicros)
	assert.Positive(t, rates("a/wrong").OutputUSDPerMtokMicros, "a price cannot overflow")
}

func TestParseReadsNoMoreThanItsLimit(t *testing.T) {
	t.Parallel()

	// A small file can unpack to an enormous one.
	document := `{"schemaVersion":1,"version":"v","updatedAt":"` + testUpdatedAt + `","models":{"a/b":{}}}`
	data := compress(t, document)
	_, err := parseWithin(data, int64(len(document)))
	require.NoError(t, err)
	_, err = parseWithin(data, int64(len(document))-1)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}
