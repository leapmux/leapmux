package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

type sshGateway struct {
	WorkerID       string
	Name           string
	AutoRegistered bool
	SshAvailable   bool
}

func (g sshGateway) label() string {
	if strings.TrimSpace(g.Name) != "" {
		return g.Name
	}
	return cli.ShortID(g.WorkerID)
}

type managedSshHost struct {
	Gateway sshGateway // WorkerID == "" when from LocalSshManager fallback
	Host    *leapmuxv1.SshHost
}

type sshGatewayDiscovery struct {
	Workers  []*leapmuxv1.Worker
	Gateways []sshGateway
	Hosts    []managedSshHost
	ListErr  error
}

// workerOnlineStatusMap maps every registered Worker ID to its current Hub
// online state. Key existence checks whether a Worker is registered on the Hub;
// the bool value checks whether it is online.
func workerOnlineStatusMap(workers []*leapmuxv1.Worker) map[string]bool {
	online := make(map[string]bool, len(workers))
	for _, w := range workers {
		if id := strings.TrimSpace(w.GetId()); id != "" {
			online[id] = w.GetOnline()
		}
	}
	return online
}

func discoverSshGatewaysFull(ctx context.Context, peer control.Peer, includeHosts bool) (sshGatewayDiscovery, error) {
	return discoverSshGatewaysWithOptions(ctx, peer, includeHosts, 0, workerProbeOptions{
		limit:            sshGatewayProbeLimit,
		contextForWorker: workerProbeTimeout(sshGatewayProbeTimeout),
	})
}

func discoverSshGatewaysWithOptions(
	ctx context.Context,
	peer control.Peer,
	includeHosts bool,
	maxWorkers int,
	probeOpts workerProbeOptions,
) (sshGatewayDiscovery, error) {
	workers, err := listAllWorkers(ctx, peer)
	if err != nil {
		return sshGatewayDiscovery{}, err
	}
	var online []*leapmuxv1.Worker
	for _, w := range workers {
		if w.GetOnline() {
			online = append(online, w)
		}
	}
	if len(online) == 0 {
		return sshGatewayDiscovery{Workers: workers}, nil
	}
	if maxWorkers > 0 && len(online) > maxWorkers {
		// Prioritize auto-registered gateway Workers (such as the local desktop
		// or daemon Worker) before truncating to the completion probe cap.
		slices.SortFunc(online, func(a, b *leapmuxv1.Worker) int {
			if a.GetAutoRegistered() != b.GetAutoRegistered() {
				if a.GetAutoRegistered() {
					return -1
				}
				return 1
			}
			return strings.Compare(a.GetId(), b.GetId())
		})
		online = online[:maxWorkers]
	}

	type probeOutcome struct {
		enabled bool
		gateway sshGateway
		hosts   []*leapmuxv1.SshHost
		listErr error
	}
	outcomes := make([]probeOutcome, len(online))

	probeOnlineWorkers(ctx, peer, online, probeOpts, func(probeCtx context.Context, idx int, w *leapmuxv1.Worker, call workerCall, openErr error) {
		if openErr != nil {
			return
		}
		var info leapmuxv1.GetWorkerSystemInfoResponse
		if err := call.Call(probeCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &info); err != nil {
			return
		}
		if !info.GetSshHostsEnabled() {
			return
		}
		out := probeOutcome{
			enabled: true,
			gateway: sshGateway{
				WorkerID:       w.GetId(),
				Name:           info.GetName(),
				AutoRegistered: w.GetAutoRegistered(),
				SshAvailable:   info.GetSshAvailable(),
			},
		}
		if includeHosts {
			var listResp leapmuxv1.ListSshHostsResponse
			if err := call.Call(probeCtx, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &listResp); err != nil {
				out.listErr = err
			} else {
				out.hosts = listResp.GetHosts()
			}
		}
		outcomes[idx] = out
	})

	var (
		probed   []probeOutcome
		firstErr error
		anyOK    bool
	)
	for _, out := range outcomes {
		if !out.enabled {
			continue
		}
		probed = append(probed, out)
		if out.listErr != nil {
			if firstErr == nil {
				firstErr = out.listErr
			}
		} else {
			anyOK = true
		}
	}
	slices.SortFunc(probed, func(a, b probeOutcome) int {
		return strings.Compare(a.gateway.WorkerID, b.gateway.WorkerID)
	})

	disc := sshGatewayDiscovery{
		Workers:  workers,
		Gateways: make([]sshGateway, 0, len(probed)),
	}
	for _, out := range probed {
		disc.Gateways = append(disc.Gateways, out.gateway)
		if includeHosts && out.listErr == nil {
			for _, h := range out.hosts {
				disc.Hosts = append(disc.Hosts, managedSshHost{
					Gateway: out.gateway,
					Host:    h,
				})
			}
		}
	}
	if includeHosts && len(probed) > 0 && !anyOK && firstErr != nil {
		disc.ListErr = firstErr
	}
	return disc, nil
}

// withExplicitGateway resolves ref to an online SSH-capable gateway Worker and
// invokes fn on the same open E2EE channel used to verify ssh_hosts_enabled.
func withExplicitGateway(
	ctx context.Context,
	peer control.Peer,
	ref string,
	fn func(call workerCall, gw sshGateway, workers []*leapmuxv1.Worker) error,
) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return cli.Usagef("--via-worker is empty")
	}
	if _, isSsh := resolve.StripSshPrefix(trimmed); isSsh {
		return cli.Usagef("--via-worker cannot target an ssh: selector; pass a gateway Worker id or name:<name>")
	}
	workers, err := listAllWorkers(ctx, peer)
	if err != nil {
		return err
	}
	listing := targetListing(peer, resolveDeps(peer))
	listing.Workers = func(context.Context) ([]*leapmuxv1.Worker, error) {
		return workers, nil
	}
	target, err := resolve.Canonical(ctx, listing, resolve.KindWorker, trimmed)
	if err != nil {
		return err
	}
	var worker *leapmuxv1.Worker
	for _, w := range workers {
		if w.GetId() == target.ID {
			worker = w
			break
		}
	}
	if worker == nil {
		return cli.Newf(cli.CodeNotFound, "no such gateway Worker: %s", trimmed)
	}
	if !worker.GetOnline() {
		return cli.Newf(cli.CodeWorkerOffline, "gateway Worker %s is offline", worker.GetId()).
			WithHint(`run "leapmux worker list" to see which Workers are online`)
	}
	return withWorkerChannel(ctx, peer, worker.GetId(), func(call workerCall) error {
		var info leapmuxv1.GetWorkerSystemInfoResponse
		if err := call.Call(ctx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &info); err != nil {
			return err
		}
		gw := sshGateway{
			WorkerID:       worker.GetId(),
			Name:           info.GetName(),
			AutoRegistered: worker.GetAutoRegistered(),
			SshAvailable:   info.GetSshAvailable(),
		}
		if !info.GetSshHostsEnabled() {
			return cli.Newf(cli.CodeUnavailable, "Worker %s has SSH host supervision disabled (ssh_hosts_enabled=false)", gw.label()).
				WithHint("start that Worker with --ssh-enabled=true or choose another gateway with --via-worker")
		}
		return fn(call, gw, workers)
	})
}

func selectDefaultGateway(gateways []sshGateway) (sshGateway, error) {
	if len(gateways) == 1 {
		return gateways[0], nil
	}
	var autoRegistered []sshGateway
	for _, gw := range gateways {
		if gw.AutoRegistered {
			autoRegistered = append(autoRegistered, gw)
		}
	}
	if len(autoRegistered) == 1 {
		return autoRegistered[0], nil
	}
	candidates := make([]cli.Candidate, 0, len(gateways))
	for _, gw := range gateways {
		candidates = append(candidates, cli.Candidate{
			ID:    gw.WorkerID,
			Kind:  "worker",
			Title: gw.Name,
		})
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%d online SSH gateway Workers are available; specify which gateway to use", len(gateways)).
		WithHint("pass --via-worker <worker> to select an SSH gateway Worker")
	e.Candidates = candidates
	return sshGateway{}, e
}

// listManagedSshHosts lists SSH hosts from the explicit --via-worker gateway,
// all discovered online SSH-capable gateway Workers, or (when 0 gateways exist
// on a HubClient) the local CLI ssh-hosts.json fallback store.
func listManagedSshHosts(ctx context.Context, peer control.Peer, viaWorkerRef string, viaWorkerChanged bool) ([]managedSshHost, []sshGateway, []*leapmuxv1.Worker, error) {
	if viaWorkerChanged {
		var (
			entries []managedSshHost
			gw      sshGateway
			workers []*leapmuxv1.Worker
		)
		if err := withExplicitGateway(ctx, peer, viaWorkerRef, func(call workerCall, resolvedGW sshGateway, allWorkers []*leapmuxv1.Worker) error {
			var resp leapmuxv1.ListSshHostsResponse
			if err := call.Call(ctx, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &resp); err != nil {
				return err
			}
			gw = resolvedGW
			workers = allWorkers
			entries = make([]managedSshHost, 0, len(resp.GetHosts()))
			for _, h := range resp.GetHosts() {
				entries = append(entries, managedSshHost{Gateway: resolvedGW, Host: h})
			}
			return nil
		}); err != nil {
			return nil, nil, nil, err
		}
		return entries, []sshGateway{gw}, workers, nil
	}
	disc, err := discoverSshGatewaysFull(ctx, peer, true)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(disc.Gateways) > 0 {
		if disc.ListErr != nil {
			return nil, disc.Gateways, disc.Workers, disc.ListErr
		}
		return disc.Hosts, disc.Gateways, disc.Workers, nil
	}
	if hc, ok := peer.(*control.HubClient); ok {
		mgr, err := control.NewLocalSshManager(hc, nil)
		if err != nil {
			return nil, nil, disc.Workers, err
		}
		localHosts, err := mgr.ListWithOnlineMap(ctx, workerOnlineStatusMap(disc.Workers))
		if err != nil {
			return nil, nil, disc.Workers, err
		}
		entries := make([]managedSshHost, 0, len(localHosts))
		for _, h := range localHosts {
			entries = append(entries, managedSshHost{Host: h})
		}
		return entries, nil, disc.Workers, nil
	}
	return nil, nil, disc.Workers, nil
}

// resolveManagedSshHost resolves ref across entries, returning CodeAmbiguousTarget
// with --via-worker guidance when multiple hosts match across gateways.
func resolveManagedSshHost(entries []managedSshHost, ref string) (managedSshHost, error) {
	hosts := make([]*leapmuxv1.SshHost, len(entries))
	byPtr := make(map[*leapmuxv1.SshHost]managedSshHost, len(entries))
	for i, entry := range entries {
		hosts[i] = entry.Host
		byPtr[entry.Host] = entry
	}
	found, amb := control.ResolveSshHostInSlice(hosts, ref)
	if found != nil {
		return byPtr[found], nil
	}
	if len(amb) > 0 {
		candidates := make([]cli.Candidate, 0, len(amb))
		multiGateway := false
		firstGW := ""
		for _, h := range amb {
			entry := byPtr[h]
			if entry.Gateway.WorkerID != "" {
				if firstGW == "" {
					firstGW = entry.Gateway.WorkerID
				} else if firstGW != entry.Gateway.WorkerID {
					multiGateway = true
				}
			}
		}
		for _, h := range amb {
			entry := byPtr[h]
			label := h.GetConfig().GetDisplayName()
			if label == "" {
				label = h.GetConfig().GetTarget()
			}
			if multiGateway && entry.Gateway.WorkerID != "" {
				label = fmt.Sprintf("%s (via %s)", label, entry.Gateway.label())
			}
			candidates = append(candidates, cli.Candidate{ID: h.GetId(), Kind: "ssh_host", Title: label})
		}
		e := cli.Newf(cli.CodeAmbiguousTarget, "%d SSH hosts match %q", len(candidates), ref)
		if multiGateway {
			e = e.WithHint("pass --via-worker <worker> to choose one gateway Worker")
		}
		e.Candidates = candidates
		return managedSshHost{}, e
	}
	return managedSshHost{}, cli.Newf(cli.CodeNotFound, "no SSH host matches %q", ref).
		WithHint(`list configured SSH hosts with "leapmux ssh list"`)
}

// matchManagedSshHost resolves ref across entries without turning not-found
// into an error. Ambiguous matches still return CodeAmbiguousTarget.
func matchManagedSshHost(entries []managedSshHost, ref string) (managedSshHost, bool, error) {
	if len(entries) == 0 {
		return managedSshHost{}, false, nil
	}
	entry, err := resolveManagedSshHost(entries, ref)
	if err == nil {
		return entry, true, nil
	}
	var cliErr *cli.Error
	if errors.As(err, &cliErr) && cliErr.Code == cli.CodeNotFound {
		return managedSshHost{}, false, nil
	}
	return managedSshHost{}, false, err
}

// Client-side registration key keepalive -----------------------------------

type sshRegKeyKeeper struct {
	client *control.HubClient
	key    string
	cancel context.CancelFunc
	done   chan struct{}
}

// normalizeSshRegKeyExpiry converts a Hub-reported registration-key expiration
// timestamp into local clock time, correcting for clock skew between the CLI
// host and the Hub using the HTTP Date response header when available.
func normalizeSshRegKeyExpiry(serverExpiresAt, localSentAt time.Time, serverDateHeader string) time.Time {
	if serverExpiresAt.IsZero() {
		return time.Time{}
	}
	if dateStr := strings.TrimSpace(serverDateHeader); dateStr != "" {
		if serverNow, err := http.ParseTime(dateStr); err == nil {
			ttl := min(max(serverExpiresAt.Sub(serverNow), 0), sshRegKeyDefaultTTL)
			return localSentAt.Add(ttl)
		}
	}
	maxExpiry := localSentAt.Add(sshRegKeyDefaultTTL)
	if serverExpiresAt.After(maxExpiry) {
		return maxExpiry
	}
	return serverExpiresAt
}

func startSshRegKeyKeeper(ctx context.Context, c *control.HubClient, clock quartz.Clock) (*sshRegKeyKeeper, error) {
	if clock == nil {
		clock = quartz.NewReal()
	}
	sentAt := clock.Now()
	createCtx, createInfo := connect.NewClientContext(ctx)
	resp, err := c.WorkerManagementService().CreateRegistrationKey(createCtx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(resp.GetRegistrationKey())
	if key == "" {
		return nil, errors.New("the Hub returned an empty registration key")
	}
	var expiresAt time.Time
	if resp.GetExpiresAt() != nil {
		expiresAt = normalizeSshRegKeyExpiry(resp.GetExpiresAt().AsTime(), sentAt, createInfo.ResponseHeader().Get("Date"))
	}

	keepCtx, keepCancel := context.WithCancel(context.WithoutCancel(ctx))
	keeper := &sshRegKeyKeeper{
		client: c,
		key:    key,
		cancel: keepCancel,
		done:   make(chan struct{}),
	}

	go func() {
		defer close(keeper.done)
		curExpiry := expiresAt
		for {
			timer := clock.NewTimer(sshRegKeyKeepaliveInterval, sshRegKeyKeepaliveTimerTag)
			select {
			case <-keepCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if !curExpiry.IsZero() && curExpiry.Sub(clock.Now()) >= sshRegKeyRenewThreshold {
				continue
			}
			extSentAt := clock.Now()
			extTimeoutCtx, extCancel := context.WithTimeout(keepCtx, 10*time.Second)
			extCtx, extInfo := connect.NewClientContext(extTimeoutCtx)
			extResp, extErr := c.WorkerManagementService().ExtendRegistrationKey(extCtx, &leapmuxv1.ExtendRegistrationKeyRequest{
				RegistrationKey: key,
			})
			extCancel()
			if extErr == nil {
				if extResp.GetExpiresAt() != nil {
					curExpiry = normalizeSshRegKeyExpiry(extResp.GetExpiresAt().AsTime(), extSentAt, extInfo.ResponseHeader().Get("Date"))
				}
				continue
			}
			if connect.CodeOf(extErr) == connect.CodeNotFound {
				// Key was already consumed or revoked.
				return
			}
			// Retry transient failures (including CodeFailedPrecondition
			// when the Hub rejects an early extension before its buffer)
			// on the next 30s tick.
		}
	}()

	return keeper, nil
}

func (k *sshRegKeyKeeper) stop(revoke bool) {
	if k == nil {
		return
	}
	k.cancel()
	<-k.done
	if revoke && k.key != "" && k.client != nil {
		revCtx, revCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer revCancel()
		_, _ = k.client.WorkerManagementService().RevokeRegistrationKey(revCtx, &leapmuxv1.RevokeRegistrationKeyRequest{
			RegistrationKey: k.key,
		})
	}
}
