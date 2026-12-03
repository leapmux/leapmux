package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/sshauth"
)

func sshAuthSettingsFromConfig(cfg *DesktopConfig) sshauth.Settings {
	s := sshauth.DefaultSettings()
	if cfg == nil {
		return s
	}
	if cfg.SshInteractiveAuthMode == SshInteractiveAuthModeDisabled {
		s.InteractiveAuthEnabled = false
	}
	switch cfg.SshKeyIdleTimeout {
	case SshKeyIdleTimeout15m:
		s.IdleTimeout = desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M
	case SshKeyIdleTimeout1h:
		s.IdleTimeout = desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H
	case SshKeyIdleTimeout4h:
		s.IdleTimeout = desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_4H
	case SshKeyIdleTimeoutUntilQuit:
		s.IdleTimeout = desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT
	}
	switch cfg.SshKeyMaxLifetime {
	case SshKeyMaxLifetime4h:
		s.MaxLifetime = desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H
	case SshKeyMaxLifetime8h:
		s.MaxLifetime = desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H
	case SshKeyMaxLifetime12h:
		s.MaxLifetime = desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_12H
	case SshKeyMaxLifetimeUntilQuit:
		s.MaxLifetime = desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT
	}
	s.LockOnSleepOrScreenLock = cfg.SshLockOnSleepOrScreenLock
	return sshauth.NormalizeSettings(s)
}

func applySshAuthSettingsToConfig(cfg *DesktopConfig, s sshauth.Settings) {
	norm := sshauth.NormalizeSettings(s)
	if norm.InteractiveAuthEnabled {
		cfg.SshInteractiveAuthMode = SshInteractiveAuthModeEnabled
	} else {
		cfg.SshInteractiveAuthMode = SshInteractiveAuthModeDisabled
	}
	switch norm.IdleTimeout {
	case desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_15M:
		cfg.SshKeyIdleTimeout = SshKeyIdleTimeout15m
	case desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_1H:
		cfg.SshKeyIdleTimeout = SshKeyIdleTimeout1h
	case desktoppb.SshKeyIdleTimeout_SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT:
		cfg.SshKeyIdleTimeout = SshKeyIdleTimeoutUntilQuit
	default:
		cfg.SshKeyIdleTimeout = SshKeyIdleTimeout4h
	}
	switch norm.MaxLifetime {
	case desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_4H:
		cfg.SshKeyMaxLifetime = SshKeyMaxLifetime4h
	case desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_8H:
		cfg.SshKeyMaxLifetime = SshKeyMaxLifetime8h
	case desktoppb.SshKeyMaxLifetime_SSH_KEY_MAX_LIFETIME_UNTIL_QUIT:
		cfg.SshKeyMaxLifetime = SshKeyMaxLifetimeUntilQuit
	default:
		cfg.SshKeyMaxLifetime = SshKeyMaxLifetime12h
	}
	cfg.SshLockOnSleepOrScreenLock = norm.LockOnSleepOrScreenLock
}

func sshAuthSettingsToProto(s sshauth.Settings) *desktoppb.SshAuthSettings {
	norm := sshauth.NormalizeSettings(s)
	return &desktoppb.SshAuthSettings{
		InteractiveAuthEnabled:  norm.InteractiveAuthEnabled,
		IdleTimeout:             norm.IdleTimeout,
		MaxLifetime:             norm.MaxLifetime,
		LockOnSleepOrScreenLock: norm.LockOnSleepOrScreenLock,
	}
}

func sshAuthSettingsFromProto(pb *desktoppb.SshAuthSettings) sshauth.Settings {
	if pb == nil {
		return sshauth.DefaultSettings()
	}
	return sshauth.NormalizeSettings(sshauth.Settings{
		InteractiveAuthEnabled:  pb.GetInteractiveAuthEnabled(),
		IdleTimeout:             pb.GetIdleTimeout(),
		MaxLifetime:             pb.GetMaxLifetime(),
		LockOnSleepOrScreenLock: pb.GetLockOnSleepOrScreenLock(),
	})
}

func sshSignInActionFromProto(a desktoppb.SshSignInAction) (sshworker.SignInAction, error) {
	switch a {
	case desktoppb.SshSignInAction_SSH_SIGN_IN_ACTION_CONNECT:
		return sshworker.SignInActionConnect, nil
	case desktoppb.SshSignInAction_SSH_SIGN_IN_ACTION_TEST:
		return sshworker.SignInActionTest, nil
	case desktoppb.SshSignInAction_SSH_SIGN_IN_ACTION_ADOPT_TEST:
		return sshworker.SignInActionAdoptTest, nil
	default:
		return "", fmt.Errorf("unsupported SSH sign-in action %v", a)
	}
}

func newDesktopSshAuthBroker(app *App, cfg *DesktopConfig) *sshauth.Broker {
	initial := sshAuthSettingsFromConfig(cfg)
	return sshauth.NewBroker(sshauth.BrokerOptions{
		Settings:         &initial,
		KeyringIndexPath: sshKeyringIndexPath(),
		OnPrompt:         app.emitSshAuthPrompt,
		OnPromptClosed:   app.emitSshAuthPromptClosed,
		OnStateChanged:   app.emitSshAuthStateChanged,
	})
}

func (a *App) setSshAuthBroker(broker *sshauth.Broker) {
	a.stopSshAuthSweep()
	a.sshAuth = broker
	if broker != nil && a.ctx != nil && a.ctx.Err() == nil {
		stop := broker.StartSweep(a.ctx, sshauth.DefaultVaultSweepInterval)
		a.sshAuthSweepMu.Lock()
		if a.ctx.Err() != nil {
			a.sshAuthSweepMu.Unlock()
			stop()
		} else {
			a.sshAuthSweepStop = stop
			a.sshAuthSweepMu.Unlock()
		}
	}
	if a.localWorker != nil {
		a.localWorker.SetSshAuth(broker, a.lockSshCredentials)
	}
}

func (a *App) stopSshAuthSweep() {
	a.sshAuthSweepMu.Lock()
	stop := a.sshAuthSweepStop
	a.sshAuthSweepStop = nil
	a.sshAuthSweepMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (a *App) emitSshAuthPrompt(ev *desktoppb.SshAuthPromptEvent) {
	if ev == nil {
		return
	}
	a.EmitEvent(&desktoppb.Event{
		Payload: &desktoppb.Event_SshAuthPrompt{
			SshAuthPrompt: ev,
		},
	})
}

func (a *App) emitSshAuthPromptClosed(promptID, reason string) {
	a.EmitEvent(&desktoppb.Event{
		Payload: &desktoppb.Event_SshAuthPromptClosed{
			SshAuthPromptClosed: &desktoppb.SshAuthPromptClosedEvent{
				PromptId: promptID,
				Reason:   reason,
			},
		},
	})
}

func (a *App) emitSshAuthStateChanged(unlockedKeys, unlockedPasswords int) {
	var diag *desktoppb.SshAuthDiagnostics
	if a.sshAuth != nil {
		diag = a.sshAuth.SnapshotDiagnostics(unlockedKeys, unlockedPasswords)
	} else {
		diag = &desktoppb.SshAuthDiagnostics{
			UnlockedKeyCount:     int32(unlockedKeys),
			SessionPasswordCount: int32(unlockedPasswords),
		}
	}
	a.EmitEvent(&desktoppb.Event{
		Payload: &desktoppb.Event_SshAuthStateChanged{
			SshAuthStateChanged: &desktoppb.SshAuthStateChangedEvent{
				Diagnostics: diag,
			},
		},
	})
}

func (a *App) ensureSshAuth() (*sshauth.Broker, error) {
	if a.sshAuth == nil {
		return nil, errors.New("desktop SSH auth broker is unavailable")
	}
	return a.sshAuth, nil
}

// lockSshCredentials closes all parked Test sessions and wipes in-memory SSH
// signers and session passwords without touching OS keyring entries.
func (a *App) lockSshCredentials() {
	if a.sshAuth != nil {
		a.sshAuth.LockCredentials()
	}
}

// BeginSshSignIn mints a single-use Desktop interactive SSH sign-in grant.
func (a *App) BeginSshSignIn(req *desktoppb.BeginSshSignInRequest) (*desktoppb.BeginSshSignInResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return nil, err
	}
	action, err := sshSignInActionFromProto(req.GetAction())
	if err != nil {
		return nil, err
	}
	grantID, expiresAtMs, err := broker.BeginSignIn(sshauth.GrantRequest{
		GatewayWorkerID:   req.GetGatewayWorkerId(),
		HostID:            req.GetHostId(),
		Target:            req.GetTarget(),
		User:              req.GetUser(),
		Port:              req.GetPort(),
		Action:            action,
		LinkedTestGrantID: req.GetLinkedTestGrantId(),
	})
	if err != nil {
		return nil, err
	}
	return &desktoppb.BeginSshSignInResponse{
		GrantId:     grantID,
		ExpiresAtMs: expiresAtMs,
	}, nil
}

// CancelSshSignIn removes an unconsumed sign-in grant and optionally closes a
// parked Test session.
func (a *App) CancelSshSignIn(req *desktoppb.CancelSshSignInRequest) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return err
	}
	broker.CancelSignIn(req.GetGrantId(), req.GetCloseParkedTest())
	return nil
}

// RespondSshAuthPrompt delivers the user's answer or cancellation to a pending
// SshAuthPromptEvent. Secrets are never logged.
func (a *App) RespondSshAuthPrompt(req *desktoppb.RespondSshAuthPromptRequest) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return err
	}
	return broker.SubmitPrompt(
		req.GetPromptId(),
		req.GetSecret(),
		req.GetPersistence(),
		req.GetCancelled(),
	)
}

// GetSshAuthSettings returns the active device-local SSH auth policy and live
// local OpenSSH / agent / OS keyring diagnostics.
func (a *App) GetSshAuthSettings(ctx context.Context, req *desktoppb.GetSshAuthSettingsRequest) (*desktoppb.GetSshAuthSettingsResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return nil, err
	}
	return &desktoppb.GetSshAuthSettingsResponse{
		Settings:    sshAuthSettingsToProto(broker.Settings()),
		Diagnostics: broker.Diagnostics(ctx, nil, req.GetRefreshDiagnostics()),
	}, nil
}

// UpdateSshAuthSettings persists the four device-local SSH auth settings into
// desktop.json and applies them immediately to the in-memory vault.
func (a *App) UpdateSshAuthSettings(ctx context.Context, req *desktoppb.UpdateSshAuthSettingsRequest) (*desktoppb.UpdateSshAuthSettingsResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return nil, err
	}
	next := sshAuthSettingsFromProto(req.GetSettings())
	if err := a.updateConfig(func(cfg *DesktopConfig) {
		applySshAuthSettingsToConfig(cfg, next)
	}); err != nil {
		return nil, fmt.Errorf("save desktop SSH auth settings: %w", err)
	}
	broker.UpdateSettings(next)
	return &desktoppb.UpdateSshAuthSettingsResponse{
		Settings:    sshAuthSettingsToProto(broker.Settings()),
		Diagnostics: broker.Diagnostics(ctx, nil, false),
	}, nil
}

// LockSshCredentials closes all parked Test sessions and wipes all in-memory
// unlocked SSH keys and session passwords without touching OS keyring entries.
func (a *App) LockSshCredentials(ctx context.Context) (*desktoppb.LockSshCredentialsResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return nil, err
	}
	broker.LockCredentials()
	return &desktoppb.LockSshCredentialsResponse{
		Diagnostics: broker.Diagnostics(ctx, nil, false),
	}, nil
}

// ForgetSshHostCredentials deletes all session passwords and host-scoped
// pwd-v1: OS keyring entries for host_id without touching shared key-v1: keys.
func (a *App) ForgetSshHostCredentials(ctx context.Context, req *desktoppb.ForgetSshHostCredentialsRequest) (*desktoppb.ForgetSshHostCredentialsResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return nil, err
	}
	hostID := strings.TrimSpace(req.GetHostId())
	if hostID == "" {
		return nil, errors.New("host_id is required")
	}
	if err := broker.ForgetHostCredentials(ctx, hostID); err != nil {
		return nil, err
	}
	return &desktoppb.ForgetSshHostCredentialsResponse{
		Diagnostics: broker.Diagnostics(ctx, nil, false),
	}, nil
}

// NotifyOsSessionLocked notifies the SSH credential vault that the host OS is
// entering sleep or screen lock.
func (a *App) NotifyOsSessionLocked(req *desktoppb.NotifyOsSessionLockedRequest) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()

	broker, err := a.ensureSshAuth()
	if err != nil {
		return err
	}
	broker.NotifyOsSessionLocked(req.GetReason())
	return nil
}
