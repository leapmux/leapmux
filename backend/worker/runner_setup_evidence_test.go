package worker

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	for _, test := range []struct {
		label        string
		start        func(*testing.T) string
		wantDeletion bool
		wantStatus   int
	}{
		{label: "authenticated deregistration", start: func(t *testing.T) string { return startCallbackErrorHub(t, true) }, wantDeletion: true},
		{label: "classified deletion refusal", start: func(t *testing.T) string { return startCallbackErrorHub(t, false) }, wantDeletion: true},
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
			storeID, err := developertools.PolicyStoreIdentity(root)
			require.NoError(t, err)
			path := filepath.Join(home, ".agents", "skills", "leapmux-review", "SKILL.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			local := developertools.New(developertools.Config{Account: account})
			workerHost := developertools.New(developertools.Config{
				Account: account, PolicyDirectory: root, WorkerID: "worker",
				Now: func() time.Time {
					require.NoError(t, os.WriteFile(path, []byte("local file"), 0o600))
					return time.Now()
				},
			}).ForPrincipal(developertools.Principal{
				Kind: "worker", AuthorityID: hubURL, WorkerID: "worker", UserID: "owner", PolicyOwnerID: "owner", PolicyStoreID: storeID,
			})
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
			err = run(ctx, RunConfig{
				HubURL: hubURL, Directory: lease, CompositeKey: key, AuthToken: "token", WorkerID: "worker", RegisteredBy: "owner",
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
			}, runCleanup{setupAccount: account, closeDatabase: (*sql.DB).Close, closeDirectory: (*lifecycle.DirectoryLease).Close})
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
