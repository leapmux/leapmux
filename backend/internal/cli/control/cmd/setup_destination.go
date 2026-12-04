package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/setupreply"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
)

type setupDestination struct {
	host    *developertools.Host
	session *session
	worker  string
	offline bool
	skipped bool
}
type setupRoutes struct {
	host         *developertools.Host
	sessions     []*session
	destinations []setupDestination
	authority    string
	origin       string
}

func (r *setupRoutes) close() {
	for _, s := range r.sessions {
		s.Close()
	}
}
func addDestinationFlags(flags *pflag.FlagSet) {
	flags.StringArray("worker", nil, "select a Worker by ID, unique prefix, name:<name>, or ssh:<target>; repeat for multiple Workers")
	flags.Bool("this-computer", false, "include this computer alongside selected Workers")
	flags.Bool("all-destinations", false, "include this computer and all authorized online Workers")
	for _, flag := range []string{"worker", "this-computer", "all-destinations"} {
		cli.SetFlagGroup(flags, flag, "Destinations")
	}
}

func setupPeerIdentity(ctx context.Context, p control.Peer) (origin, user string, err error) {
	switch peer := p.(type) {
	case *control.WorkerIPCClient:
		ipc, e := peer.ControlIPCService()
		if e != nil {
			return "", "", e
		}
		who, e := ipc.Whoami(ctx, &pb.WhoamiRequest{})
		if e != nil {
			return "", "", e
		}
		origin, user = who.GetHubUrl(), who.GetUserId()
	case *control.HubClient:
		ctx, cancel := rpcDeadline(ctx)
		defer cancel()
		var inventory pb.GetWorkerInventoryResponse
		if e := hubCallUnary(ctx, peer, rpc.WorkerManagementServiceGetWorkerInventoryProcedure, &pb.GetWorkerInventoryRequest{}, &inventory); e != nil {
			return "", "", e
		}
		origin, user = peer.HubURL, inventory.GetOwnerUserId()
	}
	if origin == "" || user == "" {
		return "", "", cli.Newf(cli.CodeUnavailable, "cannot identify the Hub and account for this setup request")
	}
	return origin, user, nil
}
func setupAuthority(origin, user string) string {
	pair, _ := json.Marshal([2]string{origin, user})
	return fmt.Sprintf("%x", sha256.Sum256(pair))
}
func openSetupRoutes(inv *cli.Invocation, write bool, operation string) (routes *setupRoutes, err error) {
	selectors := inv.StringArray("worker")
	ssh, hasSSH := explicitSsh(inv.Command)
	all, local := boolFlag(inv, "all-destinations"), boolFlag(inv, "this-computer")
	if all && (len(selectors) > 0 || hasSSH || local) {
		return nil, cli.Usagef("--all-destinations excludes --this-computer, --worker, and --ssh")
	}
	hubOnly := operation != "" && explicitHub(inv.Command) != "" && !all && !local && !hasSSH && len(selectors) == 0 && !inv.Changed(viaWorkerFlag)
	if !hubOnly && !all && !hasSSH && len(selectors) == 0 && (inv.Changed("hub") || inv.Changed(viaWorkerFlag)) {
		return nil, cli.Usagef("select a Worker with --worker, --ssh, or --all-destinations")
	}
	if inv.Changed(viaWorkerFlag) && !hasSSH && !slices.ContainsFunc(selectors, func(s string) bool { _, ok := resolve.StripSshPrefix(s); return ok }) {
		return nil, cli.Usagef("--via-worker requires an SSH destination")
	}
	if hasSSH && len(selectors) > 0 {
		return nil, cli.Usagef("--ssh and --worker exclude each other in setup")
	}
	if hasSSH {
		if ssh == "" {
			return nil, cli.Usagef("--ssh is empty")
		}
		selectors = []string{"ssh:" + ssh}
	}
	r := &setupRoutes{host: cli.LocalSetupHost(inv.Context), authority: "local", origin: "local"}
	defer func() {
		if err != nil {
			r.close()
		}
	}()
	if !hubOnly && (all || local || len(selectors) == 0) {
		r.destinations = append(r.destinations, setupDestination{host: r.host})
	}
	if !hubOnly && !all && len(selectors) == 0 {
		return r, nil
	}
	var ordinary *session
	open := func(intent workerTargetIntent) (*session, string, error) {
		s, e := openSessionForIntent(inv, intent, context.WithCancel, !write)
		if e != nil {
			return nil, "", e
		}
		r.sessions = append(r.sessions, s)
		origin, user, e := setupPeerIdentity(s.ctx, s.c)
		if e != nil {
			return nil, "", e
		}
		scope := setupAuthority(origin, user)
		if r.authority != "local" && scope != r.authority {
			return nil, "", cli.Usagef("select Workers from one authenticated Hub account")
		}
		r.authority, r.origin = scope, origin
		return s, user, nil
	}
	if hubOnly {
		if _, _, err := open(workerTargetIntent{}); err != nil {
			return nil, err
		}
		return r, nil
	}

	if all {
		s, user, e := open(workerTargetIntent{})
		if e != nil {
			return nil, e
		}
		rows, e := listAllWorkers(s.ctx, s.c)
		if e != nil {
			return nil, e
		}
		for _, w := range rows {
			if w.RegisteredBy == user {
				r.destinations = append(r.destinations, setupDestination{session: s, worker: w.Id, offline: !w.Online, skipped: !w.Online})
			}
		}
		return r, nil
	}
	for _, raw := range selectors {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, cli.Usagef("--worker is empty")
		}
		intent, e := resolveExplicitWorkerOrSshIntent(raw, "--worker", "", false, targetSourceExplicitSshFlag, targetSourceExplicitWorkerFlag)
		if e != nil {
			return nil, e
		}
		var s *session
		var id string
		if intent.isSSH() {
			s, _, e = open(intent)
			if e == nil {
				id = s.sshWorkerID
			}
		} else {
			if ordinary == nil {
				ordinary, _, e = open(intent)
			}
			s = ordinary
			if e == nil {
				var t resolve.Target
				t, e = resolve.Canonical(s.ctx, s.listing(), resolve.KindWorker, raw)
				id = t.ID
			}
		}
		if e != nil {
			return nil, e
		}
		if id == "" {
			return nil, cli.Usagef("the selected Worker has no ID")
		}
		if slices.ContainsFunc(r.destinations, func(d setupDestination) bool { return d.worker == id }) {
			continue
		}
		r.destinations = append(r.destinations, setupDestination{session: s, worker: id})
	}
	return r, nil
}
func setupCall[Q proto.Message, R proto.Message](ctx context.Context, d setupDestination, method string, q Q, reply R, local func(*developertools.Host, context.Context, Q) (R, error)) (R, error) {
	if d.host != nil {
		return local(d.host, ctx, q)
	}
	return setupWorkerCall(ctx, d, method, q, reply)
}

func setupWorkerCall[Q proto.Message, R proto.Message](ctx context.Context, d setupDestination, method string, q Q, reply R) (R, error) {
	request, cancel := setupCallDeadline(ctx, method)
	defer cancel()
	err := callInnerRPC(request, d.session.c, d.worker, method, q, reply)
	return reply, err
}
func setupCallDeadline(ctx context.Context, method string) (context.Context, context.CancelFunc) {
	if setupreply.WaitsWhileConnected(method) {
		return context.WithCancel(ctx)
	}
	if method == rpc.WorkerSystemServiceVerifySetupProcedure {
		// Leave time to open the channel, inspect the inputs, and save and
		// return the receipt after both probe budgets.
		return context.WithTimeout(ctx, 2*developertools.ShellVerificationProbeTimeout+15*time.Second)
	}
	return rpcDeadline(ctx)
}

func (d setupDestination) inspect(ctx context.Context) (*pb.InspectSetupResponse, error) {
	return setupCall(ctx, d, rpc.WorkerSystemServiceInspectSetupProcedure, &pb.InspectSetupRequest{}, new(pb.InspectSetupResponse), (*developertools.Host).Inspect)
}
func (d setupDestination) preview(ctx context.Context, intent *pb.SetupIntent) (*pb.PreviewSetupResponse, error) {
	return setupCall(ctx, d, rpc.WorkerSystemServicePreviewSetupProcedure, &pb.PreviewSetupRequest{Intent: intent}, new(pb.PreviewSetupResponse), (*developertools.Host).Preview)
}
func (d setupDestination) applyOnWorker(ctx context.Context, q *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
	return setupWorkerCall(ctx, d, rpc.WorkerSystemServiceApplySetupProcedure, q, new(pb.ApplySetupResponse))
}
func (d setupDestination) result(ctx context.Context, id, op, scope string) (*pb.GetSetupResultResponse, error) {
	return setupCall(ctx, d, rpc.WorkerSystemServiceGetSetupResultProcedure, &pb.GetSetupResultRequest{DestinationId: id, OperationId: op, RecoveryScopeId: scope}, new(pb.GetSetupResultResponse), (*developertools.Host).Result)
}

func reconcileSetupReply(ctx context.Context, routes *setupRoutes, dest setupDestination, row *setupDestinationResult, receipt *pb.SetupReceipt, err error) (*pb.SetupReceipt, error) {
	if err == nil || ctx.Err() != nil || dest.session == nil || row.WorkerID != dest.worker || row.recoveryScopeID == "" {
		return receipt, err
	}
	var failure *codedRPCError
	if !errors.As(err, &failure) || failure.Code != stageRPCFailed || !setupReplyLost(dest.session.c, failure.Cause) {
		return receipt, err
	}
	checkCtx, cancel := rpcDeadline(ctx)
	defer cancel()
	origin, user, readErr := setupPeerIdentity(checkCtx, dest.session.c)
	if readErr != nil {
		return nil, errors.Join(err, readErr)
	}
	if origin != routes.origin || setupAuthority(origin, user) != routes.authority {
		return nil, errors.Join(err, errors.New("the Hub or account changed before checking the setup receipt"))
	}
	if checkCtx.Err() != nil {
		return nil, errors.Join(err, checkCtx.Err())
	}
	result, readErr := dest.result(checkCtx, row.DestinationID, row.OperationID, row.recoveryScopeID)
	if readErr != nil {
		return nil, errors.Join(err, readErr)
	}
	if ctx.Err() != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	observed := result.GetReceipt()
	if !setupReceiptMatches(row.OperationID, row.DestinationID, row.recoveryScopeID, observed) {
		return nil, errors.Join(err, errors.New("the receipt does not identify the reviewed operation"))
	}
	switch observed.State {
	case pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE,
		pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, pb.SetupRunState_SETUP_RUN_STATE_RETIRED:
		return observed, nil
	default:
		return nil, errors.Join(err, errors.New("the setup receipt reports an unknown operation state"))
	}
}

func setupReplyLost(peer control.Peer, cause error) bool {
	var lost *setupreply.Lost
	if errors.As(cause, &lost) {
		return true
	}
	if _, ipc := peer.(*control.WorkerIPCClient); !ipc {
		return false
	}
	var network *net.OpError
	if errors.As(cause, &network) && network.Op == "dial" {
		return false
	}
	return setupreply.TransportLost(cause) || setupreply.IsRelayedLoss(cause)
}

func (d setupDestination) history(ctx context.Context, id, scope string) ([]*pb.SetupResultSummary, error) {
	var out []*pb.SetupResultSummary
	cursor := ""
	for {
		r, err := setupCall(ctx, d, rpc.WorkerSystemServiceListSetupResultsProcedure, &pb.ListSetupResultsRequest{DestinationId: id, Cursor: cursor, Limit: 100, RecoveryScopeId: scope}, new(pb.ListSetupResultsResponse), (*developertools.Host).ListResults)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Results...)
		if r.NextCursor == "" {
			return out, nil
		}
		if cursor == r.NextCursor {
			return nil, fmt.Errorf("setup history returned a repeated cursor")
		}
		cursor = r.NextCursor
	}
}
