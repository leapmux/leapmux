package artifact

import (
	"encoding/base64"
	"encoding/json"
)

// At one instant the catalog orders Workers by ID, then artifacts before
// groups, then IDs from high to low. A single Worker omits its ID.
const (
	CatalogRankArtifact = iota
	CatalogRankGroup
)

// CatalogCursor is the last row that the Worker or CLI returned. The CLI can
// end a merged page in the middle of any Worker's page.
type CatalogCursor struct {
	CreatedAt string `json:"t"`
	WorkerID  string `json:"w,omitempty"`
	KindRank  int    `json:"k,omitempty"`
	ID        string `json:"id"`
}

func (c CatalogCursor) Encode() string {
	// All fields are strings or integers.
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}
