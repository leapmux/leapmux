// Package modelcatalog holds what LeapMux knows about the models of each provider: their prices over time, and their
// context windows.
//
// scripts/generate-model-catalog.mjs merges the catalog from five upstream projects, and leapmux.dev publishes it once a
// day. A Service downloads the published catalog and keeps it in the data directory of the Worker. The program also
// embeds the catalog of its build, for the first start and for a Worker without a connection.
package modelcatalog

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
	"time"
)

const (
	// schemaVersion is the version of scripts/model-catalog.schema.json that this package reads. The site publishes one
	// file for every version of LeapMux, so a program refuses a catalog that it cannot read and keeps the one it has.
	schemaVersion = 1

	// maxCompressedBytes and maxCatalogBytes limit what a server can make the Worker store and unpack. The catalog of
	// 2026-12-23 has 1 MB compressed and 11 MB unpacked.
	maxCompressedBytes = 16 << 20
	maxCatalogBytes    = 256 << 20

	microsPerUSD = 1_000_000
)

// Rates holds the prices of 1M tokens in integer micro-USD (1 USD = 1_000_000 micros).
type Rates struct {
	InputUSDPerMtokMicros      int64
	CacheReadUSDPerMtokMicros  int64
	CacheWriteUSDPerMtokMicros int64
	OutputUSDPerMtokMicros     int64
	ReasoningUSDPerMtokMicros  int64
}

// Day is a UTC day, such as 2026-12-23. The prices of the catalog change at the start of a day.
type Day string

// DayOf returns the UTC day of t.
func DayOf(t time.Time) Day {
	return Day(t.UTC().Format(time.DateOnly))
}

type model struct {
	contextWindow int64
	prices        []Price
}

// Price is the price of a model from one day on.
type Price struct {
	From  Day // Empty for a price without a known start.
	Rates Rates
}

// Catalog is one version of the catalog. It never changes, so any goroutine can read it.
type Catalog struct {
	version   string
	updatedAt time.Time
	data      []byte
	models    map[string]model
	// names gives the key of a model for each other name, such as anthropic/claude-opus-5-6 for claude-opus-5-6.
	names map[string]string
	// The build derives nothing from the spelling of a name. See vendorSpellings and commonWindows.
	vendorSpellings map[string]string
	commonWindows   map[string]int64
	// vendorModels and providerNames serve a person who reads the prices. See Search.
	vendorModels  []vendorModel
	providerNames map[string]string
	// vendors is the normalized set of first-party model vendors from the catalog.
	vendors map[string]struct{}
	// windows and vendorCache hold each answer of ContextWindow and Vendor.
	// The option groups of an agent ask for the same models again and again.
	windows     sync.Map
	vendorCache sync.Map
}

// Parse reads a compressed catalog. The Catalog keeps data, so the caller must not change it.
func Parse(data []byte) (*Catalog, error) {
	return parseWithin(data, maxCatalogBytes)
}

// parseWithin is Parse with the limit of the unpacked size.
func parseWithin(data []byte, limit int64) (*Catalog, error) {
	var doc struct {
		SchemaVersion int      `json:"schemaVersion"`
		Version       string   `json:"version"`
		UpdatedAt     string   `json:"updatedAt"`
		Vendors       []string `json:"vendors"`
		Providers     map[string]struct {
			Name string `json:"name"`
		} `json:"providers"`
		Models map[string]modelEntry `json:"models"`
		Names  map[string]string     `json:"names"`
	}
	body, err := open(data, limit)
	if err != nil {
		return nil, err
	}
	if err := json.NewDecoder(body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse the model catalog: %w", err)
	}
	if doc.SchemaVersion != schemaVersion {
		return nil, fmt.Errorf("the model catalog has the schema version %d, and this program reads the version %d", doc.SchemaVersion, schemaVersion)
	}
	updatedAt, err := time.Parse(time.RFC3339, doc.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("parse the time of the model catalog: %w", err)
	}
	if doc.Version == "" || len(doc.Models) == 0 {
		return nil, errors.New("the model catalog has no version or no models")
	}
	catalog := &Catalog{
		version:   doc.Version,
		updatedAt: updatedAt.UTC(),
		data:      data,
		models:    make(map[string]model, len(doc.Models)),
		names:     make(map[string]string, len(doc.Names)),
	}
	for key, entry := range doc.Models {
		m := model{contextWindow: tokenCount(entry.Limits.Context)}
		for _, p := range entry.Prices {
			m.prices = append(m.prices, Price{From: p.From, Rates: p.USDPerMtok.rates()})
		}
		catalog.models[NormalizeKey(key)] = m
	}
	for name, key := range doc.Names {
		catalog.names[NormalizeKey(name)] = NormalizeKey(key)
	}
	catalog.vendorSpellings = vendorSpellings(catalog.names)
	catalog.commonWindows = commonWindows(catalog.models)
	catalog.vendorModels = vendorModels(doc.Vendors, doc.Models, doc.Names)
	catalog.vendors = make(map[string]struct{}, len(doc.Vendors))
	for _, v := range doc.Vendors {
		if norm := NormalizeKey(v); norm != "" {
			catalog.vendors[norm] = struct{}{}
		}
	}
	catalog.providerNames = make(map[string]string, len(doc.Providers))
	for id, provider := range doc.Providers {
		catalog.providerNames[NormalizeKey(id)] = provider.Name
	}
	return catalog, nil
}

// modelEntry is one model as the catalog writes it. scripts/model-catalog.schema.json lists the fields that this package
// does not read.
type modelEntry struct {
	Provider    string `json:"provider"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	ReleaseDate string `json:"releaseDate"`
	Limits      struct {
		Context float64 `json:"context"`
	} `json:"limits"`
	Prices []struct {
		From       Day         `json:"from"`
		USDPerMtok rateDollars `json:"usdPerMtok"`
	} `json:"prices"`
}

// open returns a reader of the unpacked catalog. It ends after limit bytes, and the JSON of a larger catalog is then
// incomplete.
func open(data []byte, limit int64) (io.Reader, error) {
	unpacked, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("unpack the model catalog: %w", err)
	}
	return io.LimitReader(unpacked, limit), nil
}

// updateTime reads the time of a compressed catalog. It stops at that field, which is near the start, and so it takes
// far less time than Parse.
func updateTime(data []byte) (time.Time, error) {
	body, err := open(data, maxCatalogBytes)
	if err != nil {
		return time.Time{}, err
	}
	decoder := json.NewDecoder(body)
	if _, err := decoder.Token(); err != nil {
		return time.Time{}, fmt.Errorf("parse the model catalog: %w", err)
	}
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return time.Time{}, fmt.Errorf("parse the model catalog: %w", err)
		}
		if field == "updatedAt" {
			var at time.Time
			if err := decoder.Decode(&at); err != nil {
				return time.Time{}, fmt.Errorf("parse the time of the model catalog: %w", err)
			}
			return at.UTC(), nil
		}
		var skipped json.RawMessage
		if err := decoder.Decode(&skipped); err != nil {
			return time.Time{}, fmt.Errorf("parse the model catalog: %w", err)
		}
	}
	return time.Time{}, errors.New("the model catalog states no time")
}

// rateDollars holds the prices of a model as the catalog writes them: USD for 1M tokens, without the rates that no
// source states.
type rateDollars struct {
	Input      float64  `json:"input"`
	Output     float64  `json:"output"`
	CacheRead  *float64 `json:"cacheRead"`
	CacheWrite *float64 `json:"cacheWrite"`
	Reasoning  *float64 `json:"reasoning"`
}

// rates fills in the absent rates. A provider that states no price for the cache bills those tokens as input, and one
// that states no price for reasoning bills it as output.
func (r rateDollars) rates() Rates {
	or := func(value *float64, fallback float64) int64 {
		if value != nil {
			return usdMicros(*value)
		}
		return usdMicros(fallback)
	}
	return Rates{
		InputUSDPerMtokMicros:      usdMicros(r.Input),
		CacheReadUSDPerMtokMicros:  or(r.CacheRead, r.Input),
		CacheWriteUSDPerMtokMicros: or(r.CacheWrite, r.Input),
		OutputUSDPerMtokMicros:     usdMicros(r.Output),
		ReasoningUSDPerMtokMicros:  or(r.Reasoning, r.Output),
	}
}

func usdMicros(usd float64) int64 {
	return int64(math.Round(min(max(usd, 0)*microsPerUSD, math.MaxInt32*microsPerUSD)))
}

func tokenCount(n float64) int64 {
	return int64(min(max(n, 0), math.MaxInt32))
}

// Version identifies the content of the catalog, such as 2026-12-23-1f7873faecb5.
func (c *Catalog) Version() string { return c.version }

// UpdatedAt returns when the build downloaded the sources of the catalog.
func (c *Catalog) UpdatedAt() time.Time { return c.updatedAt }

// Data returns the compressed catalog. The caller must not change it.
func (c *Catalog) Data() []byte { return c.data }

// Rates returns the prices of a model on a day. Match gives the key. A model without a price returns false.
func (c *Catalog) Rates(key string, day Day) (Rates, bool) {
	prices := c.models[key].prices
	for _, price := range slices.Backward(prices) {
		if price.From <= day {
			return price.Rates, true
		}
	}
	return Rates{}, false
}
