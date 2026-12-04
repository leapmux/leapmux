package browser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A Settings that Go code builds field by field turns the browser and its
// download off, so the defaults turn both on; the window stays off, because
// only a Worker on the user's own machine wants one.
func TestDefaultSettingsTurnTheBrowserAndItsDownloadOn(t *testing.T) {
	t.Parallel()
	assert.Equal(t, Settings{
		Enabled:     true,
		Download:    true,
		IdleTimeout: DefaultIdleTimeout,
		MaxSessions: DefaultMaxSessions,
	}, DefaultSettings())
	assert.Positive(t, DefaultIdleTimeout)
	assert.Positive(t, DefaultMaxSessions)
}
