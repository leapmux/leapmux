package seal

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateObjectID_AgentsPrefix(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{
		LaunchDefaultsObjectID,
		AgentsObjectPrefix + "other-setting",
		WorkspaceObjectPrefix + "ws-1",
		MemoryObjectPrefix + "entry-1",
		AgentsObjectPrefix + strings.Repeat("a", maxAccountIDLength),
	} {
		t.Run("accepts/"+valid, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, ValidateObjectID(valid))
		})
	}

	for _, invalid := range []string{
		"agent/launch-defaults",
		"",
		AgentsObjectPrefix,
		"agents/nested/id",
		"agents/bad_char",
		AgentsObjectPrefix + strings.Repeat("a", maxAccountIDLength+1),
	} {
		t.Run("refuses/"+invalid, func(t *testing.T) {
			t.Parallel()
			err := ValidateObjectID(invalid)
			require.Error(t, err)
			assert.Contains(t, err.Error(), AgentsObjectPrefix)
		})
	}
}
