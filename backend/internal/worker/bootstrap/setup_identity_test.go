package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"

	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/developertools/developertoolstest"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestVerifiedWorkerIdentityRefreshesAndSuspendsSkillPolicy(t *testing.T) {
	wiring, client := wireForTestWith(t, pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SeedRegisteredBy = "user-1"
		p.HubAuthorityID = "verified-test-hub"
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

	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{HubAuthorityId: svc.SetupAuthority, RegisteredBy: "user-1"}))
	<-svc.SetupRefreshDone()
	first, online := svc.SetupAssociation().Current()
	require.True(t, online)
	waitForRefresh()
	require.FileExists(t, filepath.Join(skillDir, skills.MarkerFileName))
	require.FileExists(t, path)
	require.Equal(t, originalResults+1, resultCount())

	// Leave work for a repeated refresh so a second scheduling has an effect.
	require.NoError(t, os.RemoveAll(skillDir))
	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{HubAuthorityId: svc.SetupAuthority, RegisteredBy: "user-1"}))
	<-svc.SetupRefreshDone()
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

	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{HubAuthorityId: svc.SetupAuthority, RegisteredBy: "user-2"}))
	<-svc.SetupRefreshDone()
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
	require.True(t, client.OnWorkerIdentity(&pb.WorkerIdentity{HubAuthorityId: svc.SetupAuthority, RegisteredBy: "user-1"}))
	<-svc.SetupRefreshDone()
	wiring.Shutdown()
	assert.NoFileExists(t, path)
}

func TestWorkerGreetingReturnsWhileSetupAdmissionDrains(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the verification fixture pauses a POSIX shell")
	}
	const authority = "authority"
	second := make(chan struct{})
	url := fakehubtest.StartWithAuthority(t, authority, func(ctx context.Context, stream *fakehubtest.Stream) {
		if _, err := stream.Receive(ctx); err != nil {
			return
		}
		if err := stream.Greet(ctx, "owner"); err != nil {
			return
		}
		ordinary := &pb.ConnectResponse{Payload: &pb.ConnectResponse_ReconcileNudge{ReconcileNudge: &pb.ReconcileNudge{}}}
		if err := stream.Send(ctx, ordinary); err != nil {
			return
		}
		select {
		case <-second:
		case <-ctx.Done():
			return
		}
		if err := stream.Send(ctx, ordinary); err != nil {
			return
		}
		_ = stream.ReadUntilClosed(ctx)
	})
	endpoint, err := hubtransport.New(url)
	require.NoError(t, err)
	mockClock := testutil.NewQuartzMock(t)
	client := hub.New(endpoint, hub.WithClock(mockClock))
	wiring, _ := wireForTestWith(t, pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.Client = client
		p.HubAuthorityID = authority
		p.SeedRegisteredBy = "owner"
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc := wiring.Service
	assertJournal, release := developertoolstest.HoldVerificationLockPaused(t, svc.SetupAssociation())
	descriptor, online := svc.SetupAssociation().Current()
	require.True(t, online)
	svc.WorkerID = descriptor.WorkerID
	svc.DataDir = descriptor.PolicyDirectory
	svc.SetupAccount = func(context.Context) (developertools.Account, error) {
		return developertools.Account{ID: descriptor.AccountID, InstallationID: descriptor.InstallationID, Home: filepath.Dir(descriptor.PolicyDirectory)}, nil
	}
	svc.DisconnectSetup()

	events := make(chan struct{}, 2)
	client.OnReconcileNudge = func() { events <- struct{}{} }
	newTimer, stopTimer := testutil.NewTimerTraps(t, mockClock, "hub-identity-timeout")
	connect := make(chan error, 1)
	go func() { connect <- client.Connect(ctx, "fixture-token") }()
	check := testutil.DeadlineContext(t)
	delay := testutil.WaitForTimer(t, check, newTimer)
	select {
	case <-events:
	case <-check.Done():
		t.Fatal("the Hub greeting blocked ordinary Worker traffic")
	}
	testutil.AdvanceAndAwaitStop(t, check, mockClock, delay, stopTimer)
	close(second)
	select {
	case <-events:
	case <-check.Done():
		t.Fatal("the Hub watchdog closed the verified stream while setup was still draining")
	}
	_, online = svc.SetupAssociation().Current()
	require.False(t, online)
	assertJournal()

	release()
	select {
	case <-svc.SetupRefreshDone():
	case <-check.Done():
		t.Fatal("the setup publication did not complete after releasing the old lease")
	}
	_, online = svc.SetupAssociation().Current()
	assert.True(t, online)
	cancel()
	select {
	case err := <-connect:
		require.ErrorIs(t, err, context.Canceled)
	case <-check.Done():
		t.Fatal("the Worker stream did not stop")
	}
}
