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
)

func registerDevelopmentHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceExecuteProcessProcedure, svc.development.ExecuteProcess)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceUploadFilesProcedure, svc.development.UploadFiles)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, svc.development.DownloadFiles)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceInspectWorktreeActivityProcedure, svc.development.InspectWorktreeActivity)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, svc.development.CompareWorktrees)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, svc.development.PreviewIntegration)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, svc.development.InspectIntegration)
	registerDevelopment(d, svc, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, svc.development.VerifyIntegration)
}

func registerDevelopment[T any, R decodedRequest[T], Out proto.Message](d ownerOnlyRegistrar, svc *Service, method string, call func(context.Context, channel.Caller, R, int64) (Out, error)) {
	registerOwnerGuarded(d, method, dispatchTracked, func(ctx context.Context, c channel.Caller, r R, w channel.ResponseWriter) {
		var inputs *pb.WorktreeInputs
		var filters []func(string) bool
		switch req := any(r).(type) {
		case *pb.CompareWorktreesRequest:
			inputs = req.Inputs
			for _, p := range req.Paths {
				if strings.HasSuffix(p, "/") {
					p += "**"
				}
				match, err := compileGlobPattern(p)
				if err != nil || !filepath.IsLocal(p) {
					sendInvalidArgument(w, "provide a repository-relative path or glob")
					return
				}
				filters = append(filters, match)
			}
		case *pb.PreviewIntegrationRequest:
			if refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
				return
			}
			inputs = req.Inputs
		case *pb.InspectIntegrationRequest:
			if refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
				return
			}
			if strings.HasPrefix(req.Id, "r_") && refuseUngranted(w, c, pb.Scope_SCOPE_WORKER_EXEC) {
				return
			}
		case *pb.VerifyIntegrationRequest:
			if req.Action == "reserve" || req.Action == "record" {
				if refuseUngranted(w, c, pb.Scope_SCOPE_GIT_READ) || refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
					return
				}
				if req.Action == "reserve" && req.GetRun().GetSource() != svc.WorkerID {
					sendInvalidArgument(w, "wrong source Worker")
					return
				}
			}
			if req.Action == "prepare" && req.GetRun().GetSource() != svc.WorkerID && !req.AllowTransfer {
				sendPermissionDenied(w, "remote verification requires --allow-transfer")
				return
			}
		}
		if inputs != nil {
			if len(inputs.IncludeUntracked) > 0 && refuseUngranted(w, c, pb.Scope_SCOPE_FILE_READ) {
				return
			}
			for i, s := range inputs.Selectors {
				if s == "self" {
					sel, err := svc.resolveCallingWorktree(ctx, c)
					if err != nil {
						sendValidationError(w, err)
						return
					}
					inputs.Selectors[i] = "path:" + sel.GetPath()
				} else if name, ok := strings.CutPrefix(s, "branch:"); ok {
					_, _, err := svc.resolveGitWorktree(ctx, inputs.Dir, &pb.GitWorktreeSelector{Selector: &pb.GitWorktreeSelector_Branch{Branch: name}})
					if err != nil {
						sendValidationError(w, err)
						return
					}
				}
			}
		}
		out, err := call(ctx, c, r, svc.payloadBudget(w))
		if err != nil {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				sendNotFoundError(w, err.Error())
			case errors.Is(err, fs.ErrExist), errors.Is(err, development.ErrRefused):
				_ = w.SendError(int32(codes.FailedPrecondition), err.Error())
			case errors.Is(err, context.DeadlineExceeded):
				_ = w.SendError(int32(codes.DeadlineExceeded), err.Error())
			default:
				sendInvalidArgument(w, err.Error())
			}
			return
		}
		if result, ok := any(out).(*pb.CompareWorktreesResponse); ok {
			svc.decorateComparison(ctx, c, result, filters)
		}
		sendProtoResponse(w, out)
	})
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
