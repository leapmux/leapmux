package testutil

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// WriteCompletionGenerator supplies the structured output of the completion CLI.
func WriteCompletionGenerator(t testing.TB, path, buildIdentity, script string) {
	t.Helper()
	payload, err := json.Marshal(map[string]map[string]string{
		"data": {"build_identity": buildIdentity, "script": script},
	})
	require.NoError(t, err)
	writeCompletionGeneratorPayload(t, path, payload)
}
