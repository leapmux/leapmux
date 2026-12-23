package testutil

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// WriteCompletionGenerator supplies the structured output of the completion CLI.
// buildIdentity is marshaled into data.build_identity (typically a version.Identity).
func WriteCompletionGenerator(t testing.TB, path string, buildIdentity any, script string) {
	t.Helper()
	payload, err := json.Marshal(map[string]map[string]any{
		"data": {"build_identity": buildIdentity, "script": script},
	})
	require.NoError(t, err)
	writeCompletionGeneratorPayload(t, path, payload)
}
