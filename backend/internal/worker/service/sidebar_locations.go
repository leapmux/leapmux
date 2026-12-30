package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// resolveSidebarLocations identifies the groups that the client already resolved.
// A display ID grants no access to a path and cannot verify a checkout pin.
func (svc *Service) resolveSidebarLocations(ctx context.Context, caller channel.Caller, req *leapmuxv1.ResolveSidebarLocationsRequest, sender channel.ResponseWriter) {
	if !caller.IsDirectAccount() || caller.UserID.IsZero() {
		sendPermissionDenied(sender, "resolving sidebar locations requires direct account access")
		return
	}
	if svc.WorkerID == "" {
		sendFailedPrecondition(sender, "the Worker has no ID")
		return
	}
	locations := req.GetLocations()
	if req.GetWorkspaceId() == "" || len(locations) == 0 || len(locations) > contracts.MaxArtifactBatch {
		sendInvalidArgument(sender, "provide a workspace and a valid number of locations")
		return
	}
	for _, location := range locations {
		path := location.GetPath()
		if !utf8.ValidString(path) || strings.ContainsRune(path, 0) || !filepath.IsAbs(path) {
			sendInvalidArgument(sender, "each sidebar location requires an absolute path")
			return
		}
	}
	key, err := svc.Queries.SidebarLocationKey(ctx)
	if err != nil {
		sendInternalError(sender, "could not read the sidebar location key")
		return
	}
	mac := hmac.New(sha256.New, key)
	reply := &leapmuxv1.ResolveSidebarLocationsResponse{LocationIds: make([][]byte, len(locations))}
	for i, location := range locations {
		kind := "folder"
		if location.GetCheckout() {
			kind = "checkout"
		}
		encoded, err := json.Marshal([6]string{"leapmux/sidebar-location/v1", caller.UserID.String(), svc.WorkerID, req.WorkspaceId, kind, filepath.Clean(location.Path)})
		if err != nil {
			sendInternalError(sender, "could not encode a sidebar location")
			return
		}
		mac.Reset()
		mac.Write(encoded)
		reply.LocationIds[i] = mac.Sum(nil)
	}
	sendProtoResponse(sender, reply)
}
