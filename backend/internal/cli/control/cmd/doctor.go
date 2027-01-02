package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/leapmux/leapmux/util/version"
)

// doctorCheckTimeout caps each independent doctor RPC check so one slow check
// cannot exhaust the deadline of another.
const doctorCheckTimeout = 5 * time.Second

// Test seam for deterministic OpenSSH concurrency tests.
var detectDoctorOpenSSH = sshworker.DetectSSH

func newDoctorCommand(workerTimeout time.Duration) *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:              "doctor",
		Short:            "Check local daemons, Hub connectivity, auth, pins, and online Workers",
		QuietUnsupported: true,
		Next: []string{
			"leapmux tree",
			"leapmux worker list",
			"leapmux auth status",
		},
		Examples: []cli.Example{
			{Command: "leapmux doctor"},
			{Comment: "Inspect diagnostics as JSON.", Command: "leapmux doctor --json"},
			{Comment: "Check one coding agent across your Workers.", Command: "leapmux doctor --provider codex"},
			{Comment: "Check every coding agent on one Worker.", Command: "leapmux doctor --provider all --worker self"},
			{Comment: "Check Computer Use companion, permissions, and hardware encoders across Workers.", Command: "leapmux doctor --computer"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("provider", "", `check one agent provider (such as codex) or "all"`)
			fs.Bool("computer", false, "check Computer Use companion, permissions, policy, and hardware encoders on Workers")
			addWorkerFilterFlag(fs)
			fs.Bool("refresh", false, "ignore cached provider probes of the last minute (requires --provider)")
		},
		FlagComplete: map[string]cobra.CompletionFunc{
			"provider": completeDoctorProviderFlag,
		},
		Run: func(inv *cli.Invocation) (any, error) {
			return runDoctor(inv, workerTimeout)
		},
	}), commandSshPolicy{
		temporaryCheck: func(inv *cli.Invocation) (bool, bool) {
			return inv.Changed("provider") || boolFlag(inv, "computer"), false
		},
	})
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "fail", "info"
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

type doctorWorkerCheck struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Online    bool   `json:"online"`
	PingMS    *int64 `json:"ping_ms,omitempty"`
	Version   string `json:"version,omitempty"`
	Providers *int   `json:"providers,omitempty"`
	Shells    *int   `json:"shells,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
}

type doctorSshHostCheck struct {
	ID       string `json:"id"`
	Target   string `json:"target"`
	Name     string `json:"name,omitempty"`
	State    string `json:"state"`
	WorkerID string `json:"worker_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

type doctorReport struct {
	CLIVersion string               `json:"cli_version"`
	Healthy    bool                 `json:"healthy"`
	Checks     []doctorCheck        `json:"checks"`
	Workers    []doctorWorkerCheck  `json:"workers,omitempty"`
	SshHosts   []doctorSshHostCheck `json:"ssh_hosts,omitempty"`
}

func (r doctorReport) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "LeapMux doctor (CLI %s)\n\n", termsanitize.SingleLine(r.CLIVersion)); err != nil {
		return err
	}
	for _, chk := range r.Checks {
		tag := "[" + chk.Status + "]"
		if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, termsanitize.SingleLine(chk.Name), termsanitize.SingleLine(chk.Detail)); err != nil {
			return err
		}
		if chk.Fix != "" {
			if _, err := fmt.Fprintf(w, "         fix: %s\n", termsanitize.SingleLine(chk.Fix)); err != nil {
				return err
			}
		}
	}
	if len(r.Workers) > 0 {
		if _, err := fmt.Fprintln(w, "\nWorkers:"); err != nil {
			return err
		}
		for _, wk := range r.Workers {
			label := wk.Name
			if label == "" {
				label = cli.ShortID(wk.ID)
			}
			if !wk.Online {
				if _, err := fmt.Fprintf(w, "  [warn] %-18s offline\n", termsanitize.SingleLine(label)); err != nil {
					return err
				}
				continue
			}
			if wk.Error != "" {
				if _, err := fmt.Fprintf(w, "  [fail] %-18s %s\n", termsanitize.SingleLine(label), termsanitize.SingleLine(wk.Error)); err != nil {
					return err
				}
				continue
			}
			tag := "[" + wk.Status + "]"
			var parts []string
			if wk.PingMS != nil {
				parts = append(parts, fmt.Sprintf("ping=%dms", *wk.PingMS))
			}
			if wk.Providers != nil {
				parts = append(parts, fmt.Sprintf("providers=%d", *wk.Providers))
			}
			if wk.Shells != nil {
				parts = append(parts, fmt.Sprintf("shells=%d", *wk.Shells))
			}
			if wk.Version != "" {
				parts = append(parts, "version="+termsanitize.SingleLine(wk.Version))
			}
			if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, termsanitize.SingleLine(label), strings.Join(parts, "  ")); err != nil {
				return err
			}
			if wk.Status == "warn" && wk.Version != "" && wk.Version != r.CLIVersion {
				var sshFixTarget string
				for _, host := range r.SshHosts {
					if host.WorkerID != "" && host.WorkerID == wk.ID {
						sshFixTarget = cmp.Or(host.Name, host.Target)
						break
					}
				}
				if sshFixTarget != "" {
					quotedTarget := shellquote.ForOS(runtime.GOOS).Arg(termsanitize.SingleLine(sshFixTarget))
					if _, err := fmt.Fprintf(w, "         fix: run \"leapmux ssh update %s\" to update and restart this SSH Worker (CLI is %s)\n", quotedTarget, termsanitize.SingleLine(r.CLIVersion)); err != nil {
						return err
					}
				} else if _, err := fmt.Fprintf(w, "         fix: upgrade Worker or CLI so versions match (CLI is %s)\n", termsanitize.SingleLine(r.CLIVersion)); err != nil {
					return err
				}
			}
		}
	}
	if len(r.SshHosts) > 0 {
		if _, err := fmt.Fprintln(w, "\nSSH hosts:"); err != nil {
			return err
		}
		for _, host := range r.SshHosts {
			label := cmp.Or(host.Name, host.Target)
			tag := "[info]"
			switch host.State {
			case "connected":
				tag = "[ok]"
			case "connecting", "reconnecting":
				tag = "[warn]"
			case "error":
				tag = "[fail]"
			}
			detail := host.State
			if host.Target != "" && host.Target != label {
				detail = host.Target + "  " + detail
			}
			if host.Error != "" {
				detail += " (" + host.Error + ")"
			}
			if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, termsanitize.SingleLine(label), termsanitize.SingleLine(detail)); err != nil {
				return err
			}
		}
	}
	return nil
}

func runDoctor(inv *cli.Invocation, workerTimeout time.Duration) (any, error) {
	providerRaw := strings.TrimSpace(stringFlag(inv, "provider"))
	computerMode := boolFlag(inv, "computer")
	hasWorker := inv.Changed(workerFlag)
	refresh := boolFlag(inv, "refresh")
	if computerMode && (providerRaw != "" || inv.Changed("provider")) {
		return nil, cli.Usagef("--computer and --provider exclude each other")
	}
	if computerMode {
		if refresh {
			return nil, cli.Usagef("--refresh requires --provider")
		}
		return runDoctorComputer(inv, workerTimeout)
	}
	if providerRaw != "" || inv.Changed("provider") {
		if providerRaw == "" {
			return nil, cli.Usagef("--provider requires a provider name or \"all\"")
		}
		return runDoctorProvider(inv, providerRaw, refresh)
	}
	if hasWorker || refresh {
		return nil, cli.Usagef("--worker requires --provider or --computer, and --refresh requires --provider")
	}

	report := doctorReport{
		CLIVersion: version.Format(),
		Healthy:    true,
	}
	addCheck := func(chk doctorCheck) {
		if chk.Status == "fail" {
			report.Healthy = false
		}
		report.Checks = append(report.Checks, chk)
	}

	for _, spelling := range []string{"leapmux", "lmx"} {
		detail := "No command found on this process PATH."
		if file, err := exec.LookPath(spelling); err == nil {
			detail = file
		}
		addCheck(doctorCheck{Name: "devtools_" + spelling, Status: "info", Detail: detail})
	}

	// 1. Start OpenSSH detection concurrently so it overlaps local daemon
	// probes, client/auth setup, and post-auth checks.
	var (
		opensshCheck doctorCheck
		opensshDone  = make(chan struct{})
	)
	go func() {
		defer close(opensshDone)
		opensshCheck = checkDoctorOpenSSH(inv.Context)
	}()

	localDaemonsCheck := checkLocalDaemons(inv.Context)

	// 2. Client / Hub / Auth resolution.
	c, err := newClient(inv)
	if err != nil {
		<-opensshDone
		addCheck(localDaemonsCheck)
		addCheck(opensshCheck)
		addCheck(doctorCheck{
			Name:   "connection",
			Status: "fail",
			Detail: err.Error(),
			Fix:    `run "leapmux up" to start a local instance, or "leapmux auth login --hub <url>" to sign in`,
		})
		return finishDoctorReport(inv, report)
	}

	var (
		hc         *control.HubClient
		pinHubURL  string
		isAdmin    bool
		connCheck  doctorCheck
		authChecks []doctorCheck
	)
	switch peer := c.(type) {
	case *control.WorkerIPCClient:
		connDetail := "connected through local tab IPC socket"
		if envHub := strings.TrimSpace(os.Getenv("LEAPMUX_HUB")); envHub != "" {
			connDetail += fmt.Sprintf(" ($LEAPMUX_HUB=%s ignored; $LEAPMUX_CONTROL_SOCK takes precedence)", envHub)
		}
		connCheck = doctorCheck{
			Name:   "connection",
			Status: "ok",
			Detail: connDetail,
		}
		directAuthCheck, directHub := checkDoctorTabDirectHubAuth()
		authChecks = append(authChecks, directAuthCheck)
		pinHubURL = directHub
	case *control.HubClient:
		hc = peer
		pinHubURL = hc.HubURL
		connCheck = doctorCheck{
			Name:   "connection",
			Status: "ok",
			Detail: "Hub " + hc.HubURL,
		}
		authCheck, confirmedAdmin := checkDoctorAuth(inv.Context, hc)
		isAdmin = confirmedAdmin
		authChecks = append(authChecks, authCheck)
	}

	// 3. Independent post-auth checks run concurrently with separate deadlines
	// derived from inv.Context, then append in deterministic order.
	var (
		adminNetCheck *doctorCheck
		hubCheck      doctorCheck
		pinsCheck     *doctorCheck
		workersRes    doctorWorkersResult
		sshHostsCheck *doctorCheck
		sshReports    []doctorSshHostCheck
		wg            sync.WaitGroup
	)
	if hc != nil && isAdmin {
		wg.Go(func() {
			adminNetCheck = checkDoctorAdminNetwork(inv.Context, hc)
		})
	}
	wg.Go(func() {
		hubCheck = checkDoctorHubVersion(inv.Context, c)
	})
	if pinHubURL != "" {
		wg.Go(func() {
			chk := checkDoctorPins(inv.Context, pinHubURL)
			pinsCheck = &chk
		})
	}
	wg.Go(func() {
		workersRes = checkDoctorWorkers(inv.Context, c, workerTimeout)
		sshHostsCheck, sshReports = checkDoctorSshHosts(inv.Context, c, workersRes)
	})
	wg.Wait()
	<-opensshDone

	addCheck(localDaemonsCheck)
	addCheck(opensshCheck)
	addCheck(connCheck)
	for _, chk := range authChecks {
		addCheck(chk)
	}
	if adminNetCheck != nil {
		addCheck(*adminNetCheck)
	}
	addCheck(hubCheck)
	if pinsCheck != nil {
		addCheck(*pinsCheck)
	}
	addCheck(workersRes.check)
	report.Workers = workersRes.workers
	if sshHostsCheck != nil {
		addCheck(*sshHostsCheck)
	}
	report.SshHosts = sshReports

	return finishDoctorReport(inv, report)
}

func finishDoctorReport(inv *cli.Invocation, report doctorReport) (any, error) {
	if !report.Healthy {
		if err := inv.Printer.Result(report); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return report, nil
}

func checkDoctorTabDirectHubAuth() (doctorCheck, string) {
	hub, source, err := control.DefaultHubWithSource()
	if err != nil {
		if noHub, ok := errors.AsType[*control.NoHubError](err); ok {
			if noHub.Stored > 1 {
				return doctorCheck{
					Name:   "direct_hub_auth",
					Status: "warn",
					Detail: fmt.Sprintf("no default Hub selected for direct CLI use (%d stored credentials)", noHub.Stored),
					Fix:    `run "leapmux auth use <hub>" to select a default Hub`,
				}, ""
			}
			return doctorCheck{
				Name:   "direct_hub_auth",
				Status: "info",
				Detail: "no direct Hub configured for outside-tab CLI use (tab IPC handles in-tab commands)",
			}, ""
		}
		return doctorCheck{
			Name:   "direct_hub_auth",
			Status: "warn",
			Detail: fmt.Sprintf("could not read direct Hub config: %v", err),
		}, ""
	}

	sourceLabel := doctorHubSourceLabel(source)
	precedenceNote := ""
	if source == control.HubSourceEnv {
		precedenceNote = "; $LEAPMUX_CONTROL_SOCK takes precedence inside this tab"
	}

	creds, loadErr := control.LoadCredentials(hub)
	switch {
	case loadErr == nil && creds != nil:
		userLabel := creds.Username
		if userLabel == "" {
			userLabel = cli.ShortID(creds.UserID)
		}
		exp := creds.ExpiryState(time.Now())
		if exp.RefreshExpired {
			return doctorCheck{
				Name:   "direct_hub_auth",
				Status: "warn",
				Detail: fmt.Sprintf("direct Hub %s (%s): stored credential for %s refresh token expired%s", hub, sourceLabel, userLabel, precedenceNote),
				Fix:    fmt.Sprintf(`run "%s"`, authLoginCommand(hub)),
			}, hub
		}
		if exp.AccessExpired {
			if exp.CanRefresh {
				return doctorCheck{
					Name:   "direct_hub_auth",
					Status: "ok",
					Detail: fmt.Sprintf("direct Hub %s (%s): stored credential for %s (access token expired; will refresh)%s", hub, sourceLabel, userLabel, precedenceNote),
				}, hub
			}
			return doctorCheck{
				Name:   "direct_hub_auth",
				Status: "warn",
				Detail: fmt.Sprintf("direct Hub %s (%s): stored credential for %s access token expired%s", hub, sourceLabel, userLabel, precedenceNote),
				Fix:    fmt.Sprintf(`run "%s"`, authLoginCommand(hub)),
			}, hub
		}
		return doctorCheck{
			Name:   "direct_hub_auth",
			Status: "ok",
			Detail: fmt.Sprintf("direct Hub %s (%s): stored credential for %s%s", hub, sourceLabel, userLabel, precedenceNote),
		}, hub
	case errors.Is(loadErr, control.ErrNotLoggedIn):
		if locallisten.IsLocal(hub) {
			return doctorCheck{
				Name:   "direct_hub_auth",
				Status: "ok",
				Detail: fmt.Sprintf("direct Hub %s (%s): local IPC Hub (no stored credential required)%s", hub, sourceLabel, precedenceNote),
			}, hub
		}
		return doctorCheck{
			Name:   "direct_hub_auth",
			Status: "warn",
			Detail: fmt.Sprintf("direct Hub %s (%s): no stored credential%s", hub, sourceLabel, precedenceNote),
			Fix:    fmt.Sprintf(`run "%s"`, authLoginCommand(hub)),
		}, hub
	default:
		return doctorCheck{
			Name:   "direct_hub_auth",
			Status: "warn",
			Detail: fmt.Sprintf("direct Hub %s (%s): stored credential unreadable (%v)%s", hub, sourceLabel, loadErr, precedenceNote),
			Fix:    fmt.Sprintf(`run "%s" to replace it`, authLoginCommand(hub)),
		}, hub
	}
}

func doctorHubSourceLabel(source control.HubSource) string {
	switch source {
	case control.HubSourceEnv:
		return "$LEAPMUX_HUB"
	case control.HubSourceContext:
		return "context.json"
	case control.HubSourceSingleCredential:
		return "stored credential"
	case control.HubSourceDiscovered:
		return "local Hub discovery"
	default:
		return "configured Hub"
	}
}

func checkDoctorAuth(ctx context.Context, hc *control.HubClient) (doctorCheck, bool) {
	check, err := checkHubSession(ctx, hc)
	if err != nil {
		return doctorCheck{
			Name:   "auth",
			Status: "fail",
			Detail: err.Error(),
			Fix:    fmt.Sprintf(`run "%s"`, authLoginCommand(hc.HubURL)),
		}, false
	}
	if check.Fallback {
		return doctorCheck{
			Name:   "auth",
			Status: "warn",
			Detail: check.Warning,
			Fix:    fmt.Sprintf(`check that %s is reachable, or run "leapmux auth status --hub %s"`, hc.HubURL, hc.HubURL),
		}, false
	}
	user := check.Report.GetUser()
	if hc.UserID == "" && user.GetId() != "" {
		hc.UserID = user.GetId()
	}
	detail := fmt.Sprintf("authenticated as %s (id %s)", user.GetUsername(), cli.ShortID(user.GetId()))
	status := "ok"
	fix := ""
	if creds, cerr := control.LoadCredentials(hc.HubURL); cerr == nil && creds != nil {
		if creds.Scope != "" {
			detail += fmt.Sprintf(", scopes=%s", creds.Scope)
		}
		exp := creds.ExpiryState(time.Now())
		if exp.HasAccessExpiry {
			if exp.AccessExpired {
				status = "warn"
				if exp.CanRefresh {
					detail += " (access token expired; will refresh)"
				} else {
					detail += " (access token expired)"
					fix = fmt.Sprintf(`run "%s"`, authLoginCommand(hc.HubURL))
				}
			} else {
				rem := exp.AccessRemaining.Round(time.Second)
				detail += fmt.Sprintf(", token expires in %s", rem)
			}
		}
		if exp.HasRefreshExpiry {
			if exp.RefreshExpired {
				status = "warn"
				detail += " (refresh token expired)"
				fix = fmt.Sprintf(`run "%s"`, authLoginCommand(hc.HubURL))
			} else if exp.RefreshRemaining <= 24*time.Hour {
				status = "warn"
				if fix == "" {
					fix = fmt.Sprintf(`refresh soon with "%s"`, authLoginCommand(hc.HubURL))
				}
			}
		}
	}
	return doctorCheck{
		Name:   "auth",
		Status: status,
		Detail: detail,
		Fix:    fix,
	}, user.GetIsAdmin()
}

func checkDoctorAdminNetwork(ctx context.Context, hc *control.HubClient) *doctorCheck {
	netCtx, cancel := context.WithTimeout(ctx, doctorCheckTimeout)
	defer cancel()
	netResp, err := hc.AdminNetworkService().GetListenStatus(netCtx, &leapmuxv1.GetListenStatusRequest{})
	if err != nil {
		return nil
	}
	var (
		addrs  []string
		failed []string
	)
	for _, b := range netResp.GetBound() {
		if b.GetError() != "" {
			if b.GetAddress() != "" {
				failed = append(failed, fmt.Sprintf("%s (%s)", b.GetAddress(), b.GetError()))
			} else {
				failed = append(failed, b.GetError())
			}
			continue
		}
		if b.GetAddress() != "" {
			addrs = append(addrs, b.GetAddress())
		}
	}
	addrs = append(addrs, netResp.GetLocalIpcAddresses()...)
	if len(failed) > 0 {
		status := "warn"
		detail := fmt.Sprintf("%d active listener(s): %s; %d failed: %s",
			len(addrs), strings.Join(addrs, ", "), len(failed), strings.Join(failed, ", "))
		if len(addrs) == 0 {
			status = "fail"
			detail = fmt.Sprintf("0 active listeners; %d failed: %s", len(failed), strings.Join(failed, ", "))
		}
		return &doctorCheck{
			Name:   "admin-network",
			Status: status,
			Detail: detail,
			Fix:    `inspect listener errors with "leapmux admin network status"`,
		}
	}
	return &doctorCheck{
		Name:   "admin-network",
		Status: "ok",
		Detail: fmt.Sprintf("%d active listener(s): %s", len(addrs), strings.Join(addrs, ", ")),
	}
}

func checkDoctorHubVersion(ctx context.Context, c control.Peer) doctorCheck {
	hubCtx, cancel := context.WithTimeout(ctx, doctorCheckTimeout)
	defer cancel()
	var sysResp leapmuxv1.GetSystemInfoResponse
	if err := hubCallUnary(hubCtx, c, leapmuxv1connect.SystemServiceGetSystemInfoProcedure, &leapmuxv1.GetSystemInfoRequest{}, &sysResp); err != nil {
		return doctorCheck{
			Name:   "hub",
			Status: "fail",
			Detail: "GetSystemInfo failed: " + err.Error(),
			Fix:    "verify the Hub is running and reachable",
		}
	}
	hubBuild := version.FormatBuild(sysResp.GetBuild())
	if version.CompareBuilds(sysResp.GetBuild(), version.BuildInfoProto()) == version.BuildMismatch {
		return doctorCheck{
			Name:   "hub",
			Status: "warn",
			Detail: fmt.Sprintf("reachable (build %s; CLI is %s)", hubBuild, version.Format()),
			Fix:    "upgrade the older binary so CLI and Hub versions match",
		}
	}
	detail := "reachable"
	if hubBuild != "" {
		detail = "reachable (" + hubBuild + ")"
	}
	return doctorCheck{
		Name:   "hub",
		Status: "ok",
		Detail: detail,
	}
}

func checkDoctorPins(ctx context.Context, hubURL string) doctorCheck {
	pinCtx, cancel := context.WithTimeout(ctx, doctorCheckTimeout)
	defer cancel()
	pins, pinErr := control.NewPinStore(hubURL)
	if pinErr != nil {
		return doctorCheck{
			Name:   "worker-pins",
			Status: "warn",
			Detail: pinErr.Error(),
		}
	}
	entries, listErr := pins.List(pinCtx)
	if listErr != nil {
		return doctorCheck{
			Name:   "worker-pins",
			Status: "fail",
			Detail: "pin store unreadable: " + listErr.Error(),
			Fix:    `inspect pins with "leapmux worker pins list"`,
		}
	}
	return doctorCheck{
		Name:   "worker-pins",
		Status: "ok",
		Detail: pluralize(len(entries), "pinned Worker"),
	}
}

type doctorWorkersResult struct {
	check         doctorCheck
	workers       []doctorWorkerCheck
	gatewayHosts  []*leapmuxv1.SshHost
	gatewayCount  int
	listedWorkers []*leapmuxv1.Worker
}

func checkDoctorWorkers(ctx context.Context, c control.Peer, timeout time.Duration) doctorWorkersResult {
	workerCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	workers, err := listAllWorkers(workerCtx, c)
	if err != nil {
		return doctorWorkersResult{
			check: doctorCheck{
				Name:   "workers",
				Status: "warn",
				Detail: "could not list Workers: " + err.Error(),
			},
		}
	}
	results, gatewayHosts, gatewayCount := probeDoctorWorkers(workerCtx, c, workers)
	onlineCount := 0
	failedCount := 0
	for _, wk := range results {
		if wk.Online {
			onlineCount++
			if wk.Status == "fail" {
				failedCount++
			}
		}
	}
	chk := doctorCheck{
		Name:   "workers",
		Status: "ok",
		Detail: fmt.Sprintf("%d/%d online", onlineCount, len(workers)),
	}
	if failedCount > 0 {
		chk = doctorCheck{
			Name:   "workers",
			Status: "fail",
			Detail: fmt.Sprintf("%d/%d online, %d failed E2EE probe", onlineCount, len(workers), failedCount),
			Fix:    `check Worker logs with "leapmux daemon worker logs" or "leapmux worker pins list"`,
		}
	}
	return doctorWorkersResult{
		check:         chk,
		workers:       results,
		gatewayHosts:  gatewayHosts,
		gatewayCount:  gatewayCount,
		listedWorkers: workers,
	}
}

func checkDoctorOpenSSH(ctx context.Context) doctorCheck {
	vCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	sshBin, ver, available := detectDoctorOpenSSH(vCtx)
	if !available {
		return doctorCheck{
			Name:   "openssh",
			Status: "info",
			Detail: "ssh binary not found in PATH",
			Fix:    "install OpenSSH to connect to remote SSH hosts",
		}
	}
	if ver == "" {
		ver = sshBin
	}
	return doctorCheck{
		Name:   "openssh",
		Status: "ok",
		Detail: ver,
	}
}

func checkDoctorSshHosts(ctx context.Context, c control.Peer, workersRes doctorWorkersResult) (*doctorCheck, []doctorSshHostCheck) {
	var hosts []*leapmuxv1.SshHost
	if workersRes.gatewayCount > 0 {
		hosts = workersRes.gatewayHosts
	} else if hc, ok := c.(*control.HubClient); ok {
		sshCtx, cancel := context.WithTimeout(ctx, doctorCheckTimeout)
		defer cancel()
		mgr, err := control.NewLocalSshManager(hc, nil)
		if err != nil {
			return nil, nil
		}
		var listed []*leapmuxv1.SshHost
		if len(workersRes.listedWorkers) > 0 {
			listed, err = mgr.ListWithOnlineMap(sshCtx, workerOnlineStatusMap(workersRes.listedWorkers))
		} else {
			listed, err = mgr.ListSaved(sshCtx)
		}
		if err != nil {
			return nil, nil
		}
		hosts = listed
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	reports := make([]doctorSshHostCheck, 0, len(hosts))
	connected := 0
	failed := 0
	for _, h := range hosts {
		st := h.GetStatus()
		state := sshStateLabel(st.GetState())
		switch st.GetState() {
		case leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED:
			connected++
		case leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR:
			failed++
		case leapmuxv1.SshHostState_SSH_HOST_STATE_UNSPECIFIED,
			leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING,
			leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING:
		}
		reports = append(reports, doctorSshHostCheck{
			ID:       h.GetId(),
			Target:   h.GetConfig().GetTarget(),
			Name:     h.GetConfig().GetDisplayName(),
			State:    state,
			WorkerID: h.GetWorkerId(),
			Error:    st.GetErrorMessage(),
		})
	}
	status := "ok"
	fix := ""
	detail := fmt.Sprintf("%d/%d connected", connected, len(hosts))
	if failed > 0 {
		status = "warn"
		detail = fmt.Sprintf("%d/%d connected, %d error", connected, len(hosts), failed)
		fix = `inspect failing hosts with "leapmux ssh list"`
	}
	return &doctorCheck{
		Name:   "ssh-hosts",
		Status: status,
		Detail: detail,
		Fix:    fix,
	}, reports
}

// checkLocalDaemons reports the local daemons that run in the data directory
// of their mode, as `leapmux daemon <mode> status` selects it without flags. A
// daemon that holds its lock but does not answer gives a warning, because it is
// not a stopped one.
func checkLocalDaemons(ctx context.Context) doctorCheck {
	instances, err := control.LocalInstances(control.ModeSolo, control.ModeHub, control.ModeWorker, control.ModeDev)
	if err != nil {
		return doctorCheck{Name: "local-daemons", Status: "info", Detail: "no local instance to probe: " + err.Error()}
	}
	// Only a daemon that does not answer uses up this time. Without a daemon, the probe reads local files only.
	probeCtx, cancel := context.WithTimeout(ctx, doctorCheckTimeout)
	defer cancel()
	up := make([]bool, len(instances))
	probeErrs := make([]error, len(instances))
	var wg sync.WaitGroup
	for i, instance := range instances {
		if instance.Err != nil {
			continue
		}
		wg.Go(func() {
			st, err := lifecycle.Observe(probeCtx, instance.DataDir)
			up[i], probeErrs[i] = err == nil && st.Process.State == lifecycle.ProcessRunning, err
		})
	}
	wg.Wait()
	var running, unread, unselected []string
	for i, instance := range instances {
		switch {
		case instance.Err != nil:
			unselected = append(unselected, instance.Mode+" ("+instance.Err.Error()+")")
		case probeErrs[i] != nil:
			unread = append(unread, instance.Mode+" ("+probeErrs[i].Error()+")")
		case up[i]:
			running = append(running, instance.Mode)
		}
	}
	check := doctorCheck{Name: "local-daemons", Status: "info"}
	var details []string
	switch {
	case len(running) > 0:
		check.Status = "ok"
		details = append(details, "running: "+strings.Join(running, ", "))
	case len(unread) == 0:
		details = append(details, "no local daemon running")
	}
	if len(unread) > 0 {
		check.Status = "warn"
		details = append(details, "Cannot read the state of "+strings.Join(unread, ", "))
	}
	if len(unselected) > 0 {
		check.Status = "warn"
		details = append(details, "Cannot select the data directory of "+strings.Join(unselected, ", "))
	}
	check.Detail = strings.Join(details, ". ")
	return check
}

func probeDoctorWorkers(ctx context.Context, c control.Peer, workers []*leapmuxv1.Worker) ([]doctorWorkerCheck, []*leapmuxv1.SshHost, int) {
	type gatewayProbe struct {
		workerID string
		enabled  bool
		hosts    []*leapmuxv1.SshHost
	}
	results := make([]doctorWorkerCheck, len(workers))
	gwProbes := make([]gatewayProbe, len(workers))
	for i, w := range workers {
		if !w.GetOnline() {
			results[i] = doctorWorkerCheck{ID: w.GetId(), Online: false, Status: "warn"}
		}
	}

	probeOnlineWorkers(ctx, c, workers, workerProbeOptions{
		limit: defaultWorkerProbeLimit,
	}, func(probeCtx context.Context, idx int, wk *leapmuxv1.Worker, call workerCall, openErr error) {
		check := doctorWorkerCheck{ID: wk.GetId(), Online: true, Status: "ok"}
		if openErr != nil {
			check.Status = "fail"
			check.Error = openErr.Error()
			results[idx] = check
			return
		}
		probeErr := func() error {
			start := time.Now()
			var pingResp leapmuxv1.PingResponse
			if err := call.Call(probeCtx, leapmuxv1connect.WorkerSystemServicePingProcedure, &leapmuxv1.PingRequest{}, &pingResp); err != nil {
				return fmt.Errorf("ping failed: %w", err)
			}
			pingMS := time.Since(start).Milliseconds()
			check.PingMS = &pingMS

			var (
				infoResp  leapmuxv1.GetWorkerSystemInfoResponse
				provResp  leapmuxv1.ListAvailableProvidersResponse
				provOK    bool
				shellResp leapmuxv1.ListAvailableShellsResponse
				shellOK   bool
				inner     errgroup.Group
			)
			inner.Go(func() error {
				if err := call.Call(probeCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &infoResp); err != nil {
					return fmt.Errorf("system info failed: %w", err)
				}
				return nil
			})
			inner.Go(func() error {
				if err := call.Call(probeCtx, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, &leapmuxv1.ListAvailableProvidersRequest{}, &provResp); err == nil {
					provOK = true
				}
				return nil
			})
			inner.Go(func() error {
				if err := call.Call(probeCtx, leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, &shellResp); err == nil {
					shellOK = true
				}
				return nil
			})
			if err := inner.Wait(); err != nil {
				return err
			}
			check.Name = infoResp.GetName()
			check.Version = version.FormatBuild(infoResp.GetBuild())
			if version.CompareBuilds(infoResp.GetBuild(), version.BuildInfoProto()) == version.BuildMismatch {
				check.Status = "warn"
			}
			if provOK {
				n := len(provResp.GetProviders())
				check.Providers = &n
			}
			if shellOK {
				n := len(shellResp.GetShells())
				check.Shells = &n
			}
			if infoResp.GetSshHostsEnabled() {
				gp := gatewayProbe{workerID: wk.GetId(), enabled: true}
				var listResp leapmuxv1.ListSshHostsResponse
				if err := call.Call(probeCtx, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &listResp); err == nil {
					gp.hosts = listResp.GetHosts()
				}
				gwProbes[idx] = gp
			}
			return nil
		}()
		if probeErr != nil {
			check.Status = "fail"
			check.Error = probeErr.Error()
		}
		results[idx] = check
	})

	var enabledProbes []gatewayProbe
	for _, gp := range gwProbes {
		if gp.enabled {
			enabledProbes = append(enabledProbes, gp)
		}
	}
	slices.SortFunc(enabledProbes, func(a, b gatewayProbe) int {
		return strings.Compare(a.workerID, b.workerID)
	})
	var gatewayHosts []*leapmuxv1.SshHost
	for _, gp := range enabledProbes {
		gatewayHosts = append(gatewayHosts, gp.hosts...)
	}
	return results, gatewayHosts, len(enabledProbes)
}

type doctorComputerWorkerCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Online bool   `json:"online"`
	Status string `json:"status"` // "ok", "warn", "fail"
	// The availability is absent when the Worker did not report it.
	*computerAvailabilityView
	Warnings []string `json:"warnings,omitempty"`
	Error    string   `json:"error,omitempty"`
}

func (c *doctorComputerWorkerCheck) warn(format string, args ...any) {
	c.Status = "warn"
	c.Warnings = append(c.Warnings, fmt.Sprintf(format, args...))
}

type doctorComputerReport struct {
	CLIVersion string                      `json:"cli_version"`
	Healthy    bool                        `json:"healthy"`
	Workers    []doctorComputerWorkerCheck `json:"workers"`
}

func (r doctorComputerReport) PrimaryListKey() string { return "workers" }

func (r doctorComputerReport) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "LeapMux doctor --computer (CLI %s)\n\n", termsanitize.SingleLine(r.CLIVersion)); err != nil {
		return err
	}
	if len(r.Workers) == 0 {
		_, err := fmt.Fprintln(w, "  [info] no Workers registered")
		return err
	}
	for _, wk := range r.Workers {
		label := cmp.Or(wk.Name, cli.ShortID(wk.ID))
		if !wk.Online {
			if _, err := fmt.Fprintf(w, "  [warn] %-18s offline\n", termsanitize.SingleLine(label)); err != nil {
				return err
			}
			continue
		}
		if wk.Error != "" {
			if _, err := fmt.Fprintf(w, "  [fail] %-18s %s\n", termsanitize.SingleLine(label), termsanitize.SingleLine(wk.Error)); err != nil {
				return err
			}
			continue
		}
		tag := "[" + wk.Status + "]"
		detail := fmt.Sprintf("os=%s policy=%s/%s companion=%v/%v perms=screen:%v,ax:%v",
			wk.OS, wk.EffectivePolicy, wk.LocalOptInCeiling,
			wk.CompanionInstalled, wk.CompanionConnected,
			wk.ScreenRecordingGranted, wk.AccessibilityGranted,
		)
		if len(wk.HWEncoders) > 0 {
			detail += " hw=" + strings.Join(wk.HWEncoders, ",")
		}
		if wk.VirtualModeAvailable && wk.VirtualBackend != "" {
			detail += " virtual=" + wk.VirtualBackend
		}
		if _, err := fmt.Fprintf(w, "  %-6s %-18s %s\n", tag, termsanitize.SingleLine(label), termsanitize.SingleLine(detail)); err != nil {
			return err
		}
		for _, warn := range wk.Warnings {
			if _, err := fmt.Fprintf(w, "         warn: %s\n", termsanitize.SingleLine(warn)); err != nil {
				return err
			}
		}
		for _, diag := range wk.Diagnostics {
			if _, err := fmt.Fprintf(w, "         note: %s\n", termsanitize.SingleLine(diag)); err != nil {
				return err
			}
		}
	}
	return nil
}

// runDoctorComputer probes Computer Use availability on online Workers with a
// strict per-Worker deadline so offline companions never stall diagnostics.
func runDoctorComputer(inv *cli.Invocation, workerTimeout time.Duration) (any, error) {
	if workerTimeout <= 0 || workerTimeout > doctorCheckTimeout {
		workerTimeout = doctorCheckTimeout
	}
	s, err := openSessionWith(inv, func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, workerTimeout*2)
	})
	if err != nil {
		return nil, err
	}
	defer s.Close()

	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		return nil, err
	}
	if s.hasActiveWorkerFilter() {
		workerID, resolveErr := s.resolveFilterWorker()
		if resolveErr != nil {
			return nil, resolveErr
		}
		selected := slices.IndexFunc(workers, func(wk *leapmuxv1.Worker) bool { return wk.GetId() == workerID })
		if selected < 0 {
			return nil, cli.Newf(cli.CodeNotFound, "Worker %s not found", workerID)
		}
		workers = workers[selected : selected+1]
		if !workers[0].GetOnline() {
			return nil, cli.Newf(cli.CodeWorkerOffline, "Worker %s is offline", cli.ShortID(workerID))
		}
	}

	report := doctorComputerReport{
		CLIVersion: version.Format(),
		Healthy:    true,
		Workers:    make([]doctorComputerWorkerCheck, len(workers)),
	}
	for i, wk := range workers {
		if !wk.GetOnline() {
			report.Workers[i] = doctorComputerWorkerCheck{
				ID:     wk.GetId(),
				Online: false,
				Status: "warn",
			}
		}
	}

	probeOnlineWorkers(s.ctx, s.c, workers, workerProbeOptions{
		limit: defaultWorkerProbeLimit,
	}, func(probeCtx context.Context, idx int, wk *leapmuxv1.Worker, call workerCall, openErr error) {
		check := doctorComputerWorkerCheck{
			ID:     wk.GetId(),
			Online: true,
			Status: "ok",
		}
		if openErr != nil {
			check.Status = "fail"
			check.Error = openErr.Error()
			report.Workers[idx] = check
			return
		}
		workerCtx, cancel := context.WithTimeout(probeCtx, workerTimeout)
		defer cancel()

		var infoResp leapmuxv1.GetWorkerSystemInfoResponse
		if call.Call(workerCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &infoResp) == nil {
			check.Name = infoResp.GetName()
		}

		var avail leapmuxv1.ComputerAvailability
		if err := call.Call(workerCtx, leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, &leapmuxv1.GetComputerAvailabilityRequest{}, &avail); err != nil {
			check.Status = "fail"
			check.Error = err.Error()
			report.Workers[idx] = check
			return
		}
		view := computerAvailabilityViewOf(&avail)
		check.computerAvailabilityView = &view

		if view.PhysicalUnavailableReason != "" {
			check.warn("%s", view.PhysicalUnavailableReason)
		}
		if view.WorkerHasMacOSTCCWarn {
			check.warn("the Worker binary itself holds macOS TCC grants; remove TCC permissions from the Worker and grant them only to leapmux-computer-use")
		}
		switch {
		case !view.CompanionInstalled || !view.CompanionConnected:
			check.warn(`companion not connected; run "leapmux daemon worker computer check" on this Worker`)
		default:
			for _, help := range view.permissionHelp() {
				check.warn("%s", help)
			}
		}
		if avail.GetEffectivePolicy() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
			check.warn(`Computer Use is disabled by local opt-in policy; run "%s" on the host`,
				cmp.Or(avail.GetEnableCommand(), "leapmux daemon worker computer enable")+" --mode control")
		}
		report.Workers[idx] = check
	})

	for _, wk := range report.Workers {
		if wk.Status == "fail" {
			report.Healthy = false
			break
		}
	}
	if !report.Healthy {
		if err := inv.Printer.Result(report); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return report, nil
}
