package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarkerReceiptRechecksUnrecordedPublication(t *testing.T) {
	const (
		homeEnv      = "LEAPMUX_TEST_MARKER_RECEIPT_HOME"
		boundaryEnv  = "LEAPMUX_TEST_MARKER_RECEIPT_BOUNDARY"
		operationEnv = "LEAPMUX_TEST_MARKER_RECEIPT_OPERATION"
		priorEnv     = "LEAPMUX_TEST_MARKER_RECEIPT_PRIOR"
	)
	if home := os.Getenv(homeEnv); home != "" {
		h, a := startupFixtureHost(t, home, "worker-a")
		exitAfterMarker := func(path string) {
			if filepath.Base(path) == skills.MarkerFileName {
				os.Exit(73)
			}
		}
		if os.Getenv(boundaryEnv) == "capture" {
			h.afterCapture = exitAfterMarker
			h.beforeInPlaceMutation = exitAfterMarker
		} else {
			h.afterPublication = exitAfterMarker
		}
		if os.Getenv(boundaryEnv) == "configure" {
			intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
			intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: false})
			request, _ := reviewedRequest(t, h, intent)
			request.OperationId = os.Getenv(operationEnv)
			_, err := h.Apply(t.Context(), request)
			t.Fatalf("setup returned before marker publication: %v", err)
		}
		if prior := os.Getenv(priorEnv); prior != "" {
			view, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: prior})
			require.NoError(t, err)
			marker := receiptMarkerItem(t, view.Receipt)
			require.True(t, marker.CanSupersede)
			req, _ := reviewedRequest(t, h, &pb.SetupIntent{
				DestinationId: a.destinationID(),
				Mode:          pb.SetupMode_SETUP_MODE_CONFIGURE,
				Predecessors:  []*pb.SetupPredecessor{{OperationId: prior, UnitId: marker.UnitId, JournalRevision: view.Receipt.JournalRevision}},
			})
			req.OperationId = os.Getenv(operationEnv)
			_, err = h.Apply(t.Context(), req)
			t.Fatalf("successor returned before marker publication: %v", err)
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup returned before the marker boundary: %v", err)
	}

	crash := func(t *testing.T, home, boundary, op, prior string) {
		t.Helper()
		exe, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestMarkerReceiptRechecksUnrecordedPublication$")
		cmd.Env = append(os.Environ(), homeEnv+"="+home, boundaryEnv+"="+boundary, operationEnv+"="+op, priorEnv+"="+prior)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit, "%s", out)
		require.Equal(t, 73, exit.ExitCode(), "%s", out)
	}

	for _, publication := range []string{"startup", "successor", "configure", "recorded"} {
		t.Run(publication, func(t *testing.T) {
			_, fixture := newTestHost(t)
			h, a := startupFixtureHost(t, fixture.Home, "worker-a")
			dir, _ := outdatedSkillFixture(t, h, a)
			var operation string
			switch publication {
			case "startup":
				crash(t, a.Home, "publication", "", "")
				operation = newestStartupJournal(t, h, a).Receipt.OperationId
			case "successor":
				crash(t, a.Home, "capture", "", "")
				prior := newestStartupJournal(t, h, a).Receipt.OperationId
				operation = uuid.NewString()
				crash(t, a.Home, "publication", operation, prior)
			case "configure":
				operation = uuid.NewString()
				crash(t, a.Home, "configure", operation, "")
			case "recorded":
				require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
				operation = newestStartupJournal(t, h, a).Receipt.OperationId
			}
			query := &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: operation}
			view, err := h.Result(t.Context(), query)
			require.NoError(t, err)
			published := receiptMarkerItem(t, view.Receipt)
			require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, published.Outcome)
			store := journalStore{a, *h.principal}
			journalBytes, err := os.ReadFile(store.path(operation))
			require.NoError(t, err)
			path := filepath.Join(dir, skills.MarkerFileName)
			markerBytes, err := os.ReadFile(path)
			require.NoError(t, err)
			marker, err := skills.DecodeMarker(markerBytes, recoverySkill)
			require.NoError(t, err)
			payload := filepath.Join(dir, "SKILL.md")
			replaceWithSameBytes(t, payload)
			actual, err := observeRegular(t.Context(), payload, false)
			require.NoError(t, err)
			require.NotEmpty(t, marker.FileIdentities["SKILL.md"])
			require.NotEqual(t, marker.FileIdentities["SKILL.md"], actual.identity.object)
			require.Equal(t, marker.Files["SKILL.md"], actual.digest)

			view, err = h.Result(t.Context(), query)
			require.NoError(t, err)
			projected := receiptMarkerItem(t, view.Receipt)
			if publication == "recorded" {
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, projected.Outcome)
			} else {
				assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, view.Receipt.State)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, projected.Outcome)
				assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, projected.NextAction)
				assert.True(t, projected.CanSupersede)
			}
			if publication == "configure" {
				policy := slices.IndexFunc(view.Receipt.Items, func(i *pb.SetupResultItem) bool {
					return i.UnitId == projected.UnitId && i.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION
				})
				require.NotEqual(t, -1, policy, "the policy update is a pending sibling in the same unit")
				require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, view.Receipt.Items[policy].NextAction)
				require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, view.Receipt.Items[policy].Outcome)
			}
			assert.Equal(t, published.BackupPath, projected.BackupPath)
			if publication != "successor" {
				assert.FileExists(t, projected.BackupPath)
				if publication != "recorded" && runtime.GOOS != "windows" {
					assert.Contains(t, projected.Detail, "The captured original is at ")
				}
			}
			assertFileBytes(t, path, string(markerBytes))
			assertFileBytes(t, store.path(operation), string(journalBytes))
		})
	}
}

func receiptMarkerItem(t *testing.T, receipt *pb.SetupReceipt) *pb.SetupResultItem {
	t.Helper()
	i := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool {
		return slices.ContainsFunc(item.Paths, func(path string) bool { return filepath.Base(path) == skills.MarkerFileName })
	})
	require.NotEqual(t, -1, i)
	return receipt.Items[i]
}
