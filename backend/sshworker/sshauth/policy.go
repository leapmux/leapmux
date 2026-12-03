// Package sshauth implements Desktop interactive SSH authentication: the
// in-memory credential vault, consent-pinned OS keyring store, local askpass
// IPC server and helper, conditional host-scoped SSH agent proxy, and
// single-use Desktop sign-in grant broker.
package sshauth

import (
	"time"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
)

const (
	// DefaultIdleTimeout is the default idle eviction duration for unlocked SSH
	// keys when no bridge or parked Test session uses the key.
	DefaultIdleTimeout = 4 * time.Hour

	// DefaultMaxLifetime is the default wall-clock maximum lifetime for unlocked
	// SSH credentials.
	DefaultMaxLifetime = 12 * time.Hour

	// SleepSkewThreshold is the minimum wall-clock vs monotonic-clock jump that
	// indicates OS suspend/resume when LockOnSleepOrScreenLock is enabled.
	SleepSkewThreshold = 5 * time.Second
)

// Settings controls Desktop interactive SSH authentication and credential
// retention policy.
type Settings struct {
	InteractiveAuthEnabled  bool
	IdleTimeout             desktopv1.SshKeyIdleTimeout
	MaxLifetime             desktopv1.SshKeyMaxLifetime
	LockOnSleepOrScreenLock bool
}

// DefaultSettings returns the default Desktop interactive SSH authentication
// policy: interactive enabled, 4 h idle timeout, 12 h wall-clock max lifetime,
// and lock-on-sleep disabled.
func DefaultSettings() Settings {
	return Settings{
		InteractiveAuthEnabled:  true,
		IdleTimeout:             desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H,
		MaxLifetime:             desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H,
		LockOnSleepOrScreenLock: false,
	}
}

// NormalizeSettings fills any unspecified enum values with their defaults.
func NormalizeSettings(s Settings) Settings {
	if s.IdleTimeout == desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNSPECIFIED {
		s.IdleTimeout = desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H
	}
	if s.MaxLifetime == desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNSPECIFIED {
		s.MaxLifetime = desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H
	}
	return s
}

// SettingsFromProto converts a desktop proto settings message into Settings,
// falling back to DefaultSettings when p is nil.
func SettingsFromProto(p *desktopv1.SshAuthSettings) Settings {
	if p == nil {
		return DefaultSettings()
	}
	return NormalizeSettings(Settings{
		InteractiveAuthEnabled:  p.GetInteractiveAuthEnabled(),
		IdleTimeout:             p.GetIdleTimeout(),
		MaxLifetime:             p.GetMaxLifetime(),
		LockOnSleepOrScreenLock: p.GetLockOnSleepOrScreenLock(),
	})
}

// ToProto converts Settings to its normalized desktop proto representation.
func (s Settings) ToProto() *desktopv1.SshAuthSettings {
	norm := NormalizeSettings(s)
	return &desktopv1.SshAuthSettings{
		InteractiveAuthEnabled:  norm.InteractiveAuthEnabled,
		IdleTimeout:             norm.IdleTimeout,
		MaxLifetime:             norm.MaxLifetime,
		LockOnSleepOrScreenLock: norm.LockOnSleepOrScreenLock,
	}
}

// IdleTimeoutDuration resolves an SshKeyIdleTimeout preset into a duration and
// whether idle eviction applies. SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT returns (0, false).
func IdleTimeoutDuration(v desktopv1.SshKeyIdleTimeout) (time.Duration, bool) {
	switch v {
	case desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M:
		return 15 * time.Minute, true
	case desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H:
		return time.Hour, true
	case desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H,
		desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNSPECIFIED:
		return DefaultIdleTimeout, true
	case desktopv1.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT:
		return 0, false
	default:
		return DefaultIdleTimeout, true
	}
}

// MaxLifetimeDuration resolves an SshKeyMaxLifetime preset into a wall-clock
// duration and whether max-lifetime eviction applies.
// SSH_KEY_MAX_LIFETIME_UNTIL_QUIT returns (0, false).
func MaxLifetimeDuration(v desktopv1.SshKeyMaxLifetime) (time.Duration, bool) {
	switch v {
	case desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H:
		return 4 * time.Hour, true
	case desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H:
		return 8 * time.Hour, true
	case desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H,
		desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNSPECIFIED:
		return DefaultMaxLifetime, true
	case desktopv1.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT:
		return 0, false
	default:
		return DefaultMaxLifetime, true
	}
}
