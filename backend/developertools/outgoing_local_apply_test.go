package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const outgoingBashScript = "complete -W 'completion' leapmux lmx\n"

func reviewedLocalBashDispatch(t *testing.T) (*Host, Account, OutgoingBatch, *pb.ApplySetupRequest) {
	t.Helper()
	h, account := newTestHost(t)
	h.config.Generator = filepath.Join(account.Home, "completion-generator")
	testutil.WriteCompletionGenerator(t, h.config.Generator, version.Format(), outgoingBashScript)
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION},
	})
	batch := OutgoingBatch{
		BatchID: uuid.NewString(), AuthorityID: "local",
		Destinations: []OutgoingDestination{{
			DestinationID: account.destinationID(), RecoveryScopeID: req.RecoveryScopeId,
			OperationID: req.OperationId, Route: "local", Admission: "unknown",
		}},
	}
	require.NoDirExists(t, filepath.Join(account.Home, ".local"))
	return h, account, batch, req
}

func TestLocalOutgoingApplyUsesOnlyTheParentsItCreated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Bash completion paths")
	}
	for _, tc := range []struct {
		name       string
		beforeSave func(t *testing.T, local string)
		afterSave  func(t *testing.T, host *Host, local string)
		outcome    pb.SetupOutcome
	}{
		{
			name:    "uses its own directory and records the identity",
			outcome: pb.SetupOutcome_SETUP_OUTCOME_APPLIED,
		},
		{
			name: "rejects a parent created before the outgoing save",
			beforeSave: func(t *testing.T, local string) {
				t.Helper()
				require.NoError(t, os.Mkdir(local, 0o700))
			},
			outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW,
		},
		{
			name: "rejects an unrecorded child created after the outgoing save",
			afterSave: func(t *testing.T, _ *Host, local string) {
				t.Helper()
				require.NoError(t, os.Mkdir(filepath.Join(local, "share"), 0o700))
			},
			outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW,
		},
		{
			name: "rejects a replacement for the recorded directory",
			afterSave: func(t *testing.T, _ *Host, local string) {
				t.Helper()
				require.NoError(t, os.Rename(local, local+"-original"))
				require.NoError(t, os.Mkdir(local, 0o700))
			},
			outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW,
		},
		{
			name: "rejects changed completion content",
			afterSave: func(t *testing.T, host *Host, _ string) {
				t.Helper()
				testutil.WriteCompletionGenerator(t, host.config.Generator, version.Format(), "complete -W 'status' leapmux lmx\n")
			},
			outcome: pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, account, batch, req := reviewedLocalBashDispatch(t)
			local := filepath.Join(account.Home, ".local")
			if tc.beforeSave != nil {
				tc.beforeSave(t, local)
			}
			apply, err := h.SaveOutgoingForLocalApply(t.Context(), batch, req)
			require.NoError(t, err)
			if tc.afterSave != nil {
				tc.afterSave(t, h, local)
			}
			result, err := apply(t.Context())
			require.NoError(t, err)
			checked := 0
			for _, item := range result.Receipt.Items {
				if item.Action != pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
					continue
				}
				assert.Equal(t, tc.outcome, item.Outcome, "%s: %s", item.Paths, item.Detail)
				checked++
			}
			require.Equal(t, 2, checked)
			for _, name := range []string{"leapmux", "lmx"} {
				path := filepath.Join(local, "share", "bash-completion", "completions", name)
				if tc.outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED {
					assertFileBytes(t, path, outgoingBashScript)
				} else {
					assert.NoFileExists(t, path)
				}
			}
			if tc.outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED {
				store, err := h.journalStore(t.Context(), account.destinationID())
				require.NoError(t, err)
				journal, err := store.load(req.OperationId)
				require.NoError(t, err)
				parent, err := inspectParent(local)
				require.NoError(t, err)
				defer parent.close()
				objectID, err := childDirectoryIdentity(parent.dir, filepath.Base(local))
				require.NoError(t, err)
				assert.True(t, slices.ContainsFunc(journal.CreatedDirectories, func(entry *pb.SetupCreatedDirectory) bool {
					return entry.Path == local && entry.ParentIdentity == parent.ancestry && entry.ObjectId == objectID
				}), "the first Apply must record the exact directory the outgoing save created")
			}
		})
	}
}

func TestLocalOutgoingDispatchCanBeRetiredAfterInterruption(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Bash completion paths")
	}
	h, account, batch, req := reviewedLocalBashDispatch(t)
	apply, err := h.SaveOutgoingForLocalApply(t.Context(), batch, req)
	require.NoError(t, err)
	// Reopen the store without the in-memory function that would dispatch Apply.
	restarted := New(h.config)
	saved, err := restarted.ListOutgoing(t.Context(), batch.AuthorityID)
	require.NoError(t, err)
	require.Equal(t, []OutgoingBatch{batch}, saved)
	operation := batch.Destinations[0].OperationID
	_, err = restarted.Result(t.Context(), &pb.GetSetupResultRequest{
		DestinationId: account.destinationID(), OperationId: operation, RecoveryScopeId: req.RecoveryScopeId,
	})
	require.ErrorIs(t, err, ErrResultUnavailable)
	retired, err := restarted.Retire(t.Context(), &pb.RetireSetupRequest{
		DestinationId: account.destinationID(), OperationId: operation, RecoveryScopeId: req.RecoveryScopeId,
	})
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_RETIRED, retired.Receipt.State)
	require.NoError(t, restarted.ConfirmOutgoing(t.Context(), batch.AuthorityID, batch.BatchID, operation, "retired"))
	req.OperationId = uuid.NewString()
	_, err = apply(t.Context())
	assert.ErrorIs(t, err, ErrOperationConflict)
	assert.NoDirExists(t, filepath.Join(account.Home, ".local", "share", "bash-completion"))
}

func TestLocalOutgoingObservationDoesNotSaveAfterCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Bash completion paths")
	}
	h, account, batch, req := reviewedLocalBashDispatch(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	shells := h.config.Shells
	h.config.Shells = func() shelldiscovery.Inventory {
		cancel()
		return shells()
	}

	apply, err := h.SaveOutgoingForLocalApply(ctx, batch, req)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, apply)
	assert.NoDirExists(t, filepath.Join(account.Home, ".local"))
}
