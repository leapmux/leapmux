package logging

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInfoAlwaysBypassesTheDiagnosticThreshold(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelError}))
	previous := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previous) })

	slog.Info("ordinary diagnostic", "hidden", true)
	require.NoError(t, InfoAlways(context.Background(), "worker initialized", "worker_id", "w1"))

	assert.NotContains(t, output.String(), "ordinary diagnostic")
	assert.Contains(t, output.String(), `"msg":"worker initialized"`)
	assert.Contains(t, output.String(), `"worker_id":"w1"`)
}
