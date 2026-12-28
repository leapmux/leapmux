package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

type launchResolutionKey struct{}

func pathFallbackAllowed(ctx context.Context) bool {
	return ctx.Value(launchResolutionKey{}) != nil
}

// RefreshProbeCommandPath prepares a direct executable probe. Discovery needs
// a fresh PATH. A launch can use the last successful read if a refresh fails.
func RefreshProbeCommandPath(ctx context.Context, cmd *exec.Cmd) error {
	err := shellwrap.RefreshCommandPath(cmd)
	if pathFallbackAllowed(ctx) {
		return nil
	}
	return err
}

// ErrProviderMissing reports a conclusive absence from a custom resolver.
var ErrProviderMissing = errors.New("is not installed on this machine")

// Resolution is the three-state answer a launch resolver gives. It is the
// launch-side counterpart of ProbeResult, and it exists for the same reason: the
// availability scan (agent.Registry.ListAvailable) must distinguish "the probe ran and the provider is not
// installed" from "no probe could run", or a broken shell reports an authoritative
// empty provider list that never retries. The two stay separate types because they
// answer different questions -- "is this program present" against "how do I start this
// provider" -- and a resolver that returned ProbeYes would say nothing about the spec.
//
// Unknown is the ZERO value on purpose: a resolver that falls off the end of
// its own logic then reports "nothing established", which is retryable, rather than
// an authoritative absence.
type Resolution int

const (
	// Unknown: no probe established anything. The caller must treat the scan
	// as incomplete and retryable.
	Unknown Resolution = iota
	// Found: the returned shellwrap.Spec is usable.
	Found
	// Missing: every probe ran and the provider is not usable on this machine.
	Missing
)

// ResolverFunc discovers how to launch a provider in the configured shell.
// A resolver can use CheckBinary for a command lookup. Return Unknown when a
// probe fails to establish an answer so a caller can retry.
type ResolverFunc func(ctx context.Context, shellPath string, loginShell bool) (shellwrap.Spec, Resolution)

// CheckBinary reports whether the command resolves in a fresh shell.
func CheckBinary(ctx context.Context, shellPath string, loginShell bool, binaryName string) ProbeResult {
	entries, _ := probeCommands(ctx, shellPath, loginShell, []string{binaryName}, false)
	return entries[binaryName].result
}

// ProbeResult is the answer every environment probe in this package gives: does the
// thing exist, and did the probe ESTABLISH anything at all?
//
// It replaces the `(found, conclusive bool)` pair those probes used to return. The pair
// could spell `(true, false)` -- "it works, but nothing was established" -- which means
// nothing, and a caller that read only the first boolean silently treated an
// unestablished answer as a real one. The enum cannot express the contradiction.
//
// ProbeUnknown is the ZERO value on purpose, for the same reason Unknown is: a
// probe that falls off the end of its own logic then reports "nothing established",
// which is retryable, rather than an authoritative absence.
type ProbeResult int

const (
	// ProbeUnknown: the probe established nothing. The caller must treat the answer as incomplete.
	ProbeUnknown ProbeResult = iota
	// ProbeYes: the thing is present and usable.
	ProbeYes
	// ProbeNo: the probe ran and the thing is not present.
	ProbeNo
)

// Settled reports whether the probe established anything, so a caller can tell an
// authoritative absence from a probe that never ran.
func (r ProbeResult) Settled() bool { return r != ProbeUnknown }

type commandProbeEntry struct {
	result        ProbeResult
	shellCallable bool
	path          string
}

// checkBinaries runs one fresh shell so all candidates see the same profile and PATH.
func checkBinaries(ctx context.Context, shellPath string, loginShell bool, names []string) map[string]ProbeResult {
	entries, _ := probeCommands(ctx, shellPath, loginShell, names, false)
	if len(entries) == 0 {
		return nil
	}
	results := make(map[string]ProbeResult, len(entries))
	for name, entry := range entries {
		results[name] = entry.result
	}
	return results
}

// ProgramPath finds a native executable even when a shell callable shadows it.
func ProgramPath(ctx context.Context, shellPath string, loginShell bool, name string) (string, ProbeResult) {
	entries, path := probeCommands(ctx, shellPath, loginShell, []string{name}, true)
	return path, entries[name].result
}

func probeCommands(ctx context.Context, shellPath string, loginShell bool, names []string, nativeOnly bool) (map[string]commandProbeEntry, string) {
	validNames := shellwrap.ValidCandidates(names)
	if nativeOnly {
		validNames = len(names) == 1 && validNativeProgramName(names[0])
	}
	if !validNames || ctx.Err() != nil {
		return nil, ""
	}
	shell := terminal.ShellBaseName(shellPath)
	if shell == "cmd" {
		return nil, ""
	}
	nonce := "__LEAPMUX_PROBE_" + id.Short() + "__"
	output := runShellProbe(ctx, shell, shellPath, loginShell, shellwrap.RenderCommandProbe(shell, nonce, names, nativeOnly, loginShell))
	return parseCommandProbe(output, nonce, names, nativeOnly)
}

func validNativeProgramName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}

const maxCommandProbeOutput = 1 << 20

func runShellProbe(ctx context.Context, shell, shellPath string, loginShell bool, script string) string {
	script, cleanup, err := shellwrap.PrepareProbeScript(shell, script)
	if err != nil {
		return ""
	}
	if cleanup != nil {
		defer cleanup()
	}
	cmd, err := shellwrap.NewShellCommand(ctx, shellPath, loginShell, script, os.TempDir(), nil)
	if err != nil && !pathFallbackAllowed(ctx) {
		return ""
	}
	stdout := shellwrap.LimitedBuffer{Limit: maxCommandProbeOutput}
	cmd.Stdout = &stdout
	owner := procutil.PrepareProcess(cmd)
	cmd.WaitDelay = time.Second
	if startErr := owner.Start(); startErr != nil {
		_ = owner.Close()
		return ""
	}
	waitErr := owner.Wait()
	cleanupErr := owner.Close()
	if waitErr != nil || cleanupErr != nil || ctx.Err() != nil || stdout.Truncated {
		return ""
	}
	return stdout.String()
}

// parseCommandProbe rejects an incomplete batch, including a duplicated or
// out-of-order record. Profiles can write before the frame and in exit hooks.
func parseCommandProbe(output, nonce string, names []string, nativeOnly bool) (map[string]commandProbeEntry, string) {
	results := make(map[string]commandProbeEntry, len(names))
	started, complete := false, false
	index := 0
	path := ""
	for len(output) != 0 {
		line, rest, hasNewline := strings.Cut(output, "\n")
		output = rest
		line = strings.TrimSuffix(line, "\r")
		if complete {
			if strings.HasPrefix(line, nonce) {
				return nil, ""
			}
			continue
		}
		if !hasNewline {
			return nil, ""
		}
		if !started {
			started = line == nonce+":start"
			continue
		}
		if line == "" {
			continue
		}
		if line == nonce+":complete" && index == len(names) {
			complete = true
			continue
		}
		if index >= len(names) {
			return nil, ""
		}
		record, ok := strings.CutPrefix(line, fmt.Sprintf("%s:%d:", nonce, index))
		if !ok {
			return nil, ""
		}
		switch {
		case record == "no":
			results[names[index]] = commandProbeEntry{result: ProbeNo}
		case !nativeOnly && strings.HasPrefix(record, "yes:external:"):
			entryPath := strings.TrimPrefix(record, "yes:external:")
			if !filepath.IsAbs(entryPath) {
				return nil, ""
			}
			results[names[index]] = commandProbeEntry{result: ProbeYes, shellCallable: false, path: entryPath}
		case !nativeOnly && record == "yes:shell":
			results[names[index]] = commandProbeEntry{result: ProbeYes, shellCallable: true}
		case nativeOnly && strings.HasPrefix(record, "yes:"):
			path = strings.TrimPrefix(record, "yes:")
			if !filepath.IsAbs(path) {
				return nil, ""
			}
			results[names[index]] = commandProbeEntry{result: ProbeYes}
		default:
			return nil, ""
		}
		index++
	}
	if !complete {
		return nil, ""
	}
	return results, path
}

// Locator says how to find a provider's program: by probing bare names in
// the user's shell, or by a resolver of the provider's own. It holds exactly one
// of the two; Binaries and Custom are its only constructors, so a
// locator that states both, or neither, cannot be built outside this file.
//
// Discovery and launch share the registered candidate list or resolver.
type Locator struct {
	// binaries lists the executable names to probe, the preferred one first.
	binaries []string
	// resolver replaces the binaries probe for a provider whose program is not a
	// bare name the login shell can resolve (see ResolverFunc).
	resolver ResolverFunc
	// lookup optionally supplies diagnostic lookup details in one pass when
	// resolver is set.
	lookup LookupFunc
}

// LookupFunc resolves a custom provider's full diagnostic Lookup in one pass.
type LookupFunc func(ctx context.Context, shellPath string, loginShell bool) Lookup

// Binaries finds a program by probing bare names in the user's shell,
// the preferred name first.
func Binaries(names ...string) Locator {
	return Locator{binaries: append([]string(nil), names...)}
}

// Custom finds a program through a resolver of the provider's own.
func Custom(fn ResolverFunc) Locator {
	return Locator{resolver: fn}
}

// CustomWithLookup finds a program through a resolver of the provider's own
// and uses lookup for diagnostic inspection so discovery runs once.
func CustomWithLookup(resolve ResolverFunc, lookup LookupFunc) Locator {
	return Locator{resolver: resolve, lookup: lookup}
}

// Candidates returns a copy of the bare names that the locator probes, the
// preferred one first, or nil for a locator with a resolver of its own.
func (l Locator) Candidates() []string {
	return slices.Clone(l.binaries)
}

// Valid reports whether the locator states exactly one way to find the program.
func (l Locator) Valid() bool {
	return (len(l.binaries) == 0 && l.resolver != nil) || (l.resolver == nil && shellwrap.ValidCandidates(l.binaries))
}

// Resolve says how to start the program at spawn time. displayName names the
// provider in the error a user sees.
//
// An ordinary locator carries the ordered names into the launch shell.
func (l Locator) Resolve(ctx context.Context, shellPath string, loginShell bool, displayName string) (shellwrap.Spec, error) {
	ctx = context.WithValue(ctx, launchResolutionKey{}, struct{}{})
	if l.resolver != nil {
		spec, res := l.resolver(ctx, shellPath, loginShell)
		switch res {
		case Found:
			return spec, nil
		case Missing:
			return shellwrap.Spec{}, fmt.Errorf("%s %w", displayName, ErrProviderMissing)
		default:
			return shellwrap.Spec{}, fmt.Errorf("could not determine how to launch %s (the probe did not complete)", displayName)
		}
	}
	if !shellwrap.ValidCandidates(l.binaries) {
		return shellwrap.Spec{}, fmt.Errorf("no valid provider commands registered for %s", displayName)
	}
	return shellwrap.ShellCommands(l.binaries...), nil
}

// Lookup is the resolved command details for one Locator probe.
type Lookup struct {
	Resolution    Resolution
	Spec          shellwrap.Spec
	Command       string
	Path          string
	Override      string
	ShellCallable bool
}

// Lookup resolves the locator in the given shell and reports the resolved
// launch spec, first matching candidate command, resolved external path (when
// not shadowed by a shell callable), any command override, and whether a shell
// alias, function, or cmdlet resolves it.
func (l Locator) Lookup(ctx context.Context, shellPath string, loginShell bool) Lookup {
	if l.lookup != nil {
		return l.lookup(ctx, shellPath, loginShell)
	}
	if l.resolver != nil {
		spec, res := l.resolver(ctx, shellPath, loginShell)
		return Lookup{Resolution: res, Spec: spec}
	}
	if !shellwrap.ValidCandidates(l.binaries) {
		return Lookup{Resolution: Missing}
	}
	entries, _ := probeCommands(ctx, shellPath, loginShell, l.binaries, false)
	return l.binaryLookup(entries)
}

func (l Locator) binaryLookup(entries map[string]commandProbeEntry) Lookup {
	settled := true
	for _, name := range l.binaries {
		entry := entries[name]
		switch entry.result {
		case ProbeYes:
			return Lookup{
				Resolution:    Found,
				Spec:          shellwrap.ShellCommands(l.binaries...),
				Command:       name,
				Path:          entry.path,
				ShellCallable: entry.shellCallable,
			}
		case ProbeUnknown:
			settled = false
		case ProbeNo:
			continue
		}
	}
	if !settled {
		return Lookup{Resolution: Unknown}
	}
	return Lookup{Resolution: Missing}
}

// ScanAvailability checks ordinary locators together in one shell. Custom
// resolvers run concurrently and use the same resolution logic as launch.
func ScanAvailability(ctx context.Context, shellPath string, loginShell bool, locators []Locator) []Resolution {
	results := make([]Resolution, len(locators))
	names := make([]string, 0, len(locators))
	seen := make(map[string]struct{}, len(locators))
	var pending sync.WaitGroup
	for index, locator := range locators {
		if locator.resolver != nil {
			pending.Go(func() {
				_, results[index] = locator.resolver(ctx, shellPath, loginShell)
			})
			continue
		}
		for _, name := range locator.binaries {
			if _, duplicate := seen[name]; !duplicate {
				names = append(names, name)
				seen[name] = struct{}{}
			}
		}
	}
	entries, _ := probeCommands(ctx, shellPath, loginShell, names, false)
	for index, locator := range locators {
		if locator.resolver == nil {
			results[index] = locator.binaryLookup(entries).Resolution
		}
	}
	pending.Wait()
	return results
}
