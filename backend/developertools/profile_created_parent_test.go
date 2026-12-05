package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfileKeepsApprovalWhenAdmissionCreatesTheParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX completion generator")
	}
	for _, scenario := range []struct {
		name     string
		external bool
	}{
		{name: "created by Setup"},
		{name: "created outside Setup", external: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			host, account := fileTestHost(t)
			parent := filepath.Join(account.Home, ".local")
			profile := filepath.Join(parent, ".zshrc")
			host.config.Getenv = func(key string) string {
				if key == "ZDOTDIR" {
					return parent
				}
				return ""
			}
			require.NoDirExists(t, parent)
			request, preview := reviewedRequest(t, host, completionIntent(account))
			change := actionableProfileChange(t, preview, profile)
			require.NoDirExists(t, parent)
			if scenario.external {
				host.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
					if _, err := os.Stat(parent); os.IsNotExist(err) {
						require.NoError(t, os.Mkdir(parent, 0o700))
					}
					return func() {}, nil
				}
			}

			result, err := host.Apply(t.Context(), request)
			require.NoError(t, err)
			index := slices.IndexFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool { return item.ChangeId == change.Id })
			require.NotEqual(t, -1, index)
			if scenario.external {
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Receipt.Items[index].Outcome)
				assert.NoFileExists(t, profile)
				return
			}
			require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, result.Receipt.Items[index].Outcome, result.Receipt.Items[index].Detail)
			content, err := os.ReadFile(profile)
			require.NoError(t, err)
			assert.Contains(t, string(content), profileBegin)

			store, err := host.journalStore(t.Context(), account.destinationID())
			require.NoError(t, err)
			journal, err := store.load(request.OperationId)
			require.NoError(t, err)
			stepIndex := slices.IndexFunc(journal.Steps, func(step *pb.SetupJournalStep) bool { return step.ChangeId == change.Id })
			require.NotEqual(t, -1, stepIndex)
			assert.Len(t, journal.Steps[stepIndex].PhysicalKeys, 2)
		})
	}
}
