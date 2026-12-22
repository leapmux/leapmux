package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/util/version"
)

// startDesktopLog installs the process logger. It writes to standard error, and
// to the log file that the desktop shell chose for this start of the app. The
// Hub and the Worker of solo mode run in this process, so their records reach
// the file too. The returned function closes the file.
//
// The shell chooses the path, because it must also log a sidecar that does not
// start. A sidecar that the shell did not start has no log file.
//
// A file that this process cannot open costs the log and never the app: the
// sidecar reports it on standard error and continues.
func startDesktopLog() (closeLog func()) {
	path := os.Getenv(contracts.EnvDesktopLogFile)
	// The agents and the terminals of solo mode inherit this environment, and
	// the file belongs to this process alone.
	_ = os.Unsetenv(contracts.EnvDesktopLogFile)
	started := []any{"version", version.Format(), "os", runtime.GOOS, "arch", runtime.GOARCH, "pid", os.Getpid()}

	if path == "" {
		solo.SetupLogging(nil)
		slog.Info("desktop sidecar started", started...)
		return func() {}
	}
	writer, removeOld, err := openDesktopLog(path)
	if err != nil {
		solo.SetupLogging(nil)
		slog.Info("desktop sidecar started", started...)
		slog.Warn("cannot write the log file of LeapMux Desktop", "path", path, "error", err)
		return func() {}
	}
	solo.SetupLogging(writer)
	slog.Info("desktop sidecar started", started...)
	// Old files that stay are no reason to lose the new one.
	if err := removeOld(); err != nil {
		slog.Warn("cannot remove the old log files of LeapMux Desktop", "error", err)
	}
	return func() { _ = writer.Close() }
}

// openDesktopLog opens the log file of one start of the app, and returns the
// function that removes the files of old starts. The file has the format, the
// size limit, and the access mode of the attempt logs of the other modes, and
// the directory keeps the same number of them.
func openDesktopLog(path string) (writer *lifecycle.AttemptWriter, removeOld func() error, err error) {
	paths := lifecycle.Paths{Logs: filepath.Dir(path)}
	startID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if !filepath.IsAbs(path) || paths.AttemptLogPath(startID) != filepath.Clean(path) {
		return nil, nil, fmt.Errorf("%s is not the path of an attempt log", path)
	}
	writer, err = lifecycle.AttemptLog(paths, startID)
	if err != nil {
		return nil, nil, err
	}
	return writer, func() error { return lifecycle.RotateAttemptLogs(paths, startID) }, nil
}
