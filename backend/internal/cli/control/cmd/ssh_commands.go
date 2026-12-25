package cmd

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker"
)

func runSshList(inv *cli.Invocation) (any, error) {
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	entries, _, _, err := listManagedSshHosts(s.ctx, s.c, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	rows := make([]sshHostRow, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, sshHostRowOf(entry.Host, entry.Gateway))
	}
	return sshHostListResult{Hosts: rows}, nil
}

func runSshGet(inv *cli.Invocation) (any, error) {
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	entries, _, _, err := listManagedSshHosts(s.ctx, s.c, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	entry, err := resolveManagedSshHost(entries, ref)
	if err != nil {
		return nil, err
	}
	return sshHostRowOf(entry.Host, entry.Gateway), nil
}

func runSshDisconnect(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	stopWorker := boolFlag(inv, "stop-worker")
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if stopWorker {
		ctx, cancel = context.WithTimeout(s.ctx, sshStopWorkerTimeout)
	} else {
		ctx, cancel = rpcDeadline(s.ctx)
	}
	defer cancel()

	entries, _, _, err := listManagedSshHosts(ctx, c, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	entry, err := resolveManagedSshHost(entries, ref)
	if err != nil {
		return nil, err
	}
	if entry.Gateway.WorkerID != "" {
		var resp leapmuxv1.DisconnectSshHostResponse
		if err := callInnerRPC(ctx, c, entry.Gateway.WorkerID, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{
			Id:               entry.Host.GetId(),
			StopRemoteWorker: stopWorker,
		}, &resp); err != nil {
			return nil, err
		}
		return sshHostRowOf(resp.GetHost(), entry.Gateway), nil
	}

	if !stopWorker {
		return nil, cli.Usagef("no online SSH-capable gateway Worker is available; there is no persistent gateway-managed SSH bridge to disconnect for %q", entry.Host.GetConfig().GetTarget()).
			WithHint(`stop the foreground "leapmux ssh bridge" process directly, or pass --stop-worker to stop the remote Worker daemon`)
	}
	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	if err := mgr.StopRemoteWorker(ctx, entry.Host); err != nil {
		return nil, err
	}
	entry.Host.Status = &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
	}
	return sshHostRowOf(entry.Host, sshGateway{}), nil
}

type managedSshConnectOptions struct {
	restartWorker bool
	refreshBinary bool
	workerBinary  string
	abortedMsg    string
}

func runManagedSshHostConnect(inv *cli.Invocation, opts managedSshConnectOptions) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	timeout, err := sshDurationFlag(inv, "timeout", defaultSshConnectTimeout)
	if err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	entries, _, workers, err := listManagedSshHosts(ctx, c, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	entry, err := resolveManagedSshHost(entries, ref)
	if err != nil {
		return nil, err
	}
	trustFlag := boolFlag(inv, "trust-host-key")
	noWait := boolFlag(inv, "no-wait")

	if entry.Gateway.WorkerID != "" {
		if opts.workerBinary != "" {
			return nil, cli.Usagef("--worker-binary is only supported for CLI local fallback (not when routing through a gateway Worker)").
				WithHint("set LEAPMUX_SSH_WORKER_BINARY on the gateway Worker process to override the uploaded Worker binary")
		}
		// Always ask the gateway Supervisor for an atomic ForceReconnect so
		// reconnect/update never relies on stale ListSshHosts state.
		updated, err := connectOrEnsureGatewaySshHost(ctx, inv, c, gatewayConnectOptions{
			gateway:        entry.Gateway,
			workerOnline:   workerOnlineStatusMap(workers),
			existing:       entry.Host,
			forceReconnect: true,
			restartWorker:  opts.restartWorker,
			refreshBinary:  opts.refreshBinary,
			trustFlag:      trustFlag,
			waitOnline:     !noWait,
			abortedMsg:     opts.abortedMsg,
		})
		if err != nil {
			return nil, err
		}
		return sshHostRowOf(updated, entry.Gateway), nil
	}

	cfg := entry.Host.GetConfig()
	return connectLocalSshFallback(ctx, inv, c, localSshFallbackOptions{
		cfg:           cfg,
		workerBinary:  opts.workerBinary,
		trustFlag:     trustFlag,
		noWait:        noWait,
		restartWorker: opts.restartWorker,
		refreshBinary: opts.refreshBinary,
		bridgeHint:    fmt.Sprintf(`run "leapmux ssh bridge %s"`, cfg.GetTarget()),
	})
}

func runSshReconnect(inv *cli.Invocation) (any, error) {
	return runManagedSshHostConnect(inv, managedSshConnectOptions{
		abortedMsg: "host key not trusted; reconnection aborted",
	})
}

func runSshUpdate(inv *cli.Invocation) (any, error) {
	restartOnly := boolFlag(inv, "restart-only")
	workerBinary := strings.TrimSpace(stringFlag(inv, "worker-binary"))
	if restartOnly && workerBinary != "" {
		return nil, cli.Usagef("--restart-only cannot be combined with --worker-binary").
			WithHint("drop --restart-only to upload the override binary, or drop --worker-binary to restart without refreshing")
	}
	return runManagedSshHostConnect(inv, managedSshConnectOptions{
		restartWorker: true,
		refreshBinary: !restartOnly,
		workerBinary:  workerBinary,
		abortedMsg:    "host key not trusted; update aborted",
	})
}

func runSshRemove(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	ref, err := requireNonEmptyArg(inv, "host")
	if err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	deregister := !boolFlag(inv, "keep-worker")
	stopRemote := boolFlag(inv, "stop-worker")
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if stopRemote {
		ctx, cancel = context.WithTimeout(s.ctx, sshStopWorkerTimeout)
	} else {
		ctx, cancel = rpcDeadline(s.ctx)
	}
	defer cancel()

	entries, _, _, err := listManagedSshHosts(ctx, c, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	entry, err := resolveManagedSshHost(entries, ref)
	if err != nil {
		return nil, err
	}

	var titleKey control.TitleKeyResult
	// The Worker can be gone although the rest failed, so the user must learn about its title key also.
	failed := func(err error) (any, error) {
		if keyErr := reportTitleKey(inv, titleKey); keyErr != nil {
			_ = inv.Printer.Notice("%s", cli.FromError(keyErr).Message)
		}
		return nil, err
	}
	if entry.Gateway.WorkerID != "" {
		// Deregister the linked Worker on the Hub BEFORE deleting the host row on
		// the gateway Worker (ignoring CodeNotFound so retries are idempotent).
		if deregister && strings.TrimSpace(entry.Host.GetWorkerId()) != "" {
			titleKey, err = c.RemoveWorker(ctx, entry.Host.GetWorkerId())
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				return nil, err
			}
		}
		var delResp leapmuxv1.DeleteSshHostResponse
		if err := callInnerRPC(ctx, c, entry.Gateway.WorkerID, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{
			Id:               entry.Host.GetId(),
			StopRemoteWorker: stopRemote,
		}, &delResp); err != nil {
			return failed(err)
		}
	} else {
		mgr, err := control.NewLocalSshManager(c, nil)
		if err != nil {
			return nil, err
		}
		if titleKey, err = mgr.Remove(ctx, entry.Host, deregister, stopRemote); err != nil {
			return failed(err)
		}
	}
	// The host and its Worker are gone at this point.
	if err := reportTitleKey(inv, titleKey); err != nil {
		return nil, err
	}
	return sshRemoveResult{
		ID:               entry.Host.GetId(),
		Removed:          true,
		DeregisterWorker: deregister,
		StopRemoteWorker: stopRemote,
	}, nil
}

func runSshTest(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
	if err != nil {
		return nil, err
	}
	timeout, err := sshDurationFlag(inv, "timeout", defaultSshTestTimeout)
	if err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	gw, existing, _, hasGateway, err := resolveGatewayForTarget(ctx, c, target, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}
	var baseCfg *leapmuxv1.SshHostConfig
	if existing != nil {
		baseCfg = existing.GetConfig()
	}
	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	trustFlag := boolFlag(inv, "trust-host-key")

	var res *leapmuxv1.SshTestResult
	if hasGateway {
		if err := withWorkerChannel(ctx, c, gw.WorkerID, func(call workerCall) error {
			callTest := func(trust bool, expectedFP string) (*leapmuxv1.SshTestResult, error) {
				var resp leapmuxv1.TestSshHostResponse
				if rErr := call.Call(ctx, leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{
					Config:                     cfg,
					TrustHostKey:               trust,
					ExpectedHostKeyFingerprint: expectedFP,
				}, &resp); rErr != nil {
					return nil, rErr
				}
				return resp.GetResult(), nil
			}
			var tErr error
			res, tErr = callTest(false, "")
			if tErr != nil {
				return tErr
			}
			if !res.GetReachable() && res.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN && trustFlag && res.GetHostKey().GetFingerprint() != "" {
				res, tErr = callTest(true, res.GetHostKey().GetFingerprint())
				return tErr
			}
			return nil
		}); err != nil {
			return nil, err
		}
	} else {
		mgr, mErr := control.NewLocalSshManager(c, nil)
		if mErr != nil {
			return nil, mErr
		}
		res, err = mgr.Test(ctx, cfg, false, "")
		if err != nil {
			return nil, err
		}
		if !res.GetReachable() && res.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN && trustFlag && res.GetHostKey().GetFingerprint() != "" {
			res, err = mgr.Test(ctx, cfg, true, res.GetHostKey().GetFingerprint())
			if err != nil {
				return nil, err
			}
		}
	}
	return sshTestRowOf(cfg.GetTarget(), res), nil
}

func runSshConfigList(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	viaRef, viaChanged := explicitViaWorker(inv.Command)
	var (
		resp       *leapmuxv1.DiscoverSshConfigHostsResponse
		savedLocal []*leapmuxv1.SshHost
	)
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		if viaChanged {
			return nil, err
		}
	} else {
		defer s.Close()
		ctx, cancel := rpcDeadline(s.ctx)
		defer cancel()
		if viaChanged {
			if err := withExplicitGateway(ctx, c, viaRef, func(call workerCall, _ sshGateway, _ []*leapmuxv1.Worker) error {
				var gwResp leapmuxv1.DiscoverSshConfigHostsResponse
				if dErr := call.Call(ctx, leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, &leapmuxv1.DiscoverSshConfigHostsRequest{}, &gwResp); dErr != nil {
					return dErr
				}
				resp = &gwResp
				return nil
			}); err != nil {
				return nil, err
			}
		} else {
			disc, gErr := discoverSshGatewaysFull(ctx, c, false)
			if gErr == nil && len(disc.Gateways) > 0 {
				gw, selErr := selectDefaultGateway(disc.Gateways)
				if selErr != nil {
					return nil, selErr
				}
				var gwResp leapmuxv1.DiscoverSshConfigHostsResponse
				if dErr := callInnerRPC(ctx, c, gw.WorkerID, leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, &leapmuxv1.DiscoverSshConfigHostsRequest{}, &gwResp); dErr != nil {
					return nil, dErr
				}
				resp = &gwResp
			} else if gErr == nil {
				if mgr, mErr := control.NewLocalSshManager(c, nil); mErr == nil {
					if localHosts, lErr := mgr.ListSaved(ctx); lErr == nil {
						savedLocal = localHosts
					}
				}
			}
		}
	}
	if resp == nil {
		ctx, cancel := rpcDeadline(inv.Context)
		defer cancel()
		localResp, dErr := sshworker.DiscoverSSHConfigHosts(ctx, "")
		if dErr != nil {
			return nil, dErr
		}
		if len(savedLocal) > 0 {
			savedRefs := make([]sshworker.SavedHostRef, len(savedLocal))
			for i, h := range savedLocal {
				savedRefs[i] = sshworker.SavedHostRef{ID: h.GetId(), Config: h.GetConfig()}
			}
			sshworker.AnnotateDiscoveredHosts(localResp.GetHosts(), savedRefs)
		}
		resp = localResp
	}

	rows := make([]sshConfigHostRow, 0, len(resp.GetHosts()))
	for _, h := range resp.GetHosts() {
		rows = append(rows, sshConfigHostRow{
			Alias:        h.GetAlias(),
			Hostname:     h.GetHostname(),
			User:         h.GetUser(),
			Port:         h.GetPort(),
			ProxyJump:    h.GetProxyJump(),
			IdentityFile: h.GetIdentityFile(),
			AlreadySaved: h.GetAlreadySaved(),
			SavedHostID:  h.GetSavedHostId(),
		})
	}
	return sshConfigHostListResult{
		SSHAvailable: resp.GetSshAvailable(),
		SSHVersion:   resp.GetSshVersion(),
		Hosts:        rows,
	}, nil
}

func sshHostKeyFailureCLIError(res *leapmuxv1.SshHostKeyResult, fallback string) error {
	msg := res.GetErrorMessage()
	if msg == "" {
		msg = fallback
	}
	code := cli.CodeInternal
	switch res.GetErrorCode() {
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT:
		code = cli.CodeTimeout
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_SSH_UNAVAILABLE,
		leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BRIDGE_DISCONNECTED:
		code = cli.CodeUnavailable
	case leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED:
		code = cli.CodePermissionDenied
	default:
	}
	return cli.Newf(code, "%s", msg)
}

func runSshTrustFlow(
	inv *cli.Invocation,
	cfg *leapmuxv1.SshHostConfig,
	yesFlag bool,
	checkOrTrust func(trust bool, expectedFP string) (*leapmuxv1.SshHostKeyResult, error),
) (any, error) {
	res, err := checkOrTrust(false, "")
	if err != nil {
		return nil, err
	}
	hk := res.GetHostKey()
	switch res.GetState() {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		return nil, hostKeyChangedCLIError(cfg.GetTarget(), hk.GetKnownHostsEntry(), hk.GetKeyType(), hk.GetFingerprint())
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
		return sshTrustResult{
			Target:         cfg.GetTarget(),
			Host:           cfg.GetTarget(),
			KeyType:        hk.GetKeyType(),
			Fingerprint:    hk.GetFingerprint(),
			Trusted:        true,
			AlreadyTrusted: true,
		}, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
		fp := hk.GetFingerprint()
		keyType := hk.GetKeyType()
		if fp == "" {
			return nil, cli.Newf(cli.CodeInternal, "failed to retrieve host key fingerprint for %q", cfg.GetTarget())
		}
		if err := confirmTrustUnknownHostKey(
			inv, cfg.GetTarget(), cfg.GetTarget(), keyType, fp, yesFlag,
			cli.Usagef("refusing to trust unknown host key non-interactively (key %s %s)", keyType, fp).
				WithHint("re-run interactively or pass --yes after verifying the fingerprint"),
			"host key not trusted",
		); err != nil {
			return nil, err
		}
		trustRes, tErr := checkOrTrust(true, fp)
		if tErr != nil {
			return nil, tErr
		}
		trustHK := trustRes.GetHostKey()
		switch trustRes.GetState() {
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
			return nil, hostKeyChangedCLIError(cfg.GetTarget(), trustHK.GetKnownHostsEntry(), trustHK.GetKeyType(), trustHK.GetFingerprint())
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
			return sshTrustResult{
				Target:         cfg.GetTarget(),
				Host:           cfg.GetTarget(),
				KeyType:        cmp.Or(trustHK.GetKeyType(), keyType),
				Fingerprint:    cmp.Or(trustHK.GetFingerprint(), fp),
				Trusted:        true,
				AlreadyTrusted: !trustRes.GetNewlyTrusted(),
			}, nil
		case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
			leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
			return nil, sshHostKeyFailureCLIError(trustRes, fmt.Sprintf("failed to trust host key for %q", cfg.GetTarget()))
		default:
			return nil, sshHostKeyFailureCLIError(trustRes, fmt.Sprintf("failed to trust host key for %q", cfg.GetTarget()))
		}
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
		return nil, sshHostKeyFailureCLIError(res, fmt.Sprintf("failed to verify host key for %q", cfg.GetTarget()))
	default:
		return nil, sshHostKeyFailureCLIError(res, fmt.Sprintf("failed to verify host key for %q", cfg.GetTarget()))
	}
}

func runSshTrust(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target-or-host")
	if err != nil {
		return nil, err
	}
	yesFlag := boolFlag(inv, "yes")
	viaRef, viaChanged := explicitViaWorker(inv.Command)

	var (
		c          *control.HubClient
		gateway    sshGateway
		hasGateway bool
		baseCfg    *leapmuxv1.SshHostConfig
	)
	s, hc, sErr := openDirectHubSession(inv)
	if sErr != nil {
		if viaChanged {
			return nil, sErr
		}
	} else {
		defer s.Close()
		c = hc
		checkCtx, cancel := rpcDeadline(s.ctx)
		gw, existing, _, foundGW, gErr := resolveGatewayForTarget(checkCtx, hc, target, viaRef, viaChanged)
		cancel()
		if gErr != nil {
			if viaChanged || cli.FromError(gErr).Code == cli.CodeAmbiguousTarget {
				return nil, gErr
			}
		} else {
			gateway = gw
			hasGateway = foundGW
			if existing != nil {
				baseCfg = existing.GetConfig()
			}
		}
	}

	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(inv.Context, defaultSshTestTimeout)
	defer cancel()

	if hasGateway && c != nil {
		var out any
		if err := withWorkerChannel(ctx, c, gateway.WorkerID, func(call workerCall) error {
			var flowErr error
			out, flowErr = runSshTrustFlow(inv, cfg, yesFlag, func(trust bool, expectedFP string) (*leapmuxv1.SshHostKeyResult, error) {
				var resp leapmuxv1.TrustSshHostKeyResponse
				if err := call.Call(ctx, leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, &leapmuxv1.TrustSshHostKeyRequest{
					Config:                     cfg,
					Trust:                      trust,
					ExpectedHostKeyFingerprint: expectedFP,
				}, &resp); err != nil {
					return nil, err
				}
				return resp.GetResult(), nil
			})
			return flowErr
		}); err != nil {
			return nil, err
		}
		return out, nil
	}

	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{Runner: &sshworker.Runner{}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = sup.Shutdown(context.Background()) }()

	return runSshTrustFlow(inv, cfg, yesFlag, func(trust bool, expectedFP string) (*leapmuxv1.SshHostKeyResult, error) {
		return sup.CheckOrTrustHostKey(ctx, cfg, trust, expectedFP)
	})
}

func runSshBridge(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	if locallisten.IsLocal(c.HubURL) {
		return nil, cli.Usagef("local SSH bridge cannot target local-IPC Hub socket %q directly", c.HubURL).
			WithHint(`use "leapmux ssh connect %s" through the local Solo gateway Worker, or pass --hub <https-url> for a Distributed Hub`, target)
	}

	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	mgr.OnStatusChange = func(st *leapmuxv1.SshHostStatus) {
		if inv.Printer != nil && inv.Printer.Format == cli.FormatText && st != nil && st.GetStageDetail() != "" {
			_ = inv.Printer.Notice("ssh bridge: %s", st.GetStageDetail())
		}
	}

	var baseCfg *leapmuxv1.SshHostConfig
	if existing, lErr := mgr.ListSaved(s.ctx); lErr == nil {
		if saved, _ := control.ResolveSshHostInSlice(existing, target); saved != nil {
			baseCfg = saved.GetConfig()
		}
	}
	cfg, err := buildSshConfigFromFlags(inv, target, baseCfg)
	if err != nil {
		return nil, err
	}
	cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE

	connectCtx, connectCancel := context.WithTimeout(s.ctx, defaultSshConnectTimeout)
	host, cleanup, err := connectLocalSshWithPrompt(connectCtx, inv, mgr, control.LocalConnectOptions{
		Config:             cfg,
		OverrideBinaryPath: stringFlag(inv, "worker-binary"),
		TrustHostKey:       boolFlag(inv, "trust-host-key"),
		WaitOnline:         true,
	}, true)
	connectCancel()
	if err != nil {
		return nil, err
	}
	defer func() {
		if cleanup != nil {
			_ = cleanup()
		}
	}()

	if inv.Printer != nil {
		_ = inv.Printer.Notice("bridging SSH host %s as Worker %s; press Ctrl-C to stop", cfg.GetTarget(), host.GetWorkerId())
	}
	<-s.ctx.Done()
	return sshBridgeResult{
		ID:       host.GetId(),
		Target:   cfg.GetTarget(),
		WorkerID: host.GetWorkerId(),
		Stopped:  true,
	}, nil
}
