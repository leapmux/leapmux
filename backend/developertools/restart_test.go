package developertools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func restartHost(home string) *Host {
	a := Account{ID: "test", Name: "test", Home: home, InstallationID: "instance", LocalData: home}
	return New(Config{Account: func(context.Context) (Account, error) { return a, nil }, Generator: filepath.Join(home, commandFilename("bundled-cli")), Shells: func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Default: "/bin/zsh", Paths: []string{"/bin/zsh"}}
	}, Getenv: func(string) string { return "" }})
}

func TestRestartAfterCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the generator fixture uses a POSIX executable")
	}
	if home := os.Getenv("LEAPMUX_TEST_CAPTURE_HOME"); home != "" {
		h := restartHost(home)
		a, err := h.config.Account(t.Context())
		require.NoError(t, err)
		path := filepath.Join(home, ".zshrc")
		boundary := os.Getenv("LEAPMUX_TEST_CAPTURE_BOUNDARY")
		h.afterPrepared = func(file string) {
			if file != path {
				return
			}
			switch boundary {
			case "prepared":
				os.Exit(73)
			case "substitution":
				separate := filepath.Join(home, "empty-file")
				require.NoError(t, os.WriteFile(separate, nil, 0o600))
				require.NoError(t, os.Rename(separate, path))
			}
		}
		h.afterPublication = func(file string) {
			if file == path && boundary == "published-with-changed-script" {
				os.Exit(73)
			}
		}
		h.afterCapture = func(file string) {
			if file == path && boundary != "published-with-changed-script" {
				os.Exit(73)
			}
		}
		req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}})
		req.OperationId = os.Getenv("LEAPMUX_TEST_CAPTURE_OP")
		_, err = h.Apply(t.Context(), req)
		t.Fatalf("writer returned before the crash boundary: %v", err)
	}
	for _, boundary := range []string{"prepared", "captured", "substitution", "published-with-changed-script"} {
		t.Run(boundary, func(t *testing.T) {
			_, fixture := fileTestHost(t)
			home := fixture.Home
			h := restartHost(home)
			a, err := h.config.Account(t.Context())
			require.NoError(t, err)
			path := filepath.Join(home, ".zshrc")
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			id := uuid.NewString()
			exe, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestRestartAfterCapture$")
			cmd.Env = append(os.Environ(), "LEAPMUX_TEST_CAPTURE_HOME="+home, "LEAPMUX_TEST_CAPTURE_OP="+id, "LEAPMUX_TEST_CAPTURE_BOUNDARY="+boundary)
			output, err := cmd.CombinedOutput()
			var code *exec.ExitError
			require.True(t, errors.As(err, &code), "%s", output)
			require.Equal(t, 73, code.ExitCode(), "%s", output)
			if boundary == "published-with-changed-script" {
				require.NoError(t, os.Remove(filepath.Join(home, ".zsh", "completions", "_leapmux")))
			}
			result, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: id})
			require.NoError(t, err)
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.Receipt.State)
			if boundary == "published-with-changed-script" {
				var profile *pb.SetupResultItem
				for _, item := range result.Receipt.Items {
					if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
						profile = item
						break
					}
				}
				require.NotNil(t, profile)
				require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, profile.Outcome)
				require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, profile.NextAction)
				require.FileExists(t, profile.BackupPath)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Contains(t, string(data), "fpath=")
				return
			}
			if boundary == "substitution" {
				require.NoError(t, os.WriteFile(path, []byte("competing save"), 0o600))
			}
			out, err := h.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: a.destinationID(), OperationId: id, RecoveryScopeId: testRecoveryScope(t, h)})
			require.NoError(t, err)
			var entry *pb.SetupResultItem
			for _, item := range out.Receipt.Items {
				if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
					entry = item
				}
			}
			require.NotNil(t, entry)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			if boundary == "substitution" {
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, entry.Outcome)
				assert.Equal(t, "competing save", string(data))
				assert.Contains(t, entry.Detail, "Recovery file")
			} else {
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, entry.Outcome, entry.Detail)
				assert.Contains(t, string(data), "compinit")
				assert.FileExists(t, entry.BackupPath)
			}
		})
	}
}
