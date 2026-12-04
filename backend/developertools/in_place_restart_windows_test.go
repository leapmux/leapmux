package developertools

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsInPlaceRecoveryAfterProcessExit(t *testing.T) {
	const homeEnv = "LEAPMUX_TEST_WINDOWS_SAME_FILE_HOME"
	const opEnv = "LEAPMUX_TEST_WINDOWS_SAME_FILE_OP"
	const phaseEnv = "LEAPMUX_TEST_WINDOWS_SAME_FILE_PHASE"
	if home := os.Getenv(homeEnv); home != "" {
		h, account := windowsSameFileHost(home)
		op, phase := os.Getenv(opEnv), os.Getenv(phaseEnv)
		hits := 0
		stop := func(string) {
			if phase == "live owner" {
				_, err := fmt.Fprintln(os.Stdout, "holding both locks")
				require.NoError(t, err)
				_, _ = bufio.NewReader(os.Stdin).ReadByte()
			}
			hits++
			if phase != "after truncate" || hits == 2 {
				os.Exit(73)
			}
		}
		insideRange := func(offset int64) {
			if offset >= 32<<10 {
				os.Exit(73)
			}
		}
		if phase == "during rollback" || phase == "inside rollback range" {
			h.config.WorkerID = "unbound"
			if phase == "inside rollback range" {
				h.afterInPlaceWrite = insideRange
			} else {
				h.afterInPlaceMutation = stop
			}
			err := h.RecoverInterruptedFiles(t.Context())
			t.Fatalf("rollback returned before the crash boundary %v", err)
		}
		store, err := h.journalStore(t.Context(), account.destinationID())
		require.NoError(t, err)
		err = withAccountLock(t.Context(), account, func() error {
			lock, held, err := store.operationLock(op)
			require.NoError(t, err)
			require.True(t, held)
			defer releaseOperation(lock)
			journal, err := store.load(op)
			require.NoError(t, err)
			step := journal.Steps[0]
			writer := fileWriter{store: store, journal: journal, persist: func() error {
				if err := store.save(journal, false); err != nil {
					return err
				}
				if saved := step.WindowsInPlace; saved != nil && saved.Pending == nil {
					if phase == "after intent" && saved.Current.DataOffset == 0 ||
						phase == "after checkpoint" && saved.Current.DataOffset > 0 {
						os.Exit(73)
					}
				}
				return nil
			}}
			if phase == "inside apply range" {
				writer.afterInPlaceWrite = insideRange
			} else if phase == "before write" {
				writer.beforeInPlaceMutation = stop
			} else if phase != "after intent" && phase != "after checkpoint" {
				writer.afterInPlaceMutation = stop
			}
			return writer.write(t.Context(), step)
		})
		t.Fatalf("writer returned before the crash boundary %v", err)
	}

	const largeSize = (4 << 20) + (64 << 10)
	largeOriginal, largeDesired := strings.Repeat("o", largeSize), strings.Repeat("n", largeSize)
	for _, tc := range []struct {
		name, phase, original, desired, rollback, edit string
		wantOriginal, replace, revoked                 bool
	}{
		{name: "after intent", phase: "after intent", original: "long original", desired: "short", wantOriginal: true},
		{name: "after checkpoint", phase: "after checkpoint", original: "long original", desired: "short"},
		{name: "before write", phase: "before write", original: "long original", desired: "short", wantOriginal: true},
		{name: "written prefix", original: "long original", desired: "short"},
		{name: "after truncate", phase: "after truncate", original: "long original", desired: "short"},
		{name: "grown beyond first write", original: "old", desired: strings.Repeat("n", (4<<20)+2)},
		{name: "truncate to zero", original: "old"},
		{name: "grow from zero", desired: "new"},
		{name: "different object with the same bytes", original: "long original", desired: "short", replace: true},
		{name: "intervening editor save", original: "long original", desired: "short", edit: "intervening edit"},
		{name: "interrupted rollback", original: "long original", desired: "short", rollback: "during rollback"},
		{name: "inside an ordered Apply range", phase: "inside apply range", original: largeOriginal, desired: largeDesired},
		{name: "inside an ordered rollback range", original: largeOriginal, desired: largeDesired, rollback: "inside rollback range"},
		{name: "user edit after interrupted rollback", original: largeOriginal, desired: largeDesired, rollback: "inside rollback range", edit: "intervening edit"},
		{name: "editor restores the exact original in place", original: largeOriginal, desired: largeDesired, edit: largeOriginal, wantOriginal: true},
		{name: "editor saves the exact desired file in place", original: largeOriginal, desired: largeDesired, edit: largeDesired},
		{name: "editor saves the exact desired file after revocation", original: largeOriginal, desired: largeDesired, edit: largeDesired, revoked: true},

		{name: "live operation owner", phase: "live owner", original: "long original", desired: "short"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			h, account := windowsSameFileHost(home)
			store, err := h.journalStore(t.Context(), account.destinationID())
			require.NoError(t, err)
			journal := store.newJournal(uuid.NewString(), 1)
			journal.Input = &pb.SetupJournal_Request{Request: &pb.ApplySetupRequest{OperationId: journal.Receipt.OperationId}}
			journal.BundleIdentity = bundleIdentity()
			step := addFileWriterStep(t, journal, account.Home, "profile", "started")
			waiting := addFileWriterStep(t, journal, account.Home, "unstarted", "unstarted")
			journal.Units = []*pb.SetupJournalUnit{
				{UnitId: step.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD},
				{UnitId: waiting.UnitId, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD},
			}
			require.NoError(t, os.WriteFile(step.Path, []byte(tc.original), 0o600))
			before, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			step.BeforeIdentity, step.BeforeDigest = before.revision(), before.digest
			step.ReviewedPayload, step.ExpectedDigest = []byte(tc.desired), blockDigest(tc.desired)
			stream := step.Path + ":fixture"
			require.NoError(t, os.WriteFile(stream, []byte("unmodified alternate stream"), 0o600))
			before, err = observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			step.BeforeIdentity = before.revision()
			require.NoError(t, store.save(journal, true))
			crash := func(phase string) {
				exe, err := os.Executable()
				require.NoError(t, err)
				cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestWindowsInPlaceRecoveryAfterProcessExit$")
				cmd.Env = append(os.Environ(), homeEnv+"="+home, opEnv+"="+journal.Receipt.OperationId, phaseEnv+"="+phase)
				if phase != "live owner" {
					out, err := cmd.CombinedOutput()
					var exit *exec.ExitError
					require.ErrorAs(t, err, &exit, "%s", out)
					require.Equal(t, 73, exit.ExitCode(), "%s", out)
					return
				}
				stdout, err := cmd.StdoutPipe()
				require.NoError(t, err)
				stdin, err := cmd.StdinPipe()
				require.NoError(t, err)
				require.NoError(t, cmd.Start())
				defer func() { _ = cmd.Process.Kill() }()
				line, err := bufio.NewReader(stdout).ReadString('\n')
				require.NoError(t, err)
				require.Equal(t, "holding both locks", strings.TrimSpace(line))
				require.NoError(t, h.RecoverInterruptedFiles(t.Context()))
				active, err := store.load(journal.Receipt.OperationId)
				require.NoError(t, err)
				require.NotNil(t, active.Steps[0].WindowsInPlace.Pending)
				require.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED, active.Steps[0].Progress)
				require.NoError(t, stdin.Close())
				var exit *exec.ExitError
				require.ErrorAs(t, cmd.Wait(), &exit)
				require.Equal(t, 73, exit.ExitCode())

			}
			crash(tc.phase)
			active, err := pendingWindowsWrites(account)
			require.NoError(t, err)
			require.Equal(t, []windowsPendingWrite{store.pendingWindowsWrite(journal)}, active)
			var replacementBytes []byte
			if tc.replace {
				replacementBytes, err = os.ReadFile(step.Path)
				require.NoError(t, err)
				require.NoError(t, os.Rename(step.Path, step.Path+".original"))
				require.NoError(t, os.WriteFile(step.Path, replacementBytes, 0o600))
				stream = step.Path + ".original:fixture"
			}
			if tc.rollback != "" {
				crash(tc.rollback)
				h.config.WorkerID = "unbound"
			}
			if tc.phase == "inside apply range" || tc.rollback == "inside rollback range" {
				pending, err := store.load(journal.Receipt.OperationId)
				require.NoError(t, err)
				point := pending.Steps[0].WindowsInPlace
				require.NotNil(t, point.Pending)
				live, err := os.ReadFile(step.Path)
				require.NoError(t, err)
				offset := int(point.Pending.DataOffset)
				if point.Pending.WriteQuantum != 0 {
					offset = int(point.Current.DataOffset) + int(max(32<<10, point.Pending.WriteQuantum))
					assert.Less(t, int64(offset), point.Pending.DataOffset)
					t.Logf("child exited at byte offset %d inside pending range ending at %d", offset, point.Pending.DataOffset)
				} else {
					t.Log("the volume did not prove sector geometry; the child exited after the single native write")
				}
				if tc.rollback == "" {
					require.True(t, string(live) == tc.desired[:offset]+tc.original[offset:], "the child stopped after a complete native write in Apply")
				} else {
					base := int(point.RestoreBaseline.DataOffset)
					require.True(t, string(live) == tc.original[:offset]+tc.desired[offset:base]+tc.original[base:], "the child stopped after a complete native write in rollback")
				}
			}
			if tc.edit != "" {
				require.NoError(t, os.WriteFile(step.Path, []byte(tc.edit), 0o600))
			}
			if tc.revoked {
				h.config.WorkerID = "unbound"
			}
			if tc.edit != "" || tc.wantOriginal {
				h.beforeInPlaceMutation = func(string) { t.Fatal("recovery must leave the current bytes in place") }
			}

			require.NoError(t, h.RecoverInterruptedFiles(t.Context()))
			assert.NoFileExists(t, store.pendingWindowsWrite(journal).path(account))
			persisted, err := store.load(journal.Receipt.OperationId)
			require.NoError(t, err)
			result := persisted.Receipt.Items[0]
			switch {
			case tc.replace:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Outcome)
				assertFileBytes(t, step.Path, string(replacementBytes))
			case tc.edit != "" && tc.edit != tc.original && tc.edit != tc.desired:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Outcome)
				assert.Contains(t, result.Detail, "It kept the live file")
				assertFileBytes(t, step.Path, tc.edit)
			case tc.revoked:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Outcome)
				assert.Contains(t, result.Detail, "kept the complete edited file")
				assertFileBytes(t, step.Path, tc.desired)
			case tc.rollback != "" || tc.wantOriginal:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Outcome)
				assert.Contains(t, result.Detail, "The original file is in place")
				assertFileBytes(t, step.Path, tc.original)
				t.Log("startup found or restored the exact original file")
			default:
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, result.Outcome, result.Detail)
				assertFileBytes(t, step.Path, tc.desired)
			}
			assertFileBytes(t, result.BackupPath, tc.original)
			assertFileBytes(t, waiting.Path, "original profile\n")
			assertFileBytes(t, stream, "unmodified alternate stream")
			after, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			if tc.replace {
				assert.NotEqual(t, before.identity, after.identity)
			} else {
				assert.Equal(t, before.identity, after.identity)
			}
		})
	}
}

func windowsSameFileHost(home string) (*Host, Account) {
	account := Account{ID: "same-file", Name: "same-file", Home: home, LocalData: home, InstallationID: "fixture"}
	return New(Config{Account: func(context.Context) (Account, error) { return account, nil }}), account
}
