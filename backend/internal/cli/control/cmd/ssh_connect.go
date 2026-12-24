package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func canPromptSshInteractive(inv *cli.Invocation) bool {
	if inv != nil && inv.Printer != nil && inv.Printer.Format != cli.FormatText {
		return false
	}
	in := os.Stdin
	if inv != nil && inv.Stdin != nil {
		f, ok := inv.Stdin.(*os.File)
		if !ok {
			return false
		}
		in = f
	}
	return control.PromptsAllowedFor(in)
}

func promptTrustHostKey(inv *cli.Invocation, label, endpoint, keyType, fingerprint string) (bool, error) {
	errOut := errOutOf(inv)
	if errOut == nil {
		errOut = os.Stderr
	}
	in := inv.Stdin
	if in == nil {
		in = os.Stdin
	}
	_, _ = fmt.Fprintf(errOut, "First time connecting to %q.\n", termsanitize.SingleLine(label))
	_, _ = fmt.Fprintf(errOut, "  Host:        %s\n", termsanitize.SingleLine(endpoint))
	_, _ = fmt.Fprintf(errOut, "  Key type:    %s\n", termsanitize.SingleLine(keyType))
	_, _ = fmt.Fprintf(errOut, "  Fingerprint: %s\n", termsanitize.SingleLine(fingerprint))
	_, _ = fmt.Fprintf(errOut, "Trust this host key? [y/N]: ")
	line, err := cli.ReadLine(inv.Context, in)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

func sshErrorKnownHostsEntry(err error) string {
	if se, ok := errors.AsType[*sshworker.SshError](err); ok {
		return se.HostKeyKnownHostsEntry
	}
	return ""
}

func formatKnownHostsResetEntry(knownHostsEntry, target string) string {
	entry := strings.TrimSpace(knownHostsEntry)
	if entry == "" {
		if parsed, err := sshworker.ParseTarget(strings.TrimSpace(target)); err == nil {
			if parsed.Port > 0 && parsed.Port != 22 {
				entry = fmt.Sprintf("[%s]:%d", parsed.Host, parsed.Port)
			} else {
				entry = parsed.Host
			}
		} else {
			entry = strings.TrimSpace(target)
		}
	}
	if entry == "" {
		return "<host>"
	}
	return shellquote.POSIX.Arg(entry)
}

func hostKeyChangedCLIError(target, knownHostsEntry, keyType, fingerprint string) error {
	msg := fmt.Sprintf("SSH host key for %q has changed; connection refused", target)
	if fingerprint != "" {
		msg += fmt.Sprintf(" (presented %s %s)", keyType, fingerprint)
	}
	return cli.Newf(cli.CodePermissionDenied, "%s", msg).
		WithHint(`verify the server key with its administrator, then remove the old entry on the machine running OpenSSH with "ssh-keygen -R %s" (pass -f <file> for a custom known_hosts file)`, formatKnownHostsResetEntry(knownHostsEntry, target))
}

func commandSupportsTrustHostKeyFlag(inv *cli.Invocation) bool {
	return inv != nil && inv.Command != nil && inv.Command.Flags().Lookup("trust-host-key") != nil
}

func hostKeyUnknownCLIError(inv *cli.Invocation, target, keyType, fingerprint string) error {
	msg := fmt.Sprintf("SSH host key for %q is unknown", target)
	if fingerprint != "" {
		msg += fmt.Sprintf(" (%s %s)", keyType, fingerprint)
	}
	err := cli.Newf(cli.CodePermissionDenied, "%s", msg)
	if fingerprint != "" && commandSupportsTrustHostKeyFlag(inv) {
		return err.WithHint(`verify and trust it with "leapmux ssh trust %s" or pass --trust-host-key`, target)
	}
	return err.WithHint(`verify and trust it with "leapmux ssh trust %s"`, target)
}

func confirmTrustUnknownHostKey(
	inv *cli.Invocation,
	label, endpoint, keyType, fingerprint string,
	autoTrust bool,
	nonInteractiveErr error,
	abortedMsg string,
) error {
	if autoTrust {
		return nil
	}
	if !canPromptSshInteractive(inv) {
		return nonInteractiveErr
	}
	if label == "" {
		label = endpoint
	}
	ok, err := promptTrustHostKey(inv, label, endpoint, keyType, fingerprint)
	if err != nil {
		return err
	}
	if !ok {
		return cli.Newf(cli.CodePermissionDenied, "%s", abortedMsg)
	}
	return nil
}

// preTrustGatewayHostKey inspects the remote host key on an already-open
// gateway Worker channel without running remote shell commands when a caller
// asks for `--trust-host-key --no-wait` (async connect does not surface
// HOST_KEY_UNKNOWN synchronously). Returns the verified fingerprint to pass on
// the async connect request, or empty string when the host key is already
// trusted.
func preTrustGatewayHostKey(
	ctx context.Context,
	call workerCall,
	cfg *leapmuxv1.SshHostConfig,
) (trust bool, expectedFP string, err error) {
	var resp leapmuxv1.TrustSshHostKeyResponse
	if err := call.Call(ctx, leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, &leapmuxv1.TrustSshHostKeyRequest{
		Config: cfg,
		Trust:  false,
	}, &resp); err != nil {
		return false, "", err
	}
	res := resp.GetResult()
	hk := res.GetHostKey()
	switch res.GetState() {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		return false, "", hostKeyChangedCLIError(cfg.GetTarget(), hk.GetKnownHostsEntry(), hk.GetKeyType(), hk.GetFingerprint())
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
		fp := hk.GetFingerprint()
		if fp == "" {
			return false, "", hostKeyUnknownCLIError(nil, cfg.GetTarget(), hk.GetKeyType(), fp)
		}
		return true, fp, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
		return false, "", nil
	default:
		return false, "", nil
	}
}

type gatewayConnectOptions struct {
	gateway        sshGateway
	workerOnline   map[string]bool
	existing       *leapmuxv1.SshHost
	config         *leapmuxv1.SshHostConfig
	useEnsure      bool
	forceReconnect bool
	restartWorker  bool
	refreshBinary  bool
	trustFlag      bool
	waitOnline     bool
	abortedMsg     string
}

// connectOrEnsureGatewaySshHost runs EnsureSshHost, UpdateSshHost (with
// connect_now), or ConnectSshHost on a gateway over ONE shared E2EE channel
// with client-side registration key minting, expiresAt-driven keepalive
// extension, deferred revocation, host-key TOFU confirmation,
// REGISTRATION_REQUIRED retry, GetWorker stale-state verification & one-shot
// reset_stale_registration retry, and Hub online liveness waiting.
func connectOrEnsureGatewaySshHost(
	ctx context.Context,
	inv *cli.Invocation,
	c *control.HubClient,
	opts gatewayConnectOptions,
) (*leapmuxv1.SshHost, error) {
	targetCfg := opts.config
	if targetCfg == nil && opts.existing != nil {
		targetCfg = opts.existing.GetConfig()
	}
	label := targetCfg.GetDisplayName()
	target := targetCfg.GetTarget()

	var (
		keeper           *sshRegKeyKeeper
		keepKeyOnSuccess bool
	)
	defer func() {
		if keeper != nil {
			keeper.stop(!keepKeyOnSuccess)
		}
	}()
	ensureKey := func() (string, error) {
		if keeper != nil && keeper.key != "" {
			return keeper.key, nil
		}
		k, err := startSshRegKeyKeeper(ctx, c, sshKeyClock)
		if err != nil {
			return "", err
		}
		keeper = k
		return keeper.key, nil
	}

	var (
		host           *leapmuxv1.SshHost
		needWaitOnline bool
		finalWorkerID  string
	)
	err := withWorkerChannel(ctx, c, opts.gateway.WorkerID, func(call workerCall) error {
		checkHostResponse := func(h *leapmuxv1.SshHost) error {
			if h == nil {
				return errors.New("gateway Worker returned an empty SSH host response")
			}
			st := h.GetStatus()
			if st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				hk := st.GetHostKey()
				return hostKeyChangedCLIError(target, hk.GetKnownHostsEntry(), hk.GetKeyType(), hk.GetFingerprint())
			}
			return nil
		}
		connectHost := func(req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.SshHost, error) {
			var resp leapmuxv1.ConnectSshHostResponse
			if err := call.Call(ctx, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, req, &resp); err != nil {
				return nil, err
			}
			h := resp.GetHost()
			if err := checkHostResponse(h); err != nil {
				return nil, err
			}
			return h, nil
		}
		extractConnectedWorkerID := func(h *leapmuxv1.SshHost) (string, error) {
			if h.GetStatus().GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR {
				msg := cmp.Or(h.GetStatus().GetErrorMessage(), "SSH connection failed")
				return "", cli.Newf(cli.CodeInternal, "%s", msg)
			}
			wid := strings.TrimSpace(h.GetWorkerId())
			if wid == "" {
				return "", cli.Newf(cli.CodeUnavailable, "SSH host %q connected without a registered Worker ID", target)
			}
			return wid, nil
		}

		needUpdate := opts.useEnsure && opts.existing != nil && opts.config != nil && !proto.Equal(opts.existing.GetConfig(), opts.config)

		// Mint a registration key proactively when the host has no known
		// registered Hub Worker yet (or when connection fields are changing and
		// will clear the previous server's worker_id); start keyless when
		// existing.worker_id is present in the Hub Worker list so warm
		// reconnects never mint an unnecessary key.
		var regKey string
		existingWorkerID := ""
		if opts.existing != nil && (!needUpdate || !sshworker.ConnectionFieldsChanged(opts.existing.GetConfig(), opts.config)) {
			existingWorkerID = strings.TrimSpace(opts.existing.GetWorkerId())
		}
		if _, known := opts.workerOnline[existingWorkerID]; existingWorkerID == "" || !known {
			var kErr error
			regKey, kErr = ensureKey()
			if kErr != nil {
				return kErr
			}
		}

		var (
			initTrust bool
			initFP    string
		)
		if opts.trustFlag && !opts.waitOnline && targetCfg != nil {
			var pErr error
			initTrust, initFP, pErr = preTrustGatewayHostKey(ctx, call, targetCfg)
			if pErr != nil {
				return pErr
			}
		}

		buildConnectOpts := func(trustHostKey bool, expectedFP string) *leapmuxv1.SshConnectOptions {
			return &leapmuxv1.SshConnectOptions{
				TrustHostKey:               trustHostKey,
				ExpectedHostKeyFingerprint: expectedFP,
				WaitBootstrapped:           opts.waitOnline,
				RegistrationKey:            regKey,
			}
		}
		initConnectOpts := buildConnectOpts(initTrust, initFP)
		switch {
		case needUpdate:
			var resp leapmuxv1.UpdateSshHostResponse
			if err := call.Call(ctx, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
				Id:         opts.existing.GetId(),
				Config:     opts.config,
				ConnectNow: true,
				Options:    initConnectOpts,
			}, &resp); err != nil {
				return err
			}
			host = resp.GetHost()
			if err := checkHostResponse(host); err != nil {
				return err
			}
		case opts.useEnsure:
			var resp leapmuxv1.EnsureSshHostResponse
			if err := call.Call(ctx, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
				Config:  opts.config,
				Options: initConnectOpts,
			}, &resp); err != nil {
				return err
			}
			host = resp.GetHost()
			if err := checkHostResponse(host); err != nil {
				return err
			}
		default:
			var cErr error
			host, cErr = connectHost(&leapmuxv1.ConnectSshHostRequest{
				Id:             opts.existing.GetId(),
				Options:        initConnectOpts,
				ForceReconnect: opts.forceReconnect,
				RestartWorker:  opts.restartWorker,
				RefreshBinary:  opts.refreshBinary,
			})
			if cErr != nil {
				return cErr
			}
		}

		// Handle HOST_KEY_UNKNOWN with --trust-host-key or interactive confirmation.
		if st := host.GetStatus(); st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN {
			hk := st.GetHostKey()
			fp := hk.GetFingerprint()
			keyType := hk.GetKeyType()
			if fp == "" {
				return hostKeyUnknownCLIError(inv, target, keyType, fp)
			}
			if err := confirmTrustUnknownHostKey(
				inv, label, target, keyType, fp, opts.trustFlag,
				hostKeyUnknownCLIError(inv, target, keyType, fp),
				opts.abortedMsg,
			); err != nil {
				return err
			}
			var retryErr error
			host, retryErr = connectHost(&leapmuxv1.ConnectSshHostRequest{
				Id:             host.GetId(),
				ForceReconnect: opts.forceReconnect,
				RestartWorker:  opts.restartWorker,
				RefreshBinary:  opts.refreshBinary,
				Options:        buildConnectOpts(true, fp),
			})
			if retryErr != nil {
				return retryErr
			}
		}

		// Handle REGISTRATION_REQUIRED (at most one retry) by minting a key and retrying.
		if host.GetStatus().GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED {
			var kErr error
			regKey, kErr = ensureKey()
			if kErr != nil {
				return kErr
			}
			var retryErr error
			// Omit ForceReconnect on ordinary reconnect retries so the gateway
			// Supervisor can hand off its parked awaitingReg session instead of
			// dialing a second SSH connection. Keep ForceReconnect when
			// RestartWorker or RefreshBinary requires it.
			host, retryErr = connectHost(&leapmuxv1.ConnectSshHostRequest{
				Id:             host.GetId(),
				ForceReconnect: opts.restartWorker || opts.refreshBinary,
				RestartWorker:  opts.restartWorker,
				RefreshBinary:  opts.refreshBinary,
				Options:        buildConnectOpts(false, ""),
			})
			if retryErr != nil {
				return retryErr
			}
		}

		if !opts.waitOnline {
			// Leave a minted key alive for the in-flight async bootstrap on the gateway Worker.
			keepKeyOnSuccess = true
			return nil
		}

		workerID, err := extractConnectedWorkerID(host)
		if err != nil {
			return err
		}

		// Verify the reported Worker exists on Hub; if Hub returns NotFound, the
		// remote state.json is stale — mint a key (if none is held) and retry once
		// with reset_stale_registration: true.
		wkResp, wkErr := c.WorkerManagementService().GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
		if wkErr != nil && connect.CodeOf(wkErr) == connect.CodeNotFound {
			var kErr error
			regKey, kErr = ensureKey()
			if kErr != nil {
				return kErr
			}
			var resetErr error
			host, resetErr = connectHost(&leapmuxv1.ConnectSshHostRequest{
				Id: host.GetId(),
				Options: &leapmuxv1.SshConnectOptions{
					WaitBootstrapped:       true,
					RegistrationKey:        regKey,
					ResetStaleRegistration: true,
				},
			})
			if resetErr != nil {
				return resetErr
			}
			workerID, err = extractConnectedWorkerID(host)
			if err != nil {
				return err
			}
			wkResp, wkErr = c.WorkerManagementService().GetWorker(ctx, &leapmuxv1.GetWorkerRequest{WorkerId: workerID})
		}
		if wkErr != nil {
			return wkErr
		}
		finalWorkerID = workerID
		needWaitOnline = !wkResp.GetWorker().GetOnline()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if needWaitOnline {
		cb := sshworker.NewConnectRegistrationCallbacks(sshworker.ConnectRegistrationCallbacksConfig{
			Client: c.WorkerManagementService(),
		})
		if err := cb.WaitWorkerOnline(ctx, finalWorkerID); err != nil {
			return nil, err
		}
	}
	return host, nil
}

func buildSshConfigFromFlags(inv *cli.Invocation, target string, base *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHostConfig, error) {
	var cfg *leapmuxv1.SshHostConfig
	if base != nil {
		cfg = proto.CloneOf(base)
	} else {
		cfg = &leapmuxv1.SshHostConfig{
			Target:        strings.TrimSpace(target),
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		}
	}
	if inv.Changed("name") {
		cfg.DisplayName = strings.TrimSpace(stringFlag(inv, "name"))
	}
	if inv.Changed("user") {
		cfg.User = strings.TrimSpace(stringFlag(inv, "user"))
	}
	if port, err := sshPortFlag(inv); err != nil {
		return nil, err
	} else if port > 0 {
		cfg.Port = port
	}
	if inv.Changed("identity") {
		cfg.IdentityFile = strings.TrimSpace(stringFlag(inv, "identity"))
	}
	if inv.Changed("proxy-jump") {
		cfg.ProxyJump = strings.TrimSpace(stringFlag(inv, "proxy-jump"))
	}
	if inv.Changed("remote-dir") {
		cfg.RemoteDataDir = strings.TrimSpace(stringFlag(inv, "remote-dir"))
	}
	if inv.Changed("binary-source") {
		src, err := parseSshBinarySource(stringFlag(inv, "binary-source"))
		if err != nil {
			return nil, err
		}
		cfg.BinarySource = src
	}
	if inv.Changed("transport") {
		tr, err := parseSshTransportMode(stringFlag(inv, "transport"))
		if err != nil {
			return nil, err
		}
		cfg.TransportMode = tr
	}
	if inv.Changed("auto-connect") {
		cfg.AutoConnect = boolFlag(inv, "auto-connect")
	}
	if inv.Changed("forward-agent") {
		cfg.ForwardAgent = boolFlag(inv, "forward-agent")
	}
	if inv.Changed("ssh-option") {
		cfg.ExtraSshOptions = inv.StringArray("ssh-option")
	}
	if err := sshworker.ValidateConfig(cfg); err != nil {
		return nil, cli.Usagef("invalid SSH host configuration: %v", err)
	}
	return cfg, nil
}

// resolveGatewayForTarget resolves which gateway Worker (if any) handles target
// along with any existing saved host entry and Hub Worker online-status map.
func resolveGatewayForTarget(
	ctx context.Context,
	c *control.HubClient,
	target string,
	viaRef string,
	viaChanged bool,
) (gw sshGateway, existing *leapmuxv1.SshHost, workerOnline map[string]bool, hasGateway bool, err error) {
	entries, gateways, workers, err := listManagedSshHosts(ctx, c, viaRef, viaChanged)
	if err != nil {
		return sshGateway{}, nil, nil, false, err
	}
	workerOnline = workerOnlineStatusMap(workers)

	if len(gateways) == 0 {
		if matched, ok, mErr := matchManagedSshHost(entries, target); mErr != nil {
			return sshGateway{}, nil, nil, false, mErr
		} else if ok {
			existing = matched.Host
		}
		return sshGateway{}, existing, workerOnline, false, nil
	}

	if matched, ok, mErr := matchManagedSshHost(entries, target); mErr != nil {
		return sshGateway{}, nil, nil, false, mErr
	} else if ok {
		return matched.Gateway, matched.Host, workerOnline, true, nil
	}

	selected, err := selectDefaultGateway(gateways)
	if err != nil {
		return sshGateway{}, nil, nil, false, err
	}
	return selected, nil, workerOnline, true, nil
}

func runSshConnect(inv *cli.Invocation) (any, error) {
	if err := rejectSshMutationInsideTab(); err != nil {
		return nil, err
	}
	target, err := requireNonEmptyArg(inv, "target")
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

	gw, existing, workerOnline, hasGateway, err := resolveGatewayForTarget(ctx, c, target, viaRef, viaChanged)
	if err != nil {
		return nil, err
	}

	workerBinary := strings.TrimSpace(stringFlag(inv, "worker-binary"))
	if workerBinary != "" && hasGateway {
		return nil, cli.Usagef("--worker-binary is only supported for CLI local fallback or ssh bridge (not when routing through a gateway Worker)").
			WithHint("set LEAPMUX_SSH_WORKER_BINARY on the gateway Worker process to override the uploaded Worker binary")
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
	noWait := boolFlag(inv, "no-wait")

	if hasGateway {
		host, err := connectOrEnsureGatewaySshHost(ctx, inv, c, gatewayConnectOptions{
			gateway:      gw,
			workerOnline: workerOnline,
			existing:     existing,
			config:       cfg,
			useEnsure:    true,
			trustFlag:    trustFlag,
			waitOnline:   !noWait,
			abortedMsg:   "host key not trusted; connection aborted",
		})
		if err != nil {
			return nil, err
		}
		return sshHostRowOf(host, gw), nil
	}

	// Zero online SSH gateways: run locally via LocalSshManager fallback.
	return connectLocalSshFallback(ctx, inv, c, localSshFallbackOptions{
		cfg:          cfg,
		workerBinary: workerBinary,
		trustFlag:    trustFlag,
		noWait:       noWait,
		bridgeHint:   fmt.Sprintf(`run "leapmux ssh bridge %s" to hold the SSH bridge open, pass --transport direct if the remote host can reach the Hub directly, or start an SSH-enabled Worker`, target),
	})
}

type localSshFallbackOptions struct {
	cfg           *leapmuxv1.SshHostConfig
	workerBinary  string
	trustFlag     bool
	noWait        bool
	restartWorker bool
	refreshBinary bool
	bridgeHint    string
}

func connectLocalSshFallback(
	ctx context.Context,
	inv *cli.Invocation,
	c *control.HubClient,
	opts localSshFallbackOptions,
) (any, error) {
	mgr, err := control.NewLocalSshManager(c, nil)
	if err != nil {
		return nil, err
	}
	if opts.cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE {
		return nil, cli.Usagef("no online SSH-capable gateway Worker is available; persistent SSH bridge mode must stay running in the foreground").
			WithHint("%s", opts.bridgeHint)
	}
	host, cleanup, err := connectLocalSshWithPrompt(ctx, inv, mgr, control.LocalConnectOptions{
		Config:             opts.cfg,
		OverrideBinaryPath: opts.workerBinary,
		TrustHostKey:       opts.trustFlag,
		WaitOnline:         !opts.noWait,
		ForceDirect:        opts.cfg.GetTransportMode() == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		RestartWorker:      opts.restartWorker,
		RefreshBinary:      opts.refreshBinary,
	}, false)
	if cleanup != nil {
		_ = cleanup()
	}
	if err != nil {
		return nil, err
	}
	return sshHostRowOf(host, sshGateway{}), nil
}

func connectLocalSshWithPrompt(
	ctx context.Context,
	inv *cli.Invocation,
	mgr *control.LocalSshManager,
	opts control.LocalConnectOptions,
	forceBridge bool,
) (*leapmuxv1.SshHost, func() error, error) {
	host, cleanup, err := mgr.StartBridge(ctx, opts, forceBridge)
	if err == nil {
		return host, cleanup, nil
	}
	code := sshworker.ErrorCodeOf(err)
	st := host.GetStatus()
	hk := st.GetHostKey()
	if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED || st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
		return nil, nil, hostKeyChangedCLIError(opts.Config.GetTarget(), cmp.Or(hk.GetKnownHostsEntry(), sshErrorKnownHostsEntry(err)), hk.GetKeyType(), hk.GetFingerprint())
	}
	if code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN {
		fp := hk.GetFingerprint()
		keyType := hk.GetKeyType()
		if fp == "" {
			if probe, pErr := sshworker.ProbeHostKey(ctx, mgr.Runner, opts.Config); pErr == nil {
				fp = probe.Fingerprint
				keyType = probe.KeyType
			}
		}
		if fp == "" {
			return nil, nil, hostKeyUnknownCLIError(inv, opts.Config.GetTarget(), keyType, fp)
		}
		if err := confirmTrustUnknownHostKey(
			inv, opts.Config.GetDisplayName(), opts.Config.GetTarget(), keyType, fp, opts.TrustHostKey,
			hostKeyUnknownCLIError(inv, opts.Config.GetTarget(), keyType, fp),
			"host key not trusted; connection aborted",
		); err != nil {
			return nil, nil, err
		}
		retryOpts := opts
		retryOpts.TrustHostKey = true
		retryOpts.ExpectedHostKeyFingerprint = fp
		host, cleanup, err = mgr.StartBridge(ctx, retryOpts, forceBridge)
		if err != nil {
			if sshworker.ErrorCodeOf(err) == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				retryHK := host.GetStatus().GetHostKey()
				return nil, nil, hostKeyChangedCLIError(opts.Config.GetTarget(), cmp.Or(retryHK.GetKnownHostsEntry(), sshErrorKnownHostsEntry(err)), retryHK.GetKeyType(), retryHK.GetFingerprint())
			}
			return nil, nil, err
		}
		return host, cleanup, nil
	}
	return nil, nil, err
}
