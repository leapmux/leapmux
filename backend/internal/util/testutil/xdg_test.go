package testutil

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClearXDGBaseDirectories(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg/config")
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	t.Run("clears both variables", func(t *testing.T) {
		ClearXDGBaseDirectories(t)
		assert.Empty(t, os.Getenv("XDG_CONFIG_HOME"))
		assert.Empty(t, os.Getenv("XDG_DATA_HOME"))
	})
	assert.Equal(t, "/xdg/config", os.Getenv("XDG_CONFIG_HOME"), "the test restores the variable")
	assert.Equal(t, "/xdg/data", os.Getenv("XDG_DATA_HOME"))
}
