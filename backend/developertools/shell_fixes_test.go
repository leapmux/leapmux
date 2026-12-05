package developertools

import (
	"bytes"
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
	for _, boundary := range []string{"capture", "publication", "competing save"} {
		t.Run(boundary, func(t *testing.T) {
			h, a := fileTestHost(t)
			profile := filepath.Join(a.Home, ".zshrc")
			script := filepath.Join(a.Home, ".zsh", "completions", "_leapmux")
			const original = "compinit\n"
			require.NoError(t, os.WriteFile(profile, []byte(original), 0o600))
			originalInfo, err := testutil.StatByHandle(profile)
			require.NoError(t, err)
			request, _ := reviewedRequest(t, h, completionIntent(a))
			called := false
			changeScript := func(path string) {
				if path == profile {
					called = true
					if boundary == "capture" {
						require.NoError(t, os.Remove(script))
					} else {
						replaceWithSameBytes(t, script)
						if boundary == "competing save" {
							require.NoError(t, os.WriteFile(profile, []byte("user save\n"), 0o600))
						}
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
			assert.Contains(t, item.Detail, "reviewed completion dependency")
			assertFileBytes(t, item.BackupPath, original)
			_, principal, err := h.destination(t.Context())
			require.NoError(t, err)
			store := journalStore{account: a, principal: principal}
			saved, err := store.load(request.OperationId)
			require.NoError(t, err)
			step := findJournalStep(t, saved, item.ChangeId)
			capturePath := store.recoveryPath(saved, step)
			if boundary == "competing save" {
				assertFileBytes(t, profile, "user save\n")
				assertFileBytes(t, capturePath, original)
				assert.Contains(t, item.Detail, capturePath)
			} else {
				assertFileBytes(t, profile, original)
				current, err := os.Stat(profile)
				require.NoError(t, err)
				assert.True(t, os.SameFile(originalInfo, current))
				assert.NotContains(t, item.Detail, capturePath)
				if boundary == "capture" {
					assertFileBytes(t, capturePath, "")
				} else {
					assert.NoFileExists(t, capturePath)
				}
			}
			if boundary != "capture" {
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
		assert.Zero(t, item.NextAction)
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

func TestBashUninstallRetainsExplicitAliasLoader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX startup file and generator")
	}
	host, account := fileTestHost(t)
	host.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	profile := resolveShellProfile(account, host.config.Getenv, "/bin/bash", "/bin/bash")
	primary := filepath.Join(profile.scriptDir, "leapmux")
	alias := filepath.Join(profile.scriptDir, "lmx")
	startup := []byte("source " + quoteSh(alias) + " # use this command spelling\n")
	require.NoError(t, os.WriteFile(profile.installation.InteractiveProfile, startup, 0o600))
	intent := &pb.SetupIntent{
		DestinationId: account.destinationID(),
		Mode:          pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools:         []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION},
		Changes: []*pb.SetupChoice{{Key: completionKey(pb.SetupShell_SETUP_SHELL_BASH), Selected: true},
			{Key: profileKey(profile.installation.ProfileId), Selected: false}},
	}
	install, _ := reviewedRequest(t, host, intent)
	_, err := host.Apply(t.Context(), install)
	require.NoError(t, err)
	require.FileExists(t, alias)
	require.FileExists(t, primary)

	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	uninstall, preview := reviewedRequest(t, host, intent)
	require.True(t, slices.ContainsFunc(preview.Changes, func(c *pb.SetupChange) bool {
		return c.Action == pb.SetupAction_SETUP_ACTION_MANUAL_STEP && slices.Contains(c.Paths, alias)
	}))
	_, err = host.Apply(t.Context(), uninstall)
	require.NoError(t, err)
	assert.FileExists(t, alias)
	assert.NoFileExists(t, primary)
	assert.False(t, matchesCompletionLoader("source "+quoteSh(alias+".backup"), &profile, alias))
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
			assert.FileExists(t, script)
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

func TestCompletionUninstallKeepsUnselectedSharedStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	zsh := filepath.Join(a.Home, "other", "zsh")
	h.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/zsh", zsh}, Default: "/bin/zsh"}
	}
	startup := filepath.Join(a.Home, ".zshrc")
	original := []byte("export LANG=C\ncompinit\n")
	require.NoError(t, os.WriteFile(startup, original, 0o600))
	intent := completionIntent(a)
	install, _ := reviewedRequest(t, h, intent)
	_, err := h.Apply(t.Context(), install)
	require.NoError(t, err)
	configured, err := os.ReadFile(startup)
	require.NoError(t, err)
	require.Contains(t, string(configured), profileBegin)
	scan, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, scan.InstalledShells, 2)
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	intent.Changes = []*pb.SetupChoice{{Key: profileKey(scan.InstalledShells[1].ProfileId), Selected: false}}
	uninstall, review := reviewedRequest(t, h, intent)
	for _, change := range review.Changes {
		if slices.Contains(change.Paths, startup) {
			assert.False(t, change.Actionable)
		}
	}
	_, err = h.Apply(t.Context(), uninstall)
	require.NoError(t, err)
	actual, err := os.ReadFile(startup)
	require.NoError(t, err)
	assert.Equal(t, configured, actual)
	assert.NoFileExists(t, filepath.Join(a.Home, ".zsh", "completions", "_leapmux"))

	intent.Changes[0].Selected = true
	uninstall, _ = reviewedRequest(t, h, intent)
	_, err = h.Apply(t.Context(), uninstall)
	require.NoError(t, err)
	actual, err = os.ReadFile(startup)
	require.NoError(t, err)
	assert.Equal(t, original, actual)
}

func TestBashUninstallPreservesScriptUntilTheReviewedLoaderIsRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	for _, scenario := range []string{"edited managed block", "read-only profile", "approved removal"} {
		t.Run(scenario, func(t *testing.T) {
			h, a := fileTestHost(t)
			h.config.Shells = func() shelldiscovery.Inventory {
				return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}}
			}
			intent := completionIntent(a)
			intent.Changes = []*pb.SetupChoice{{Key: completionKey(pb.SetupShell_SETUP_SHELL_BASH), Selected: true}}
			install, _ := reviewedRequest(t, h, intent)
			_, err := h.Apply(t.Context(), install)
			require.NoError(t, err)
			profile := resolveShellProfile(a, h.config.Getenv, "/bin/bash", "")
			startup := profile.installation.InteractiveProfile
			script := filepath.Join(profile.scriptDir, "leapmux")
			before, err := os.ReadFile(startup)
			require.NoError(t, err)
			require.Contains(t, string(before), profileBegin)
			scriptBytes, err := os.ReadFile(script)
			require.NoError(t, err)
			intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			uninstall, _ := reviewedRequest(t, h, intent)
			switch scenario {
			case "edited managed block":
				before = bytes.Replace(before, []byte(profileEnd), []byte("# keep this edit\n"+profileEnd), 1)
				require.NoError(t, os.WriteFile(startup, before, 0o600))
			case "read-only profile":
				require.NoError(t, os.Chmod(startup, 0o400))
			case "approved removal":
				h.afterCapture = func(path string) {
					if path == script {
						after, err := os.ReadFile(startup)
						require.NoError(t, err)
						assert.NotContains(t, string(after), profileBegin)
					}
				}
			}
			result, err := h.Apply(t.Context(), uninstall)
			require.NoError(t, err)
			if scenario == "approved removal" {
				assert.NoFileExists(t, script)
				return
			}
			after, err := os.ReadFile(startup)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			actual, err := os.ReadFile(script)
			if assert.NoError(t, err) {
				assert.Equal(t, scriptBytes, actual)
			}
			assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
				return slices.Contains(item.Paths, script) && item.Outcome != pb.SetupOutcome_SETUP_OUTCOME_APPLIED
			}), "the receipt must disclose the blocked script removal")
		})
	}
}

func TestFishWrapperRequiresTheReviewedPrimaryScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	for _, afterReview := range []bool{false, true} {
		h, a := fileTestHost(t)
		fish := filepath.Join(a.Home, "fish")
		h.config.Shells = func() shelldiscovery.Inventory {
			return shelldiscovery.Inventory{Paths: []string{fish}, Default: fish}
		}
		profile := resolveShellProfile(a, h.config.Getenv, fish, fish)
		path := filepath.Join(profile.scriptDir, "leapmux.fish")
		alias := filepath.Join(profile.scriptDir, "lmx.fish")
		require.NoError(t, os.MkdirAll(profile.scriptDir, 0o700))
		intent := completionIntent(a)
		if afterReview {
			req, _ := reviewedRequest(t, h, intent)
			require.NoError(t, os.WriteFile(path, []byte("# local completion\n"), 0o600))
			_, err := h.Apply(t.Context(), req)
			require.NoError(t, err)
			assert.NoFileExists(t, alias)
		} else {
			require.NoError(t, os.WriteFile(path, []byte("# local completion\n"), 0o600))
			review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
			require.NoError(t, err)
			for _, change := range review.Changes {
				if slices.Contains(change.Paths, alias) {
					assert.False(t, change.Actionable)
				}
			}
		}
	}
}

func TestSetupCanKeepTheReviewedReplacementOfAManagedProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX fixture generator")
	}
	h, a := fileTestHost(t)
	startup := filepath.Join(a.Home, ".zshrc")
	intent := completionIntent(a)
	req, _ := reviewedRequest(t, h, intent)
	_, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	resourceAtPath := func() *pb.SetupResource {
		t.Helper()
		scan, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		for _, row := range scan.Resources {
			if row.Path == startup {
				return row
			}
		}
		t.Fatal("startup file was not inspected")
		return nil
	}
	original := resourceAtPath()
	replaceWithSameBytes(t, startup)
	replacement := resourceAtPath()
	require.NotEqual(t, original.Revision, replacement.Revision)
	before, err := os.Stat(startup)
	require.NoError(t, err)
	bytesBefore, err := os.ReadFile(startup)
	require.NoError(t, err)
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(review.Changes, func(c *pb.SetupChange) bool {
		return slices.Contains(c.Paths, startup) && !c.Actionable && c.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
	}))
	intent.Repairs = []*pb.SetupRepair{{ResourceId: replacement.Id, Revision: original.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}}
	_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrReviewChanged)
	intent.Repairs[0].Revision = replacement.Revision
	keep, _ := reviewedRequest(t, h, intent)
	done, err := h.Apply(t.Context(), keep)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(done.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return slices.Contains(item.Paths, startup) && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_KEPT
	}))
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	intent.Repairs = nil
	uninstall, _ := reviewedRequest(t, h, intent)
	_, err = h.Apply(t.Context(), uninstall)
	require.NoError(t, err)
	after, err := os.Stat(startup)
	require.NoError(t, err)
	bytesAfter, err := os.ReadFile(startup)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	assert.Equal(t, bytesBefore, bytesAfter)
}
