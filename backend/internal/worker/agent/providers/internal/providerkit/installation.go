package providerkit

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const (
	// versionProbeTimeout caps `--version` checks during diagnostic inspection.
	versionProbeTimeout = 10 * time.Second
	// maxVersionOutput caps stdout read from a `--version` command.
	maxVersionOutput = 64 << 10
)

// ErrNoVersion reports that a `--version` command exited 0 without printing a
// recognizable version number.
var ErrNoVersion = errors.New("version output contains no version number")

var versionPattern = regexp.MustCompile(`(?:^|[\s(:=])v?(\d+(?:\.\d+)+(?:[-+][0-9A-Za-z._+-]*[0-9A-Za-z])?)(?:$|[\s),.:;])`)

// InspectCLI builds an InstallationFunc that runs `<program> --version` with a
// 10-second timeout.
func InspectCLI(locator launch.Locator, label string) agent.InstallationFunc {
	return func(ctx context.Context, opts agent.Options, _ launch.Lookup) agent.Installation {
		version, err := CLIVersion(ctx, locator, label, opts, versionProbeTimeout)
		return agent.Installation{
			Version:    version,
			VersionErr: err,
		}
	}
}

// CLIVersion runs `<program> --version` through the user's shell and returns
// the version from the first line that carries one.
func CLIVersion(ctx context.Context, locator launch.Locator, label string, opts agent.Options, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = versionProbeTimeout
	}
	res, err := RunCLIResult(ctx, CLIRun{
		Locator:    locator,
		Label:      label,
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Args:       []string{"--version"},
		WorkingDir: opts.WorkingDir,
		Timeout:    timeout,
		MaxOutput:  maxVersionOutput,
	})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		stderr := strings.TrimSpace(string(res.Stderr))
		if stderr != "" {
			return "", fmt.Errorf("exit status %d: %s", res.ExitCode, stderr)
		}
		return "", fmt.Errorf("exit status %d", res.ExitCode)
	}
	if version, ok := parseVersionOutput(res.Stdout); ok {
		return version, nil
	}
	if version, ok := parseVersionOutput(res.Stderr); ok {
		return version, nil
	}
	return "", ErrNoVersion
}

func parseVersionOutput(raw []byte) (string, bool) {
	cleaned := termsanitize.Text(string(raw))
	var fallback string
	for line := range strings.SplitSeq(cleaned, "\n") {
		match := versionPattern.FindStringSubmatch(line)
		if len(match) < 2 || match[1] == "" {
			continue
		}
		if isPreambleWarningLine(line) {
			if fallback == "" {
				fallback = match[1]
			}
			continue
		}
		return match[1], true
	}
	if fallback != "" {
		return fallback, true
	}
	return "", false
}

func isPreambleWarningLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(lower, "warning:") ||
		strings.HasPrefix(lower, "(node:") ||
		strings.Contains(lower, "deprecationwarning") ||
		strings.Contains(lower, "experimentalwarning")
}
