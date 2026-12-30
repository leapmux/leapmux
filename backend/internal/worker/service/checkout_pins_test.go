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

	"github.com/leapmux/leapmux/generated/contracts"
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
	resolve := func(pin string, want pb.CheckoutPinState) *pb.CheckoutPinLocation {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pin}}, w)
		requireNoRejection(t, w)
		var reply pb.ResolveCheckoutPinsResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
		require.Len(t, reply.Locations, 1)
		require.Equal(t, want, reply.Locations[0].State)
		if want == pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED {
			require.Contains(t, reply.Locations[0].Mismatch, "Shared Git directory path changed from")
		} else {
			require.Empty(t, reply.Locations[0].Mismatch)
		}
		if want != pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY {
			require.Nil(t, reply.Locations[0].Git)
		}
		return reply.Locations[0]
	}
	const ready = pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY
	base := pathutil.Canonicalize(t.TempDir())
	path := filepath.Join(base, "docs")
	require.NoError(t, os.Mkdir(path, 0700))
	for _, denied := range []channel.Caller{browserQuakeCaller(), channel.NewCaller(caller.UserID, authscope.MustNew(pb.Scope_SCOPE_WORKSPACE_WRITE))} {
		w := newTestWriter()
		dispatchBrowserCaller(d, denied, rpc.WorkerPrivateServicePrepareCheckoutPinProcedure, &pb.PrepareCheckoutPinRequest{Path: path}, w)
		requireRejection(t, w, codes.PermissionDenied)
	}
	require.Empty(t, resolve(id.Generate(), pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN).Path)
	pin := prepare(path)
	foreignPin := storeTestCheckoutPin(t, svc, "user-2", path)
	require.Empty(t, resolve(foreignPin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN).Path)
	foreign := newTestWriter()
	dispatchAs(d, userid.MustNew("user-2"), rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pin}}, foreign)
	requireRejection(t, foreign, codes.PermissionDenied)
	nonBrowser := registerBrowserRequest("pinned-file", fileTabPayload(filepath.Join(path, "file.txt"), path))
	nonBrowser.CheckoutPinId = pin
	rejectedFile := newTestWriter()
	dispatch(d, rpc.WorkerPrivateServiceRegisterTabPayloadProcedure, nonBrowser, rejectedFile)
	require.Contains(t, requireRejection(t, rejectedFile, codes.InvalidArgument).message, "only a Browser payload")
	requireNoBrowserTab(t, svc, "pinned-file")
	plain := resolve(pin, ready)
	require.Equal(t, path, plain.Path)
	require.Nil(t, plain.Git)
	moved := path + "-old"
	require.NoError(t, os.Rename(path, moved))
	require.Equal(t, path, resolve(pin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_MISSING).Path)
	require.NoError(t, os.Mkdir(path, 0700))
	require.Equal(t, path, resolve(pin, ready).Path)
	repo := initRepo(t)
	checkout := prepare(repo)
	run(t, repo, "git", "checkout", "-b", "changed")
	resolved := resolve(checkout, ready)
	require.Equal(t, pathutil.Canonicalize(repo), resolved.Path)
	require.NotNil(t, resolved.Git)
	require.Equal(t, "changed", resolved.Git.BranchName)
	require.Equal(t, filepath.Base(repo), resolved.Git.RepoLabel)
	require.False(t, resolved.Git.IsWorktree)
	fileOnly := channel.NewCaller(caller.UserID, authscope.MustNew(pb.Scope_SCOPE_FILE_READ))
	pinWriter := newTestWriter()
	dispatchBrowserCaller(d, fileOnly, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{checkout}}, pinWriter)
	requireNoRejection(t, pinWriter)
	var fileOnlyReply pb.ResolveCheckoutPinsResponse
	require.NoError(t, proto.Unmarshal(pinWriter.responsesSnapshot()[0].GetPayload(), &fileOnlyReply))
	require.Len(t, fileOnlyReply.Locations, 1)
	require.Equal(t, ready, fileOnlyReply.Locations[0].State)
	require.Nil(t, fileOnlyReply.Locations[0].Git)
	run(t, repo, "git", "checkout", "--detach")
	t.Run("mixed batch at the request limit", func(t *testing.T) {
		ids := []string{pin, foreignPin, checkout}
		for len(ids) < contracts.MaxArtifactBatch {
			ids = append(ids, id.Generate())
		}
		request := func(ids []string) *testResponseWriter {
			w := newTestWriter()
			dispatch(d, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: ids}, w)
			return w
		}
		w := request(ids)
		requireNoRejection(t, w)
		var reply pb.ResolveCheckoutPinsResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
		require.Len(t, reply.Locations, len(ids))
		head := run(t, repo, "git", "rev-parse", "HEAD")
		for i, loc := range reply.Locations {
			require.Equal(t, ids[i], loc.PinId)
			switch loc.PinId {
			case pin:
				require.Equal(t, ready, loc.State)
				require.Equal(t, path, loc.Path)
				require.Nil(t, loc.Git)
			case checkout:
				require.Equal(t, ready, loc.State)
				require.Equal(t, resolved.Path, loc.Path)
				require.Equal(t, head[:shortSHALen], loc.GetGit().GetBranchName())
			default:
				require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN, loc.State)
				require.Empty(t, loc.Path)
				require.Nil(t, loc.Git)
			}
		}
		requireRejection(t, request(append(ids, id.Generate())), codes.InvalidArgument)
		requireRejection(t, request([]string{checkout, checkout}), codes.InvalidArgument)
	})
	require.NoError(t, os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, ".old")))
	run(t, repo, "git", "-c", "core.fsmonitor=false", "init")
	for _, key := range []string{"core.fsmonitor", "gc.auto", "maintenance.auto"} {
		value := "0"
		if key == "core.fsmonitor" {
			value = "false"
		}
		run(t, repo, "git", "config", key, value)
	}
	resolve(checkout, ready)
	redirectGitDirectory(t, filepath.Join(repo, ".git"))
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
	require.Equal(t, pathutil.Canonicalize(repo), resolve(checkout, pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED).Path)
	resolve(prepare(repo), ready)
	if runtime.GOOS != "windows" {
		alias := filepath.Join(base, "alias")
		require.NoError(t, os.Symlink(path, alias))
		require.Equal(t, path, resolve(prepare(alias), ready).Path)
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
			if err := os.WriteFile(swapped, nil, 0600); err != nil {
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
		require.Empty(t, resolve(browserPin, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN).Path)
		requireNoRejection(t, register(request))
		require.DirExists(t, literal)
	}
	svc.CheckPinRetirement = func(context.Context, []string) (*pb.CheckPinRetirementResponse, error) {
		return nil, errors.New("offline")
	}
	require.Error(t, svc.ReconcileCheckoutPins(t.Context()))
	require.Equal(t, path, resolve(pin, ready).Path)
	require.DirExists(t, moved)
}

func TestCheckoutPinFollowsSavedPaths(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	svc.ReserveCheckoutPin = func(context.Context) (*pb.ReserveCheckoutPinResponse, error) {
		return &pb.ReserveCheckoutPinResponse{OwnerUserId: "user-1", PinId: id.Generate()}, nil
	}
	repo := pathutil.Canonicalize(initRepo(t))
	for _, path := range []string{pathutil.Canonicalize(t.TempDir()), repo} {
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServicePrepareCheckoutPinProcedure, &pb.PrepareCheckoutPinRequest{Path: path}, w)
		requireNoRejection(t, w)
		var reply pb.PrepareCheckoutPinResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
		rows, err := svc.Queries.ListCheckoutPins(t.Context(), db.ListCheckoutPinsParams{OwnerUserID: "user-1", PinIds: []string{reply.PinId}})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		row := rows[0]
		require.Equal(t, path, row.Path)
		var saved map[string]any
		require.NoError(t, json.Unmarshal([]byte(row.IdentityJson), &saved))
		if path == repo {
			dir := filepath.Join(repo, ".git")
			require.Equal(t, map[string]any{"git": map[string]any{"gitDir": dir, "commonDir": dir}}, saved)
		} else {
			require.Empty(t, saved)
		}
		// An existing pin may contain obsolete identifiers for all three directories.
		stale := map[string]any{"Volume": 42, "FileIndex": 7, "CreatedAtUnixNanos": 1}
		saved["directory"] = stale
		saved["directoryVolume"] = "another-volume"
		if git, ok := saved["git"].(map[string]any); ok {
			git["gitDirID"], git["commonDirID"] = stale, stale
			saved["gitVolume"], saved["commonVolume"] = "old", "old"
		}
		raw, err := json.Marshal(saved)
		require.NoError(t, err)
		row.IdentityJson = string(raw)
		location, state, reason := readPin(t.Context(), row)
		require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY, state, reason)
		require.NotNil(t, location)
		require.NoError(t, location.verify(t.Context()))
		if path == repo {
			redirectGitDirectory(t, filepath.Join(repo, ".git"))
			location, state, reason = readPin(t.Context(), row)
			require.Nil(t, location)
			require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED, state)
			require.Contains(t, reason, "Shared Git directory path changed")
		}
	}
}

func TestCheckoutPinRechecksFolderTypeAndTarget(t *testing.T) {
	t.Parallel()
	base := pathutil.Canonicalize(t.TempDir())
	path := filepath.Join(base, "docs")
	row := db.CheckoutPinPayload{Path: path, IdentityJson: "{}"}
	checkReplaced := func(reason string) {
		t.Helper()
		loc, state, detail := readPin(t.Context(), row)
		require.Nil(t, loc)
		require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_REPLACED, state)
		require.Equal(t, reason, detail)
	}

	require.NoError(t, os.WriteFile(path, nil, 0o600))
	checkReplaced("The saved path is no longer a folder.")
	require.NoError(t, os.Remove(path))

	if runtime.GOOS != "windows" {
		target := filepath.Join(base, "other")
		require.NoError(t, os.Symlink(target, path))
		checkReplaced("The folder exists, but a linked path or Git directory is missing.")
		require.NoError(t, os.Mkdir(target, 0o700))
		checkReplaced(`Folder path changed from "` + path + `" to "` + target + `".`)
		require.NoError(t, os.Remove(path))
	}

	require.NoError(t, os.CopyFS(path, os.DirFS(testutil.NewEmptyGitRepo(t))))
	checkReplaced("The folder is now a Git checkout.")
	require.NoError(t, os.Rename(filepath.Join(path, ".git"), filepath.Join(base, "metadata")))
	loc, state, detail := readPin(t.Context(), row)
	require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY, state)
	require.Empty(t, detail)
	require.NotNil(t, loc)
	require.Equal(t, path, loc.Path)
	require.Nil(t, loc.Identity.Git)
}

func TestCheckoutPinRejectsInvalidDescriptor(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "null", "[]", `{"git":false}`} {
		loc, state, reason := readPin(t.Context(), db.CheckoutPinPayload{Path: t.TempDir(), IdentityJson: raw})
		require.Nil(t, loc)
		require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_UNKNOWN, state)
		require.Empty(t, reason)
	}
}

func TestCheckoutPinIdentityDetails(t *testing.T) {
	t.Parallel()
	var mismatch pinMismatch
	require.ErrorAs(t, comparePinPath("Folder", "a", "b"), &mismatch)
	require.Equal(t, pinMismatch(`Folder path changed from "a" to "b".`), mismatch)
	var plain *pinGitPaths
	git := &pinGitPaths{CommonDir: "repo", GitDir: "one"}
	require.ErrorAs(t, git.compare(&pinGitPaths{CommonDir: "repo", GitDir: "two"}), &mismatch)
	require.Equal(t, pinMismatch(`Worktree Git directory path changed from "one" to "two".`), mismatch)
	require.ErrorAs(t, plain.compare(git), &mismatch)
	require.Contains(t, string(mismatch), "now a Git checkout")
	require.ErrorAs(t, git.compare(plain), &mismatch)
	require.Contains(t, string(mismatch), "no longer a Git checkout")
	require.ErrorIs(t, mismatch, errPinChanged)
	require.Equal(t, errPinChanged.Error(), mismatch.Error())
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
				invalidPin := id.Generate()
				require.NoError(t, svc.Queries.InsertCheckoutPin(t.Context(), db.InsertCheckoutPinParams{
					OwnerUserID: "user-1", PinID: invalidPin, Path: canonical, IdentityJson: "{}",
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

// Keep the working tree and commits intact while changing the Git directory path.
func redirectGitDirectory(t *testing.T, directory string) {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "relocated-git")
	require.NoError(t, os.Rename(directory, dest))
	require.NoError(t, os.WriteFile(directory, []byte("gitdir: "+filepath.ToSlash(dest)+"\n"), 0o600))
}

func TestPinnedMutationsReverifyPathsAfterIndexLock(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"checkout", "create", "delete"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, writer := setupTestService(t)
			ctx := testutil.WallClockContext(t)
			repo := filepath.Join(pathutil.Canonicalize(t.TempDir()), "linked")
			run(t, initRepo(t), "git", "worktree", "add", "-b", "linked", repo)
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
			// Keep the common directory and its lock unchanged. Only the
			// worktree Git directory moves while the operation waits.
			moved := info.GitDir + "-moved"
			require.NoError(t, os.Rename(info.GitDir, moved))
			require.NoError(t, os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+filepath.ToSlash(moved)+"\n"), 0o600))
			unlock()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("mutation did not return")
			}
			require.Contains(t, requireRejection(t, writer, codes.FailedPrecondition).message, "pinned location")
			require.Equal(t, head, run(t, repo, "git", "rev-parse", "HEAD"))
			require.Equal(t, main, currentBranchName(t, repo))
			require.Equal(t, refs, run(t, repo, "git", "show-ref"))
			contents, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "main content", string(contents))
		})
	}
}

func TestPinnedLinkedCheckoutFollowsPathsButRemovalRequiresFreshReview(t *testing.T) {
	t.Parallel()
	for _, replacedPart := range []string{"checkout", "common Git directory", "worktree Git directory"} {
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
			switch replacedPart {
			case "checkout":
				moved := path + "-old"
				require.NoError(t, os.Rename(path, moved))
				require.NoError(t, os.CopyFS(path, os.DirFS(moved)))
			case "common Git directory":
				admin, err := filepath.Rel(info.CommonDir, info.GitDir)
				require.NoError(t, err)
				require.NoError(t, replaceLaunchDirectory(info.CommonDir, filepath.Join(t.TempDir(), "original-git"), admin))
			case "worktree Git directory":
				replaceGitDirectory(t, info.GitDir)
			}
			state := newTestWriter()
			dispatch(dispatcher, rpc.WorkerPrivateServiceResolveCheckoutPinsProcedure, &pb.ResolveCheckoutPinsRequest{PinIds: []string{pinID}}, state)
			requireNoRejection(t, state)
			var resolved pb.ResolveCheckoutPinsResponse
			require.NoError(t, proto.Unmarshal(state.responsesSnapshot()[0].GetPayload(), &resolved))
			require.Equal(t, pb.CheckoutPinState_CHECKOUT_PIN_STATE_READY, resolved.GetLocations()[0].GetState())
			require.Empty(t, resolved.GetLocations()[0].GetMismatch())
			// A pin follows the path. The removal approval still covers only the
			// specific worktree that the user reviewed.
			outcome := svc.removeReviewedWorktree(t.Context(), browserUserCaller(), &pb.RemoveReviewedWorktreeRequest{Path: path, RemovalSelectionId: reviewed.GetRemovalSelectionId(), Force: true}, path)
			require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, outcome.GetOutcome())
			require.DirExists(t, path)
			require.Equal(t, preservedRef, run(t, repo, "git", "show-ref"))
			require.Equal(t, "linked", currentBranchName(t, path))
		})
	}
}

func TestPinPathCase(t *testing.T) {
	t.Parallel()
	require.Error(t, comparePinPath("Folder", "Project", "project"))
	require.False(t, (&pinGitPaths{CommonDir: "Project"}).sameRepository("project"))
}
