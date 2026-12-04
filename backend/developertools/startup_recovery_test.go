package developertools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recoverySkill = "leapmux-review"

func startupFixtureHost(t *testing.T, home, worker string) (*Host, Account) {
	t.Helper()
	h := restartHost(home)
	a, err := h.config.Account(t.Context())
	require.NoError(t, err)
	h.config.PolicyDirectory = filepath.Join(home, worker)
	h.config.WorkerID = worker
	require.NoError(t, os.MkdirAll(h.config.PolicyDirectory, 0o700))
	store, err := PolicyStoreIdentity(h.config.PolicyDirectory)
	require.NoError(t, err)
	return h.ForPrincipal(Principal{
		Kind: "worker", AuthorityID: "hub", WorkerID: worker, PolicyOwnerID: "owner",
		UserID: "owner", PolicyStoreID: store,
	}), a
}

func outdatedSkillFixture(t *testing.T, h *Host, account Account) (string, []string) {
	t.Helper()
	intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	return writeOutdatedSkill(t, account, recoverySkill)
}

func writeOutdatedSkill(t *testing.T, account Account, name string) (string, []string) {
	t.Helper()
	dir := filepath.Join(account.Home, ".agents", "skills", name)
	skill, ok := skills.Lookup(name)
	require.True(t, ok)
	hashes := map[string]string{}
	identities := map[string]string{}
	var files []string
	for _, file := range skill.Files {
		path := filepath.Join(dir, file.RelPath)
		line := "older clean " + file.RelPath + "\n"
		require.NoError(t, os.WriteFile(path, []byte(line), 0o600))
		o, err := observeRegular(t.Context(), path, false)
		require.NoError(t, err)
		files = append(files, path)
		hashes[file.RelPath] = o.digest
		identities[file.RelPath] = o.identity.object
	}
	baseline := skills.NewMarker(skill, hashes)
	baseline.FileIdentities = identities
	marker, err := skills.RecordBytes(baseline)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, skills.MarkerFileName), marker, 0o600))
	require.GreaterOrEqual(t, len(files), 2)
	return dir, files
}

func newestStartupJournal(t *testing.T, h *Host, a Account) *pb.SetupJournal {
	t.Helper()
	s := journalStore{a, *h.principal}
	all, err := s.all(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(all, func(j *pb.SetupJournal) bool { return j.GetStartupRefresh() != nil })
	require.NotEqual(t, -1, i)
	return all[i]
}

func TestStartupRefreshPreflightsEveryFileBeforeContinuing(t *testing.T) {
	const env = "LEAPMUX_TEST_STARTUP_PREFLIGHT_HOME"
	if home := os.Getenv(env); home != "" {
		h, _ := startupFixtureHost(t, home, "worker-a")
		h.afterPrepared = func(path string) {
			if filepath.Base(path) != skills.MarkerFileName {
				os.Exit(73)
			}
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup writer returned before the crash boundary: %v", err)
	}
	_, fixture := newTestHost(t)
	h, account := startupFixtureHost(t, fixture.Home, "worker-a")
	dir, files := outdatedSkillFixture(t, h, account)
	before := map[string][]byte{}
	for _, path := range files {
		var err error
		before[path], err = os.ReadFile(path)
		require.NoError(t, err)
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestStartupRefreshPreflightsEveryFileBeforeContinuing$")
	cmd.Env = append(os.Environ(), env+"="+account.Home)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 73, exit.ExitCode(), "%s", output)
	old := newestStartupJournal(t, h, account)
	marker := filepath.Join(dir, skills.MarkerFileName)
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(marker, append(data, '\n'), 0o600))

	restarted, _ := startupFixtureHost(t, account.Home, "worker-a")
	require.NoError(t, restarted.RefreshConfiguredSkills(t.Context()))
	for path, expected := range before {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.True(t, slices.Equal(expected, content), "%s changed before the stale marker was checked", path)
	}
	result, err := restarted.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: old.Receipt.OperationId})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
	}))
}

func TestCompletedPredecessorShowsTheDurablyAdmittedSuccessor(t *testing.T) {
	h, account := fileTestHost(t)
	intent := &pb.SetupIntent{DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	originalRequest, _ := reviewedRequest(t, h, intent)
	foreign := filepath.Join(commandDirectories(account, h.config.Getenv, nil)[0].path, commandFilename("leapmux"))
	h.beforePublication = func(path string) {
		if path == foreign {
			testutil.WriteExecutable(t, path, "independent save")
		}
	}
	original, err := h.Apply(t.Context(), originalRequest)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, original.Receipt.State)
	i := slices.IndexFunc(original.Receipt.Items, func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, foreign) })
	require.NotEqual(t, -1, i)
	failure := original.Receipt.Items[i]
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, failure.Outcome)

	h.beforePublication = nil
	resource := setupResourceAt(t, h, foreign)
	revised := &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Repairs:      []*pb.SetupRepair{{ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}},
		Predecessors: []*pb.SetupPredecessor{{OperationId: originalRequest.OperationId, UnitId: failure.UnitId, JournalRevision: original.Receipt.JournalRevision}},
	}
	request, _ := reviewedRequest(t, h, revised)
	_, err = h.Apply(t.Context(), request)
	require.NoError(t, err)
	restarted := New(h.config)
	op := originalRequest.OperationId
	receipt, err := restarted.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: op})
	require.NoError(t, err)
	assert.Equal(t, failure.Outcome, receipt.Receipt.Items[i].Outcome)
	assert.Equal(t, failure.Detail, receipt.Receipt.Items[i].Detail)
	assert.Equal(t, request.OperationId, receipt.Receipt.Items[i].SuccessorOperationId)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, receipt.Receipt.Items[i].NextAction)
	history, err := restarted.ListResults(t.Context(), &pb.ListSetupResultsRequest{DestinationId: account.destinationID()})
	require.NoError(t, err)
	n := slices.IndexFunc(history.Results, func(row *pb.SetupResultSummary) bool { return row.OperationId == op })
	require.NotEqual(t, -1, n)
	assert.Zero(t, history.Results[n].OutstandingItems)
	resume, err := restarted.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: op, RecoveryScopeId: receipt.Receipt.RecoveryScopeId})
	require.NoError(t, err)
	assert.Equal(t, request.OperationId, resume.Receipt.Items[i].SuccessorOperationId)
	content, err := os.ReadFile(foreign)
	require.NoError(t, err)
	assert.Equal(t, "independent save", string(content))
}

func TestOrphanConfirmationRechecksAndSuspendsTheCurrentPolicy(t *testing.T) {
	helper, account := newTestHost(t)
	worker, account := startupFixtureHost(t, account.Home, "worker-a")
	dir, _ := outdatedSkillFixture(t, worker, account)
	request, _ := reviewedRequest(t, worker, selectOneSkill(account, recoverySkill, skills.TargetAgents))
	admissions := 0
	worker.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		admissions++
		if admissions > 1 {
			return nil, ErrReviewChanged
		}
		return func() {}, nil
	}
	original, err := worker.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, original.Receipt.State)
	journal, err := (journalStore{account, *worker.principal}).load(request.OperationId)
	require.NoError(t, err)
	require.NoError(t, worker.RecordRegistrationChange(t.Context(), journal.PolicyBinding, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED))
	helper.config.Account = worker.config.Account
	local := New(helper.config)
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte("kept local edit"), 0o600))
	views, err := local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.True(t, views[0].CanReconcile, views[0].Reason)
	assert.NotEmpty(t, views[0].PolicyRevision)
	assert.Contains(t, views[0].PolicyEffect, "Suspend startup refresh")

	policyPath := filepath.Join(worker.config.PolicyDirectory, skills.WorkerStateFileName)
	policy, err := os.ReadFile(policyPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(policyPath, append(policy, '\n'), 0o600))
	_, err = local.ReconcileLocal(t.Context(), views[0].ID, views[0].Revision)
	require.ErrorIs(t, err, ErrReviewChanged)
	views, err = local.ListLocalUnits(t.Context())
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.True(t, views[0].CanReconcile, views[0].Reason)

	_, err = local.ReconcileLocal(t.Context(), views[0].ID, views[0].Revision)
	require.NoError(t, err)
	state, err := readAccountState(account)
	require.NoError(t, err)
	assert.True(t, policyIsSuspended(state, journal.PolicyBinding))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "kept local edit", string(after))
}

func TestSkillWriterRecoversAtDurableBoundaries(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_SKILL_RECOVERY_HOME"
	const boundaryEnv = "LEAPMUX_TEST_SKILL_RECOVERY_BOUNDARY"
	const operationEnv = "LEAPMUX_TEST_SKILL_RECOVERY_OPERATION"
	const priorEnv = "LEAPMUX_TEST_SKILL_RECOVERY_PRIOR"
	if home := os.Getenv(homeEnv); home != "" {
		h, account := startupFixtureHost(t, home, "worker-a")
		p := *h.principal
		p.CanReadFiles = true
		h = h.ForPrincipal(p)
		switch boundary := os.Getenv(boundaryEnv); boundary {
		case "after first payload publication":
			h.afterPublication = func(path string) {
				if filepath.Base(path) == "SKILL.md" {
					os.Exit(73)
				}
			}
		case "after retirement capture":
			h.afterCapture = func(path string) {
				if filepath.Base(path) == "retired.md" {
					os.Exit(73)
				}
			}
		case "before marker publication":
			h.beforePublication = func(path string) {
				if filepath.Base(path) == skills.MarkerFileName {
					os.Exit(73)
				}
			}
		case "before policy publication":
			h.beforePublication = func(path string) {
				if filepath.Base(path) == skills.WorkerStateFileName {
					os.Exit(73)
				}
			}
			intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
			intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: false})
			request, _ := reviewedRequest(t, h, intent)
			request.OperationId = os.Getenv(operationEnv)
			_, err := h.Apply(t.Context(), request)
			t.Fatalf("policy writer returned before the crash boundary: %v", err)
		case "after durable successor admission":
			prior, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: os.Getenv(priorEnv)})
			require.NoError(t, err)
			var held *pb.SetupResultItem
			for _, item := range prior.Receipt.Items {
				if item.CanSupersede {
					held = item
					break
				}
			}
			require.NotNil(t, held, "the interrupted startup must offer a fresh review")
			intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
			intent.Predecessors = []*pb.SetupPredecessor{{
				OperationId: prior.Receipt.OperationId, UnitId: held.UnitId, JournalRevision: prior.Receipt.JournalRevision,
			}}
			intent.SetSuggestions = pb.SetupSuggestion_SETUP_SUGGESTION_MUTED
			h.config.CommandSource = h.config.Generator
			foreign := filepath.Join(commandDirectories(account, h.config.Getenv, nil)[0].path, commandFilename("leapmux"))
			resource := setupResourceAt(t, h, foreign)
			intent.Repairs = []*pb.SetupRepair{{
				ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP,
			}}
			admission := 0
			h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
				admission++
				if admission == 2 {
					os.Exit(73)
				}
				return func() {}, nil
			}
			request, _ := reviewedRequest(t, h, intent)
			request.OperationId = os.Getenv(operationEnv)
			testutil.WriteExecutable(t, foreign, "newer independent command")
			_, err = h.Apply(t.Context(), request)
			t.Fatalf("successor returned before the crash boundary: %v", err)
		default:
			t.Fatalf("unexpected crash boundary %q", boundary)
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup writer returned before the crash boundary: %v", err)
	}

	crash := func(t *testing.T, account Account, boundary, operation, prior string) {
		t.Helper()
		exe, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSkillWriterRecoversAtDurableBoundaries$")
		cmd.Env = append(os.Environ(), homeEnv+"="+account.Home, boundaryEnv+"="+boundary, operationEnv+"="+operation, priorEnv+"="+prior)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit, "%s", out)
		require.Equal(t, 73, exit.ExitCode(), "%s", out)
	}

	for _, boundary := range []string{"after first payload publication", "after retirement capture", "before marker publication", "before policy publication"} {
		t.Run(boundary, func(t *testing.T) {
			_, fixture := newTestHost(t)
			h, account := startupFixtureHost(t, fixture.Home, "worker-a")
			dir, paths := outdatedSkillFixture(t, h, account)
			markerPath := filepath.Join(dir, skills.MarkerFileName)
			retired := filepath.Join(dir, "retired.md")
			if boundary == "after retirement capture" {
				const oldBytes = "retired upstream file\n"
				require.NoError(t, os.WriteFile(retired, []byte(oldBytes), 0o600))
				oldMarker, err := os.ReadFile(markerPath)
				require.NoError(t, err)
				marker, err := skills.DecodeMarker(oldMarker, recoverySkill)
				require.NoError(t, err)
				observation, err := observeRegular(t.Context(), retired, false)
				require.NoError(t, err)
				marker.Files["retired.md"] = observation.digest
				marker.FileIdentities["retired.md"] = observation.identity.object
				data, err := skills.RecordBytes(marker)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(markerPath, data, 0o600))
			}

			operation := uuid.NewString()
			crash(t, account, boundary, operation, "")
			if boundary != "before policy publication" {
				operation = newestStartupJournal(t, h, account).Receipt.OperationId
			}
			request := &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: operation}
			result, err := h.Result(t.Context(), request)
			require.NoError(t, err)
			require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.Receipt.State)
			switch boundary {
			case "after first payload publication":
				var first *pb.SetupResultItem
				for _, item := range result.Receipt.Items {
					if slices.Contains(item.Paths, filepath.Join(dir, "SKILL.md")) {
						first = item
					}
				}
				require.NotNil(t, first)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, first.Outcome)
				backup, err := os.ReadFile(first.BackupPath)
				require.NoError(t, err)
				assert.Equal(t, "older clean SKILL.md\n", string(backup))
				require.NotEmpty(t, first.BackupResourceId)
				owner := *h.principal
				owner.CanReadFiles = true
				compared, err := h.ForPrincipal(owner).Preview(t.Context(), &pb.PreviewSetupRequest{Intent: &pb.SetupIntent{
					DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, CompareResourceIds: []string{first.BackupResourceId},
				}})
				require.NoError(t, err)
				require.Len(t, compared.Changes, 1)
				assert.Contains(t, compared.Changes[0].Diff, "-older clean SKILL.md")
				later := slices.IndexFunc(paths, func(path string) bool { return filepath.Base(path) != "SKILL.md" })
				require.NotEqual(t, -1, later)
				unchanged, err := os.ReadFile(paths[later])
				require.NoError(t, err)
				assert.True(t, string(unchanged) != "", "later fixture file must have content")
				assert.True(t, strings.HasPrefix(string(unchanged), "older clean "))
			case "after retirement capture":
				assert.NoFileExists(t, retired)
				var removed *pb.SetupResultItem
				for _, item := range result.Receipt.Items {
					if slices.Contains(item.Paths, retired) {
						removed = item
					}
				}
				require.NotNil(t, removed)
				backup, err := os.ReadFile(removed.BackupPath)
				require.NoError(t, err)
				assert.Equal(t, "retired upstream file\n", string(backup))
			case "before marker publication":
				if runtime.GOOS == "windows" {
					assert.FileExists(t, markerPath)
				} else {
					assert.NoFileExists(t, markerPath)
				}
			case "before policy publication":
				path := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
				if runtime.GOOS == "windows" {
					assert.FileExists(t, path)
				} else {
					assert.NoFileExists(t, path)
				}
			}

			if boundary == "before policy publication" {
				_, err = h.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: operation, RecoveryScopeId: result.Receipt.RecoveryScopeId})
				require.NoError(t, err)
			} else {
				require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
			}
			result, err = h.Result(t.Context(), request)
			require.NoError(t, err)
			assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
			skill, ok := skills.Lookup(recoverySkill)
			require.True(t, ok)
			assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(dir), skill).State)
			assert.NoFileExists(t, retired)
			policy, err := skills.LoadWorkerState(h.config.PolicyDirectory)
			require.NoError(t, err)
			assert.Equal(t, boundary != "before policy publication", policy.AutoSync)
		})
	}

	t.Run("after durable successor admission", func(t *testing.T) {
		_, fixture := newTestHost(t)
		owner, account := startupFixtureHost(t, fixture.Home, "worker-a")
		other, _ := startupFixtureHost(t, fixture.Home, "worker-b")
		selection := selectOneSkill(account, recoverySkill, skills.TargetAgents)
		selection.Changes = append(selection.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
		applySkillSelection(t, owner, selection)
		const independent = "leapmux-handoff"
		for _, change := range selection.Changes {
			if change.Key.GetSkillName() == independent {
				change.Selected = true
			}
		}
		applySkillSelection(t, other, selection)
		dir, paths := writeOutdatedSkill(t, account, recoverySkill)
		independentDir, _ := writeOutdatedSkill(t, account, independent)
		crash(t, account, "after first payload publication", "", "")
		prior := newestStartupJournal(t, owner, account)
		require.NoError(t, other.RefreshConfiguredSkills(t.Context()))
		independentSkill, ok := skills.Lookup(independent)
		require.True(t, ok)
		assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(independentDir), independentSkill).State)

		successor := uuid.NewString()
		testutil.WriteExecutable(t, owner.config.Generator, "#!/bin/sh\nexit 1\n")
		bin := commandDirectories(account, owner.config.Getenv, nil)[0].path
		require.NoError(t, os.MkdirAll(bin, 0o700))
		foreign := filepath.Join(bin, commandFilename("leapmux"))
		testutil.WriteExecutable(t, foreign, "reviewed independent command")
		crash(t, account, "after durable successor admission", successor, prior.Receipt.OperationId)
		admitted, err := (journalStore{account, *owner.principal}).load(successor)
		require.NoError(t, err)
		var transferred, rejected *pb.SetupJournalUnit
		for _, unit := range admitted.Units {
			if unit.GetAcceptedPredecessor().GetOperationId() == prior.Receipt.OperationId {
				transferred = unit
			}
			if unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED {
				rejected = unit
			}
		}
		require.NotNil(t, transferred)
		require.NotNil(t, rejected)
		assert.Empty(t, rejected.PhysicalReservationKeys)
		assert.Nil(t, rejected.AcceptedPredecessor)
		for _, key := range prior.Units[0].PhysicalReservationKeys {
			assert.Contains(t, transferred.PhysicalReservationKeys, key)
		}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, filepath.Base(path) != "SKILL.md", strings.HasPrefix(string(data), "older clean "), path)
		}

		request := &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: prior.Receipt.OperationId, RecoveryScopeId: prior.Receipt.RecoveryScopeId}
		view, err := owner.Resume(t.Context(), request)
		require.NoError(t, err)
		require.NotEmpty(t, view.Receipt.Items)
		assert.Equal(t, successor, view.Receipt.Items[0].SuccessorOperationId)
		assert.NotEmpty(t, view.Receipt.Items[0].SuccessorUnitId)
		assert.NotEqual(t, view.Receipt.Items[0].UnitId, view.Receipt.Items[0].SuccessorUnitId)
		request.OperationId = successor
		completed, err := owner.Resume(t.Context(), request)
		require.NoError(t, err)
		assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, completed.Receipt.State)
		state, err := readAccountState(account)
		require.NoError(t, err)
		assert.Equal(t, pb.SetupSuggestion_SETUP_SUGGESTION_MUTED, state.Suggestions)
		content, err := os.ReadFile(foreign)
		require.NoError(t, err)
		assert.Equal(t, "newer independent command", string(content))
		skill, ok := skills.Lookup(recoverySkill)
		require.True(t, ok)
		assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(dir), skill).State)
		markerBytes, err := os.ReadFile(filepath.Join(dir, skills.MarkerFileName))
		require.NoError(t, err)
		marker, err := skills.DecodeMarker(markerBytes, recoverySkill)
		require.NoError(t, err)
		for _, file := range skill.Files {
			current, err := observeRegular(t.Context(), filepath.Join(dir, filepath.FromSlash(file.RelPath)), false)
			require.NoError(t, err)
			assert.Equal(t, current.identity.object, marker.FileIdentities[file.RelPath], file.RelPath)
		}
	})
}

func TestStartupRefreshReviewsWrongTypeMarkerAndContinuesOtherUnit(t *testing.T) {
	const env = "LEAPMUX_TEST_STARTUP_WRONG_TYPE_HOME"
	const staleSkill = "leapmux-help"
	if home := os.Getenv(env); home != "" {
		h, _ := startupFixtureHost(t, home, "worker-a")
		h.afterPrepared = func(path string) {
			if filepath.Base(path) == "SKILL.md" && filepath.Base(filepath.Dir(path)) == staleSkill {
				os.Exit(73)
			}
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup writer returned before the crash boundary: %v", err)
	}
	_, fixture := newTestHost(t)
	h, account := startupFixtureHost(t, fixture.Home, "worker-a")
	intent := selectOneSkill(account, recoverySkill, skills.TargetAgents)
	for _, choice := range intent.Changes {
		if choice.Key.GetSkillName() == staleSkill {
			choice.Selected = true
		}
	}
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	staleDir, staleFiles := writeOutdatedSkill(t, account, staleSkill)
	independentDir, _ := writeOutdatedSkill(t, account, recoverySkill)
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestStartupRefreshReviewsWrongTypeMarkerAndContinuesOtherUnit$")
	cmd.Env = append(os.Environ(), env+"="+account.Home)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 73, exit.ExitCode(), "%s", output)
	old := newestStartupJournal(t, h, account)
	require.Len(t, old.Units, 2)
	require.Equal(t, old.Units[0].UnitId, old.Steps[0].UnitId)
	require.Contains(t, old.Steps[0].Path, staleDir)
	independent, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	require.Equal(t, skills.StateOutdated, skills.InspectOne(filepath.Dir(independentDir), independent).State)

	marker := filepath.Join(staleDir, skills.MarkerFileName)
	require.NoError(t, os.Remove(marker))
	require.NoError(t, os.Mkdir(marker, 0o700))
	restarted, _ := startupFixtureHost(t, account.Home, "worker-a")
	require.NoError(t, restarted.RefreshConfiguredSkills(t.Context()))
	for _, path := range staleFiles {
		rel, err := filepath.Rel(staleDir, path)
		require.NoError(t, err)
		assertFileBytes(t, path, "older clean "+filepath.ToSlash(rel)+"\n")
	}
	assert.DirExists(t, marker)
	assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(independentDir), independent).State)
	result, err := restarted.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: old.Receipt.OperationId})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.Receipt.State)
	assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.UnitId == old.Units[0].UnitId && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
	}))
	assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.UnitId == old.Units[1].UnitId && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED
	}))
}
