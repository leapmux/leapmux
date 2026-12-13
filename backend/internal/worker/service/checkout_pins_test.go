package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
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
	foreignPin := storeTestCheckoutPin(t, svc, "user-2", path)
	require.Empty(t, resolve(foreignPin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN))
	foreign := newTestWriter()
	dispatchAs(d, userid.MustNew("user-2"), rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pin}}, foreign)
	requireRejection(t, foreign, codes.PermissionDenied)
	nonBrowser := registerBrowserRequest("pinned-file", fileTabPayload(filepath.Join(path, "file.txt"), path))
	nonBrowser.CheckoutPinId = pin
	rejectedFile := newTestWriter()
	dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, nonBrowser, rejectedFile)
	require.Contains(t, requireRejection(t, rejectedFile, codes.InvalidArgument).message, "only a Browser payload")
	requireNoBrowserTab(t, svc, "pinned-file")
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

func TestCheckoutPinsRejectUnrepresentableCanonicalPath(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name, directory string
		linuxOnly       bool
	}{
		{name: "control character", directory: "control\ncharacter"},
		{name: "invalid UTF-8", directory: "invalid\xff", linuxOnly: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" || (scenario.linuxOnly && runtime.GOOS != "linux") {
				t.Skip("the host filesystem may reject the test filename")
			}
			root := pathutil.Canonicalize(t.TempDir())
			invalid := filepath.Join(root, scenario.directory)
			require.NoError(t, os.Mkdir(invalid, 0o700))
			invalidAlias := filepath.Join(root, "invalid-alias")
			require.NoError(t, os.Symlink(invalid, invalidAlias))
			t.Run("prepare", func(t *testing.T) {
				svc, dispatcher, _ := setupBrowserService(t)
				reservations := 0
				svc.ReserveCheckoutPin = func(context.Context) (*pb.ReserveCheckoutPinResponse, error) {
					reservations++
					return &pb.ReserveCheckoutPinResponse{OwnerUserId: "user-1", PinId: id.Generate()}, nil
				}
				writer := newTestWriter()
				dispatch(dispatcher, rpc.WorkerPrivateServicePrepareCheckoutPinProcedure, &pb.PrepareCheckoutPinRequest{Path: invalidAlias}, writer)
				requireRejection(t, writer, codes.FailedPrecondition)
				require.Zero(t, reservations)
			})
			t.Run("resolve with a valid pin", func(t *testing.T) {
				svc, dispatcher, _ := setupBrowserService(t)
				canonical, err := filepath.EvalSymlinks(invalidAlias)
				require.NoError(t, err)
				identity, err := knownDirectory(canonical)
				require.NoError(t, err)
				descriptor, err := json.Marshal(locationIdentity{Directory: identity})
				require.NoError(t, err)
				invalidPin := id.Generate()
				require.NoError(t, svc.Queries.InsertCheckoutPin(t.Context(), db.InsertCheckoutPinParams{
					OwnerUserID: "user-1", PinID: invalidPin, Path: canonical, IdentityJson: string(descriptor),
				}))
				valid := filepath.Join(root, "docs ")
				require.NoError(t, os.Mkdir(valid, 0o700))
				validAlias := filepath.Join(root, "valid-alias")
				require.NoError(t, os.Symlink(valid, validAlias))
				validPin := storeTestCheckoutPin(t, svc, "user-1", validAlias)

				writer := newTestWriter()
				dispatch(dispatcher, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{invalidPin, validPin}}, writer)
				requireNoRejection(t, writer)
				responses := writer.responsesSnapshot()
				require.Len(t, responses, 1)
				var reply pb.ResolveCheckoutPinsResponse
				require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &reply))
				require.Len(t, reply.Locations, 2)
				require.Equal(t, invalidPin, reply.Locations[0].GetPinId())
				require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_INACCESSIBLE, reply.Locations[0].GetState())
				require.Empty(t, reply.Locations[0].GetPath())
				require.Equal(t, validPin, reply.Locations[1].GetPinId())
				require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY, reply.Locations[1].GetState())
				require.Equal(t, valid, reply.Locations[1].GetPath())
			})
		})
	}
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

// Seed another account's descriptor without changing this Worker's registered owner.
func storeTestCheckoutPin(t *testing.T, svc *Service, owner, dir string) string {
	t.Helper()
	pin, err := capturePin(t.Context(), dir)
	require.NoError(t, err)
	raw, err := json.Marshal(pin.Identity)
	require.NoError(t, err)
	pinID := id.Generate()
	require.NoError(t, svc.Queries.InsertCheckoutPin(t.Context(), db.InsertCheckoutPinParams{
		OwnerUserID: owner, PinID: pinID, Path: pin.Path, IdentityJson: string(raw),
	}))
	return pinID
}

func replaceGitDirectory(t *testing.T, directory string) {
	t.Helper()
	original := filepath.Join(t.TempDir(), "original-git")
	require.NoError(t, os.Rename(directory, original))
	require.NoError(t, os.CopyFS(directory, os.DirFS(original)))
}

func TestPinnedMutationsReverifyIdentityAfterIndexLock(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"checkout", "create", "delete"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, writer := setupTestService(t)
			ctx := testutil.WallClockContext(t)
			repo := pathutil.Canonicalize(initRepo(t))
			main := currentBranchName(t, repo)
			run(t, repo, "git", "checkout", "-b", "target")
			file := filepath.Join(repo, "pin-mutation.txt")
			require.NoError(t, os.WriteFile(file, []byte("target content"), 0o600))
			run(t, repo, "git", "add", "pin-mutation.txt")
			run(t, repo, "git", "commit", "-m", "target content")
			run(t, repo, "git", "checkout", main)
			// The delete target must be fully merged so the unguarded deletion can succeed.
			run(t, repo, "git", "merge", "--no-ff", "target", "-m", "merge target")
			require.NoError(t, os.WriteFile(file, []byte("main content"), 0o600))
			run(t, repo, "git", "commit", "-am", "main content")
			pinID := storeTestCheckoutPin(t, svc, "user-1", repo)
			head := run(t, repo, "git", "rev-parse", "HEAD")
			refs := run(t, repo, "git", "show-ref")
			info, err := queryGitPathInfo(ctx, repo)
			require.NoError(t, err)
			lock := svc.gitIndexLock(info.CommonDir)
			lock.Lock()
			unlock := sync.OnceFunc(lock.Unlock)
			defer unlock()
			waiting := make(chan struct{})
			svc.beforeGitIndexLockFn = func(string) { close(waiting) }
			done := make(chan struct{})
			go func() {
				defer close(done)
				switch operation {
				case "checkout":
					dispatch(dispatcher, rpc.WorkerGitServiceCheckoutBranchProcedure, &pb.CheckoutBranchRequest{Path: repo, Branch: "target", CheckoutPinId: pinID}, writer)
				case "create":
					dispatch(dispatcher, rpc.WorkerGitServiceCreateBranchProcedure, &pb.CreateBranchRequest{Path: repo, NewBranch: "must-not-exist", CheckoutPinId: pinID}, writer)
				case "delete":
					dispatch(dispatcher, rpc.WorkerGitServiceDeleteBranchProcedure, &pb.DeleteBranchRequest{Path: repo, BranchToDelete: "target", CheckoutPinId: pinID}, writer)
				}
			}()
			select {
			case <-waiting:
			case <-ctx.Done():
				t.Fatal("mutation did not reach the repository lock")
			}
			replaceGitDirectory(t, info.CommonDir)
			unlock()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("mutation did not return")
			}
			require.Len(t, writer.rejections(), 1)
			require.Contains(t, writer.rejections()[0].message, "pinned location")
			require.Equal(t, head, run(t, repo, "git", "rev-parse", "HEAD"))
			require.Equal(t, main, currentBranchName(t, repo))
			require.Equal(t, refs, run(t, repo, "git", "show-ref"))
			contents, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "main content", string(contents))
		})
	}
}

func TestPinnedLinkedCheckoutRefusesReplacementAcrossReview(t *testing.T) {
	t.Parallel()
	for _, replacedPart := range []string{"checkout", "common Git directory"} {
		t.Run(replacedPart, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			repo := initRepo(t)
			path := filepath.Join(pathutil.Canonicalize(t.TempDir()), "linked")
			run(t, repo, "git", "worktree", "add", "-b", "linked", path)
			info, err := queryGitPathInfo(t.Context(), path)
			require.NoError(t, err)
			require.NotEqual(t, info.GitDir, info.CommonDir)
			pinID := storeTestCheckoutPin(t, svc, "user-1", path)
			request := &pb.InspectBranchDeletionRequest{Path: path, CheckoutPinId: pinID, PrepareWorktreeRemoval: true}
			writer := newTestWriter()
			dispatch(dispatcher, rpc.WorkerGitServiceInspectBranchDeletionProcedure, request, writer)
			requireNoRejection(t, writer)
			var reviewed pb.InspectBranchDeletionResponse
			require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &reviewed))
			require.NotEmpty(t, reviewed.RemovalSelectionId, "a pin alone does not block removal")
			preservedRef := run(t, repo, "git", "show-ref")
			if replacedPart == "checkout" {
				moved := path + "-old"
				require.NoError(t, os.Rename(path, moved))
				require.NoError(t, os.CopyFS(path, os.DirFS(moved)))
			} else {
				replaceGitDirectory(t, info.CommonDir)
			}
			state := newTestWriter()
			dispatch(dispatcher, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pinID}}, state)
			requireNoRejection(t, state)
			var resolved pb.ResolveCheckoutPinsResponse
			require.NoError(t, proto.Unmarshal(state.responsesSnapshot()[0].GetPayload(), &resolved))
			require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED, resolved.GetLocations()[0].GetState())
			refused := newTestWriter()
			dispatch(dispatcher, rpc.WorkerGitServiceInspectBranchDeletionProcedure, request, refused)
			require.Contains(t, requireRejection(t, refused, codes.FailedPrecondition).message, "pinned location")
			outcome := svc.removeReviewedWorktree(t.Context(), browserUserCaller(), &pb.RemoveReviewedWorktreeRequest{Path: path, RemovalSelectionId: reviewed.GetRemovalSelectionId(), Force: true}, path)
			require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, outcome.GetOutcome())
			require.DirExists(t, path)
			require.Equal(t, preservedRef, run(t, repo, "git", "show-ref"))
			require.Equal(t, "linked", currentBranchName(t, path))
		})
	}
}
