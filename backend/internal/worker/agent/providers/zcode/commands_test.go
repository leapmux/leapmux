package zcode

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZCodeCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, zcodeProvider{})
}

func TestZCodeReferenceCatalogParser(t *testing.T) {
	t.Parallel()

	entries := parseZCodeReferenceCatalog(json.RawMessage(`{
		"skills": [
			{"name": "inspect", "description": "Inspect code", "path": "/repo/.zcode/skills/inspect/SKILL.md", "scope": "project"}
		]
	}`))
	require.Len(t, entries, 1)
	assert.Equal(t, "inspect", entries[0].Name)
	assert.Equal(t, "/inspect ", entries[0].LeadingText)
}
