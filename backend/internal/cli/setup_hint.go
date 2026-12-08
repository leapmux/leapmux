package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/developertools"
)

type localSetupKey struct{}

// WithLocalSetupHost supplies the OS account and executable inventory for an
// embedded CLI invocation. Child commands share its destination.
func WithLocalSetupHost(ctx context.Context, h *developertools.Host) context.Context {
	return context.WithValue(ctx, localSetupKey{}, h)
}

// LocalSetupHost uses this process as the completion generator. A private tab
// CLI can disappear when its Worker stops, so it cannot supply installed links.
func LocalSetupHost(ctx context.Context) *developertools.Host {
	if h, ok := ctx.Value(localSetupKey{}).(*developertools.Host); ok {
		return h
	}
	executable, _ := os.Executable()
	source := developertools.StableSetupCLI(executable)
	if tab := os.Getenv("LEAPMUX_CONTROL_CLI"); filepath.IsAbs(tab) && sameDirectoryPath(filepath.Dir(executable), filepath.Dir(tab)) {
		source = ""
	}
	return developertools.New(developertools.Config{Generator: executable, CommandSource: source})
}

func sameDirectoryPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(ca, cb) {
			return true
		}
	} else if ca == cb {
		return true
	}
	fiA, errA := os.Stat(ca)
	fiB, errB := os.Stat(cb)
	return errA == nil && errB == nil && fiA.IsDir() && fiB.IsDir() && os.SameFile(fiA, fiB)
}

func SetupInteractive(inv *Invocation) bool {
	in, ok := inv.Stdin.(*os.File)
	return NonInteractiveReason() == "" && ok && IsTerminalFile(in) && isTerminalWriter(inv.Printer.Out) && isTerminalWriter(inv.Printer.Err) && inv.Printer.Format == FormatText
}

// SuggestSetup lets the OS account arbitrate the one-time invitation. Neither
// a failed inspection nor a noninteractive login consumes it.
func SuggestSetup(inv *Invocation) {
	suggestSetup(inv, func(ctx context.Context, deliver func() error) (bool, error) {
		return LocalSetupHost(ctx).PresentSuggestion(ctx, deliver)
	})
}
func suggestSetup(inv *Invocation, present func(context.Context, func() error) (bool, error)) {
	if !SetupInteractive(inv) || inv.Changed("format") || inv.Changed("quiet") || inv.Changed("json") || os.Getenv("LEAPMUX_CONTROL_SOCK") != "" {
		return
	}
	_, _ = present(inv.Context, func() error {
		_, err := fmt.Fprintln(inv.Printer.Err, "Run leapmux setup to set up the CLI, shell completion, and Agent Skills.")
		return err
	})
}
