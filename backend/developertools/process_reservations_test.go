package developertools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSameSetupUUIDUsesSeparatePrincipalAndInstallationStores(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_SETUP_NAMESPACE_HOME"
	const installationEnv = "LEAPMUX_TEST_SETUP_NAMESPACE_INSTALLATION"
	const principalEnv = "LEAPMUX_TEST_SETUP_NAMESPACE_PRINCIPAL"
	const operationEnv = "LEAPMUX_TEST_SETUP_NAMESPACE_UUID"
	if home := os.Getenv(homeEnv); home != "" {
		h := restartHost(home)
		account, err := h.config.Account(t.Context())
		require.NoError(t, err)
		account.InstallationID = os.Getenv(installationEnv)
		h.config.Account = func(context.Context) (Account, error) { return account, nil }
		user := os.Getenv(principalEnv)
		h = h.ForPrincipal(Principal{Kind: "desktop", UserID: user, AuthorityID: "test-hub", DesktopSession: "test-session"})
		id := os.Getenv(operationEnv)
		lookup := &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: id}
		_, err = h.Result(t.Context(), lookup)
		require.ErrorIs(t, err, ErrResultUnavailable)
		if account.InstallationID == "installation-a" && user == "alice" {
			retired, err := h.Retire(t.Context(), &pb.RetireSetupRequest{DestinationId: lookup.DestinationId, OperationId: id, RecoveryScopeId: testRecoveryScope(t, h)})
			require.NoError(t, err)
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_RETIRED, retired.Receipt.State)
			request, _ := reviewedRequest(t, h, &pb.SetupIntent{
				DestinationId: lookup.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
				SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED,
			})
			request.OperationId = id
			_, err = h.Apply(t.Context(), request)
			require.ErrorIs(t, err, ErrOperationConflict)
			state, err := readAccountState(account)
			require.NoError(t, err)
			assert.Equal(t, pb.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE, state.Suggestions)
			return
		}
		suggestion := pb.SetupSuggestion_SETUP_SUGGESTION_MUTED
		if user == "bob" {
			suggestion = pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED
		}
		request, _ := reviewedRequest(t, h, &pb.SetupIntent{
			DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, SetSuggestions: suggestion,
		})
		request.OperationId = id
		result, err := h.Apply(t.Context(), request)
		require.NoError(t, err)
		assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
		require.Len(t, result.Receipt.Items, 1)
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, result.Receipt.Items[0].Outcome)
		readback, err := h.Result(t.Context(), lookup)
		require.NoError(t, err)
		assert.Equal(t, result.Receipt.JournalRevision, readback.Receipt.JournalRevision)
		return
	}

	_, account := newTestHost(t)
	operation := uuid.NewString()
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, setup := range []struct{ installation, principal string }{
		{"installation-a", "alice"}, {"installation-a", "bob"}, {"installation-b", "alice"},
	} {
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSameSetupUUIDUsesSeparatePrincipalAndInstallationStores$")
		override := filepath.Join(account.Home, "ignored-"+setup.installation+"-"+setup.principal)
		cmd.Env = append(os.Environ(), homeEnv+"="+account.Home, installationEnv+"="+setup.installation,
			principalEnv+"="+setup.principal, operationEnv+"="+operation, "HOME="+override, "XDG_STATE_HOME="+override)
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		assert.NoDirExists(t, override)
	}
	for _, test := range []struct {
		installation string
		count        int
		suggestions  pb.SetupSuggestion
	}{{"installation-a", 2, pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED}, {"installation-b", 1, pb.SetupSuggestion_SETUP_SUGGESTION_MUTED}} {
		account.InstallationID = test.installation
		assert.FileExists(t, filepath.Join(account.stateRoot(), "account.lock"))
		state, err := readAccountState(account)
		require.NoError(t, err)
		assert.Equal(t, test.suggestions, state.Suggestions)
		records, err := filepath.Glob(filepath.Join(account.stateRoot(), "operations", "*", operation+".pb"))
		require.NoError(t, err)
		assert.Len(t, records, test.count)
		for _, record := range records {
			var journal pb.SetupJournal
			require.NoError(t, readPrivateRecord(record, &journal))
			expected := pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
			if test.installation == "installation-a" && journal.PrincipalId == "alice" {
				expected = pb.SetupRunState_SETUP_RUN_STATE_RETIRED
			}
			assert.Equal(t, expected, journal.Receipt.State)
		}
	}
}

func TestInterruptedProtectedSkillKeepsTheFileReadRequirement(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_PROTECTED_RESUME_HOME"
	const idEnv = "LEAPMUX_TEST_PROTECTED_RESUME_OP"
	if home := os.Getenv(homeEnv); home != "" {
		h, account := startupFixtureHost(t, home, "worker-a")
		p := *h.principal
		p.CanReadFiles = true
		h = h.ForPrincipal(p)
		path := filepath.Join(home, ".agents", "skills", recoverySkill, "SKILL.md")
		resource := setupResourceAt(t, h, path)
		intent := &pb.SetupIntent{DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Repairs: []*pb.SetupRepair{{
			ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE,
		}}}
		req, _ := reviewedRequest(t, h, intent)
		req.OperationId = os.Getenv(idEnv)
		h.afterPrepared = func(prepared string) {
			if prepared == path {
				os.Exit(73)
			}
		}
		_, err := h.Apply(t.Context(), req)
		t.Fatalf("protected writer returned before the crash boundary: %v", err)
	}

	_, fixture := newTestHost(t)
	narrow, account := startupFixtureHost(t, fixture.Home, "worker-a")
	// The same narrow grant can inspect and apply a clean skill selection.
	selection := selectOneSkill(account, recoverySkill, skills.TargetAgents)
	applySkillSelection(t, narrow, selection)
	path := filepath.Join(account.Home, ".agents", "skills", recoverySkill, "SKILL.md")
	const private = "local protected edit\n"
	require.NoError(t, os.WriteFile(path, []byte(private), 0o600))
	resource := setupResourceAt(t, narrow, path)
	op := uuid.NewString()
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestInterruptedProtectedSkillKeepsTheFileReadRequirement$")
	cmd.Env = append(os.Environ(), homeEnv+"="+account.Home, idEnv+"="+op)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 73, exit.ExitCode(), "%s", output)

	result, err := narrow.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: op})
	require.NoError(t, err)
	found := slices.IndexFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool { return item.ResourceId == resource.Id })
	require.NotEqual(t, -1, found)
	item := result.Receipt.Items[found]
	require.NotEmpty(t, item.BackupResourceId)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.Receipt.State)
	resume := &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: op, RecoveryScopeId: result.Receipt.RecoveryScopeId}
	_, err = narrow.Resume(t.Context(), resume)
	require.ErrorIs(t, err, ErrFileReadRequired)
	file, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, private, string(file))

	p := *narrow.principal
	p.CanReadFiles = true
	wide := narrow.ForPrincipal(p)
	for _, id := range []string{resource.Id, item.BackupResourceId} {
		compare := &pb.PreviewSetupRequest{Intent: &pb.SetupIntent{
			DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, CompareResourceIds: []string{id},
		}}
		_, err := narrow.Preview(t.Context(), compare)
		require.ErrorIs(t, err, ErrFileReadRequired)
		if id == resource.Id {
			preview, err := wide.Preview(t.Context(), compare)
			require.NoError(t, err)
			require.NotEmpty(t, preview.Changes)
			assert.Contains(t, preview.Changes[0].Diff, "local protected edit")
		}
	}
	finished, err := wide.Resume(t.Context(), resume)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, finished.Receipt.State)
	backup, err := wide.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, CompareResourceIds: []string{item.BackupResourceId},
	}})
	require.NoError(t, err)
	require.Len(t, backup.Changes, 1)
	assert.Contains(t, backup.Changes[0].Diff, "local protected edit")
}
