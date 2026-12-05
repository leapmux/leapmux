package developertools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarkerOnlyStartupReviewKeepsTheHeldSkillScope(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_MARKER_RECOVERY_HOME"
	const boundaryEnv = "LEAPMUX_TEST_MARKER_RECOVERY_BOUNDARY"
	if home := os.Getenv(homeEnv); home != "" {
		h, _ := startupFixtureHost(t, home, "worker-a")
		switch os.Getenv(boundaryEnv) {
		case "capture":
			h.afterCapture = func(path string) {
				if filepath.Base(path) == skills.MarkerFileName {
					os.Exit(73)
				}
			}
			h.beforeInPlaceMutation = h.afterCapture
		case "publication":
			h.afterPublication = func(path string) {
				if filepath.Base(path) == skills.MarkerFileName {
					os.Exit(73)
				}
			}
		default:
			t.Fatal("unexpected marker crash boundary")
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup writer returned before the crash boundary: %v", err)
	}

	for _, tc := range []struct {
		name           string
		boundary       string
		updatedPayload bool
		replacePayload bool
		restoreRetired bool
		atPublication  bool
		relaxRoot      bool
	}{
		{name: "captured marker with current payloads", boundary: "capture"},
		{name: "published marker", boundary: "publication"},
		{name: "kept marker with a replaced payload", boundary: "publication", replacePayload: true},
		{name: "captured marker after payload writes", boundary: "capture", updatedPayload: true},
		{name: "foreign replacement after admission", boundary: "capture", updatedPayload: true, replacePayload: true},
		{name: "foreign replacement before publication", boundary: "capture", replacePayload: true, atPublication: true},
		{name: "retired file restored after admission", boundary: "capture", restoreRetired: true},
		{name: "root permissions change before publication", boundary: "capture", atPublication: true, relaxRoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.relaxRoot && runtime.GOOS == "windows" {
				t.Skip("exercises Unix directory write permissions")
			}
			_, fixture := newTestHost(t)
			h, account := startupFixtureHost(t, fixture.Home, "worker-a")
			root := filepath.Join(account.Home, ".agents", "skills")
			dir := filepath.Join(root, recoverySkill)
			path := filepath.Join(dir, skills.MarkerFileName)
			const retiredFile = "retired.md"
			const retiredContent = "retired upstream file\n"
			retiredPath := filepath.Join(dir, retiredFile)
			if tc.updatedPayload {
				outdatedSkillFixture(t, h, account)
			} else {
				intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
				intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
				applySkillSelection(t, h, intent)
				old, err := os.ReadFile(path)
				require.NoError(t, err)
				marker, err := skills.DecodeMarker(old, recoverySkill)
				require.NoError(t, err)
				marker.Version = "previous-version"
				marker.FileIdentities = map[string]string{}
				for rel := range marker.Files {
					observed, err := observeRegular(t.Context(), filepath.Join(dir, filepath.FromSlash(rel)), false)
					require.NoError(t, err)
					marker.FileIdentities[rel] = observed.identity.object
				}
				if tc.restoreRetired {
					require.NoError(t, os.WriteFile(retiredPath, []byte(retiredContent), 0o600))
					observed, err := observeRegular(t.Context(), retiredPath, false)
					require.NoError(t, err)
					marker.Files[retiredFile] = observed.digest
					marker.FileIdentities[retiredFile] = observed.identity.object
					require.NoError(t, os.Remove(retiredPath))
				}
				old, err = skills.RecordBytes(marker)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(path, old, 0o600))
			}

			exe, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestMarkerOnlyStartupReviewKeepsTheHeldSkillScope$")
			cmd.Env = append(os.Environ(), homeEnv+"="+account.Home, boundaryEnv+"="+tc.boundary)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "%s", output)
			require.Equal(t, 73, exit.ExitCode(), "%s", output)
			prior := newestStartupJournal(t, h, account)
			if tc.updatedPayload {
				require.Greater(t, len(prior.Steps), 1)
			} else {
				require.Len(t, prior.Steps, 1)
			}
			require.Equal(t, path, prior.Steps[len(prior.Steps)-1].Path)
			require.Equal(t, pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER, prior.Steps[len(prior.Steps)-1].GetOperation())
			view, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: prior.Receipt.OperationId})
			require.NoError(t, err)
			i := slices.IndexFunc(view.Receipt.Items, func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, path) })
			require.NotEqual(t, -1, i)
			item := view.Receipt.Items[i]
			require.True(t, item.CanSupersede)
			require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER, item.NextAction)
			policyPath := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
			state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
			require.NoError(t, err)
			state.AutoSync = false
			policy, err := skills.RecordBytes(state)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(policyPath, policy, 0o600))
			reviewRequest := &pb.SetupIntent{DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Predecessors: []*pb.SetupPredecessor{{
				OperationId: prior.Receipt.OperationId, UnitId: item.UnitId, JournalRevision: view.Receipt.JournalRevision,
			}}}
			if tc.name == "captured marker with current payloads" && runtime.GOOS != "windows" {
				t.Run("receipt and preview reject a newly writable root", func(t *testing.T) {
					original, err := os.Stat(root)
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, os.Chmod(root, original.Mode().Perm())) })
					require.NoError(t, os.Chmod(root, original.Mode().Perm()|0o022))
					blocked, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: prior.Receipt.OperationId})
					require.NoError(t, err)
					require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, blocked.Receipt.Items[i].NextAction)
					_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: reviewRequest})
					require.ErrorIs(t, err, ErrReviewChanged)
				})
			}
			request, preview := reviewedRequest(t, h, reviewRequest)
			require.Len(t, preview.Changes, 1)
			require.Equal(t, []string{path}, preview.Changes[0].Paths)
			var keptMarker os.FileInfo
			var keptMarkerBytes []byte
			if tc.boundary == "publication" {
				require.Equal(t, pb.SetupAction_SETUP_ACTION_KEEP_EDIT, preview.Changes[0].Action)
				require.False(t, preview.Changes[0].BacksUpOriginal)
				keptMarker, err = testutil.StatByHandle(path)
				require.NoError(t, err)
				keptMarkerBytes, err = os.ReadFile(path)
				require.NoError(t, err)
			}
			for _, name := range skills.Names() {
				if name != recoverySkill {
					assert.NoDirExists(t, filepath.Join(root, name))
				}
			}
			var original, foreign os.FileInfo
			payloadPath := filepath.Join(dir, "SKILL.md")
			rootInfo, err := os.Stat(root)
			require.NoError(t, err)
			if tc.replacePayload || tc.restoreRetired || tc.relaxRoot {
				changeDependency := func() {
					if tc.relaxRoot {
						require.NoError(t, os.Chmod(root, rootInfo.Mode().Perm()|0o022))
						t.Cleanup(func() { _ = os.Chmod(root, rootInfo.Mode().Perm()) })
						foreign, err = os.Stat(payloadPath)
						require.NoError(t, err)
						return
					}
					if tc.restoreRetired {
						require.NoError(t, os.WriteFile(retiredPath, []byte(retiredContent), 0o600))
						foreign, err = testutil.StatByHandle(retiredPath)
						require.NoError(t, err)
						return
					}
					contents, e := os.ReadFile(payloadPath)
					require.NoError(t, e)
					original, err = testutil.StatByHandle(payloadPath)
					require.NoError(t, err)
					require.NoError(t, os.Rename(payloadPath, payloadPath+".original"))
					require.NoError(t, os.WriteFile(payloadPath, contents, 0o600))
					foreign, err = testutil.StatByHandle(payloadPath)
					require.NoError(t, err)
				}
				if tc.atPublication {
					h.beforePublication = func(current string) {
						if current == path {
							changeDependency()
						}
					}
				} else {
					admissions := 0
					h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
						admissions++
						if admissions == 2 {
							changeDependency()
						}
						return func() {}, nil
					}
				}
			}
			observeActive := tc.name == "captured marker with current payloads"
			inspectedActive := false
			if observeActive {
				admissions := 0
				h.config.AdmitUnit = func(ctx context.Context, _ Principal) (func(), error) {
					admissions++
					if admissions == 2 {
						active, err := h.Result(ctx, &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: request.OperationId})
						require.NoError(t, err)
						require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, active.Receipt.State)
						require.Len(t, active.Receipt.Items, 1)
						assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, active.Receipt.Items[0].NextAction)
						assert.False(t, active.Receipt.Items[0].CanSupersede)
						fenced, err := h.Result(ctx, &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: prior.Receipt.OperationId})
						require.NoError(t, err)
						assert.Equal(t, request.OperationId, fenced.Receipt.Items[i].SuccessorOperationId)
						assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, fenced.Receipt.Items[i].NextAction)
						inspectedActive = true
					}
					return func() {}, nil
				}
			}
			result, err := h.Apply(t.Context(), request)
			require.NoError(t, err)
			require.Len(t, result.Receipt.Items, 1)
			assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
			if keptMarker != nil {
				store, err := h.journalStore(t.Context(), account.destinationID())
				require.NoError(t, err)
				successor, err := store.load(request.OperationId)
				require.NoError(t, err)
				require.Len(t, successor.Steps, 1)
				assert.Equal(t, pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_REVIEWED_SKILL_MARKER, successor.Steps[0].GetOperation())
				assert.False(t, isNewSkillStep(successor.Steps[0], successor))
				current, err := testutil.StatByHandle(path)
				require.NoError(t, err)
				assert.True(t, os.SameFile(keptMarker, current))
				assertFileBytes(t, path, string(keptMarkerBytes))
				assert.Empty(t, result.Receipt.Items[0].BackupPath)
			}
			if observeActive {
				require.True(t, inspectedActive)
				assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, result.Receipt.Items[0].NextAction)
				assert.False(t, result.Receipt.Items[0].CanSupersede)
				store, err := h.journalStore(t.Context(), account.destinationID())
				require.NoError(t, err)
				successor, err := store.load(request.OperationId)
				require.NoError(t, err)
				require.Len(t, successor.Steps, 1)
				step := successor.Steps[0]
				require.Equal(t, pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_REVIEWED_SKILL_MARKER, step.Operation)
				// Unix captures the original before replacing it. Windows
				// updates the existing marker in place.
				assert.Equal(t, runtime.GOOS != "windows", isNewSkillStep(step, successor))
			}
			if tc.replacePayload || tc.restoreRetired || tc.relaxRoot {
				require.NotNil(t, foreign, "the fixture must change after durable admission")
				assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, result.Receipt.Items[0].NextAction)
				if runtime.GOOS == "windows" || keptMarker != nil {
					assert.FileExists(t, path)
				} else {
					assert.NoFileExists(t, path)
				}
				if tc.replacePayload {
					require.False(t, os.SameFile(original, foreign))
					retained, err := os.Stat(payloadPath)
					require.NoError(t, err)
					assert.True(t, os.SameFile(foreign, retained))
				} else if tc.relaxRoot {
					retained, err := os.Stat(payloadPath)
					require.NoError(t, err)
					assert.True(t, os.SameFile(foreign, retained))
				} else {
					retained, err := os.Stat(retiredPath)
					require.NoError(t, err)
					assert.True(t, os.SameFile(foreign, retained))
					content, err := os.ReadFile(retiredPath)
					require.NoError(t, err)
					assert.Equal(t, retiredContent, string(content))
				}

				failed, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: request.OperationId})
				require.NoError(t, err)
				require.Len(t, failed.Receipt.Items, 1)
				held := failed.Receipt.Items[0]
				require.True(t, held.CanSupersede)
				assert.Equal(t, pb.SetupMode_SETUP_MODE_UNSPECIFIED, held.GetRecoveryMode())
				h.config.AdmitUnit = nil
				h.beforePublication = nil
				reviewRequest.Predecessors[0] = &pb.SetupPredecessor{
					OperationId: request.OperationId, UnitId: held.UnitId, JournalRevision: failed.Receipt.JournalRevision,
				}
				_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: reviewRequest})
				require.ErrorIs(t, err, ErrReviewChanged)
				if tc.replacePayload {
					require.NoError(t, os.Remove(payloadPath))
					require.NoError(t, os.Rename(payloadPath+".original", payloadPath))
				} else if tc.relaxRoot {
					require.NoError(t, os.Chmod(root, rootInfo.Mode().Perm()))
				} else {
					require.NoError(t, os.Remove(retiredPath))
				}

				recovered, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: request.OperationId})
				require.NoError(t, err)
				require.Len(t, recovered.Receipt.Items, 1)
				assert.True(t, recovered.Receipt.Items[0].CanSupersede)
				assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER, recovered.Receipt.Items[0].NextAction)
				next, preview := reviewedRequest(t, h, reviewRequest)
				require.Len(t, preview.Changes, 1)
				require.Equal(t, []string{path}, preview.Changes[0].Paths)
				completed, err := h.Apply(t.Context(), next)
				require.NoError(t, err)
				require.Len(t, completed.Receipt.Items, 1)
				expected := pb.SetupOutcome_SETUP_OUTCOME_APPLIED
				if keptMarker != nil {
					expected = pb.SetupOutcome_SETUP_OUTCOME_KEPT
				}
				assert.Equal(t, expected, completed.Receipt.Items[0].Outcome)
				if tc.replacePayload {
					current, err := os.Stat(payloadPath)
					require.NoError(t, err)
					assert.True(t, os.SameFile(original, current))
				} else {
					assert.NoFileExists(t, retiredPath)
				}
				require.FileExists(t, path)

				fenced, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: request.OperationId})
				require.NoError(t, err)
				require.Len(t, fenced.Receipt.Items, 1)
				assert.Equal(t, next.OperationId, fenced.Receipt.Items[0].SuccessorOperationId)
				assert.False(t, fenced.Receipt.Items[0].CanSupersede)
			} else {
				expected := pb.SetupOutcome_SETUP_OUTCOME_APPLIED
				if tc.boundary == "publication" {
					expected = pb.SetupOutcome_SETUP_OUTCOME_KEPT
				}
				assert.Equal(t, expected, result.Receipt.Items[0].Outcome)
				installed, err := os.ReadFile(path)
				require.NoError(t, err)
				installedMarker, err := skills.DecodeMarker(installed, recoverySkill)
				require.NoError(t, err)
				skill, ok := skills.Lookup(recoverySkill)
				require.True(t, ok)
				require.Len(t, installedMarker.Files, len(skill.Files))
				require.Len(t, installedMarker.FileIdentities, len(skill.Files))
				for _, file := range skill.Files {
					observed, err := observeRegular(t.Context(), filepath.Join(dir, filepath.FromSlash(file.RelPath)), false)
					require.NoError(t, err)
					assert.Equal(t, file.ContentHash, installedMarker.Files[file.RelPath])
					assert.Equal(t, observed.identity.object, installedMarker.FileIdentities[file.RelPath])
				}
				assert.Equal(t, skills.BundledVersion(), installedMarker.Version)
			}
			policyAfter, err := os.ReadFile(policyPath)
			require.NoError(t, err)
			assert.Equal(t, policy, policyAfter)
			view, err = h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: prior.Receipt.OperationId})
			require.NoError(t, err)
			assert.Equal(t, request.OperationId, view.Receipt.Items[i].SuccessorOperationId)
		})
	}
}
