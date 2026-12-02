package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
)

func TestSshBridgeCommandFlags(t *testing.T) {
	t.Parallel()

	t.Run("rejects --hub with exit code 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(context.Background(), []string{"_ssh-bridge", "--hub", "http://127.0.0.1:1"}, strings.NewReader(""), &stdout, &stderr, testCLIRunners(t))
		assert.Equal(t, cli.ExitUsage, code)
	})

	t.Run("absent from commands --json and root help", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(context.Background(), []string{"commands", "--json"}, strings.NewReader(""), &stdout, &stderr, testCLIRunners(t))
		require.Equal(t, cli.ExitOK, code, "stderr: %s", stderr.String())

		var env struct {
			Data cli.CommandTree `json:"data"`
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &env))
		require.NotEmpty(t, env.Data.Commands)
		for _, entry := range env.Data.Commands {
			assert.NotContains(t, entry.Path, "_ssh-bridge", "hidden _ssh-bridge must not appear in commands --json")
		}

		stdout.Reset()
		stderr.Reset()
		code = runCLI(context.Background(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr, testCLIRunners(t))
		require.Equal(t, cli.ExitOK, code)
		assert.NotContains(t, stdout.String(), "_ssh-bridge", "hidden _ssh-bridge must not appear in root help")
	})
}
