//go:build !darwin

package main

import (
	"context"
	"io"

	"github.com/leapmux/leapmux/internal/cli"
)

func runFileAccessProbe() bool                                         { return false }
func selectServiceExecutable(_, program string) (string, func() error) { return program, nil }
func localServiceSetup(context.Context, *cli.Printer, io.Reader, lifecycleCommandLine, modeDependencies, *lifecycleActionResult) {
}
