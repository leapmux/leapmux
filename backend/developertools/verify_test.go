package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyRunsOneSequenceAndClearsOnlyItsParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture generator uses a POSIX shell")
	}
	h, a := fileTestHost(t)
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return filepath.Join(a.Home, ".local", "bin")
		}
		return ""
	}
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS, pb.SetupTool_SETUP_TOOL_COMPLETION}})
	applied, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var parent *pb.SetupResultItem
	for _, it := range applied.Receipt.Items {
		if it.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
			parent = it
		}
	}
	require.NotNil(t, parent)
	require.NotEmpty(t, parent.ExpectedRevision)
	vr := &pb.VerifySetupRequest{DestinationId: a.destinationID(), ParentOperationId: req.OperationId, RecoveryScopeId: req.RecoveryScopeId, OperationId: uuid.NewString(), ResourceId: parent.ResourceId, ResourceRevision: parent.ExpectedRevision}
	start, finish := make(chan struct{}), make(chan struct{})
	var count atomic.Int32
	h.verifySpelling = func(ctx context.Context, _ *Host, _ Account, v shellVerification, name string) error {
		if count.Add(1) == 1 {
			close(start)
			select {
			case <-finish:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		data, err := os.ReadFile(filepath.Join(v.profile.scriptDir, "_leapmux"))
		if err != nil {
			return err
		}
		if string(data) != "completion for zsh\n" {
			return ErrReviewChanged
		}
		_, err = os.Stat(v.winners[name])
		return err
	}
	type result struct {
		r *pb.VerifySetupResponse
		e error
	}
	done := make(chan result, 1)
	go func() { r, err := h.Verify(t.Context(), vr); done <- result{r, err} }()
	select {
	case <-start:
	case early := <-done:
		t.Fatalf("verification never launched: %v", early.e)
	}
	again, err := h.Verify(t.Context(), vr)
	close(finish)
	res := <-done
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, again.Receipt.State)
	require.NoError(t, res.e)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, res.r.Receipt.Items[0].Outcome)
	require.EqualValues(t, 2, count.Load())
	_, err = New(h.config).Verify(t.Context(), vr)
	require.NoError(t, err)
	r, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: req.OperationId})
	require.NoError(t, err)
	for _, it := range r.Receipt.Items {
		if it.ResourceId == parent.ResourceId {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, it.NextAction)
		}
	}
}

func TestVerifyRejectsNewRevisionWithOldParentAndReportsTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	req, _ := reviewedRequest(t, h, completionIntent(a))
	apply, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var parent *pb.SetupResultItem
	for _, item := range apply.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
			parent = item
		}
	}
	require.NotNil(t, parent)
	require.NotEmpty(t, parent.ExpectedRevision)
	replaceWithSameBytes(t, parent.Paths[0])
	store, err := h.journalStore(t.Context(), a.destinationID())
	require.NoError(t, err)
	current, err := h.checkTarget(t.Context(), store, parent.ResourceId)
	require.NoError(t, err)
	require.NotEqual(t, parent.ExpectedRevision, current.revision)
	var calls int
	h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error {
		calls++
		return context.DeadlineExceeded
	}
	_, err = h.Verify(t.Context(), &pb.VerifySetupRequest{DestinationId: a.destinationID(), OperationId: uuid.NewString(), ParentOperationId: req.OperationId, RecoveryScopeId: req.RecoveryScopeId, ResourceId: parent.ResourceId, ResourceRevision: current.revision})
	require.ErrorIs(t, err, ErrReviewChanged)
	assert.Zero(t, calls)
	result, err := h.Verify(t.Context(), &pb.VerifySetupRequest{DestinationId: a.destinationID(), OperationId: uuid.NewString(), ResourceId: parent.ResourceId, ResourceRevision: current.revision})
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, result.Receipt.Items[0].Outcome)
	assert.Equal(t, "Shell verification timed out.", result.Receipt.Items[0].Detail)
	assert.Equal(t, 1, calls)
}

func TestVerifyReinspectsChangedInputsWithoutClearingTheParent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{"probe succeeds", nil},
		{"probe cannot load changed script", errors.New("completion is unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifyAfterScriptChange(t, tc.failure)
		})
	}
}

func verifyAfterScriptChange(t *testing.T, probeFailure error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, account := fileTestHost(t)
	req, _ := reviewedRequest(t, h, completionIntent(account))
	applied, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var parent *pb.SetupResultItem
	for _, item := range applied.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
			parent = item
		}
	}
	require.NotNil(t, parent)
	request := &pb.VerifySetupRequest{
		DestinationId:     account.destinationID(),
		OperationId:       uuid.NewString(),
		ParentOperationId: req.OperationId, RecoveryScopeId: req.RecoveryScopeId,
		ResourceId:       parent.ResourceId,
		ResourceRevision: parent.ExpectedRevision,
	}
	h.verifySpelling = func(_ context.Context, _ *Host, _ Account, _ shellVerification, name string) error {
		if name == "lmx" {
			replaceWithSameBytes(t, parent.Paths[0])
		}
		return probeFailure
	}
	stale, err := h.Verify(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, stale.Receipt.Items, 1)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, stale.Receipt.Items[0].NextAction)
	assert.Empty(t, stale.Receipt.Items[0].VerifiedRevision)

	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	current, err := h.checkTarget(t.Context(), store, parent.ResourceId)
	require.NoError(t, err)
	require.NotEqual(t, parent.ExpectedRevision, current.revision)
	h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error { return nil }
	fresh, err := h.Verify(t.Context(), &pb.VerifySetupRequest{
		DestinationId:    account.destinationID(),
		OperationId:      uuid.NewString(),
		ResourceId:       parent.ResourceId,
		ResourceRevision: current.revision,
	})
	require.NoError(t, err)
	require.Equal(t, current.revision, fresh.Receipt.Items[0].VerifiedRevision)
	original, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: req.OperationId})
	require.NoError(t, err)
	for _, item := range original.Receipt.Items {
		if item.ResourceId == parent.ResourceId {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_VERIFY, item.NextAction)
		}
	}
}

func TestStandaloneVerificationInAPristineAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses a POSIX shell")
	}
	h, account := newTestHost(t)
	commandDir := filepath.Join(account.Home, "bin")
	require.NoError(t, os.Mkdir(commandDir, 0o700))
	shell := filepath.Join(commandDir, "bash")
	testutil.WriteExecutable(t, shell, "#!/bin/sh\nexit 1\n")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
	}
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return commandDir
		}
		return ""
	}
	before, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.NoDirExists(t, account.stateRoot())
	var target *pb.SetupResource
	for _, resource := range before.Resources {
		if resource.Id == before.InstalledShells[0].ProfileId {
			target = resource
			break
		}
	}
	require.NotNil(t, target)
	request := &pb.VerifySetupRequest{OperationId: uuid.NewString(), DestinationId: before.DestinationId, ResourceId: target.Id, ResourceRevision: target.Revision}
	result, err := h.Verify(t.Context(), request)
	require.NoError(t, err, "creating the setup state directory must not invalidate an absent completion file")
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, result.Receipt.Items[0].Outcome)
	require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_VERIFY, result.Receipt.Items[0].NextAction)
	require.Equal(t, request.OperationId, result.Receipt.OperationId)
	profile := before.InstalledShells[0].InteractiveProfile
	require.NotEmpty(t, profile)
	require.NoError(t, os.WriteFile(profile, []byte("# user added a profile\n"), 0o600))
	request.OperationId = uuid.NewString()
	_, err = h.Verify(t.Context(), request)
	require.ErrorIs(t, err, ErrReviewChanged)
}

func TestVerificationReplayDefersInterruptionUntilAccountLockIsAvailable(t *testing.T) {
	h, account := newTestHost(t)
	destination := account.destinationID()
	s, err := h.journalStore(t.Context(), destination)
	require.NoError(t, err)
	req := &pb.VerifySetupRequest{DestinationId: destination, OperationId: uuid.NewString(), ResourceId: "profile", ResourceRevision: "reviewed"}
	h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error {
		t.Error("an exact replay launched a shell")
		return ErrReviewChanged
	}
	err = withAccountLock(t.Context(), account, func() error {
		lock, held, err := s.operationLock(req.OperationId)
		require.NoError(t, err)
		require.True(t, held)
		journal := s.newJournal(req.OperationId, 1)
		journal.Input = &pb.SetupJournal_Verification{Verification: req}
		journal.Receipt.Items = []*pb.SetupResultItem{{ChangeId: req.OperationId, ResourceId: req.ResourceId, Outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED}}
		require.NoError(t, s.save(journal, true))
		releaseOperation(lock)

		replay, err := h.Verify(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, replay.Receipt.State)
		assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, replay.Receipt.Items[0].NextAction)
		return nil
	})
	require.NoError(t, err)
	recovered, err := h.Verify(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, recovered.Receipt.State)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_VERIFY, recovered.Receipt.Items[0].NextAction)
}

func TestApplyPinsTheObservedProfileRevisionForLinkedVerification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	profile := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.WriteFile(profile, []byte("# initial profile\n"), 0o600))
	req, _ := reviewedRequest(t, h, completionIntent(a))
	changed := false
	h.afterVerificationObservation = func(path string) {
		if path == profile && !changed {
			changed = true
			require.NoError(t, os.WriteFile(path, []byte("# replacement profile\n"), 0o600))
		}
	}
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.True(t, changed)
	var item *pb.SetupResultItem
	for _, it := range result.Receipt.Items {
		if it.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
			item = it
			break
		}
	}
	require.NotNil(t, item)
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
	store, err := h.journalStore(t.Context(), a.destinationID())
	require.NoError(t, err)
	current, err := h.checkTarget(t.Context(), store, item.ResourceId)
	require.NoError(t, err)
	h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error {
		t.Error("the old receipt allowed a probe of the replacement profile")
		return nil
	}
	require.NotEmpty(t, item.ExpectedRevision)
	require.NotEqual(t, current.revision, item.ExpectedRevision)
	for _, revision := range []string{current.revision, item.ExpectedRevision} {
		_, err = h.Verify(t.Context(), &pb.VerifySetupRequest{
			DestinationId: a.destinationID(), OperationId: uuid.NewString(), ParentOperationId: req.OperationId, RecoveryScopeId: req.RecoveryScopeId,
			ResourceId: item.ResourceId, ResourceRevision: revision,
		})
		require.ErrorIs(t, err, ErrReviewChanged)
	}
}

func TestLinkedVerificationRefusesAPublishedFileUnderAReplacedParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX generator fixture")
	}
	for _, dirs := range []string{".zsh/completions", ".local/bin"} {
		for _, existing := range []bool{false, true} {
			label := "parent created by Apply"
			if existing {
				label = "parent existed at Preview"
			}
			t.Run(dirs+"/"+label, func(t *testing.T) {
				h, a := fileTestHost(t)
				dir := filepath.Join(a.Home, filepath.FromSlash(dirs))
				h.config.Getenv = func(key string) string {
					if key == "PATH" {
						return filepath.Join(a.Home, ".local", "bin")
					}
					return ""
				}
				if existing {
					require.NoError(t, os.MkdirAll(dir, 0o700))
				}
				intent := completionIntent(a)
				intent.Tools = append(intent.Tools, pb.SetupTool_SETUP_TOOL_COMMANDS)
				req, _ := reviewedRequest(t, h, intent)
				_, err := h.Apply(t.Context(), req)
				require.NoError(t, err)
				store, err := h.journalStore(t.Context(), a.destinationID())
				require.NoError(t, err)
				journal, err := store.load(req.OperationId)
				require.NoError(t, err)
				var item *pb.SetupResultItem
				for _, row := range journal.Receipt.Items {
					if row.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
						item = row
						break
					}
				}
				require.NotNil(t, item)
				require.NotEmpty(t, item.ExpectedRevision)
				require.NoError(t, os.Rename(dir, dir+".previous"))
				require.NoError(t, os.Mkdir(dir, 0o700))
				entries, err := os.ReadDir(dir + ".previous")
				require.NoError(t, err)
				require.NotEmpty(t, entries)
				for _, entry := range entries {
					require.NoError(t, os.Rename(filepath.Join(dir+".previous", entry.Name()), filepath.Join(dir, entry.Name())))
				}
				h.finalizeVerificationEvidence(t.Context(), store, journal)
				require.Empty(t, item.ExpectedRevision)
				require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REINSPECT, item.NextAction)
			})
		}
	}
}
