package service

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/development"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
)

func registerDevelopmentHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, rpc.WorkerDevelopmentServiceExecuteProcessProcedure, dispatchTracked, svc.handleExecuteProcess)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceUploadFilesProcedure, svc.development.UploadFiles)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, svc.development.DownloadFiles)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceInspectWorktreeActivityProcedure, svc.development.InspectWorktreeActivity)
	registerOwnerGuarded(d, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, dispatchTracked, svc.handleCompareWorktrees)
	registerOwnerGuarded(d, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, dispatchTracked, svc.handlePreviewIntegration)
	registerOwnerGuarded(d, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, dispatchTracked, svc.handleInspectIntegration)
	registerOwnerGuarded(d, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, dispatchTracked, svc.handleVerifyIntegration)
}

func registerDevelopment[T any, R decodedRequest[T], Out proto.Message](d ownerOnlyRegistrar, svc *Service, method string, call func(context.Context, channel.Caller, R, int64) (Out, error)) {
	registerOwnerGuarded(d, method, dispatchTracked, func(ctx context.Context, c channel.Caller, r R, w channel.ResponseWriter) {
		budget := svc.payloadBudget(w)
		out, err := call(ctx, c, r, budget)
		sendDevelopmentResult(w, method, out, err)
	})
}

func (svc *Service) handleExecuteProcess(ctx context.Context, c channel.Caller, req *pb.ExecuteProcessRequest, w channel.ResponseWriter) {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	if err := svc.development.ExecuteProcess(ctx, c, req, svc.payloadBudget(w), w); err != nil {
		sendDevelopmentError(w, method, err)
	}
}

func sendDevelopmentResult(w channel.ResponseWriter, method string, out proto.Message, err error) {
	if err != nil {
		sendDevelopmentError(w, method, err)
		return
	}
	sendProtoResponse(w, out)
}

func (svc *Service) resolveDevelopmentInputs(ctx context.Context, c channel.Caller, inputs *pb.WorktreeInputs, w channel.ResponseWriter) (context.Context, bool) {
	if inputs != nil {
		expectedBranches := map[string]string{}
		for i, s := range inputs.Selectors {
			if s == "self" {
				sel, err := svc.resolveCallingWorktree(ctx, c)
				if err != nil {
					sendValidationError(w, err)
					return ctx, false
				}
				inputs.Selectors[i] = "path:" + sel.GetPath()
			} else if name, ok := strings.CutPrefix(s, "branch:"); ok {
				_, entry, err := svc.resolveGitWorktree(ctx, inputs.Dir, &pb.GitWorktreeSelector{Selector: &pb.GitWorktreeSelector_Branch{Branch: name}})
				if errors.Is(err, errGitWorktreeAmbiguous) {
					_ = w.SendErrorWithDetails(int32(codes.NotFound), err.Error(), pb.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, pb.RpcErrorReason_RPC_ERROR_REASON_AMBIGUOUS_WORKTREE)
					return ctx, false
				}
				if errors.Is(err, errGitWorktreeNotFound) {
					sendNotFoundError(w, err.Error())
					return ctx, false
				}
				if err != nil {
					sendValidationError(w, err)
					return ctx, false
				}
				inputs.Selectors[i] = "path:" + entry.Path
				expectedBranches[entry.Path] = entry.Branch
			}
		}
		if len(expectedBranches) > 0 {
			ctx = development.WithExpectedWorktreeBranches(ctx, expectedBranches)
		}
	}
	return ctx, true
}

func (svc *Service) handleCompareWorktrees(ctx context.Context, c channel.Caller, req *pb.CompareWorktreesRequest, w channel.ResponseWriter) {
	const method = rpc.WorkerDevelopmentServiceCompareWorktreesProcedure
	budget := svc.payloadBudget(w)
	var filters []func(string) bool

	if len(req.Inputs.GetIncludeUntracked()) > 0 && refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
		return
	}
	if req.Inputs.GetCommitted() || req.Inputs.GetWorking() || len(req.Inputs.GetIncludeUntracked()) > 0 {
		sendInvalidArgument(w, "comparison supports tracked working changes only")
		return
	}
	if int64(proto.Size(req)) > budget {
		_ = w.SendError(int32(codes.FailedPrecondition), "comparison request exceeds channel budget, select fewer worktrees or paths")
		return
	}

	for _, p := range req.Paths {
		if strings.HasSuffix(p, "/") {
			p += "**"
		}
		match, err := codeindex.CompilePathGlobPattern(p)
		if err != nil || !filepath.IsLocal(p) {
			sendInvalidArgument(w, "provide a repository-relative path or glob")
			return
		}
		filters = append(filters, match)
	}
	ctx, ok := svc.resolveDevelopmentInputs(ctx, c, req.Inputs, w)
	if !ok {
		return
	}
	out, err := svc.development.CompareWorktrees(ctx, c, req, budget)
	if err == nil {
		svc.decorateComparison(ctx, c, out, filters)
		if int64(proto.Size(out)) > budget {
			_ = w.SendError(int32(codes.FailedPrecondition), "comparison with attached tabs exceeds channel budget, select fewer checkouts")
			return
		}
	}
	sendDevelopmentResult(w, method, out, err)
}

func (svc *Service) handlePreviewIntegration(ctx context.Context, c channel.Caller, req *pb.PreviewIntegrationRequest, w channel.ResponseWriter) {
	const method = rpc.WorkerDevelopmentServicePreviewIntegrationProcedure
	budget := svc.payloadBudget(w)

	if refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
		return
	}

	ctx, ok := svc.resolveDevelopmentInputs(ctx, c, req.Inputs, w)
	if !ok {
		return
	}
	out, err := svc.development.PreviewIntegration(ctx, c, req, budget)
	sendDevelopmentResult(w, method, out, err)
}

func (svc *Service) handleInspectIntegration(ctx context.Context, c channel.Caller, req *pb.InspectIntegrationRequest, w channel.ResponseWriter) {
	const method = rpc.WorkerDevelopmentServiceInspectIntegrationProcedure
	budget := svc.payloadBudget(w)

	if refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
		return
	}
	if strings.HasPrefix(req.Id, "r_") && refuseUngranted(w, c, pb.Scope_SCOPE_WORKER_EXEC) {
		return
	}
	out, err := svc.development.InspectIntegration(ctx, c, req, budget)
	sendDevelopmentResult(w, method, out, err)
}

func (svc *Service) handleVerifyIntegration(ctx context.Context, c channel.Caller, req *pb.VerifyIntegrationRequest, w channel.ResponseWriter) {
	const method = rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure
	budget := svc.payloadBudget(w)

	if req.Action == "reserve" || req.Action == "record" || req.Action == "lookup" {
		if refuseUngranted(w, c, pb.Scope_SCOPE_GIT_READ) || refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
			return
		}
		if (req.Action == "reserve" || req.Action == "lookup") && req.GetRun().GetSource() != svc.WorkerID {
			sendInvalidArgument(w, "wrong source Worker")
			return
		}
	}
	if req.Action == "prepare" && req.GetRun().GetSource() != svc.WorkerID && !req.AllowTransfer {
		sendPermissionDenied(w, "remote verification requires --allow-transfer")
		return
	}
	out, err := svc.development.VerifyIntegration(ctx, c, req, budget)
	sendDevelopmentResult(w, method, out, err)
}

func sendDevelopmentError(w channel.ResponseWriter, method string, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		sendNotFoundError(w, err.Error())
	case errors.Is(err, development.ErrRefused) &&
		(method == rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure || method == rpc.WorkerDevelopmentServiceInspectIntegrationProcedure):
		_ = w.SendErrorWithDetails(int32(codes.FailedPrecondition), err.Error(), pb.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, pb.RpcErrorReason_RPC_ERROR_REASON_INTEGRATION_REFUSED)
	case errors.Is(err, fs.ErrExist), errors.Is(err, development.ErrRefused):
		sendFailedPrecondition(w, err.Error())
	case errors.Is(err, context.Canceled):
		_ = w.SendError(int32(codes.Canceled), err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		_ = w.SendError(int32(codes.DeadlineExceeded), err.Error())
	default:
		sendInvalidArgument(w, err.Error())
	}
}

func (svc *Service) decorateComparison(ctx context.Context, c channel.Caller, res *pb.CompareWorktreesResponse, filters []func(string) bool) {
	var tabs []liveWorktreeTab
	if c.Allows(pb.Scope_SCOPE_AGENT_READ) {
		tabs, _ = svc.liveWorktreeTabs(ctx)
	}
	skip := func(p string) bool {
		return !slices.ContainsFunc(filters, func(f func(string) bool) bool { return f(p) })
	}
	for _, row := range res.Checkouts {
		if len(filters) > 0 {
			row.Committed = slices.DeleteFunc(row.Committed, skip)
			row.Staged = slices.DeleteFunc(row.Staged, skip)
			row.Unstaged = slices.DeleteFunc(row.Unstaged, skip)
			row.Untracked = slices.DeleteFunc(row.Untracked, skip)
		}
		if row.Error != "" {
			continue
		}
		for _, tab := range tabs {
			if tab.key.tabType != pb.TabType_TAB_TYPE_AGENT {
				continue
			}
			for _, dir := range tab.referenceDirs() {
				if rel, err := filepath.Rel(row.Path, dir); err == nil && filepath.IsLocal(rel) {
					row.Agents = append(row.Agents, tab.key.tabID)
					break
				}
			}
		}
		slices.Sort(row.Agents)
	}
}
