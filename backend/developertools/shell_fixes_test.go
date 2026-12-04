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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBashLoginDoesNotCoalesceAnUnprovenSource(t *testing.T) {
	for _, content := range []string{
		"if false; then\nsource ~/.bashrc\nfi\n",
		"return\nsource ~/.bashrc\n",
		"cat <<'END'\nsource ~/.bashrc\nEND\n",
	} {
		h, a := newTestHost(t)
		loginFile := filepath.Join(a.Home, ".bash_profile")
		require.NoError(t, os.WriteFile(loginFile, []byte(content), 0o600))
		base := resolveShellProfile(a, h.config.Getenv, "/bin/bash", "/bin/bash")
		login, ok := bashLoginScope(a, base)
		require.True(t, ok)
		assert.False(t, login.installation.ProfileResolved, content)
		assert.Equal(t, loginFile, login.installation.InteractiveProfile)
	}
}

func TestReadOnlyProfileRemainsUnchangedThroughApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX startup file and generator")
	}
	h, a := fileTestHost(t)
	path := filepath.Join(a.Home, ".zshrc")
	initial := []byte("compinit\n")
	require.NoError(t, os.WriteFile(path, initial, 0o444))
	req, _ := reviewedRequest(t, h, completionIntent(a))
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, item := range result.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, item.Outcome)
		}
	}
	output, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, initial, output)
}

func TestCompletionUninstallKeepsByteIdenticalForeignProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX startup file and generator")
	}
	h, a := fileTestHost(t)
	req, _ := reviewedRequest(t, h, completionIntent(a))
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	path := filepath.Join(a.Home, ".zshrc")
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	replaceWithSameBytes(t, path)
	intent := completionIntent(a)
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	req, _ = reviewedRequest(t, h, intent)
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, item := range result.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, item.Outcome)
		}
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, original, data)
}

func TestCompletionGeneratorFailureLeavesStartupEditBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX startup file and generator")
	}
	h, a := fileTestHost(t)
	testutil.WriteExecutable(t, h.config.Generator, "#!/bin/sh\nprintf 'wrong version\\n'\n")
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: completionIntent(a)})
	require.NoError(t, err)
	for _, c := range review.Changes {
		if c.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE && len(c.Paths) > 0 {
			assert.False(t, c.Actionable)
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, c.Outcome)
		}
	}
}

func TestCompletionPublicationFailurePreservesItsStartupFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX startup file and generator")
	}
	h, a := fileTestHost(t)
	scriptParent := filepath.Join(a.Home, ".zsh", "completions")
	require.NoError(t, os.MkdirAll(scriptParent, 0o700))
	req, _ := reviewedRequest(t, h, completionIntent(a))
	h.beforePublication = func(path string) {
		if filepath.Dir(path) == scriptParent {
			require.NoError(t, os.Rename(scriptParent, scriptParent+".old"))
			require.NoError(t, os.Mkdir(scriptParent, 0o700))
		}
	}
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, item := range result.Receipt.Items {
		if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
			assert.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
		}
	}
	assert.NoFileExists(t, filepath.Join(a.Home, ".zshrc"))
}

func TestStartupWriteRechecksCompletionEvidenceAtWriteBoundaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX startup file and generator")
	}
	for _, boundary := range []string{"capture", "publication"} {
		t.Run(boundary, func(t *testing.T) {
			h, a := fileTestHost(t)
			profile := filepath.Join(a.Home, ".zshrc")
			script := filepath.Join(a.Home, ".zsh", "completions", "_leapmux")
			const original = "compinit\n"
			require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
			request, _ := reviewedRequest(t, h, completionIntent(a))
			called := false
			changeScript := func(path string) {
				if path == profile {
					called = true
					if boundary == "capture" {
						require.NoError(t, os.Remove(script))
					} else {
						replaceWithSameBytes(t, script)
					}
				}
			}
			if boundary == "capture" {
				h.afterPrepared = changeScript
			} else {
				h.beforePublication = changeScript
			}
			result, err := h.Apply(t.Context(), request)
			require.NoError(t, err)
			require.True(t, called)
			i := slices.IndexFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
				return item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE
			})
			require.NotEqual(t, -1, i)
			item := result.Receipt.Items[i]
			require.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
			assert.Contains(t, item.Detail, "reviewed completion script")
			assertFileBytes(t, item.BackupPath, original)
			_, principal, err := h.destination(t.Context())
			require.NoError(t, err)
			store := journalStore{account: a, principal: principal}
			saved, err := store.load(request.OperationId)
			require.NoError(t, err)
			step := findJournalStep(t, saved, item.ChangeId)
			switch boundary {
			case "capture":
				assertFileBytes(t, profile, original)
				assertFileBytes(t, step.CapturePath, "")
			case "publication":
				assert.NoFileExists(t, profile)
				assertFileBytes(t, step.CapturePath, original)
				assertFileBytes(t, script+".original", "completion for zsh\n")
				assertFileBytes(t, script, "completion for zsh\n")
			}
		})
	}
}

func findJournalStep(t *testing.T, j *pb.SetupJournal, changeID string) *pb.SetupJournalStep {
	t.Helper()
	i := slices.IndexFunc(j.Steps, func(step *pb.SetupJournalStep) bool { return step.ChangeId == changeID })
	require.NotEqual(t, -1, i)
	return j.Steps[i]
}

func TestVerificationEvidenceChangesWhenAReviewedObjectChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX fixture executables")
	}
	for _, subject := range []string{"shell contents", "profile object", "command object"} {
		t.Run(subject, func(t *testing.T) {
			h, a := fileTestHost(t)
			shell := filepath.Join(a.Home, "zsh")
			testutil.WriteExecutable(t, shell, "original")
			h.config.Shells = func() shelldiscovery.Inventory {
				return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
			}
			h.config.Getenv = func(key string) string {
				if key == "PATH" {
					return a.Home
				}
				return ""
			}
			winner := filepath.Join(a.Home, "lmx")
			testutil.WriteExecutable(t, winner, "command")
			profile := filepath.Join(a.Home, ".zshrc")
			require.NoError(t, os.WriteFile(profile, []byte("compinit\n"), 0o600))
			h.verifySpelling = func(context.Context, *Host, Account, shellVerification, string) error { return nil }
			before, err := h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			id := before.InstalledShells[0].ProfileId
			readStatus := func() *pb.SetupResource {
				t.Helper()
				scan, err := h.Inspect(t.Context(), nil)
				require.NoError(t, err)
				for _, row := range scan.Resources {
					if row.Id == id {
						return row
					}
				}
				t.Fatal("no shell verification resource")
				return nil
			}
			start := readStatus()
			_, err = h.Verify(t.Context(), &pb.VerifySetupRequest{DestinationId: a.destinationID(), OperationId: uuid.NewString(), ResourceId: id, ResourceRevision: start.Revision})
			require.NoError(t, err)
			assert.Equal(t, pb.SetupState_SETUP_STATE_VERIFIED, readStatus().State)
			switch subject {
			case "shell contents":
				testutil.WriteExecutable(t, shell, "edited")
			case "profile object":
				replaceWithSameBytes(t, profile)
			case "command object":
				replaceWithSameBytes(t, winner)
			}
			current := readStatus()
			assert.NotEqual(t, start.Revision, current.Revision)
			assert.Equal(t, pb.SetupState_SETUP_STATE_UNVERIFIED, current.State)
		})
	}
}

func replaceWithSameBytes(t *testing.T, path string) {
	t.Helper()
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.Rename(path, path+".original"))
	if info.Mode().Perm()&0o111 != 0 {
		testutil.WriteExecutable(t, path, string(before))
	} else {
		require.NoError(t, os.WriteFile(path, before, info.Mode().Perm()))
	}
}

func completionIntent(a Account) *pb.SetupIntent {
	return &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}}
}

func TestStartupInventoryShowsBothHardLinkedPaths(t *testing.T) {
	h, a := newTestHost(t)
	first := filepath.Join(a.Home, "one.nu")
	second := filepath.Join(a.Home, "two.nu")
	require.NoError(t, os.WriteFile(first, []byte("# original\n"), 0o600))
	require.NoError(t, os.Link(first, second))
	scan := &inventory{account: a, reply: &pb.InspectSetupResponse{}}
	for _, path := range []string{first, second} {
		profile := resolveShellProfile(a, h.config.Getenv, filepath.Join(a.Home, filepath.Base(path), "nu"), "")
		profile.useConfirmedProfile(&pb.SetupInteractiveProfile{AbsolutePath: path})
		scan.profiles = append(scan.profiles, profile)
	}
	require.NoError(t, h.inspectFiles(t.Context(), scan, &pb.SetupAccountState{}))
	var found []string
	for _, row := range scan.reply.Resources {
		if row.GetKey().GetStartupProfileId() != "" {
			found = append(found, row.Path)
			assert.Equal(t, pb.SetupState_SETUP_STATE_NEEDS_REVIEW, row.State)
		}
	}
	assert.ElementsMatch(t, []string{first, second}, found)
}

func TestCompletionUninstallIsRepeatableWithProtectedNeighbors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	profile := filepath.Join(a.Home, ".zshrc")
	startup := []byte("# keep user settings\ncompinit\n")
	require.NoError(t, os.WriteFile(profile, startup, 0o600))
	req, _ := reviewedRequest(t, h, completionIntent(a))
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	dir := filepath.Join(a.Home, ".zsh", "completions")
	script := filepath.Join(dir, "_leapmux")
	foreign := filepath.Join(dir, "_foreign")
	require.NoError(t, os.WriteFile(foreign, []byte("# external completion\n"), 0o600))
	link := filepath.Join(dir, "_linked")
	require.NoError(t, os.Symlink(foreign, link))
	intent := completionIntent(a)
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	req, _ = reviewedRequest(t, h, intent)
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 2)
	for _, item := range result.Receipt.Items {
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome)
	}
	second, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	for _, change := range second.Changes {
		assert.False(t, change.Actionable)
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED, change.Outcome)
	}
	replayed, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, result.Receipt, replayed.Receipt)
	current, err := os.ReadFile(profile)
	require.NoError(t, err)
	assert.Equal(t, startup, current)
	assert.NoFileExists(t, script)
	other, err := os.ReadFile(foreign)
	require.NoError(t, err)
	assert.Equal(t, "# external completion\n", string(other))
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, foreign, target)
}

func TestCompletionUninstallReportsRetainedUserLoader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX startup file and generator")
	}
	for _, protected := range []string{"foreign regular file", "retargeted link"} {
		t.Run(protected, func(t *testing.T) {
			host, account := fileTestHost(t)
			host.config.Shells = func() shelldiscovery.Inventory {
				return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
			}
			family := pb.SetupShell_SETUP_SHELL_BASH
			intent := &pb.SetupIntent{
				DestinationId: account.destinationID(),
				Mode:          pb.SetupMode_SETUP_MODE_CONFIGURE,
				Tools:         []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION},
				Changes:       []*pb.SetupChoice{{Key: completionKey(family), Selected: true}},
			}
			profile := resolveShellProfile(account, host.config.Getenv, "/bin/bash", "/bin/bash")
			startupPath := profile.installation.InteractiveProfile
			startup := []byte("# my startup file\n" + profile.loader + "\n")
			require.NoError(t, os.WriteFile(startupPath, startup, 0o600))
			install, _ := reviewedRequest(t, host, intent)
			_, err := host.Apply(t.Context(), install)
			require.NoError(t, err)
			script := filepath.Join(profile.scriptDir, "leapmux")
			require.FileExists(t, script)
			alias := filepath.Join(profile.scriptDir, "lmx")
			require.NoError(t, os.Remove(alias))
			foreign := []byte("# external completion\n")
			if protected == "foreign regular file" {
				require.NoError(t, os.WriteFile(alias, foreign, 0o600))
			} else {
				other := filepath.Join(account.Home, "external-completion")
				require.NoError(t, os.WriteFile(other, foreign, 0o600))
				require.NoError(t, os.Symlink(other, alias))
			}

			intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			uninstall, preview := reviewedRequest(t, host, intent)
			index := slices.IndexFunc(preview.Changes, func(c *pb.SetupChange) bool {
				return c.Action == pb.SetupAction_SETUP_ACTION_MANUAL_STEP && slices.Contains(c.Paths, startupPath)
			})
			require.NotEqual(t, -1, index, "review must disclose the retained user loader")
			manual := preview.Changes[index]
			assert.False(t, manual.Actionable)
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_KEPT, manual.Outcome)
			assert.NotZero(t, manual.NextAction)
			assert.Contains(t, manual.Summary, "Remove the completion loader")
			assert.Contains(t, manual.Paths, script)
			result, err := host.Apply(t.Context(), uninstall)
			require.NoError(t, err)
			index = slices.IndexFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool { return item.ChangeId == manual.Id })
			require.NotEqual(t, -1, index, "receipt must disclose the retained user loader")
			item := result.Receipt.Items[index]
			assert.Equal(t, manual.Action, item.Action)
			assert.Equal(t, manual.Outcome, item.Outcome)
			assert.Equal(t, manual.NextAction, item.NextAction)
			assert.Equal(t, manual.Summary, item.Detail)
			assert.Equal(t, manual.Paths, item.Paths)
			assert.Empty(t, item.ManualCommand)
			assert.Empty(t, item.BackupPath)
			current, err := os.ReadFile(startupPath)
			require.NoError(t, err)
			assert.Equal(t, startup, current)
			assert.NoFileExists(t, script)
			if protected == "retargeted link" {
				target, err := os.Readlink(alias)
				require.NoError(t, err)
				assert.Equal(t, filepath.Join(account.Home, "external-completion"), target)
			}
			current, err = os.ReadFile(alias)
			require.NoError(t, err)
			assert.Equal(t, foreign, current)
		})
	}
}
