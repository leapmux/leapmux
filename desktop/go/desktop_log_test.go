package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/util/useronly"
)

// The limits of backend/lifecycle/diagnostics.go, which the desktop log reuses.
const (
	desktopLogSegmentBytes = 4 << 20
	desktopLogOldStarts    = 10
)

// desktopLogID is a name that the desktop shell could choose.
const desktopLogID = "18841f2c0d7a1b000000000000001a2b"

// assignDesktopLog sets the path as the shell does, and restores the process
// logger when the test ends. It returns the file that receives standard error.
func assignDesktopLog(t *testing.T, path string) *os.File {
	t.Helper()
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	previousStderr, previousLogger, previousOutput := os.Stderr, slog.Default(), log.Writer()
	os.Stderr = stderr
	t.Cleanup(func() {
		solo.SetupLogging(nil)
		slog.SetDefault(previousLogger)
		// slog.SetDefault redirects the log package to the new logger. The first
		// logger writes through the log package, so the redirect must go.
		log.SetOutput(previousOutput)
		os.Stderr = previousStderr
		require.NoError(t, stderr.Close())
	})
	t.Setenv(contracts.EnvDesktopLogFile, path)
	return stderr
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestDesktopLogWritesAPrivateFileBesideStandardError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "desktop", "logs", desktopLogID+".log")
	stderr := assignDesktopLog(t, path)

	closeLog := startDesktopLog()
	slog.Warn("a record of the sidecar", "worker_id", "w1")
	log.Print("a line of the log package")
	closeLog()
	slog.Info("a record after the close")

	assert.Empty(t, os.Getenv(contracts.EnvDesktopLogFile), "an agent must not inherit the path")
	var messages []string
	for line := range strings.Lines(readText(t, path)) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &record), "each line is one JSON object: %q", line)
		messages = append(messages, record["msg"].(string))
		if record["msg"] == "desktop sidecar started" {
			assert.NotEmpty(t, record["version"])
			assert.Equal(t, runtime.GOOS, record["os"])
			assert.Equal(t, runtime.GOARCH, record["arch"])
		}
	}
	assert.Equal(t, []string{"desktop sidecar started", "a record of the sidecar", "a line of the log package"}, messages)
	console := readText(t, stderr.Name())
	assert.Contains(t, console, "a record of the sidecar")
	assert.Contains(t, console, "a record after the close", "standard error outlives the file")

	require.NoError(t, useronly.VerifyFile(path))
	require.NoError(t, useronly.VerifyDirectory(filepath.Dir(path)))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		info, err = os.Stat(filepath.Dir(path))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}
}

// The shell writes to the file first, and it writes again while the sidecar
// runs, for example when the sidecar ends.
func TestDesktopLogKeepsTheLinesOfTheShell(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, useronly.Mkdir(logs))
	path := filepath.Join(logs, desktopLogID+".log")
	appendAsShell := func(line string) {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		require.NoError(t, err)
		_, err = file.WriteString(line + "\n")
		require.NoError(t, err)
		require.NoError(t, file.Close())
	}
	appendAsShell("shell line before the sidecar")
	assignDesktopLog(t, path)

	closeLog := startDesktopLog()
	appendAsShell("shell line during the session")
	slog.Info("sidecar line after the shell")
	closeLog()

	text := readText(t, path)
	order := []int{
		strings.Index(text, "shell line before the sidecar"),
		strings.Index(text, "desktop sidecar started"),
		strings.Index(text, "shell line during the session"),
		strings.Index(text, "sidecar line after the shell"),
	}
	assert.IsIncreasing(t, order, "no line may overwrite another")
	assert.GreaterOrEqual(t, order[0], 0)
}

func TestDesktopLogLimitsTheSizeOfOneStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", desktopLogID+".log")
	assignDesktopLog(t, path)
	closeLog := startDesktopLog()

	// More than the three segments together can hold.
	message := strings.Repeat("x", 1<<20)
	for index := range 16 {
		slog.Error(message, "index", index)
	}
	slog.Error("the newest record")
	closeLog()

	segments, err := filepath.Glob(path + "*")
	require.NoError(t, err)
	assert.Equal(t, []string{path, path + ".1", path + ".2"}, segments, "the oldest segment goes away")
	for _, segment := range segments {
		info, err := os.Stat(segment)
		require.NoError(t, err)
		assert.LessOrEqual(t, info.Size(), int64(desktopLogSegmentBytes), segment)
	}
	assert.Contains(t, readText(t, path), "the newest record")
}

func TestDesktopLogLimitsTheNumberOfOldStarts(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, useronly.Mkdir(logs))
	const starts = desktopLogOldStarts + 3
	name := func(start int) string { return filepath.Join(logs, fmt.Sprintf("%032x.log", start)) }
	for start := range starts {
		ended := time.Now().Add(time.Duration(start-starts) * time.Hour)
		for _, segment := range []string{name(start), name(start) + ".1"} {
			require.NoError(t, os.WriteFile(segment, []byte("old\n"), 0o600))
			require.NoError(t, os.Chtimes(segment, ended, ended))
		}
	}
	notes := filepath.Join(logs, "notes.txt")
	require.NoError(t, os.WriteFile(notes, []byte("of the user\n"), 0o600))
	path := filepath.Join(logs, desktopLogID+".log")
	assignDesktopLog(t, path)

	startDesktopLog()()

	assert.FileExists(t, path)
	assert.FileExists(t, notes, "only log files go away")
	for start := range starts {
		for _, segment := range []string{name(start), name(start) + ".1"} {
			if start < starts-desktopLogOldStarts {
				assert.NoFileExists(t, segment)
			} else {
				assert.FileExists(t, segment)
			}
		}
	}
}

// A log that cannot be written must not stop the app. Standard error states the
// reason.
func TestDesktopLogContinuesWithoutAFile(t *testing.T) {
	directory := t.TempDir()
	blocked := filepath.Join(directory, "file")
	require.NoError(t, os.WriteFile(blocked, []byte("not a directory"), 0o600))
	cases := map[string]string{
		"a parent is a file":  filepath.Join(blocked, "logs", desktopLogID+".log"),
		"a relative path":     filepath.Join("logs", desktopLogID+".log"),
		"no attempt ID":       filepath.Join(directory, "logs", "desktop.log"),
		"another extension":   filepath.Join(directory, "logs", desktopLogID+".txt"),
		"the path of nothing": string(filepath.Separator),
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		readOnly := filepath.Join(directory, "read-only")
		require.NoError(t, os.Mkdir(readOnly, 0o500))
		cases["a read-only directory"] = filepath.Join(readOnly, desktopLogID+".log")
		shared := filepath.Join(directory, "shared")
		require.NoError(t, os.Mkdir(shared, 0o700))
		require.NoError(t, os.Chmod(shared, 0o755))
		cases["a directory that others can read"] = filepath.Join(shared, desktopLogID+".log")
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			stderr := assignDesktopLog(t, path)

			closeLog := startDesktopLog()
			slog.Info("the app continues")
			closeLog()

			assert.NoFileExists(t, path)
			console := readText(t, stderr.Name())
			assert.Contains(t, console, "cannot write the log file of LeapMux Desktop")
			assert.Contains(t, console, "the app continues")
		})
	}
}

func TestDesktopLogWithoutAPathWritesToStandardErrorOnly(t *testing.T) {
	stderr := assignDesktopLog(t, "")

	closeLog := startDesktopLog()
	slog.Info("a record of the sidecar")
	closeLog()

	console := readText(t, stderr.Name())
	assert.Contains(t, console, "a record of the sidecar")
	assert.NotContains(t, console, "cannot write the log file")
}

func TestAFailedConnectionToAHubIsLoggedWithoutThePassword(t *testing.T) {
	locallistentest.SandboxHome(t)
	for _, test := range []struct {
		name, hubURL string
		wantHub      string
	}{
		// Nothing listens on port 1 of the loopback address.
		{name: "an unreachable Hub", hubURL: "http://user:hunter2@127.0.0.1:1/path?code=hunter2", wantHub: "http://127.0.0.1:1"},
		// The error quotes the text of the user, so the log leaves it out.
		{name: "an address that does not parse", hubURL: "http://user:hunter2@[::1"},
		{name: "an address without a host", hubURL: "http://user:hunter2@"},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := NewApp("")
			t.Cleanup(func() { assert.NoError(t, app.Shutdown()) })

			output := captureSlog(t, func() {
				require.Error(t, app.ConnectDistributed(t.Context(), test.hubURL))
			})

			assert.NotContains(t, output, "hunter2")
			if test.wantHub == "" {
				assert.Empty(t, output)
				return
			}
			assert.Contains(t, output, "could not connect to the Hub")
			assert.Contains(t, output, `"hub_url":"`+test.wantHub+`"`)
		})
	}
}

func TestAFailedStartOfSoloModeIsLogged(t *testing.T) {
	locallistentest.SandboxHome(t)
	app := NewApp("")
	t.Cleanup(func() { assert.NoError(t, app.Shutdown()) })
	app.startSolo = func(context.Context) (*soloRuntime, error) {
		return nil, errors.New("another Hub is already running")
	}

	output := captureSlog(t, func() { require.Error(t, app.ConnectSolo(t.Context())) })

	assert.Contains(t, output, "could not connect in solo mode")
	assert.Contains(t, output, "another Hub is already running")
}

func TestOnlyAFailureOfTheLocalWorkerIsLogged(t *testing.T) {
	app := &App{}

	output := captureSlog(t, func() {
		app.emitLocalWorkerStatusChanged(nil)
		app.emitLocalWorkerStatusChanged(&desktoppb.LocalWorkerStatus{
			State: desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_CONNECTED, WorkerId: "w1",
		})
	})
	assert.Empty(t, output)

	output = captureSlog(t, func() {
		app.emitLocalWorkerStatusChanged(&desktoppb.LocalWorkerStatus{
			State:        desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR,
			WorkerId:     "w1",
			ErrorMessage: "the Hub refused the registration",
		})
	})
	assert.Contains(t, output, "the local Worker failed")
	assert.Contains(t, output, "the Hub refused the registration")
}
