package settingsregistry_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/settingsregistry"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The configuration reference lists every setting of the Hub with its fields
// and their defaults, and no setting that the Hub does not have.
func TestConfigReferenceListsEveryHubSetting(t *testing.T) {
	t.Parallel()
	documented := map[string]string{}
	for _, heading := range []string{"### Hub settings", "### Email settings", "### Limits and timeouts", "### Captcha settings"} {
		for _, row := range testutil.ConfigReferenceTable(t, heading, "Setting key", "Default") {
			key := testutil.FirstCodeSpan(row["Setting key"])
			if field := testutil.FirstCodeSpan(row["Field"]); field != "" {
				key += "." + field
			}
			documented[key] = testutil.FirstCodeSpan(row["Default"])
		}
	}
	for _, row := range testutil.ConfigReferenceTable(t, "### Rate limits", "Setting key", "Default") {
		documented[testutil.FirstCodeSpan(row["Setting key"])] = row["Default"]
	}

	defined := map[string]string{}
	for _, desc := range settingsregistry.NewManager(nil).Registered() {
		if limit, ok := desc.Default().(ratelimit.LimitValue); ok {
			// The page states the budget of a rate limit as one phrase. Every limit is on by default.
			require.True(t, limit.Enabled, desc.Name())
			require.Zero(t, limit.WindowSeconds%60, desc.Name())
			defined[desc.Name()] = fmt.Sprintf("%d in %d minutes", limit.MaxAttempts, limit.WindowSeconds/60)
			continue
		}
		for name, value := range defaultsOf(t, desc) {
			defined[name] = value
		}
	}
	assert.Equal(t, defined, documented)
}

// defaultsOf returns the default of a setting as text, or one default for each
// field of a setting with named fields.
func defaultsOf(t *testing.T, desc settings.Descriptor) map[string]string {
	t.Helper()
	raw, err := json.Marshal(desc.Default())
	require.NoError(t, err)
	fields := desc.UI().Fields
	if len(fields) == 1 && fields[0].Name == "" {
		if raw[0] == '{' {
			// The page describes the default of a whole document in words.
			return map[string]string{desc.Name(): ""}
		}
		return map[string]string{desc.Name(): defaultText(t, raw)}
	}
	document := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &document))
	defaults := make(map[string]string, len(fields))
	for _, field := range fields {
		defaults[desc.Name()+"."+field.Name] = defaultText(t, document[field.Name])
	}
	return defaults
}

// defaultText writes a JSON value as the page does: a string without quotation
// marks, and every other value as JSON. A field that the document omits is empty.
func defaultText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var text string
		require.NoError(t, json.Unmarshal(raw, &text))
		return text
	}
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, raw))
	return strings.ReplaceAll(compact.String(), "null", "[]")
}
