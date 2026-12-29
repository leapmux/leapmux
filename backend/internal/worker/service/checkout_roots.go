package service

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
)

const checkoutProbeLimit = 4

type checkoutProbe struct {
	waiters   int
	done      chan struct{}
	cancel    context.CancelFunc
	root      string
	discovery leapmuxv1.GitCheckoutDiscovery
}

type checkoutRootPool struct {
	ctx     context.Context
	cancel  context.CancelFunc
	permits chan struct{}
	mu      sync.Mutex
	active  map[string]*checkoutProbe
	lookup  func(context.Context, string) (string, error)
}

func newCheckoutRootPool() *checkoutRootPool {
	ctx, cancel := context.WithCancel(context.Background())
	return &checkoutRootPool{ctx: ctx, cancel: cancel, permits: make(chan struct{}, checkoutProbeLimit), active: make(map[string]*checkoutProbe), lookup: func(ctx context.Context, dir string) (string, error) {
		return discoverGitRepository(ctx, dir, gitutil.QueryToplevel)
	}}
}

// Only simultaneous reads share a probe. The Git status cache cannot prove
// that the directory still belongs to the same checkout.
func (svc *Service) checkoutRoot(ctx context.Context, dir string) (string, leapmuxv1.GitCheckoutDiscovery) {
	pool := svc.checkoutRoots
	pool.mu.Lock()
	probe := pool.active[dir]
	if probe == nil {
		probeCtx, cancel := svc.clockTimeout(pool.ctx, gitReadTimeout, "checkout-root-probe")
		probe = &checkoutProbe{done: make(chan struct{}), cancel: cancel, discovery: leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE}
		pool.active[dir] = probe
		go pool.run(probeCtx, dir, probe)
	}
	probe.waiters++
	pool.mu.Unlock()
	select {
	case <-probe.done:
		return probe.root, probe.discovery
	case <-ctx.Done():
	case <-pool.ctx.Done():
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	// Publication and timeout can both wake this waiter. The pool lock
	// orders publication against the decision to abandon the probe.
	select {
	case <-probe.done:
		return probe.root, probe.discovery
	default:
	}
	probe.waiters--
	if probe.waiters == 0 && pool.active[dir] == probe {
		delete(pool.active, dir)
		probe.cancel()
	}
	return "", leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE
}

func (pool *checkoutRootPool) run(ctx context.Context, dir string, probe *checkoutProbe) {
	defer func() {
		pool.mu.Lock()
		if pool.active[dir] == probe {
			delete(pool.active, dir)
		}
		close(probe.done)
		pool.mu.Unlock()
		probe.cancel()
	}()
	select {
	case pool.permits <- struct{}{}:
		defer func() { <-pool.permits }()
	case <-ctx.Done():
		return
	}
	if ctx.Err() != nil {
		return
	}
	root, err := pool.lookup(ctx, dir)
	if ctx.Err() != nil {
		return
	}
	if err == nil && root != "" {
		probe.root = root
		probe.discovery = leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_WORKTREE_FOUND
	} else if err != nil {
		if diagnostic := gitInfoDiscoveryDiagnostic(err); diagnostic != nil {
			probe.discovery = diagnostic.GetCheckoutDiscovery()
		}
	}
}

func (svc *Service) resolveCheckoutRoots(parent context.Context, _ channel.Caller, r *leapmuxv1.ResolveCheckoutRootsRequest, sender channel.ResponseWriter) {
	if len(r.WorkingDirs) > contracts.MaxCheckoutRootPaths {
		sendInvalidArgument(sender, "too many checkout directories")
		return
	}
	ctx, cancel := svc.clockTimeout(parent, gitReadTimeout, "checkout-roots")
	defer cancel()
	seen := make(map[string]bool)
	response := &leapmuxv1.ResolveCheckoutRootsResponse{}
	for _, path := range r.WorkingDirs {
		if seen[path] {
			continue
		}
		seen[path] = true
		response.Results = append(response.Results, &leapmuxv1.CheckoutRootResult{WorkingDir: path, Discovery: leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE, ErrorHint: "The Worker could not verify the Git checkout for this directory."})
	}
	var next atomic.Int32
	var group sync.WaitGroup
	for range min(checkoutProbeLimit, len(response.Results)) {
		group.Go(func() {
			for ctx.Err() == nil && svc.checkoutRoots.ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(response.Results) {
					return
				}
				row := response.Results[i]
				dir, err := validate.ResolveLiteralPath(row.WorkingDir, svc.HomeDir)
				if err != nil {
					continue
				}
				row.CheckoutRoot, row.Discovery = svc.checkoutRoot(ctx, dir)
				if row.Discovery != leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE {
					row.ErrorHint = ""
				}
			}
		})
	}
	group.Wait()
	if parent.Err() == nil {
		sendProtoResponse(sender, response)
	}
}
