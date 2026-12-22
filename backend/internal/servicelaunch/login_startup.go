package servicelaunch

import (
	"context"
	"errors"
)

// ErrLoginStartupUnavailable reports a machine that cannot start LeapMux at
// login now, because the account has no active desktop session.
var ErrLoginStartupUnavailable = errors.New("login startup requires an active desktop session")

// anyLoginStartup is the CheckLoginStartup of macOS and Windows. launchd and the
// Task Scheduler start an instance at the next login of the account, whatever
// sessions exist now, so every machine accepts login startup.
type anyLoginStartup struct{}

func (anyLoginStartup) CheckLoginStartup(context.Context) error { return nil }
