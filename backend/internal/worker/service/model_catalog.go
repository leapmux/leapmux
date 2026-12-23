package service

import (
	"context"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

func registerModelCatalogHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, dispatchPlain, svc.handleGetModelCatalog)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, dispatchTracked, svc.handleRefreshModelCatalog)
}

func (svc *Service) handleGetModelCatalog(
	_ context.Context,
	_ channel.Caller,
	req *leapmuxv1.GetModelCatalogRequest,
	sender channel.ResponseWriter,
) {
	catalog, status := svc.ModelCatalog.Current()
	resp := &leapmuxv1.GetModelCatalogResponse{Status: modelCatalogStatusToProto(status)}
	if req.GetKnownVersion() != catalog.Version() {
		resp.CatalogJsonGzip = catalog.Data()
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleRefreshModelCatalog(
	ctx context.Context,
	caller channel.Caller,
	_ *leapmuxv1.RefreshModelCatalogRequest,
	sender channel.ResponseWriter,
) {
	if !canWriteUsage(caller) {
		sendPermissionDenied(sender, "refreshing the model catalog requires a direct account with agent:write scope")
		return
	}
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	status, err := svc.ModelCatalog.Refresh(ctx)
	if err != nil {
		// Refresh fails only when the caller leaves.
		sendValidationError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RefreshModelCatalogResponse{Status: modelCatalogStatusToProto(status)})
}

func modelCatalogStatusToProto(status modelcatalog.Status) *leapmuxv1.ModelCatalogStatus {
	format := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return timefmt.Format(t)
	}
	return &leapmuxv1.ModelCatalogStatus{
		Version:        status.Version,
		UpdatedAt:      format(status.UpdatedAt),
		CheckedAt:      format(status.CheckedAt),
		RefreshEnabled: status.RefreshEnabled,
		RetryAt:        format(status.RetryAt),
		LastError:      status.LastError,
	}
}
