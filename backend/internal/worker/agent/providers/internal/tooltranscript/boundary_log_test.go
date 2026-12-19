package tooltranscript

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// warnings collects the message of each record of WARN or above.
type warnings struct {
	mu       sync.Mutex
	messages []string
}

func (h *warnings) Enabled(context.Context, slog.Level) bool { return true }

func (h *warnings) Handle(_ context.Context, record slog.Record) error {
	if record.Level >= slog.LevelWarn {
		h.mu.Lock()
		h.messages = append(h.messages, record.Message)
		h.mu.Unlock()
	}
	return nil
}

func (h *warnings) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *warnings) WithGroup(string) slog.Handler      { return h }

// A turn end that meets an observation that another flush still owns is the
// normal course: that flush settles the row, so the boundary logs nothing.
// The test replaces the default logger, so it does not run in parallel.
func TestToolTranscriptTurnBoundaryLogsNoInFlightObservation(t *testing.T) {
	handler := &warnings{}
	previous := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(previous) })

	transcript, sink, writer := newObservationTranscript(t)
	persistClosingToolRow(t, transcript, []byte(`{"toolCallId":"call"}`))
	loseExternalObservationCAS(t, sink, writer)
	_, err := transcript.EnrichToolSpan("call", func([]byte) ([]byte, error) { return []byte(`{"frame":"retained"}`), nil })
	require.NoError(t, err)
	release := make(chan struct{})
	var once sync.Once
	finishRead := func() { once.Do(func() { close(release) }) }
	defer finishRead()
	reader := &heldObservationReader{ProviderServices: writer.ProviderServices, entered: make(chan struct{}), release: release}
	writer.ProviderServices = reader
	first := make(chan error, 1)
	go func() { first <- transcript.flushObservations() }()
	select {
	case <-reader.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the observation read did not start")
	}
	require.NoError(t, transcript.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"done":true}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	finishRead()
	select {
	case err = <-first:
	case <-time.After(30 * time.Second):
		t.Fatal("the observation flush did not finish after release")
	}
	require.NoError(t, err)

	handler.mu.Lock()
	defer handler.mu.Unlock()
	for _, message := range handler.messages {
		assert.NotContains(t, strings.ToLower(message), "turn boundary", "the boundary logs no observation that another flush owns")
	}
}
