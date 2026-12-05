package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workingBashCompletion = "_init_completion() { return 0; }\n__start_leapmux() { COMPREPLY=(completion); }\ncomplete -F __start_leapmux lmx leapmux\n"

func verificationRuntimeFixture(t *testing.T, shellName string) (*Host, Account, string) {
	t.Helper()
	shell, err := exec.LookPath(shellName)
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("requires a native POSIX " + shellName + " fixture")
	}
	h, account := fileTestHost(t)
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
	}
	dir := filepath.Join(account.Home, ".local", "bin")
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return dir
		}
		return ""
	}
	request, _ := reviewedRequest(t, h, &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS},
	})
	_, err = h.Apply(t.Context(), request)
	require.NoError(t, err)
	if shellName == "bash" {
		profile := resolveShellProfile(account, h.config.Getenv, shell, shell)
		require.NoError(t, os.MkdirAll(profile.scriptDir, 0o700))
		for _, file := range completionFileNames(pb.SetupShell_SETUP_SHELL_BASH) {
			require.NoError(t, os.WriteFile(filepath.Join(profile.scriptDir, file), []byte("# completion fixture\n"), 0o600))
		}
	}
	return h, account, shell
}

func verificationRequestForScope(t *testing.T, h *Host, scope string) *pb.VerifySetupRequest {
	t.Helper()
	scan, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, shell := range scan.InstalledShells {
		if shell.ProfileScope != scope {
			continue
		}
		for _, row := range scan.Resources {
			if row.Id == shell.ProfileId {
				return &pb.VerifySetupRequest{DestinationId: scan.DestinationId, OperationId: uuid.NewString(), ResourceId: row.Id, ResourceRevision: row.Revision}
			}
		}
	}
	t.Fatal("missing verification evidence for " + scope)
	return nil
}

func runInteractiveVerification(t *testing.T, h *Host) *pb.SetupResultItem {
	t.Helper()
	result, err := h.Verify(t.Context(), verificationRequestForScope(t, h, "interactive"))
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 1)
	return result.Receipt.Items[0]
}

func TestVerificationExercisesTheConfirmedBashStartupFile(t *testing.T) {
	h, account, _ := verificationRuntimeFixture(t, "bash")
	require.NoError(t, os.WriteFile(filepath.Join(account.Home, ".bashrc"), []byte(workingBashCompletion), 0o600))
	control := runInteractiveVerification(t, h)
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, control.Outcome, control.Detail)
	custom := filepath.Join(account.Home, "custom bash startup")
	require.NoError(t, os.WriteFile(custom, []byte("# no completion in this profile\n"), 0o600))
	target := verificationRequestForScope(t, h, "interactive")
	confirm, err := h.ReviewProfile(t.Context(), pb.SetupShell_SETUP_SHELL_BASH, target.ResourceId, custom)
	require.NoError(t, err)
	require.NoError(t, h.ConfirmProfile(t.Context(), confirm))
	item := runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, item.Outcome)
	assert.Empty(t, item.VerifiedRevision)
}

func TestInteractiveZshVerificationDoesNotUseTheLoginProfile(t *testing.T) {
	h, account, _ := verificationRuntimeFixture(t, "zsh")
	zshenv := filepath.Join(account.Home, ".zshenv")
	// The fixture registers its own completions. Ubuntu's global compinit
	// can wait for input about directories in the runner's FPATH.
	const fixtureZshenv = "skip_global_compinit=1\n"
	require.NoError(t, os.WriteFile(zshenv, []byte(fixtureZshenv), 0o600))
	script := "export PATH=" + quoteSh(filepath.Join(account.Home, ".local", "bin")) + "\ntypeset -A _comps\n_comps[leapmux]=_fixture\n_comps[lmx]=_fixture\n_fixture() { local -a completions; completions=(completion:test); _describe fixture completions; }\n"
	require.NoError(t, os.WriteFile(filepath.Join(account.Home, ".zprofile"), []byte(script), 0o600))
	item := runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, item.Outcome)
	assert.Empty(t, item.VerifiedRevision)
	require.Equal(t, "The shell could not verify both command names. Reinspect the destination and try again.", item.Detail)
	require.NoError(t, os.WriteFile(filepath.Join(account.Home, ".zshrc"), []byte(script), 0o600))
	item = runInteractiveVerification(t, h)
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome, item.Detail)
	require.NoError(t, os.WriteFile(zshenv, []byte(fixtureZshenv+"# changed startup environment\n"), 0o600))
	assert.NotEqual(t, item.VerifiedRevision, verificationRequestForScope(t, h, "interactive").ResourceRevision)
}

func TestBashVerificationFindsReviewedCommandsAddedByStartup(t *testing.T) {
	h, account, _ := verificationRuntimeFixture(t, "bash")
	h.nativeEnvironment = true
	h.config.Getenv = func(string) string { return "" }
	startup := filepath.Join(account.Home, ".bashrc")
	dir := filepath.Join(account.Home, ".local", "bin")
	line := "export PATH=" + quoteSh(dir) + "\n"
	require.NoError(t, os.WriteFile(startup, []byte(line+workingBashCompletion), 0o600))
	initial := runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, initial.Outcome)
	assert.NotEmpty(t, initial.VerifiedRevision)

	foreign := filepath.Join(account.Home, "other-bin")
	require.NoError(t, os.Mkdir(foreign, 0o700))
	testutil.WriteExecutable(t, filepath.Join(foreign, "lmx"), "#!/bin/sh\nexit 0\n")
	require.NoError(t, os.WriteFile(startup, []byte("export PATH="+quoteSh(foreign+":"+dir)+"\n"+workingBashCompletion), 0o600))
	changed := runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, changed.Outcome)
	assert.Empty(t, changed.VerifiedRevision)
}

func TestBashVerificationUsesATerminalForReviewedStartup(t *testing.T) {
	h, account, _ := verificationRuntimeFixture(t, "bash")
	startup := filepath.Join(account.Home, ".bashrc")
	guard := "[[ -t 0 && -t 1 ]] || return\n"
	require.NoError(t, os.WriteFile(startup, []byte(guard+workingBashCompletion), 0o600))
	item := runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
	assert.NotEmpty(t, item.VerifiedRevision)
	require.NoError(t, os.WriteFile(startup, []byte(guard+"_init_completion() { return 0; }\n__start_leapmux() { COMPREPLY=(other); }\ncomplete -F __start_leapmux lmx leapmux\n"), 0o600))
	item = runInteractiveVerification(t, h)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, item.Outcome)
	assert.Empty(t, item.VerifiedRevision)
}

func TestVerificationDoesNotLaunchAnExecutableReplacedAfterAdmission(t *testing.T) {
	h, account, _ := verificationRuntimeFixture(t, "bash")
	shell := filepath.Join(account.Home, "bash")
	testutil.WriteExecutable(t, shell, "#!/bin/sh\nprintf '%s\\n' \"$LEAPMUX_SETUP_CHECK_MARK\"\n")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{shell}} }
	request := verificationRequestForScope(t, h, "interactive")
	marker := filepath.Join(account.Home, "replacement-started")
	replaced := false
	h.config.Now = func() time.Time {
		if !replaced {
			replaced = true
			require.NoError(t, os.Rename(shell, shell+".old"))
			testutil.WriteExecutable(t, shell, "#!/bin/sh\nprintf 'replacement' > "+quoteSh(marker)+"\n")
		}
		return time.Now()
	}
	result, err := h.Verify(t.Context(), request)
	require.NoError(t, err)
	require.True(t, replaced)
	require.Len(t, result.Receipt.Items, 1)
	assert.NoFileExists(t, marker)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, result.Receipt.Items[0].NextAction)
}
