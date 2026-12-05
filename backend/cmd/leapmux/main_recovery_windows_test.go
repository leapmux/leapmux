//go:build setup_e2e

package main

import (
	"testing"

	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMainChecksInterruptedSetupBeforePrintingVersion(t *testing.T) {
	code, stdout, stderr := runMain(t, []string{"--version"}, "LEAPMUX_SETUP_TEST_ROOT=", "LEAPMUX_SETUP_TEST_HOME=", "LEAPMUX_SETUP_TEST_ACCOUNT=")
	require.Zero(t, code)
	assert.Equal(t, version.Format()+"\n", stdout)
	assert.Contains(t, stderr, "the setup acceptance account is missing")
}
