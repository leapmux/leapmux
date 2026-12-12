package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestPrivateCheckoutPins(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	caller := browserUserCaller()
	svc.ReserveCheckoutPin = func(context.Context) (*pb.ReserveCheckoutPinResponse, error) {
		return &pb.ReserveCheckoutPinResponse{OwnerUserId: "user-1", PinId: id.Generate()}, nil
	}
	prepare := func(path string) string {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServicePrepareCheckoutPinProcedure, &pb.PrepareCheckoutPinRequest{Path: path}, w)
		requireNoRejection(t, w)
		var reply pb.PrepareCheckoutPinResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
		require.True(t, id.IsGenerated(reply.PinId))
		return reply.PinId
	}
	resolve := func(pin string, want pb.CheckoutPinState) string {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pin}}, w)
		requireNoRejection(t, w)
		var reply pb.ResolveCheckoutPinsResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
		require.Len(t, reply.Locations, 1)
		require.Equal(t, want, reply.Locations[0].State)
		return reply.Locations[0].Path
	}
	const ready = pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY
	const replaced = pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED
	base := pathutil.Canonicalize(t.TempDir())
	path := filepath.Join(base, "docs")
	require.NoError(t, os.Mkdir(path, 0700))
	for _, denied := range []channel.Caller{browserQuakeCaller(), channel.NewCaller(caller.UserID, authscope.MustNew(pb.Scope_SCOPE_WORKSPACE_WRITE))} {
		w := newTestWriter()
		dispatchBrowserCaller(d, denied, rpc.WorkerPrivateServicePrepareCheckoutPinProcedure, &pb.PrepareCheckoutPinRequest{Path: path}, w)
		requireRejection(t, w, codes.PermissionDenied)
	}
	require.Empty(t, resolve(id.Generate(), pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN))
	pin := prepare(path)
	require.Equal(t, path, resolve(pin, ready))
	moved := path + "-old"
	require.NoError(t, os.Rename(path, moved))
	resolve(pin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_MISSING)
	require.NoError(t, os.Mkdir(path, 0700))
	resolve(pin, replaced)
	repo := initRepo(t)
	checkout := prepare(repo)
	run(t, repo, "git", "checkout", "-b", "changed")
	require.Equal(t, pathutil.Canonicalize(repo), resolve(checkout, ready))
	run(t, repo, "git", "checkout", "--detach")
	resolve(checkout, ready)
	require.NoError(t, os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, ".old")))
	run(t, repo, "git", "-c", "core.fsmonitor=false", "init")
	for _, key := range []string{"core.fsmonitor", "gc.auto", "maintenance.auto"} {
		value := "0"
		if key == "core.fsmonitor" {
			value = "false"
		}
		run(t, repo, "git", "config", key, value)
	}
	for _, mutation := range []struct {
		method  string
		request proto.Message
	}{
		{rpc.WorkerGitServiceCreateBranchProcedure, &pb.CreateBranchRequest{Path: pathutil.Canonicalize(repo), NewBranch: "must-not-exist", CheckoutPinId: checkout}},
		{rpc.WorkerGitServiceCheckoutBranchProcedure, &pb.CheckoutBranchRequest{Path: pathutil.Canonicalize(repo), Branch: "changed", CheckoutPinId: checkout}},
		{rpc.WorkerGitServiceDeleteBranchProcedure, &pb.DeleteBranchRequest{Path: pathutil.Canonicalize(repo), BranchToDelete: "changed", CheckoutPinId: checkout}},
	} {
		w := newTestWriter()
		dispatch(d, mutation.method, mutation.request, w)
		require.Len(t, w.rejections(), 1)
		require.Contains(t, w.rejections()[0].message, "pinned location")
	}
	resolve(checkout, replaced)
	resolve(prepare(repo), ready)
	if runtime.GOOS != "windows" {
		alias := filepath.Join(base, "alias")
		require.NoError(t, os.Symlink(path, alias))
		require.Equal(t, path, resolve(prepare(alias), ready))
		literal := path + " "
		require.NoError(t, os.Mkdir(literal, 0700))
		browserPin := prepare(literal)
		request := registerBrowserRequest("pinned-browser", browserTabPayload("", "", ""))
		request.Payload.WorkingDir = literal
		request.CheckoutPinId = browserPin
		register := func(req *pb.RegisterTabPayloadRequest) *testResponseWriter {
			w := newTestWriter()
			dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, req, w)
			return w
		}
		wrong := proto.CloneOf(request)
		wrong.Payload.WorkingDir = path
		requireRejection(t, register(wrong), codes.FailedPrecondition)
		requireNoBrowserTab(t, svc, "pinned-browser")
		swapped := filepath.Join(base, "swapped")
		require.NoError(t, os.Mkdir(swapped, 0700))
		raced := proto.CloneOf(request)
		raced.Creation = creationIntent("raced")
		raced.CheckoutPinId = prepare(swapped)
		raced.Payload.WorkingDir = swapped
		svc.worktreeLifecycle.beforeAdmissionFn = func() {
			if err := os.Rename(swapped, swapped+"-old"); err != nil {
				panic(err)
			}
			if err := os.Mkdir(swapped, 0700); err != nil {
				panic(err)
			}
		}
		rejected := register(raced)
		svc.worktreeLifecycle.beforeAdmissionFn = nil
		require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, requireRejection(t, rejected, codes.FailedPrecondition).reason)
		requireNoBrowserTab(t, svc, "raced")
		requireNoRejection(t, register(request))
		stored, err := svc.TabPayloads.Get(t.Context(), "user-1", "pinned-browser")
		require.NoError(t, err)
		require.Equal(t, literal, stored.WorkingDir)
		require.Equal(t, literal, tabPayloadLinkDir(stored))
		svc.CheckPinRetirement = func(context.Context, []string) (*pb.CheckPinRetirementResponse, error) {
			return &pb.CheckPinRetirementResponse{OwnerUserId: "user-1", RetiredPinIds: []string{browserPin}}, nil
		}
		require.NoError(t, svc.ReconcileCheckoutPins(t.Context()))
		require.Empty(t, resolve(browserPin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN))
		requireNoRejection(t, register(request))
		require.DirExists(t, literal)
	}
	svc.CheckPinRetirement = func(context.Context, []string) (*pb.CheckPinRetirementResponse, error) {
		return nil, errors.New("offline")
	}
	require.Error(t, svc.ReconcileCheckoutPins(t.Context()))
	resolve(pin, replaced)
	require.DirExists(t, moved)
}

func TestPinnedBrowserRequiresVerifiedLocation(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	req := registerBrowserRequest("unverified-browser", browserTabPayload("", "", ""))
	req.CheckoutPinId = id.Generate()
	req.Payload.WorkingDir = t.TempDir()
	w := newTestWriter()
	dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, req, w)
	requireRejection(t, w, codes.FailedPrecondition)
	requireNoBrowserTab(t, svc, "unverified-browser")
}

func TestPrivateLocationRefusesZeroOwner(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	var zero userid.UserID
	caller := channel.LocalAgentCaller(zero)
	pin := id.Generate()
	path := t.TempDir()
	svc.ReserveCheckoutPin = func(context.Context) (*pb.ReserveCheckoutPinResponse, error) {
		return &pb.ReserveCheckoutPinResponse{OwnerUserId: "user-1", PinId: pin}, nil
	}
	w := newTestWriter()
	svc.prepareCheckoutPin(ctx, caller, &pb.PrepareCheckoutPinRequest{Path: path}, w)
	requireRejection(t, w, codes.PermissionDenied)
	_, err := svc.verifyCheckoutPin(ctx, zero, pin, path)
	require.Error(t, err)
	require.Error(t, svc.verifyScratchFolder(ctx, zero, pin, path))
	svc.owner.Store(nil)
	svc.CheckPinRetirement = func(context.Context, []string) (*pb.CheckPinRetirementResponse, error) {
		t.Fatal("checked pins without an owner")
		return nil, nil
	}
	require.NoError(t, svc.ReconcileCheckoutPins(ctx))
}
