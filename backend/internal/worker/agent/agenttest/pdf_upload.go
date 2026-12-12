package agenttest

import (
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// BeforeUploadReturns runs change when an upload hits the Git exclusion
// warning, after writing its files and before returning to its caller. The
// test must run serially because this helper replaces the process logger.
func BeforeUploadReturns(t *testing.T, dir string, change func()) {
	t.Helper()
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	require.NoError(t, os.RemoveAll(exclude))
	require.NoError(t, os.MkdirAll(exclude, 0o700))

	previous := slog.Default()
	writer, flags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	// The default handler writes through log, which SetDefault redirects to
	// this handler. A separate handler avoids that recursion.
	slog.SetDefault(slog.New(uploadLogHandler{Handler: slog.NewTextHandler(io.Discard, nil), change: change}))
}

type uploadLogHandler struct {
	slog.Handler
	change func()
}

func (handler uploadLogHandler) Handle(_ context.Context, record slog.Record) error {
	if strings.Contains(record.Message, "Git exclude file") {
		handler.change()
	}
	return nil
}
