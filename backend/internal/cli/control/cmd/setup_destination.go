package cmd

import (
	"context"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
)

type setupDestination struct {
	host     *developertools.Host
	session  *session
	workerID string
	offline  bool
}

type setupRoutes struct {
	host         *developertools.Host
	sessions     []*session
	destinations []setupDestination
}

func (r *setupRoutes) close() {
	for _, s := range r.sessions {
		s.Close()
	}
}

func addSetupDestinationFlags(flags *pflag.FlagSet, allWorkersHelp string) {
	flags.StringArray("worker", nil, `target a Worker by ID, unique prefix, "name:<name>", or "self"; repeat for multiple Workers`)
	flags.Bool("all-workers", false, allWorkersHelp)
	for _, flag := range []string{"worker", "all-workers"} {
		cli.SetFlagGroup(flags, flag, "Destinations")
	}
}

func setupOwnerUser(ctx context.Context, p control.Peer) (string, error) {
	switch peer := p.(type) {
	case *control.WorkerIPCClient:
		ipc, err := peer.ControlIPCService()
		if err != nil {
			return "", err
		}
		who, err := ipc.Whoami(ctx, &pb.WhoamiRequest{})
		if err != nil {
			return "", err
		}
		if who.GetUserId() != "" {
			return who.GetUserId(), nil
		}
	case *control.HubClient:
		callCtx, cancel := rpcDeadline(ctx)
		defer cancel()
		var inventory pb.GetWorkerInventoryResponse
		if err := hubCallUnary(callCtx, peer, rpc.WorkerManagementServiceGetWorkerInventoryProcedure, &pb.GetWorkerInventoryRequest{}, &inventory); err != nil {
			return "", err
		}
		if inventory.GetOwnerUserId() != "" {
			return inventory.GetOwnerUserId(), nil
		}
	}
	return "", cli.Newf(cli.CodeUnavailable, "cannot identify the authenticated Hub account for this setup request")
}

func openSetupRoutes(inv *cli.Invocation) (routes *setupRoutes, err error) {
	selectors := inv.StringArray("worker")
	allWorkers := boolFlag(inv, "all-workers")
	if allWorkers && len(selectors) > 0 {
		return nil, cli.Usagef("--all-workers and --worker exclude each other")
	}
	if !allWorkers && len(selectors) == 0 && inv.Changed("hub") {
		return nil, cli.Usagef("--hub requires --worker or --all-workers")
	}

	r := &setupRoutes{host: cli.LocalSetupHost(inv.Context)}
	defer func() {
		if err != nil {
			r.close()
		}
	}()

	if !allWorkers && len(selectors) == 0 {
		r.destinations = append(r.destinations, setupDestination{host: r.host})
		return r, nil
	}

	s, err := openSessionForIntent(inv, workerTargetIntent{}, context.WithCancel, false)
	if err != nil {
		return nil, err
	}
	r.sessions = append(r.sessions, s)

	if allWorkers {
		user, err := setupOwnerUser(s.ctx, s.c)
		if err != nil {
			return nil, err
		}
		rows, err := listAllWorkers(s.ctx, s.c)
		if err != nil {
			return nil, err
		}
		for _, w := range rows {
			if w.RegisteredBy != user {
				continue
			}
			r.destinations = append(r.destinations, setupDestination{
				session:  s,
				workerID: w.Id,
				offline:  !w.Online,
			})
		}
		return r, nil
	}

	for _, raw := range selectors {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, cli.Usagef("--worker must not be empty")
		}
		if _, isSSH := resolve.StripSshPrefix(raw); isSSH {
			return nil, cli.Usagef("standalone SSH targets are not supported by leapmux setup; select a registered Worker")
		}
		target, err := resolve.Canonical(s.ctx, s.listing(), resolve.KindWorker, raw)
		if err != nil {
			return nil, err
		}
		if target.ID == "" {
			return nil, cli.Usagef("the selected Worker has no ID")
		}
		if slices.ContainsFunc(r.destinations, func(d setupDestination) bool { return d.workerID == target.ID }) {
			continue
		}
		r.destinations = append(r.destinations, setupDestination{
			session:  s,
			workerID: target.ID,
		})
	}
	return r, nil
}

func validateRemoteWorkerStatus(d setupDestination, st *pb.DeveloperToolsStatus) error {
	if d.host != nil {
		return nil
	}
	got := st.GetWorkerId()
	if got == "" || got != d.workerID {
		return cli.Newf(cli.CodeUnavailable, "worker %s returned mismatched developer tools identity %q", d.workerID, got)
	}
	return nil
}

func setupCall[Q proto.Message, R proto.Message](
	ctx context.Context,
	d setupDestination,
	method string,
	q Q,
	reply R,
	local func(*developertools.Host, context.Context, Q) (R, error),
) (R, error) {
	if d.host != nil {
		return local(d.host, ctx, q)
	}
	callCtx, cancel := rpcDeadline(ctx)
	defer cancel()
	err := callInnerRPC(callCtx, d.session.c, d.workerID, method, q, reply)
	return reply, err
}

func setupGet(ctx context.Context, d setupDestination) (*pb.GetDeveloperToolsResponse, error) {
	resp, err := setupCall(
		ctx,
		d,
		rpc.WorkerSystemServiceGetDeveloperToolsProcedure,
		&pb.GetDeveloperToolsRequest{},
		new(pb.GetDeveloperToolsResponse),
		(*developertools.Host).Get,
	)
	if err != nil {
		return nil, err
	}
	if err := validateRemoteWorkerStatus(d, resp.GetStatus()); err != nil {
		return nil, err
	}
	return resp, nil
}

func setupSet(ctx context.Context, d setupDestination, req *pb.SetDeveloperToolsRequest) (*pb.SetDeveloperToolsResponse, error) {
	resp, err := setupCall(
		ctx,
		d,
		rpc.WorkerSystemServiceSetDeveloperToolsProcedure,
		req,
		new(pb.SetDeveloperToolsResponse),
		(*developertools.Host).Set,
	)
	if err != nil {
		return nil, err
	}
	if err := validateRemoteWorkerStatus(d, resp.GetStatus()); err != nil {
		return nil, err
	}
	return resp, nil
}
