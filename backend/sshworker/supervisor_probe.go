package sshworker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/version"
)

// CheckOrTrustHostKey inspects cfg's host key against known_hosts and, when
// trust is true, pins it atomically if the probed fingerprint matches
// expectedFingerprint. Unlike Test, it never runs remote shell commands.
func (s *Supervisor) CheckOrTrustHostKey(ctx context.Context, cfg *leapmuxv1.SshHostConfig, trust bool, expectedFingerprint string) (*leapmuxv1.SshHostKeyResult, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if err := ValidateTrustHostKey(trust, expectedFingerprint); err != nil {
		return nil, err
	}

	if trust {
		probe, newlyTrusted, err := trustHostKeyWithResult(ctx, s.runner, cfg, expectedFingerprint)
		if err == nil {
			return &leapmuxv1.SshHostKeyResult{
				State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
				NewlyTrusted: newlyTrusted,
				HostKey:      sshHostKeyInfo(probe.KeyType, probe.Fingerprint, probe.KnownHostsEntry),
			}, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if sshErr, ok := errors.AsType[*SshError](err); ok {
			res := &leapmuxv1.SshHostKeyResult{
				HostKey: sshHostKeyInfo(
					cmp.Or(sshErr.HostKeyType, probe.KeyType),
					cmp.Or(sshErr.HostKeyFingerprint, probe.Fingerprint),
					cmp.Or(sshErr.HostKeyKnownHostsEntry, probe.KnownHostsEntry),
				),
				ErrorCode:    sshErr.Code,
				ErrorMessage: sshErr.Error(),
			}
			if sshErr.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				res.State = leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
			}
			return res, nil
		}
		return nil, err
	}

	state, probe, err := checkHostKeyDetailed(ctx, s.runner, cfg)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}

	switch state {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
		_ = fillHostKeyProbeDetails(ctx, s.runner, cfg, &probe)
		return &leapmuxv1.SshHostKeyResult{
			State:   leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
			HostKey: sshHostKeyInfo(probe.KeyType, probe.Fingerprint, probe.KnownHostsEntry),
		}, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		_ = fillHostKeyProbeDetails(ctx, s.runner, cfg, &probe)
		entry := cmp.Or(knownHostsEntryOf(err), probe.KnownHostsEntry)
		return &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED,
			HostKey:      sshHostKeyInfo(probe.KeyType, probe.Fingerprint, entry),
			ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			ErrorMessage: fmt.Sprintf("SSH host key for %q has changed (%s %s); remove the old entry with ssh-keygen -R before connecting", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
		}, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
		if probeErr := fillHostKeyProbeDetails(ctx, s.runner, cfg, &probe); probeErr != nil {
			if errors.Is(probeErr, context.Canceled) || errors.Is(probeErr, context.DeadlineExceeded) {
				return nil, probeErr
			}
			return &leapmuxv1.SshHostKeyResult{
				State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
				ErrorCode:    ErrorCodeOf(probeErr),
				ErrorMessage: probeErr.Error(),
			}, nil
		}
		entry := cmp.Or(knownHostsEntryOf(err), probe.KnownHostsEntry)
		return &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
			HostKey:      sshHostKeyInfo(probe.KeyType, probe.Fingerprint, entry),
			ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			ErrorMessage: fmt.Sprintf("SSH host key for %q is not in known_hosts (%s %s)", cfg.GetTarget(), probe.KeyType, probe.Fingerprint),
		}, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
		errMsg := "SSH host-key check failed"
		if err != nil {
			errMsg = err.Error()
		}
		return &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
			ErrorCode:    ErrorCodeOf(err),
			ErrorMessage: errMsg,
		}, nil
	}
	return &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
		ErrorCode:    ErrorCodeOf(err),
		ErrorMessage: fmt.Sprintf("unexpected SSH host-key state %v", state),
	}, nil
}

func sshTestErrorResult(err error, latency time.Duration) *leapmuxv1.SshTestResult {
	res := &leapmuxv1.SshTestResult{
		Reachable:    false,
		ErrorCode:    ErrorCodeOf(err),
		ErrorMessage: err.Error(),
		LatencyMs:    latency.Milliseconds(),
	}
	if sshErr, ok := errors.AsType[*SshError](err); ok {
		res.HostKey = sshHostKeyInfo(sshErr.HostKeyType, sshErr.HostKeyFingerprint, sshErr.HostKeyKnownHostsEntry)
	}
	return res
}

// TestOptions configures a Supervisor.Test probe invocation.
type TestOptions struct {
	TrustHostKey               bool
	ExpectedHostKeyFingerprint string
	DesktopAuthGrantID         string
	OwnerUserID                string
	HubScope                   string
}

// Test probes connectivity, host-key status, platform metadata, existing
// Worker binary, and installed coding agents on cfg. When authorized by a
// single-use Desktop TEST grant, the authenticated `/bin/sh -s` session is
// parked for 60 seconds so a follow-up Save & connect (ADOPT_TEST) reuses it
// without re-authenticating.
func (s *Supervisor) Test(ctx context.Context, cfg *leapmuxv1.SshHostConfig, opts TestOptions) (*leapmuxv1.SshTestResult, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if err := ValidateTrustHostKey(opts.TrustHostKey, opts.ExpectedHostKeyFingerprint); err != nil {
		return nil, err
	}
	start := s.clock.Now()

	// Pin an explicit host-key fingerprint BEFORE PrepareAttempt so known_hosts
	// already contains the trusted entry when the broker scans known_hosts.
	if opts.TrustHostKey {
		if _, _, err := trustHostKeyWithResult(ctx, s.runner, cfg, opts.ExpectedHostKeyFingerprint); err != nil {
			return sshTestErrorResult(err, s.clock.Now().Sub(start)), nil
		}
	}

	var (
		claimedGrant *ClaimedGrant
		authHandle   *AttemptHandle
		execCfg      *AttemptExecConfig
		attemptCtx   = ctx
	)
	if s.authBroker != nil {
		if grantID := opts.DesktopAuthGrantID; grantID != "" {
			if cg, ok := s.authBroker.ConsumeGrant(grantID, s.gatewayWorkerID, "", cfg, []SignInAction{SignInActionTest}); ok {
				claimedGrant = cg
			}
		}
		var prepErr error
		authHandle, prepErr = s.authBroker.PrepareAttempt(ctx, PrepareAttemptRequest{
			Runner:       s.runner,
			Config:       cfg,
			HostLabel:    workerDisplayName(cfg),
			OwnerUserID:  opts.OwnerUserID,
			HubScope:     cmp.Or(opts.HubScope, s.hubScope),
			ClaimedGrant: claimedGrant,
		})
		if prepErr != nil {
			return sshTestErrorResult(prepErr, s.clock.Now().Sub(start)), nil
		}
		if authHandle != nil {
			if authHandle.Close != nil {
				defer authHandle.Close()
			}
			if authHandle.AttemptCtx != nil {
				attemptCtx = authHandle.AttemptCtx
			}
			execCfg = authHandle.ExecConfig
		}
	}

	sess, err := OpenSingleSession(attemptCtx, s.runner, cfg, execCfg)
	if err != nil {
		if ErrorCodeOf(err) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED && authHandle != nil && authHandle.OnAuthFailed != nil {
			authHandle.OnAuthFailed()
		}
		return sshTestErrorResult(err, s.clock.Now().Sub(start)), nil
	}
	detach := sess.AttachContext(attemptCtx)
	cacheVer, fallbackVer := s.cacheVersions()
	probe, err := sess.Probe(attemptCtx, cacheVer, fallbackVer)
	detach()
	if err != nil {
		_ = sess.Close()
		if ErrorCodeOf(err) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED && authHandle != nil && authHandle.OnAuthFailed != nil {
			authHandle.OnAuthFailed()
		}
		return sshTestErrorResult(err, s.clock.Now().Sub(start)), nil
	}
	if authHandle != nil && authHandle.CommitPendingSaves != nil {
		_ = authHandle.CommitPendingSaves(attemptCtx)
	}

	var (
		parkedReady     bool
		parkedExpiresMs int64
	)
	if claimedGrant != nil && s.parkedTests != nil {
		var usedKeys []string
		if authHandle != nil && authHandle.UsedKeyIDs != nil {
			usedKeys = authHandle.UsedKeyIDs()
		}
		if len(usedKeys) > 0 && s.authBroker != nil {
			s.authBroker.AcquireBridgeUse(usedKeys...)
			sess.SetUsedKeyIDs(usedKeys)
		}
		verifiedFPs := ""
		if authHandle != nil {
			verifiedFPs = authHandle.VerifiedHopFingerprints
		}
		expiresAt, parkErr := s.parkedTests.Park(&ParkedTestEntry{
			Key: ParkedTestKey{
				OwnerUserID:             opts.OwnerUserID,
				HubScope:                cmp.Or(opts.HubScope, s.hubScope),
				ConfigHash:              ParkedTestConfigHash(cfg),
				VerifiedHopFingerprints: verifiedFPs,
				LinkedTestGrantID:       claimedGrant.GrantID,
			},
			Session:    sess,
			Probe:      probe,
			UsedKeyIDs: usedKeys,
		})
		if parkErr == nil {
			parkedReady = true
			parkedExpiresMs = expiresAt.UnixMilli()
		} else {
			_ = sess.CloseGraceful(DefaultPersistentCloseTimeout)
			s.releaseUsedKeys(usedKeys)
		}
	} else {
		_ = sess.CloseGraceful(DefaultPersistentCloseTimeout)
	}

	existingPath := probe.CachedBinaryPath
	existingVer := cmp.Or(s.version, version.Value)
	if existingPath == "" {
		existingPath = probe.ExistingBinaryPath
		existingVer = probe.ExistingBinaryVersion
	}

	return &leapmuxv1.SshTestResult{
		Reachable:                true,
		RemoteOs:                 probe.OS,
		RemoteArch:               probe.Arch,
		RemoteHostname:           probe.Hostname,
		ExistingWorkerVersion:    existingVer,
		ExistingWorkerPath:       existingPath,
		DetectedAgents:           probe.DetectedAgents,
		LatencyMs:                s.clock.Now().Sub(start).Milliseconds(),
		ParkedSessionReady:       parkedReady,
		ParkedSessionExpiresAtMs: parkedExpiresMs,
	}, nil
}

func sshHostKeyInfo(keyType, fingerprint, knownHostsEntry string) *leapmuxv1.SshHostKeyInfo {
	if keyType == "" && fingerprint == "" && knownHostsEntry == "" {
		return nil
	}
	return &leapmuxv1.SshHostKeyInfo{
		KeyType:         keyType,
		Fingerprint:     fingerprint,
		KnownHostsEntry: knownHostsEntry,
	}
}
