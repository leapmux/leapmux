//go:build !linux

package main

import (
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// Only Linux requires extra system packages or an AppArmor profile.
func prepareBrowser(inv *cli.Invocation, _ string, exe browser.Executable) (any, error) {
	return checkSetupBrowser(inv.Context, exe.Path)
}
