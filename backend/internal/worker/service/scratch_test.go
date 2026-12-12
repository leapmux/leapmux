package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestScratchLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("startup failed")
	}
	open := func(req *pb.OpenAgentRequest) *pb.AgentInfo {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
		requireNoRejection(t, w)
		var resp pb.OpenAgentResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return resp.Agent
	}
	list := func() []*pb.ScratchFolder {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServiceListScratchFoldersProcedure, &pb.ListScratchFoldersRequest{}, w)
		requireNoRejection(t, w)
		var resp pb.ListScratchFoldersResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return resp.Folders
	}
	require.Empty(t, list())
	req := &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("scratch-agent")}
	a := open(req)
	require.True(t, id.IsGenerated(a.ScratchId))
	require.Equal(t, filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch", a.ScratchId), a.WorkingDir)
	require.DirExists(t, a.WorkingDir)
	require.Equal(t, a.ScratchId, open(req).ScratchId)
	require.Len(t, list(), 1)
	marker := filepath.Join(a.WorkingDir, ".saved")
	require.NoError(t, os.WriteFile(marker, []byte("retain"), 0600))
	b := open(&pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("second")})
	require.NotEqual(t, a.WorkingDir, b.WorkingDir)
	closeTabAndWait(t, svc, d, &pb.CloseTabRequest{Tab: agentTabIdent(a.Id)})
	runCleanup(t.Context(), svc.DB, svc.InputQueue, time.Now().Add(8*24*time.Hour))
	_, err := svc.Queries.GetAgentByID(t.Context(), a.Id)
	require.Error(t, err)
	require.FileExists(t, marker)
	require.Len(t, list(), 2)
	reopened := open(&pb.OpenAgentRequest{WorkingDir: a.WorkingDir, Creation: creationIntent("reopen")})
	require.Equal(t, a.ScratchId, reopened.ScratchId)
	require.NoError(t, os.Rename(a.WorkingDir, a.WorkingDir+"-moved"))
	require.NoError(t, os.Mkdir(a.WorkingDir, 0700))
	require.Error(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.ScratchId, a.WorkingDir))
	require.Len(t, list(), 1)
}

func TestScratchRefusesUnsafeBase(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := svc.DataDir
	svc.DataDir = ""
	_, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.Error(t, err)
	svc.DataDir = initRepo(t)
	_, err = svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.Error(t, err)
	if runtime.GOOS != "windows" {
		svc.DataDir = dir
		elsewhere := t.TempDir()
		require.NoError(t, os.Symlink(elsewhere, filepath.Join(dir, "scratch")))
		_, err = svc.createScratchFolder(t.Context(), svc.RegisteredBy())
		require.Error(t, err)
		entries, err := os.ReadDir(elsewhere)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestScratchRollbackAndIndeterminateCommit(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("offline")
	}
	for _, kind := range []string{"empty", "hidden", "substituted", "unknown"} {
		a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
		require.NoError(t, err)
		switch kind {
		case "hidden":
			require.NoError(t, os.WriteFile(filepath.Join(a.path, ".hidden"), nil, 0600))
		case "substituted":
			require.NoError(t, os.Rename(a.path, a.path+"-original"))
			require.NoError(t, os.Mkdir(a.path, 0700))
		}
		a.finish(&creationOperation{commitAttempted: kind == "unknown"})
		if kind == "empty" {
			require.NoDirExists(t, a.path)
		} else {
			require.DirExists(t, a.path)
		}
	}
	req := &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("lost")}
	svc.commitCreationFn = func(tx *sql.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		return errors.New("commit reply lost")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
	require.Len(t, w.rejections(), 1)
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.rejections()[0].reason)
	row, err := svc.Queries.GetAgentByID(t.Context(), "lost")
	require.NoError(t, err)
	require.DirExists(t, row.WorkingDir)
	svc.commitCreationFn = nil
	retry := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, retry)
	requireNoRejection(t, retry)
	var reply pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(retry.responsesSnapshot()[0].GetPayload(), &reply))
	require.Equal(t, row.ScratchID, reply.GetAgent().GetScratchId())
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 51})
	require.NoError(t, err)
	require.Len(t, folders, 1)
}

func TestScratchReplacedBaseAcrossRestart(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no process in this test")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("retained"), Scratch: true}, w)
	requireNoRejection(t, w)
	drainAllInFlight(svc)
	var reply pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	folder := reply.Agent.GetWorkingDir()
	base := filepath.Dir(folder)
	require.NoError(t, os.Rename(base, base+"-old"))
	require.NoError(t, os.Mkdir(base, 0700))
	require.NoError(t, os.Rename(filepath.Join(base+"-old", filepath.Base(folder)), folder))
	orphan := filepath.Join(base, id.Generate())
	require.NoError(t, os.Mkdir(orphan, 0700))
	restarted := &Service{Config: svc.Config, Queries: svc.Queries}
	restarted.SetRegisteredBy(svc.RegisteredBy())
	restarted.inspectScratchInventory(t.Context())
	_, err := restarted.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.ErrorContains(t, err, "Scratch directory changed")
	require.Error(t, restarted.verifyScratchFolder(t.Context(), svc.RegisteredBy(), reply.Agent.GetScratchId(), folder))
	require.DirExists(t, orphan)
}
