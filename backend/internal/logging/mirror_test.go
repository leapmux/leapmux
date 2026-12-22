package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useMirror installs the process logger with a mirror, and restores the
// process-wide state that Setup and SetMirror change. The tests that call it
// cannot run in parallel.
func useMirror(t *testing.T) *bytes.Buffer {
	t.Helper()
	previous, level := slog.Default(), GetLevel()
	t.Cleanup(func() {
		SetMirror(nil)
		SetLevel(level)
		slog.SetDefault(previous)
	})
	var file bytes.Buffer
	SetMirror(&file)
	Setup()
	return &file
}

func decodeRecords(t *testing.T, file *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.Lines(file.String()) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record), "each line is one JSON object: %q", line)
		records = append(records, record)
	}
	return records
}

func TestMirrorReceivesTheRecordsOfTheProcessLogger(t *testing.T) {
	file := useMirror(t)

	slog.With("component", "http").Warn("first\nsecond", "count", 3)

	records := decodeRecords(t, file)
	require.Len(t, records, 1)
	assert.Equal(t, "WARN", records[0]["level"])
	assert.Equal(t, "first\nsecond", records[0]["msg"])
	assert.Equal(t, "http", records[0]["component"])
	assert.EqualValues(t, 3, records[0]["count"])
	written, err := time.Parse(time.RFC3339Nano, records[0]["time"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), written, time.Minute)
	assert.True(t, strings.HasSuffix(records[0]["time"].(string), "Z"), "the file states each time in UTC")
}

func TestMirrorFollowsAHigherLogLevel(t *testing.T) {
	file := useMirror(t)

	SetLevel(slog.LevelError)
	slog.Info("hidden by the threshold")
	require.NoError(t, InfoAlways(context.Background(), "required record"))
	slog.Error("shown by the threshold")

	records := decodeRecords(t, file)
	require.Len(t, records, 2)
	assert.Equal(t, "required record", records[0]["msg"],
		"a record that ignores the threshold must reach the file too")
	assert.Equal(t, "shown by the threshold", records[1]["msg"])
}

// A debug record can contain a whole request, with the text of a message and
// with a password. The file holds none, also when the user asks for debug logs.
func TestMirrorHoldsNoDebugRecord(t *testing.T) {
	var console, file bytes.Buffer
	logger := slog.New(mirroredHandler{
		console: slog.NewJSONHandler(&console, &slog.HandlerOptions{Level: slog.LevelDebug}),
		mirror:  slog.NewJSONHandler(&file, nil),
	})

	logger.Debug("request payload", "payload", "the text of a message")
	logger.With("payload", "bound").Debug("another request")
	logger.Info("an ordinary record")

	assert.Contains(t, console.String(), "the text of a message")
	records := decodeRecords(t, &file)
	require.Len(t, records, 1)
	assert.Equal(t, "an ordinary record", records[0]["msg"])
}

func TestALaterSetupKeepsTheMirrorUntilItEnds(t *testing.T) {
	file := useMirror(t)

	Setup()
	slog.Info("after a second setup")
	SetMirror(nil)
	Setup()
	slog.Info("after the end")

	records := decodeRecords(t, file)
	require.Len(t, records, 1)
	assert.Equal(t, "after a second setup", records[0]["msg"])
}

// A user sends the file to somebody else, so it never holds the text that an
// agent wrote. Standard error of the same process still shows it.
func TestMirrorOmitsConsoleOnlyText(t *testing.T) {
	const secret = "the user asked about sk-secret"
	var console, file bytes.Buffer
	logger := slog.New(mirroredHandler{
		console: slog.NewJSONHandler(&console, nil),
		mirror:  slog.NewJSONHandler(&file, &slog.HandlerOptions{ReplaceAttr: mirrorAttr}),
	})

	logger.Info("attribute", "stderr", ConsoleOnly(secret), "error", errors.New("exit status 1"))
	logger.With("stderr", ConsoleOnly(secret)).Info("bound attribute")
	logger.WithGroup("agent").Info("grouped attribute", "stderr", ConsoleOnly(secret))
	logger.Info("empty", "stderr", ConsoleOnly(""))

	assert.Equal(t, 3, strings.Count(console.String(), secret))
	assert.NotContains(t, file.String(), "sk-secret")
	records := decodeRecords(t, &file)
	require.Len(t, records, 4)
	assert.Equal(t, "omitted (30 bytes)", records[0]["stderr"])
	assert.Equal(t, "exit status 1", records[0]["error"], "the other attributes stay")
	assert.Equal(t, "omitted (30 bytes)", records[1]["stderr"])
	assert.Equal(t, map[string]any{"stderr": "omitted (30 bytes)"}, records[2]["agent"])
	assert.Equal(t, "omitted (0 bytes)", records[3]["stderr"])
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// A launcher that ended closes standard error, and a full disk stops the file.
// Neither failure may stop the other output.
func TestAFailedOutputDoesNotStopTheOther(t *testing.T) {
	broken := errors.New("broken output")
	for _, test := range []struct {
		name          string
		brokenConsole bool
	}{
		{name: "console", brokenConsole: true},
		{name: "file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var working bytes.Buffer
			good := slog.NewJSONHandler(&working, nil)
			bad := slog.NewJSONHandler(failingWriter{err: broken}, nil)
			handler := mirroredHandler{console: good, mirror: bad}
			if test.brokenConsole {
				handler = mirroredHandler{console: bad, mirror: good}
			}

			err := handler.Handle(t.Context(), slog.NewRecord(time.Now(), slog.LevelInfo, "still written", 0))

			require.ErrorIs(t, err, broken)
			assert.Contains(t, working.String(), "still written")
		})
	}
}
