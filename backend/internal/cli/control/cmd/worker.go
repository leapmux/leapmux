package cmd

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/util/validate"
)

// pinOpTimeout limits a command's transactions with the local pin store.
const pinOpTimeout = 10 * time.Second

func newWorkerCommand() *cobra.Command {
	workerReadPolicy := commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow}
	return cli.SetAliases(cli.Group("worker", "List Workers, open shells, read what they report, and register new ones",
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your Workers with their names",
			Examples: []cli.Example{
				{Command: "leapmux worker list"},
			},
			Run: runWorkerList,
		}), commandSshPolicy{temporary: temporarySshAllow}),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "get [worker]",
			Short: "Show what the Hub knows about a Worker (default: the Worker of this tab)",
			Examples: []cli.Example{
				{Command: "leapmux worker get"},
				{Command: "leapmux worker get name:build-box"},
			},
			Complete: completeTargets,
			Run:      runWorkerGet,
		}), workerReadPolicy),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "info [worker]",
			Short: "Show what an online Worker reports about itself: name, OS, home, build, and settings",
			Long: `Show what an online Worker reports about itself. keep_runs is how many finished runs of
each Automation stay there, and 0 means every run.`,
			Examples: []cli.Example{
				{Command: "leapmux worker info"},
			},
			Complete: completeTargets,
			Run:      runWorkerInfo,
		}), workerReadPolicy),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "ping [worker]",
			Short: "Measure end-to-end encrypted round-trip latency to an online Worker",
			Examples: []cli.Example{
				{Command: "leapmux worker ping"},
				{Command: "leapmux worker ping name:build-box"},
			},
			Complete: completeTargets,
			Run:      runWorkerPing,
		}), workerReadPolicy),
		newShellCommand(),
		newWorkerExecCommand(),
		cli.NewLeaf(cli.Leaf{
			Use:     "rename <worker> <name>",
			Short:   "Rename a Worker",
			Mutates: true,
			Examples: []cli.Example{
				{Command: `leapmux worker rename self "Work Laptop"`},
				{Command: `leapmux worker rename name:old-box "GPU Box"`},
				{Command: `leapmux worker rename ssh:gpu-box "GPU Box"`},
			},
			Complete: completeTargets,
			Run:      runWorkerRename,
		}),
		newWorkerSetLeaf(),
		cli.NewLeaf(cli.Leaf{
			Use:         "deregister <worker>",
			Aliases:     []string{"rm"},
			Short:       "Deregister one of your Workers from the Hub",
			Mutates:     true,
			Destructive: true,
			Long: `Remove a Worker from your account. The removed Worker gets no later change of the
workspace titles and of the shared memory.

The command refuses the only machine that holds the workspace titles and the
shared memory. The database stays on the machine, so its copy counts again when
you register it again.`,
			Examples: []cli.Example{
				{Command: "leapmux worker deregister name:old-box"},
				{Comment: "Remove the last machine, and lose the workspace titles and the shared memory.", Command: "leapmux worker deregister name:old-box --remove-only-copy"},
			},
			Flags:    func(fs *pflag.FlagSet) { cli.BindRemoveOnlyCopy(fs) },
			Complete: completeTargets,
			Run:      runWorkerDeregister,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:              "email-instructions",
			Mutates:          true,
			QuietUnsupported: true,
			Short:            "Email the command that registers a new Worker to your verified email address",
			Examples: []cli.Example{
				{Command: "leapmux worker email-instructions"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("command", "", "custom registration command for the email: one line of at most 4096 characters")
			},
			Run: runWorkerEmailInstructions,
		}),
		cli.Group("key", "Create, extend, and revoke registration keys for new Workers",
			cli.NewLeaf(cli.Leaf{
				Use:     "create",
				Aliases: []string{"new"},
				Mutates: true,
				Short:   "Create a registration key that a new Worker uses once, within five minutes",
				Long: `Create a registration key for a new Worker, and print it. The key works once,
and it expires after five minutes. On the new machine, pass it on the standard
input of "leapmux daemon worker register --registration-key-stdin".

The Hub can ask you to prove your identity in a browser before it creates a key.
A script cannot give this proof, so run this command once yourself before the
script runs.

A key is for a script. When a person registers the machine, run
"leapmux daemon worker register" without a key, and approve its code in the app.`,
				Next: []string{
					"leapmux daemon worker register --hub <url> --registration-key-stdin",
				},
				Examples: []cli.Example{
					{Command: "leapmux worker key create"},
					{Comment: "Keep the key in a variable of a script.", Command: `K=$(leapmux worker key create --json | jq -r .data.key)`},
				},
				Run: runWorkerKeyCreate,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:     "extend <key>",
				Mutates: true,
				Short:   "Renew a registration key for five more minutes from now",
				Long: `Renew a registration key, so that it expires five minutes from now. The Hub
accepts the renewal only while less than two minutes remain. It cannot renew a
key that expired: create a new one.`,
				Examples: []cli.Example{
					{Command: "leapmux worker key extend lmx_reg_..."},
				},
				Run: runWorkerKeyExtend,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:              "revoke <key>",
				Aliases:          []string{"rm"},
				Mutates:          true,
				Destructive:      true,
				QuietUnsupported: true,
				Short:            "Revoke an unused registration key immediately",
				Examples: []cli.Example{
					{Command: "leapmux worker key revoke lmx_reg_..."},
				},
				Run: runWorkerKeyRevoke,
			}),
		),
		cli.Group("pins", "Inspect and reset the Worker keys that this machine trusts",
			cli.NewLeaf(cli.Leaf{
				Use:     "list",
				Aliases: []string{"ls"},
				Short:   "List the Worker keys that this machine pinned for the Hub",
				Examples: []cli.Example{
					{Command: "leapmux worker pins list"},
				},
				Run: runWorkerPinsList,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:   "get <worker>",
				Short: "Show the pinned key of one Worker",
				Args:  map[string]string{"worker": pinnedWorkerArgHelp},
				Examples: []cli.Example{
					{Command: "leapmux worker pins get 5f2c9a1d"},
				},
				Complete: completePinnedWorkers,
				Run:      runWorkerPinsGet,
			}),
			cli.NewLeaf(cli.Leaf{
				Use:         "remove <worker>",
				Aliases:     []string{"rm"},
				Short:       "Forget a Worker's pinned key, so the next connection pins it again",
				Args:        map[string]string{"worker": pinnedWorkerArgHelp},
				Mutates:     true,
				Destructive: true,
				Examples: []cli.Example{
					{Comment: "Forget the key of a Worker that was reinstalled.", Command: "leapmux worker pins remove 5f2c9a1d"},
				},
				Complete: completePinnedWorkers,
				Run:      runWorkerPinsRemove,
			}),
		),
	), "wk")
}

// workerRow is one worker in a result.
type workerRow struct {
	ID string `json:"id" table:"ID,short"`
	// Name is what the worker reports about itself. An offline worker
	// reports nothing, so its name is empty.
	Name         string `json:"name,omitempty" table:"NAME"`
	Online       bool   `json:"online" table:"ONLINE,state"`
	SshTarget    string `json:"ssh_target,omitempty" table:"SSH TARGET"`
	LastSeenAt   string `json:"last_seen_at,omitempty" table:"LAST SEEN,dim"`
	CreatedAt    string `json:"created_at,omitempty"`
	RegisteredBy string `json:"registered_by,omitempty"`
	// AutoRegistered prints when false too: absent and false are different
	// answers to "did the worker register itself".
	AutoRegistered bool `json:"auto_registered"`
}

func workerRowOf(w *leapmuxv1.Worker, name, sshTarget string) workerRow {
	return workerRow{
		ID:             w.GetId(),
		Name:           name,
		Online:         w.GetOnline(),
		SshTarget:      sshTarget,
		LastSeenAt:     formatTime(w.GetLastSeenAt()),
		CreatedAt:      formatTime(w.GetCreatedAt()),
		RegisteredBy:   w.GetRegisteredBy(),
		AutoRegistered: w.GetAutoRegistered(),
	}
}

// workerList is the result of `worker list`.
type workerList struct {
	Workers []workerRow `json:"workers"`
}

func (l workerList) DefaultHiddenColumns() []string {
	for _, w := range l.Workers {
		if w.SshTarget != "" {
			return nil
		}
	}
	return []string{"ssh_target"}
}

func sshHostStateRank(state leapmuxv1.SshHostState) int {
	switch state {
	case leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED:
		return 3
	case leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING, leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING:
		return 2
	default:
		return 1
	}
}

func indexSshTargetsByWorkerID(hosts []*leapmuxv1.SshHost) map[string]string {
	targets := make(map[string]string, len(hosts))
	ranks := make(map[string]int, len(hosts))
	for _, h := range hosts {
		wid := strings.TrimSpace(h.GetWorkerId())
		t := strings.TrimSpace(h.GetConfig().GetTarget())
		if wid == "" || t == "" {
			continue
		}
		rank := sshHostStateRank(h.GetStatus().GetState())
		if prev, exists := ranks[wid]; !exists || rank > prev {
			targets[wid] = t
			ranks[wid] = rank
		}
	}
	return targets
}

func localSavedSshTargets(ctx context.Context, peer control.Peer) map[string]string {
	hc, ok := peer.(*control.HubClient)
	if !ok {
		return map[string]string{}
	}
	mgr, err := control.NewLocalSshManager(hc, nil)
	if err != nil {
		return map[string]string{}
	}
	localHosts, err := mgr.ListSaved(ctx)
	if err != nil {
		return map[string]string{}
	}
	return indexSshTargetsByWorkerID(localHosts)
}

// probeWorkerNamesAndSshTargets probes online Workers once per Worker over a
// shared E2EE channel to collect both display names (GetWorkerSystemInfo) and
// linked SSH host targets (SshHostService.ListSshHosts on SSH-capable gateways).
// When zero online SSH gateways respond, a HubClient falls back to the local
// CLI ssh-hosts.json store.
func probeWorkerNamesAndSshTargets(ctx context.Context, peer control.Peer, workers []*leapmuxv1.Worker) (map[string]string, map[string]string) {
	names := map[string]string{}
	hasOnline := false
	for _, w := range workers {
		if w.GetOnline() {
			hasOnline = true
			break
		}
	}
	if !hasOnline {
		return names, localSavedSshTargets(ctx, peer)
	}

	type probeResult struct {
		workerID string
		name     string
		gateway  bool
		hosts    []*leapmuxv1.SshHost
	}
	results := make([]probeResult, len(workers))

	probeOnlineWorkers(ctx, peer, workers, workerProbeOptions{
		limit: sshGatewayProbeLimit,
	}, func(probeCtx context.Context, idx int, w *leapmuxv1.Worker, call workerCall, openErr error) {
		res := probeResult{workerID: w.GetId()}
		if openErr != nil {
			results[idx] = res
			return
		}
		var info leapmuxv1.GetWorkerSystemInfoResponse
		if err := call.Call(probeCtx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &info); err != nil {
			results[idx] = res
			return
		}
		res.name = info.GetName()
		if info.GetSshHostsEnabled() {
			res.gateway = true
			listCtx, cancel := context.WithTimeout(probeCtx, sshGatewayProbeTimeout)
			defer cancel()
			var listResp leapmuxv1.ListSshHostsResponse
			if err := call.Call(listCtx, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{}, &listResp); err == nil {
				res.hosts = listResp.GetHosts()
			}
		}
		results[idx] = res
	})

	slices.SortFunc(results, func(a, b probeResult) int {
		return strings.Compare(a.workerID, b.workerID)
	})

	gatewayCount := 0
	var allHosts []*leapmuxv1.SshHost
	for _, res := range results {
		if res.workerID == "" {
			continue
		}
		if res.name != "" {
			names[res.workerID] = res.name
		}
		if res.gateway {
			gatewayCount++
			allHosts = append(allHosts, res.hosts...)
		}
	}
	if gatewayCount > 0 {
		return names, indexSshTargetsByWorkerID(allHosts)
	}
	return names, localSavedSshTargets(ctx, peer)
}

// runWorkerList prints EVERY worker the caller owns, with the name that
// each online worker reports. The hub answers one page per call, so the
// command reads each page in turn.
func runWorkerList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		return nil, err
	}
	var (
		names      map[string]string
		sshTargets map[string]string
	)
	if len(workers) > 0 {
		names, sshTargets = probeWorkerNamesAndSshTargets(s.ctx, s.c, workers)
	}
	rows := make([]workerRow, 0, len(workers))
	for _, w := range workers {
		rows = append(rows, workerRowOf(w, names[w.GetId()], sshTargets[w.GetId()]))
	}
	return workerList{Workers: rows}, nil
}

// listAllWorkers reads every page of the caller's workers, over whichever
// transport the client uses.
func listAllWorkers(ctx context.Context, c control.Peer) ([]*leapmuxv1.Worker, error) {
	return readAllPages(func(page *leapmuxv1.PageRequest) ([]*leapmuxv1.Worker, *leapmuxv1.PageResponse, error) {
		var resp leapmuxv1.ListWorkersResponse
		err := hubCallUnary(ctx, c, leapmuxv1connect.WorkerManagementServiceListWorkersProcedure, &leapmuxv1.ListWorkersRequest{Page: page}, &resp)
		return resp.GetWorkers(), resp.GetPage(), err
	}, (*leapmuxv1.Worker).GetId)
}

// resolveOptionalWorker resolves the optional [worker] positional argument,
// falling back to s.workerScope() (self -> context default -> sole online
// worker) when omitted.
func (s *session) resolveOptionalWorker(arg string) (string, error) {
	if strings.TrimSpace(arg) != "" {
		target, err := s.resolveOne(resolve.KindWorker, arg)
		if err != nil {
			return "", err
		}
		return target.ID, nil
	}
	return s.workerScope()
}

type resolvedWorkerForGet struct {
	workerID   string
	worker     *leapmuxv1.Worker
	name       string
	nameLoaded bool
	sshTarget  string
}

// resolveWorkerForGet resolves the optional [worker] argument and returns any
// hub worker record, display name, and SSH target already learned during
// resolution, so runWorkerGet avoids redundant RPCs and E2EE handshakes.
func (s *session) resolveWorkerForGet(arg string) (resolvedWorkerForGet, error) {
	if strings.TrimSpace(arg) == "" {
		workerID, err := s.workerScope()
		if err != nil {
			return resolvedWorkerForGet{}, err
		}
		return resolvedWorkerForGet{
			workerID:  workerID,
			sshTarget: s.resolvedSshTargetFor(workerID),
		}, nil
	}
	var (
		listedWorkers []*leapmuxv1.Worker
		fetchedNames  map[string]string
		queriedNames  map[string]struct{}
		sshTargets    map[string]string
	)
	listing := s.listing()
	rawWorkers := listing.Workers
	listing.Workers = func(ctx context.Context) ([]*leapmuxv1.Worker, error) {
		workers, listErr := rawWorkers(ctx)
		if listErr == nil {
			listedWorkers = workers
		}
		return workers, listErr
	}
	if rawWorkersByIDPrefix := listing.WorkersByIDPrefix; rawWorkersByIDPrefix != nil {
		listing.WorkersByIDPrefix = func(ctx context.Context, idPrefix string) ([]*leapmuxv1.Worker, error) {
			workers, listErr := rawWorkersByIDPrefix(ctx, idPrefix)
			if listErr == nil {
				listedWorkers = workers
			}
			return workers, listErr
		}
	}
	listing.WorkerNames = func(ctx context.Context, workers []*leapmuxv1.Worker) map[string]string {
		names, targets := probeWorkerNamesAndSshTargets(ctx, s.c, workers)
		if fetchedNames == nil {
			fetchedNames = map[string]string{}
			queriedNames = map[string]struct{}{}
		}
		for _, w := range workers {
			queriedNames[w.GetId()] = struct{}{}
		}
		maps.Copy(fetchedNames, names)
		sshTargets = targets
		return names
	}
	target, err := resolve.Canonical(s.ctx, listing, resolve.KindWorker, arg)
	if err != nil {
		return resolvedWorkerForGet{}, err
	}
	var worker *leapmuxv1.Worker
	for _, w := range listedWorkers {
		if w.GetId() == target.ID {
			worker = w
			break
		}
	}
	_, nameLoaded := queriedNames[target.ID]
	sshTarget := sshTargets[target.ID]
	if sshTarget == "" {
		sshTarget = s.resolvedSshTargetFor(target.ID)
	}
	return resolvedWorkerForGet{
		workerID:   target.ID,
		worker:     worker,
		name:       fetchedNames[target.ID],
		nameLoaded: nameLoaded,
		sshTarget:  sshTarget,
	}, nil
}

// runWorkerGet prints the hub's row of one worker, which the hub answers
// for an offline worker too.
func runWorkerGet(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	resolved, err := s.resolveWorkerForGet(inv.Arg("worker"))
	if err != nil {
		return nil, err
	}
	worker := resolved.worker
	if worker == nil {
		var resp leapmuxv1.GetWorkerResponse
		if err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure, &leapmuxv1.GetWorkerRequest{WorkerId: resolved.workerID}, &resp); err != nil {
			return nil, err
		}
		worker = resp.GetWorker()
	}
	name := resolved.name
	if worker.GetOnline() && !resolved.nameLoaded {
		name = fetchWorkerNames(s.ctx, s.c, []string{resolved.workerID})[resolved.workerID]
	}
	return workerRowOf(worker, name, resolved.sshTarget), nil
}

// workerInfo is what a worker reports about itself.
type workerInfo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Icon    string    `json:"icon"`
	Color   string    `json:"color"`
	OS      string    `json:"os"`
	Arch    string    `json:"arch"`
	HomeDir string    `json:"home_dir"`
	Build   buildInfo `json:"build"`
	// KeepRuns is how many finished runs of each Automation stay, and 0 means every run. It is absent when the caller must
	// not read the Automations.
	KeepRuns *uint32 `json:"keep_runs,omitempty"`
}

// runWorkerInfo prints what a worker reports about itself. Only the worker
// can answer, so it needs a channel to an online worker.
func runWorkerInfo(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.resolveOptionalWorker(inv.Arg("worker"))
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	var resp leapmuxv1.GetWorkerSystemInfoResponse
	var keepRuns *uint32
	if err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, &resp); err != nil {
			return err
		}
		var settings leapmuxv1.GetAutomationSettingsResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure, &leapmuxv1.GetAutomationSettingsRequest{}, &settings); err != nil {
			slog.Debug("the Worker did not give its settings for the Automations", "worker_id", workerID, "error", err)
			return nil
		}
		keepRuns = new(settings.GetSettings().GetKeepRuns())
		return nil
	}); err != nil {
		return nil, err
	}
	return workerInfo{
		ID:      workerID,
		Name:    resp.GetName(),
		Icon:    resp.GetIcon(),
		Color:   contracts.WorkerColorSlug[resp.GetColor()],
		OS:      resp.GetOs(),
		Arch:    resp.GetArch(),
		HomeDir: resp.GetHomeDir(),
		Build:   buildInfoOf(resp.GetBuild()),

		KeepRuns: keepRuns,
	}, nil
}

// registrationKey is the result of `worker key create` and `worker key extend`.
type registrationKey struct {
	Key       string `json:"key"`
	ExpiresAt string `json:"expires_at"`
}

func (r registrationKey) QuietLines() []string { return []string{r.Key} }

// runWorkerKeyCreate mints a registration key. The RPC needs the worker:admin
// scope, which the bridge of a tab's socket does not carry, so the command
// always talks to the hub directly.
func runWorkerKeyCreate(inv *cli.Invocation) (any, error) {
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	resp, err := c.WorkerManagementService().CreateRegistrationKey(s.ctx, &leapmuxv1.CreateRegistrationKeyRequest{})
	if err != nil {
		return nil, err
	}
	return registrationKey{Key: resp.GetRegistrationKey(), ExpiresAt: formatTime(resp.GetExpiresAt())}, nil
}

type workerPingResult struct {
	ID        string `json:"id"`
	LatencyMS int64  `json:"latency_ms"`
}

func runWorkerPing(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.resolveOptionalWorker(inv.Arg("worker"))
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	var latencyMS int64
	if err := withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		start := time.Now()
		var resp leapmuxv1.PingResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerSystemServicePingProcedure, &leapmuxv1.PingRequest{}, &resp); err != nil {
			return err
		}
		latencyMS = time.Since(start).Milliseconds()
		return nil
	}); err != nil {
		return nil, err
	}
	return workerPingResult{
		ID:        workerID,
		LatencyMS: latencyMS,
	}, nil
}

type workerRenameResult struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	SshHostID string `json:"ssh_host_id,omitempty"`
}

func (r workerRenameResult) QuietLines() []string {
	if r.ID != "" {
		return []string{r.ID}
	}
	return []string{r.SshHostID}
}

func renameOnlineWorker(ctx context.Context, peer control.Peer, workerID, newName string) (string, error) {
	var resp leapmuxv1.RenameWorkerResponse
	if err := callInnerRPC(ctx, peer, workerID, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{Name: newName}, &resp); err != nil {
		return "", err
	}
	if resp.GetName() != "" {
		return resp.GetName(), nil
	}
	return newName, nil
}

func updateManagedSshHostDisplayName(ctx context.Context, hc *control.HubClient, localMgr **control.LocalSshManager, entry managedSshHost, newName string) error {
	if entry.Gateway.WorkerID != "" {
		cfg := proto.CloneOf(entry.Host.GetConfig())
		if cfg == nil {
			cfg = &leapmuxv1.SshHostConfig{}
		}
		cfg.DisplayName = newName
		var resp leapmuxv1.UpdateSshHostResponse
		return callInnerRPC(ctx, hc, entry.Gateway.WorkerID, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id:         entry.Host.GetId(),
			Config:     cfg,
			ConnectNow: false,
		}, &resp)
	}
	if *localMgr == nil {
		mgr, err := control.NewLocalSshManager(hc, nil)
		if err != nil {
			return err
		}
		*localMgr = mgr
	}
	_, err := (*localMgr).UpdateDisplayName(ctx, entry.Host.GetId(), newName)
	return err
}

func updateManagedSshHostsDisplayName(ctx context.Context, hc *control.HubClient, entries []managedSshHost, newName string) error {
	var localMgr *control.LocalSshManager
	type appliedUpdate struct {
		entry    managedSshHost
		prevName string
	}
	applied := make([]appliedUpdate, 0, len(entries))
	for _, entry := range entries {
		prevName := entry.Host.GetConfig().GetDisplayName()
		if err := updateManagedSshHostDisplayName(ctx, hc, &localMgr, entry, newName); err != nil {
			rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			for _, a := range slices.Backward(applied) {
				_ = updateManagedSshHostDisplayName(rollbackCtx, hc, &localMgr, a.entry, a.prevName)
			}
			cancel()
			return err
		}
		applied = append(applied, appliedUpdate{entry: entry, prevName: prevName})
	}
	return nil
}

func runWorkerRename(inv *cli.Invocation) (any, error) {
	workerArg, err := requireNonEmptyArg(inv, "worker")
	if err != nil {
		return nil, err
	}
	newName := validate.CleanName(inv.Arg("name"))
	if newName == "" {
		return nil, cli.Usagef("Worker name cannot be empty")
	}

	// RenameWorker and UpdateSshHost require SCOPE_WORKER_ADMIN, and ssh:
	// targets must be resolved read-only without dialing or bootstrapping.
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	viaRef, viaChanged := explicitViaWorker(inv.Command)
	var (
		workerID      string
		linkedEntries []managedSshHost
		onlineByID    map[string]bool
	)

	if sshTarget, isSsh := resolve.StripSshPrefix(workerArg); isSsh {
		if sshTarget == "" {
			return nil, cli.Usagef(`"ssh:" needs an SSH target after the colon`)
		}
		entries, _, workers, lErr := listManagedSshHosts(s.ctx, c, viaRef, viaChanged)
		if lErr != nil {
			return nil, lErr
		}
		entry, rErr := resolveManagedSshHost(entries, sshTarget)
		if rErr != nil {
			return nil, rErr
		}
		onlineByID = workerOnlineStatusMap(workers)
		workerID = strings.TrimSpace(entry.Host.GetWorkerId())
		linkedEntries = []managedSshHost{entry}
	} else {
		target, rErr := s.resolveOne(resolve.KindWorker, workerArg)
		if rErr != nil {
			return nil, rErr
		}
		workerID = target.ID
		entries, _, workers, lErr := listManagedSshHosts(s.ctx, c, viaRef, viaChanged)
		if lErr != nil {
			return nil, lErr
		}
		onlineByID = workerOnlineStatusMap(workers)
		for _, entry := range entries {
			if strings.TrimSpace(entry.Host.GetWorkerId()) == workerID {
				linkedEntries = append(linkedEntries, entry)
			}
		}
	}

	finalName := newName
	if len(linkedEntries) > 0 {
		// Rename the online remote Worker before mutating SSH host metadata so a
		// rejected or unreachable remote RPC never leaves gateway metadata ahead.
		if workerID != "" && onlineByID[workerID] {
			renamed, rErr := renameOnlineWorker(s.ctx, c, workerID, newName)
			if rErr != nil {
				return nil, rErr
			}
			finalName = renamed
		}
		if uErr := updateManagedSshHostsDisplayName(s.ctx, c, linkedEntries, finalName); uErr != nil {
			return nil, uErr
		}
		return workerRenameResult{
			ID:        workerID,
			Name:      finalName,
			SshHostID: linkedEntries[0].Host.GetId(),
		}, nil
	}

	if online, known := onlineByID[workerID]; known {
		if !online {
			return nil, cli.Newf(cli.CodeWorkerOffline, "Worker %s is offline", workerID)
		}
	} else if err := maybePreflightWorker(s.ctx, c, workerID); err != nil {
		return nil, err
	}
	renamed, err := renameOnlineWorker(s.ctx, c, workerID, newName)
	if err != nil {
		return nil, err
	}
	return workerRenameResult{
		ID:   workerID,
		Name: renamed,
	}, nil
}

func runWorkerDeregister(inv *cli.Invocation) (any, error) {
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerArg := strings.TrimSpace(inv.Arg("worker"))
	var workerID string
	if sshTarget, isSsh := resolve.StripSshPrefix(workerArg); isSsh {
		// Resolve saved SSH host read-only so deregistering never dials or
		// bootstraps the remote host, and works even when the host is offline.
		if sshTarget == "" {
			return nil, cli.Usagef(`"ssh:" needs an SSH target after the colon`)
		}
		viaRef, viaChanged := explicitViaWorker(inv.Command)
		entries, _, _, lErr := listManagedSshHosts(s.ctx, c, viaRef, viaChanged)
		if lErr != nil {
			return nil, lErr
		}
		entry, rErr := resolveManagedSshHost(entries, sshTarget)
		if rErr != nil {
			return nil, rErr
		}
		workerID = strings.TrimSpace(entry.Host.GetWorkerId())
		if workerID == "" {
			return nil, cli.Newf(cli.CodeNotFound, "SSH host %q has no registered Worker", sshTarget)
		}
	} else {
		target, rErr := s.resolveOne(resolve.KindWorker, workerArg)
		if rErr != nil {
			return nil, rErr
		}
		workerID = target.ID
	}
	unsent := reportUnsentChanges(s.ctx, inv, c, workerID)
	if err := c.DeregisterWorker(s.ctx, workerID, boolFlag(inv, "remove-only-copy")); err != nil {
		return nil, err
	}
	return struct {
		ID           string `json:"id"`
		Deregistered bool   `json:"deregistered"`
		// Absent when nobody could ask the machine.
		UnsentChanges *uint32 `json:"unsent_changes,omitempty"`
	}{ID: workerID, Deregistered: true, UnsentChanges: unsent}, nil
}

// unsentChangesTimeout limits the question to a machine that goes away. Its removal must not
// wait for a machine that is broken.
const unsentChangesTimeout = 5 * time.Second

// reportUnsentChanges asks a machine, before its removal, how many changes of the workspace
// titles and of the shared memory did not reach the Hub, and it tells the user. It returns nil
// when nobody can ask the machine.
func reportUnsentChanges(ctx context.Context, inv *cli.Invocation, c *control.HubClient, workerID string) *uint32 {
	ctx, cancel := context.WithTimeout(ctx, unsentChangesTimeout)
	defer cancel()
	resp := &leapmuxv1.GetAccountStoreResponse{}
	if err := callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{}, resp); err != nil {
		slog.Debug("nobody knows whether the Worker has changes that did not reach the Hub", "error", err)
		return nil
	}
	count := resp.GetLevel().GetWaitingChanges()
	if text := cli.UnsentChanges(count); text != "" {
		_ = inv.Printer.Notice("%s", text)
	}
	return &count
}

func runWorkerKeyExtend(inv *cli.Invocation) (any, error) {
	key, err := requireNonEmptyArg(inv, "key")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	resp, err := c.WorkerManagementService().ExtendRegistrationKey(s.ctx, &leapmuxv1.ExtendRegistrationKeyRequest{RegistrationKey: key})
	if err != nil {
		return nil, err
	}
	return registrationKey{Key: key, ExpiresAt: formatTime(resp.GetExpiresAt())}, nil
}

func runWorkerKeyRevoke(inv *cli.Invocation) (any, error) {
	key, err := requireNonEmptyArg(inv, "key")
	if err != nil {
		return nil, err
	}
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if _, err := c.WorkerManagementService().RevokeRegistrationKey(s.ctx, &leapmuxv1.RevokeRegistrationKeyRequest{RegistrationKey: key}); err != nil {
		return nil, err
	}
	return struct {
		Key     string `json:"key"`
		Revoked bool   `json:"revoked"`
	}{Key: key, Revoked: true}, nil
}

func runWorkerEmailInstructions(inv *cli.Invocation) (any, error) {
	s, c, err := openDirectHubSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	command := strings.TrimSpace(stringFlag(inv, "command"))
	if command == "" {
		command = "leapmux daemon worker register --hub " + c.HubURL
	}
	if _, err := c.WorkerManagementService().EmailRegistrationInstructions(s.ctx, &leapmuxv1.EmailRegistrationInstructionsRequest{Command: command}); err != nil {
		return nil, err
	}
	return struct {
		Command string `json:"command"`
		Sent    bool   `json:"sent"`
	}{Command: command, Sent: true}, nil
}

// The `worker pins` verbs read and change this machine's TOFU pin store
// for one hub. The file lives under control.StateDir() (XDG_STATE_HOME, or
// $LEAPMUX_CONTROL_STATE_DIR / $LEAPMUX_CONTROL_CONFIG_DIR), keyed by the
// hub, and no hub RPC is involved: a <worker> here is an id, or a unique
// prefix of an id, among the pins.

// pinRow is one pinned worker key.
type pinRow struct {
	WorkerID        string `json:"worker_id" table:"WORKER,short"`
	P521PublicKey   string `json:"p521_public_key"`
	MlkemPublicKey  string `json:"mlkem_public_key"`
	SlhdsaPublicKey string `json:"slhdsa_public_key"`
	FirstSeenAt     string `json:"first_seen_at,omitempty" table:"FIRST SEEN,dim"`
	LastUsedAt      string `json:"last_used_at,omitempty" table:"LAST USED,dim"`
}

func (p pinRow) QuietLines() []string { return []string{p.WorkerID} }

func pinRowOf(p control.PinListEntry) pinRow {
	return pinRow{
		WorkerID:        p.WorkerID,
		P521PublicKey:   p.Entry.P521PublicKey,
		MlkemPublicKey:  p.Entry.MlkemPublicKey,
		SlhdsaPublicKey: p.Entry.SlhdsaPublicKey,
		FirstSeenAt:     formatWallTime(p.Entry.FirstSeenAt),
		LastUsedAt:      formatWallTime(p.Entry.LastUsedAt),
	}
}

// openPinStore opens the pin store of the invocation's hub.
func openPinStore(cmd *cobra.Command) (*control.PinStore, error) {
	hub, err := hubURLFor(cmd)
	if err != nil {
		return nil, err
	}
	return control.NewPinStore(hub)
}

// pinList is the result of `worker pins list`.
type pinList struct {
	Pins []pinRow `json:"pins"`
}

func (l pinList) QuietLines() []string {
	out := make([]string, 0, len(l.Pins))
	for _, p := range l.Pins {
		out = append(out, p.WorkerID)
	}
	return out
}

// withPinStore opens the invocation's pin store and runs fn under a context
// limited by pinOpTimeout.
func withPinStore(inv *cli.Invocation, fn func(context.Context, *control.PinStore) (any, error)) (any, error) {
	pins, err := openPinStore(inv.Command)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(inv.Context, pinOpTimeout)
	defer cancel()
	return fn(ctx, pins)
}

func runWorkerPinsList(inv *cli.Invocation) (any, error) {
	return withPinStore(inv, func(ctx context.Context, pins *control.PinStore) (any, error) {
		entries, err := pins.List(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]pinRow, 0, len(entries))
		for _, p := range entries {
			rows = append(rows, pinRowOf(p))
		}
		return pinList{Pins: rows}, nil
	})
}

// pinnedWorkerArgHelp describes the <worker> argument of the pin commands.
// A pin belongs to the local credential store, not to the hub, so these
// commands match only the ids that the store holds.
const pinnedWorkerArgHelp = `A Worker id, a unique prefix of 4 or more characters of one, or "id:<id>", as "leapmux worker pins list" prints it.`

// findPin returns the pin matching input by exact worker ID (any length) or
// unique ID prefix of at least resolve.MinPrefixLength characters, with or
// without the "id:" qualifier.
func findPin(ctx context.Context, pins *control.PinStore, input string) (control.PinListEntry, error) {
	input = strings.TrimSpace(input)
	if rest, ok := strings.CutPrefix(input, "id:"); ok {
		input = strings.TrimSpace(rest)
		if input == "" {
			return control.PinListEntry{}, cli.Usagef(`"id:" needs a Worker id after the colon`)
		}
	}
	entries, err := pins.List(ctx)
	if err != nil {
		return control.PinListEntry{}, err
	}
	found, ambiguous, ok := lookupByIDPrefixMin(entries, input, resolve.MinPrefixLength, func(p control.PinListEntry) string {
		return p.WorkerID
	})
	if ok {
		return found, nil
	}
	if len(ambiguous) == 0 {
		return control.PinListEntry{}, cli.Newf(cli.CodeNotFound, "no Worker key is pinned for %q", input).
			WithHint(`list pinned Workers with "leapmux worker pins list"`)
	}
	candidates := make([]cli.Candidate, 0, len(ambiguous))
	for _, p := range ambiguous {
		candidates = append(candidates, cli.Candidate{ID: p.WorkerID, Kind: "worker"})
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%d pinned Workers match %q", len(candidates), input)
	e.Candidates = candidates
	return control.PinListEntry{}, e
}

func findPinForRemoval(ctx context.Context, pins *control.PinStore, input string) (string, error) {
	input = strings.TrimSpace(input)
	if rest, ok := strings.CutPrefix(input, "id:"); ok {
		input = strings.TrimSpace(rest)
		if input == "" {
			return "", cli.Usagef(`"id:" needs a Worker id after the colon`)
		}
	}
	ids, err := pins.RemovalCandidates(ctx)
	if err != nil {
		return "", err
	}
	found, ambiguous, ok := lookupByIDPrefixMin(ids, input, resolve.MinPrefixLength, func(id string) string { return id })
	if ok {
		return found, nil
	}
	if len(ambiguous) == 0 {
		return "", cli.Newf(cli.CodeNotFound, "no Worker key is pinned for %q", input).
			WithHint(`list pinned Workers with "leapmux worker pins list"`)
	}
	candidates := make([]cli.Candidate, 0, len(ambiguous))
	for _, id := range ambiguous {
		candidates = append(candidates, cli.Candidate{ID: id, Kind: "worker"})
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%d pinned Workers match %q", len(candidates), input)
	e.Candidates = candidates
	return "", e
}

func runWorkerPinsGet(inv *cli.Invocation) (any, error) {
	return withPinStore(inv, func(ctx context.Context, pins *control.PinStore) (any, error) {
		p, err := findPin(ctx, pins, inv.Arg("worker"))
		if err != nil {
			return nil, err
		}
		return pinRowOf(p), nil
	})
}

// pinRemoveResult is the result of `worker pins remove`.
type pinRemoveResult struct {
	WorkerID string `json:"worker_id"`
	Removed  bool   `json:"removed"`
}

func (r pinRemoveResult) QuietLines() []string { return []string{r.WorkerID} }

// runWorkerPinsRemove drops a pin so the next verified channel can pin its key.
func runWorkerPinsRemove(inv *cli.Invocation) (any, error) {
	return withPinStore(inv, func(ctx context.Context, pins *control.PinStore) (any, error) {
		workerID, err := findPinForRemoval(ctx, pins, inv.Arg("worker"))
		if err != nil {
			return nil, err
		}
		if err := pins.Remove(ctx, workerID); err != nil {
			return nil, err
		}
		return pinRemoveResult{WorkerID: workerID, Removed: true}, nil
	})
}
