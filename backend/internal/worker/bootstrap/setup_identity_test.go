package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestVerifiedWorkerIdentityRefreshesAndSuspendsSkillPolicy(t *testing.T) {
	wiring, client := wireForTestWith(t, pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SeedRegisteredBy = "user-1"
	})
	svc := wiring.Service
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir, err := filepath.EvalSymlinks(svc.DataDir)
	require.NoError(t, err)
	svc.HomeDir, svc.DataDir = home, dir
	svc.SetupAccount = func(context.Context) (developertools.Account, error) {
		return developertools.Account{ID: "fixture", Home: home, LocalData: home, InstallationID: "fixture"}, nil
	}
	storeID, err := developertools.PolicyStoreIdentity(dir)
	require.NoError(t, err)
	policy := &pb.SetupPolicyBinding{AuthorityId: svc.SetupAuthority, WorkerId: svc.WorkerID, OwnerId: "user-1", StoreId: storeID}
	local := developertools.New(developertools.Config{Account: svc.SetupAccount})
	owner := developertools.New(developertools.Config{Account: svc.SetupAccount, WorkerID: svc.WorkerID, PolicyDirectory: dir}).ForPrincipal(developertools.Principal{Kind: "worker", AuthorityID: svc.SetupAuthority, WorkerID: svc.WorkerID, UserID: "user-1", PolicyOwnerID: "user-1", PolicyStoreID: storeID})
	state, _, err := owner.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AutoSync: proto.Bool(true), AddSkills: []string{"leapmux-review"}}, false)
	require.NoError(t, err)
	require.True(t, proto.Equal(policy, state.PolicyBinding))
	setup, err := owner.Inspect(t.Context(), nil)
	require.NoError(t, err)
	resultCount := func() int {
		t.Helper()
		history, err := owner.ListResults(t.Context(), &pb.ListSetupResultsRequest{DestinationId: setup.GetDestinationId()})
		require.NoError(t, err)
		require.Empty(t, history.GetNextCursor())
		return len(history.GetResults())
	}
	waitForRefresh := func() {
		t.Helper()
		select {
		case <-svc.SetupRefreshDone():
		case <-time.After(30 * time.Second):
			t.Fatal("worker skill refresh did not finish")
		}
	}
	originalResults := resultCount()
	skillDir := filepath.Join(home, ".agents", "skills", "leapmux-review")
	path := filepath.Join(skillDir, "SKILL.md")
	require.NoError(t, os.RemoveAll(skillDir))

	_, online := svc.SetupAssociation().Current()
	require.False(t, online)
	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{}), "the watchdog still knows the seeded owner")
	_, online = svc.SetupAssociation().Current()
	require.False(t, online)
	waitForRefresh()
	require.NoFileExists(t, path)
	require.Equal(t, originalResults, resultCount())

	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "user-1"}))
	first, online := svc.SetupAssociation().Current()
	require.True(t, online)
	waitForRefresh()
	require.FileExists(t, filepath.Join(skillDir, skills.MarkerFileName))
	require.FileExists(t, path)
	require.Equal(t, originalResults+1, resultCount())

	// Leave work for a repeated refresh so a second scheduling has an effect.
	require.NoError(t, os.RemoveAll(skillDir))
	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "user-1"}))
	waitForRefresh()
	assert.NoFileExists(t, path)
	assert.Equal(t, originalResults+1, resultCount())
	repeated, online := svc.SetupAssociation().Current()
	require.True(t, online)
	assert.Equal(t, first.Generation, repeated.Generation)
	svc.DisconnectSetup()

	blocked := filepath.Join(home, ".agents", "skills", "leapmux", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(blocked), 0o700))
	now := func() time.Time {
		require.NoError(t, os.WriteFile(blocked, []byte("local file"), 0o600))
		return time.Now()
	}
	held := developertools.New(developertools.Config{Account: svc.SetupAccount, WorkerID: svc.WorkerID, PolicyDirectory: dir, Now: now}).
		ForPrincipal(developertools.Principal{Kind: "worker", AuthorityID: svc.SetupAuthority, WorkerID: svc.WorkerID, UserID: "user-1", PolicyOwnerID: "user-1", PolicyStoreID: storeID})
	_, _, err = held.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{"leapmux"}}, false)
	require.Error(t, err)
	holds, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, holds)
	for _, hold := range holds {
		assert.False(t, hold.CanReconcile, "a disconnected registration supplies no evidence")
	}

	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "user-2"}))
	waitForRefresh()
	replacement, online := svc.SetupAssociation().Current()
	require.True(t, online)
	assert.Equal(t, "user-2", replacement.OwnerID)
	assert.Greater(t, replacement.Generation, first.Generation)
	holds, err = local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, holds)
	for _, hold := range holds {
		assert.True(t, hold.CanReconcile, "the real identity callback records positive evidence")
	}
	saved, err := skills.LoadWorkerState(dir)
	require.NoError(t, err)
	assert.True(t, proto.Equal(policy, saved.PolicyBinding))
	assert.NoFileExists(t, path)

	// Returning to the original owner does not reactivate its suspended policy.
	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "user-1"}))
	wiring.Shutdown()
	assert.NoFileExists(t, path)
}
