package developertools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func probeRestartHost(home string) *Host {
	a := Account{ID: "probe-user", Name: "probe-user", Home: home, LocalData: home, RoamingData: home, Documents: home, InstallationID: "probe-machine"}
	dir := filepath.Join(home, "bin")
	shell := filepath.Join(dir, commandFilename("zsh"))
	return New(Config{Account: func(context.Context) (Account, error) { return a, nil }, Getenv: func(k string) string {
		if k == "PATH" {
			return dir
		}
		return ""
	}, Shells: func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
	}})
}

func TestInterruptedVerificationNeverRelaunchesItsUUID(t *testing.T) {
	if home := os.Getenv("LEAPMUX_TEST_VERIFY_HOME"); home != "" {
		h := probeRestartHost(home)
		h.verifySpelling = func(_ context.Context, _ *Host, _ Account, _ shellVerification, name string) error {
			point := os.Getenv("LEAPMUX_TEST_VERIFY_STOP")
			if point == "before" {
				os.Exit(74)
			}
			file, err := os.OpenFile(filepath.Join(home, "attempts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			require.NoError(t, err)
			_, err = file.WriteString(name + "\n")
			require.NoError(t, errors.Join(err, file.Sync(), file.Close()))
			if point == "between" || name == "leapmux" {
				os.Exit(74)
			}
			return nil
		}
		r, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		id := r.InstalledShells[0].ProfileId
		for _, row := range r.Resources {
			if row.Id == id {
				_, e := h.Verify(t.Context(), &pb.VerifySetupRequest{DestinationId: r.DestinationId, ResourceId: id, ResourceRevision: row.Revision, OperationId: os.Getenv("LEAPMUX_TEST_VERIFY_ID")})
				t.Fatalf("verification returned before simulated process exit: %v", e)
			}
		}
		t.Fatal("no verification resource")
	}
	for _, tc := range []struct{ boundary, attempts string }{{"before", ""}, {"between", "lmx\n"}, {"after", "lmx\nleapmux\n"}} {
		t.Run(tc.boundary, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			dir := filepath.Join(home, "bin")
			require.NoError(t, os.Mkdir(dir, 0o700))
			for _, n := range []string{"zsh", "leapmux", "lmx"} {
				testutil.WriteExecutable(t, filepath.Join(dir, commandFilename(n)), "fixture")
			}
			h := probeRestartHost(home)
			status, err := h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			resource := status.InstalledShells[0].ProfileId
			var revision string
			for _, row := range status.Resources {
				if row.Id == resource {
					revision = row.Revision
				}
			}
			require.NotEmpty(t, revision)
			req := &pb.VerifySetupRequest{DestinationId: status.DestinationId, OperationId: uuid.NewString(), ResourceId: resource, ResourceRevision: revision}
			exe, err := os.Executable()
			require.NoError(t, err)
			child := exec.CommandContext(t.Context(), exe, "-test.run=^TestInterruptedVerificationNeverRelaunchesItsUUID$")
			child.Env = append(os.Environ(), "LEAPMUX_TEST_VERIFY_HOME="+home, "LEAPMUX_TEST_VERIFY_ID="+req.OperationId, "LEAPMUX_TEST_VERIFY_STOP="+tc.boundary)
			output, err := child.CombinedOutput()
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "%s", output)
			require.Equal(t, 74, exit.ExitCode(), "%s", output)
			launched := 0
			h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error { launched++; return nil }
			replayed, err := h.Verify(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, replayed.Receipt.State)
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_VERIFY, replayed.Receipt.Items[0].NextAction)
			require.NotNil(t, replayed.Receipt.VerificationParentOperationId)
			assert.Empty(t, replayed.Receipt.GetVerificationParentOperationId())
			assert.Zero(t, launched)
			attempts, err := os.ReadFile(filepath.Join(home, "attempts"))
			if tc.attempts != "" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, os.ErrNotExist)
			}
			assert.Equal(t, tc.attempts, strings.ReplaceAll(string(attempts), "\r\n", "\n"))
			req.OperationId = uuid.NewString()
			fresh, err := h.Verify(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, fresh.Receipt.State)
			assert.Equal(t, 2, launched)
		})
	}
}
