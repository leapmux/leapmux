//go:build linux

package browser

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// libraryResolver finds the shared libraries that an executable lacks, and
// the Debian or Ubuntu packages that provide them. Its functions are seams
// for the tests.
type libraryResolver struct {
	// ldd returns the output of `ldd <exe>`.
	ldd func(ctx context.Context, exe string) ([]byte, error)
	// aptCachePolicy returns the output of `apt-cache policy <package>`.
	aptCachePolicy func(ctx context.Context, pkg string) ([]byte, error)
	// hasAptCache reports whether apt-cache exists.
	hasAptCache func() bool
}

const libraryCommandTimeout = 10 * time.Second

func runWithTimeout(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, libraryCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(browserEnv(), "LC_ALL=C")
	return cmd.CombinedOutput()
}

var systemLibraries = libraryResolver{
	ldd: func(ctx context.Context, exe string) ([]byte, error) { return runWithTimeout(ctx, "ldd", exe) },
	aptCachePolicy: func(ctx context.Context, pkg string) ([]byte, error) {
		return runWithTimeout(ctx, "apt-cache", "policy", pkg)
	},
	hasAptCache: func() bool {
		_, err := exec.LookPath("apt-cache")
		return err == nil
	},
}

// MissingLibraries returns each shared library that `ldd <exe>` reports as
// "not found", in the order that ldd lists them.
func MissingLibraries(ctx context.Context, exe string) []string {
	return systemLibraries.missing(ctx, exe)
}

func (r libraryResolver) missing(ctx context.Context, exe string) []string {
	out, _ := r.ldd(ctx, exe)
	var missing []string
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		name, rest, ok := strings.Cut(line, "=>")
		if !ok || !strings.Contains(rest, "not found") {
			continue
		}
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			missing = append(missing, name)
		}
	}
	return missing
}

// CanResolveDebianPackages reports whether apt-cache is available.
func CanResolveDebianPackages() bool { return systemLibraries.hasAptCache() }

// DebianPackages resolves the deb.deps file that Chrome for Testing ships
// beside its executable into the packages of this system: each entry becomes
// the first of its alternatives, or that name with a t64 suffix (the names
// that Ubuntu 24.04 and later use), whose `apt-cache policy` shows a
// candidate. unresolved lists the entries with no candidate. ok is false when
// apt-cache is absent or the executable has no deb.deps.
func DebianPackages(ctx context.Context, exe string) (packages, unresolved []string, ok bool) {
	return systemLibraries.debianPackages(ctx, exe)
}

func (r libraryResolver) debianPackages(ctx context.Context, exe string) (packages, unresolved []string, ok bool) {
	if !r.hasAptCache() {
		return nil, nil, false
	}
	deps, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "deb.deps"))
	if err != nil {
		return nil, nil, false
	}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(deps))
	for scanner.Scan() {
		entry := strings.TrimSpace(scanner.Text())
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		chosen := ""
		for _, alternative := range strings.Split(entry, "|") {
			name := strings.TrimSpace(alternative)
			if i := strings.IndexAny(name, " ("); i >= 0 {
				name = name[:i]
			}
			if name == "" {
				continue
			}
			for _, candidate := range []string{name, name + "t64"} {
				if ctx.Err() != nil {
					return nil, nil, false
				}
				if r.hasCandidate(ctx, candidate) {
					chosen = candidate
					break
				}
			}
			if chosen != "" {
				break
			}
		}
		if chosen == "" {
			unresolved = append(unresolved, entry)
			continue
		}
		if !seen[chosen] {
			seen[chosen] = true
			packages = append(packages, chosen)
		}
	}
	return packages, unresolved, true
}

func (r libraryResolver) hasCandidate(ctx context.Context, pkg string) bool {
	out, err := r.aptCachePolicy(ctx, pkg)
	if err != nil {
		return false
	}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if value, found := strings.CutPrefix(line, "Candidate:"); found {
			value = strings.TrimSpace(value)
			return value != "" && value != "(none)"
		}
	}
	return false
}

// checkLibraries refuses an executable that lacks shared libraries, with a
// message that lists them. For the managed Chrome for Testing, the message
// also gives the command that installs them, when apt-cache can resolve it.
func checkLibraries(ctx context.Context, exe string, managed bool) error {
	return systemLibraries.check(ctx, exe, managed)
}

func (r libraryResolver) check(ctx context.Context, exe string, managed bool) error {
	missing := r.missing(ctx, exe)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	listed := missing
	more := ""
	if len(listed) > 3 {
		more = fmt.Sprintf(", and %d more", len(listed)-3)
		listed = listed[:3]
	}
	subject := fmt.Sprintf("The browser at %s", exe)
	if managed {
		subject = "Chrome for Testing"
	}
	reason := fmt.Sprintf("%s needs libraries that this system lacks: %s%s.", subject, strings.Join(listed, ", "), more)
	if !managed {
		return &UnavailableError{Reason: reason}
	}
	packages, unresolved, ok := r.debianPackages(ctx, exe)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ok || len(packages) == 0 {
		return &UnavailableError{Reason: reason + " Install the dependencies of your distribution's Chromium package, or run a -browser image of LeapMux."}
	}
	command := "sudo apt-get install --no-install-recommends " + strings.Join(packages, " ")
	reason += " Install them with: " + command + " or run a -browser image of LeapMux."
	if len(unresolved) > 0 {
		reason += fmt.Sprintf(" No package of this system provides: %s.", strings.Join(unresolved, ", "))
	}
	return &UnavailableError{Reason: reason, InstallCommand: command}
}
