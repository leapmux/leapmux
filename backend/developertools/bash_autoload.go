package developertools

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	bashCompletionPackageScript = "/usr/share/bash-completion/bash_completion"
	bashCompletionLegacyScript  = "/etc/bash_completion"
	bashSystemStartupTemplate   = "/etc/skel/.bashrc"
)

var bashCompletionPackageGuard = []string{
	"if ! shopt -oq posix; then",
	"if [ -f " + bashCompletionPackageScript + " ]; then",
	". " + bashCompletionPackageScript,
	"elif [ -f " + bashCompletionLegacyScript + " ]; then",
	". " + bashCompletionLegacyScript,
	"fi",
	"fi",
}

var bashLiteralPathAssignment = regexp.MustCompile(`^(?:export[ \t]+)?PATH="(?:[a-zA-Z0-9_./:+,-]+|\$(?:HOME\b|PATH\b|\{(?:HOME|PATH)\}))*"$`)

// bashInteractiveBody skips the exact interactive case guard used by the
// distro Bash startup template. The startup scopes that setup verifies are
// both interactive, so Bash takes the empty branch of this guard.
func bashInteractiveBody(text string) string {
	rest := text
	for _, expected := range []string{"case $- in", "*i*) ;;", "*) return;;", "esac"} {
		for {
			line, next, _ := strings.Cut(rest, "\n")
			rest = next
			line = strings.TrimSpace(line)
			if line == expected {
				break
			}
			if rest == "" || line != "" && !strings.HasPrefix(line, "#") {
				return text
			}
		}
	}
	return rest
}

func bashStartupCodeLines(text string) []string {
	var lines []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.Trim(raw, " \t")
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

func bashCompletionSources(text string, matchesSystemTemplate bool) []string {
	body := bashInteractiveBody(text)
	lines := bashStartupCodeLines(body)
	packageScripts := []string{bashCompletionPackageScript, bashCompletionLegacyScript}

	// The trusted package template can configure aliases and prompts before
	// this block. Leave those commands in place and let Verify exercise them.
	if matchesSystemTemplate && body != text && len(lines) >= len(bashCompletionPackageGuard) &&
		slices.Equal(lines[len(lines)-len(bashCompletionPackageGuard):], bashCompletionPackageGuard) {
		return packageScripts
	}
	for index, line := range lines {
		remaining := lines[index:]
		if slices.Equal(remaining, bashCompletionPackageGuard) {
			return packageScripts
		}
		if len(remaining) == 1 {
			for _, path := range packageScripts {
				if line == ". "+path || line == "source "+path {
					return []string{path}
				}
			}
		}
		name, safe := bashStartupAssignment(line)
		if !safe || name == "HOME" || name == "XDG_DATA_HOME" || strings.HasPrefix(name, "BASH_COMPLETION") {
			return nil
		}
	}
	return nil
}

// existingBashAutoload recognizes an existing activation without executing
// the profile or its initializer. Only fresh verification proves loading.
func existingBashAutoload(ctx context.Context, content []byte) bool {
	if runtime.GOOS != "linux" || len(content) == 0 {
		return false
	}
	text := string(content)
	sources := bashCompletionSources(text, false)
	if len(sources) == 0 && systemSourceTrusted(bashSystemStartupTemplate) {
		template, err := observeRegular(ctx, bashSystemStartupTemplate, true)
		if err == nil && bytes.Equal(content, template.content) {
			sources = bashCompletionSources(text, true)
		}
	}
	for _, path := range sources {
		// The distro guard chooses the second source only if the first is
		// absent. Keep review when the source it would choose is untrusted.
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return err == nil && systemSourceTrusted(path)
		}
	}
	return false
}
