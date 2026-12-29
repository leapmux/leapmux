// Package launch checks the directory used to start an agent or terminal.
package launch

import (
	"context"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/repopaths"
)

// Verification carries checks that agents and terminals run during startup.
type Verification struct {
	// VerifyDirectories checks the admission's live directories and registration
	// without acquiring Git or database locks. It also runs during exclusion.
	VerifyDirectories func() error
	// GitCommonDir is the verified exclusion route when startup has Git evidence.
	GitCommonDir string
	// VerifyDestination checks Git or Scratch evidence before process dispatch.
	VerifyDestination func(context.Context) error
}

// EnsureExcluded separates best-effort writes from verification failures. A failed check of the launch evidence
// refuses startup, even if the directory returns before the provider call.
func (verification *Verification) EnsureExcluded(workingDir string) (excludeErr, verifyErr error) {
	if verification == nil || verification.VerifyDirectories == nil {
		return repopaths.EnsureExcluded(workingDir), nil
	}
	if err := verification.VerifyDirectories(); err != nil {
		return nil, err
	}
	var commonGuard *gitutil.DirectoryGuard
	common := verification.GitCommonDir
	if common == "" {
		excludePath, ok := repopaths.GitInfoExcludePath(workingDir)
		if !ok {
			return nil, nil
		}
		var err error
		commonGuard, err = gitutil.OpenDirectoryGuard(filepath.Dir(filepath.Dir(excludePath)))
		if err != nil {
			return err, nil
		}
		defer func() { _ = commonGuard.Close() }()
		common = commonGuard.Path()
	}
	excludeErr = repopaths.EnsureExcludedInCommonDir(common, func() error {
		if verifyErr = verification.VerifyDirectories(); verifyErr != nil {
			return verifyErr
		}
		if commonGuard != nil {
			verifyErr = commonGuard.Verify()
			return verifyErr
		}
		return nil
	})
	return excludeErr, verifyErr
}

// Verify checks the destination after any startup waits.
func (v *Verification) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil || v == nil {
		return err
	}
	if v.VerifyDestination != nil {
		if err := v.VerifyDestination(ctx); err != nil {
			return err
		}
	}
	if v.VerifyDirectories != nil {
		if err := v.VerifyDirectories(); err != nil {
			return err
		}
	}
	return ctx.Err()
}
