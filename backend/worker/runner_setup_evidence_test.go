package worker

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/drain"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerShutdownRecordsOnlyVerifiedSetupDeletion(t *testing.T) {
	const authority = "40ad072b-6a05-4e3d-9e4b-d3eb5e959c70"
	for _, test := range []struct {
		label        string
		start        func(*testing.T) string
		wantDeletion bool
		wantStatus   int
		holdLock     bool
	}{
		{label: "authenticated deregistration", start: func(t *testing.T) string { return startCallbackErrorHubWithAuthority(t, true, authority) }, wantDeletion: true},
		{label: "classified deletion refusal", start: func(t *testing.T) string { return startCallbackErrorHubWithAuthority(t, false, authority) }, wantDeletion: true, holdLock: true},
		{label: "concealed not found", start: startConcealedSetupRefusal, wantStatus: http.StatusNotFound},
		{label: "offline", start: startOfflineSetupHub},
	} {
		t.Run(test.label, func(t *testing.T) {
			hubURL := test.start(t)
			root, err := lifecycle.CanonicalDir(t.TempDir())
			require.NoError(t, err)
			home, err := lifecycle.CanonicalDir(t.TempDir())
			require.NoError(t, err)
			account := func(context.Context) (developertools.Account, error) {
				return developertools.Account{ID: "fixture", Home: home, LocalData: home, InstallationID: "fixture"}, nil
			}
			lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, root), lifecycle.RoleWorker, root)
			require.NoError(t, err)
			t.Cleanup(func() { _ = lease.Close() })
			path := filepath.Join(home, ".agents", "skills", "leapmux-review", "SKILL.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			local := developertools.New(developertools.Config{Account: account})
			worker := developertools.New(developertools.Config{
				Account: account, PolicyDirectory: root, WorkerID: "worker",
				Now: func() time.Time {
					require.NoError(t, os.WriteFile(path, []byte("local file"), 0o600))
					return time.Now()
				},
			})
			association := new(developertools.SetupAssociation)
			descriptor, _, err := association.Publish(t.Context(), worker, authority, "owner")
			require.NoError(t, err)
			workerHost, err := association.Bind(descriptor, "worker", "owner", "", false)
			require.NoError(t, err)
			_, _, err = workerHost.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{"leapmux-review"}}, false)
			require.Error(t, err)
			holds, err := local.ListLocalUnits(t.Context())
			require.NoError(t, err)
			require.NotEmpty(t, holds)
			for _, hold := range holds {
				assert.False(t, hold.CanReconcile)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			key, err := noiseutil.GenerateCompositeKeypair()
			require.NoError(t, err)
			deleted := false
			var refusal error
			cfg := RunConfig{
				HubURL: hubURL, HubAuthorityID: authority, Directory: lease, CompositeKey: key, AuthToken: "token", WorkerID: "worker", RegisteredBy: "owner",
				EncryptionMode: pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
				OnDeregister: func() error {
					deleted = true
					holds, err := local.ListLocalUnits(t.Context())
					require.NoError(t, err)
					require.NotEmpty(t, holds)
					for _, hold := range holds {
						assert.True(t, hold.CanReconcile, "deletion evidence is durable before the cleanup callback")
					}
					return nil
				},
				OnConnectionState: func(state ConnectionState) {
					if !test.wantDeletion && !state.Connected {
						refusal = state.Err
						cancel()
					}
				},
			}
			cleanup := runCleanup{setupAccount: account, closeDatabase: (*sql.DB).Close, closeDirectory: (*lifecycle.DirectoryLease).Close}
			if test.holdLock {
				parent := filepath.Join(home, ".local", "state", "leapmux", "developer-tools", "fixture")
				if runtime.GOOS == "windows" {
					parent = filepath.Join(home, "LeapMux", "developer-tools", "fixture")
				}
				lock, lockErr := os.OpenFile(filepath.Join(parent, "account.lock"), os.O_RDWR, 0)
				require.NoError(t, lockErr)
				defer func() { _ = lock.Close() }()
				require.NoError(t, filelock.Lock(ctx, lock))
				clock := testutil.NewQuartzMock(t)
				const budget = time.Minute
				cfg.ShutdownDeadline = drain.NewDeadline(clock, budget)
				done := make(chan error, 1)
				go func() { done <- run(ctx, cfg, cleanup) }()
				require.Eventually(t, func() bool {
					units, err := local.ListLocalUnits(ctx)
					return err == nil && len(units) > 0 && units[0].CanReconcile
				}, 10*time.Second, 10*time.Millisecond)
				clock.Advance(budget).MustWait(ctx)
				select {
				case err = <-done:
				case <-ctx.Done():
					t.Fatal("Worker shutdown did not return while the account lock remained held")
				}
			} else {
				err = run(ctx, cfg, cleanup)
			}

			require.NoError(t, err)
			assert.Equal(t, test.wantDeletion, deleted)
			if !test.wantDeletion {
				require.Error(t, refusal)
			}
			if test.wantStatus != 0 {
				var upgrade *hub.UpgradeRefusedError
				require.ErrorAs(t, refusal, &upgrade)
				assert.Equal(t, test.wantStatus, upgrade.StatusCode)
			}
			after, err := local.ListLocalUnits(t.Context())
			require.NoError(t, err)
			require.Len(t, after, len(holds))
			for _, hold := range after {
				assert.Equal(t, test.wantDeletion, hold.CanReconcile)
			}
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "local file", string(data))
		})
	}
}

func startConcealedSetupRefusal(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(http.NotFound))
	t.Cleanup(server.Close)
	return server.URL
}

func startOfflineSetupHub(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(http.NotFound))
	server.Close()
	return server.URL
}
