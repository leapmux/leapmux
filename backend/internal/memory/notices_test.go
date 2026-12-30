package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

func TestNoticeID_LengthAndCharset(t *testing.T) {
	t.Parallel()
	longRoleID := strings.Repeat("r", 64)
	longEntryID := strings.Repeat("e", 64)
	longRepoKey := "github.com/org/" + strings.Repeat("a/b/", 120) // ~495 bytes with slashes
	require.Greater(t, len(longRepoKey), 400)

	targets := []*leapmuxv1.MemoryNoticeTarget{
		SettingsNoticeTarget(),
		LaunchDefaultsNoticeTarget(),
		RoleNoticeTarget(longRoleID),
		RoleNoticeTarget(strings.Repeat("r", 63) + "x"),
		EntryNoticeTarget(longEntryID),
		EntryNoticeTarget(strings.Repeat("e", 63) + "y"),
		InstructionsNoticeTarget(userLevel.Proto()),
		InstructionsNoticeTarget(Level{Kind: LevelRepository, ID: longRepoKey}.Proto()),
		InstructionsNoticeTarget(Level{Kind: LevelRepository, ID: longRepoKey + "z"}.Proto()),
		InstructionsNoticeTarget(workLevel.Proto()),
	}

	seenPrefixes := map[string]*leapmuxv1.MemoryNoticeTarget{}
	for _, target := range targets {
		ext := NoticeID(target)
		objID := NoticeObjectID(ext)
		require.NoError(t, seal.ValidateObjectID(seal.MemoryObjectPrefix+objID), "target=%v objID=%q", target, objID)
		assert.True(t, strings.HasPrefix(objID, NoticePrefix))
		assert.Equal(t, ext, ExternalNoticeID(seal.MemoryObjectPrefix+objID))
		assert.False(t, strings.HasPrefix(ext, NoticePrefix))
		// Distinct within the first 8 characters for short-ID usability.
		prefix := ext
		if len(prefix) > 8 {
			prefix = prefix[:8]
		}
		if prev, dup := seenPrefixes[prefix]; dup {
			t.Errorf("external ID prefix %q collided between %v and %v", prefix, prev, target)
		}
		seenPrefixes[prefix] = target
	}

	// checkObjectID rejects notice-* IDs.
	err := checkObjectID("notice-foo")
	assert.Equal(t, codes.InvalidArgument, codeOf(err))

	// Adding a notice must never lengthen entry ShortIDs.
	s := newStore(t)
	s.must(theUser, add("abcd1234", userLevel, "T", "Body"))
	shortBefore := s.model().ShortID("abcd1234")
	s.must(codexAgent, appendText("abcd1234", "More."))
	_, ok := s.model().NoticeFor(EntryNoticeTarget("abcd1234"))
	require.True(t, ok)
	assert.Equal(t, shortBefore, s.model().ShortID("abcd1234"), "notice ID must not collide with entry short IDs")
}

func TestUpsertNotice_StateTransitions(t *testing.T) {
	t.Parallel()
	s := newStore(t)

	// 1. Agent creates role -> CREATED.
	s.write(SaveRole(s.model(), codexAgent, "planner", "", &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "Plan first."}))
	notice, ok := s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, notice.Object.GetMemoryNotice().GetKind())
	assert.Empty(t, notice.Object.GetMemoryNotice().GetBaselineChangeId())

	// 2. Snooze the notice, then agent edits the CREATED role -> stays CREATED, clears snoozed_until.
	snoozeUntil := s.now.Add(time.Hour)
	s.write(SetNoticeAction(s.model(), ExternalNoticeID(notice.ID()), notice.ChangeID, false, &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(snoozeUntil)}))
	snoozed, ok := s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	require.NotNil(t, snoozed.Object.GetMemoryNotice().GetSnoozedUntil())

	s.write(SaveRole(s.model(), codexAgent, "planner", s.changeID("planner"), &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "Plan thoroughly."}))
	notice, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, notice.Object.GetMemoryNotice().GetKind(), "CREATED -> edit stays CREATED")
	assert.Nil(t, notice.Object.GetMemoryNotice().GetSnoozedUntil(), "agent edit wakes snoozed notice")

	// 3. Agent deletes the CREATED role (with an entry so deleted_entry_ids is populated) -> becomes DELETED.
	s.entry("pe1", Level{Kind: LevelRole, ID: "planner"}, false)
	s.write(DeleteRole(s.model(), codexAgent, "planner", ""))
	notice, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, notice.Object.GetMemoryNotice().GetKind())
	require.Equal(t, []string{"pe1"}, notice.Object.GetMemoryNotice().GetDeletedEntryIds())

	// 4. Agent restores the newly created, then deleted role -> stays CREATED (baseline is still empty) and clears deleted_entry_ids.
	s.write(RestoreRole(s.model(), codexAgent, "planner", "", s.versions("planner")[1], nil))
	notice, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, notice.Object.GetMemoryNotice().GetKind())
	assert.Empty(t, notice.Object.GetMemoryNotice().GetDeletedEntryIds())

	// 5. User edit deletes the notice.
	s.write(SaveRole(s.model(), theUser, "planner", s.changeID("planner"), &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "User edited."}))
	_, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	assert.False(t, ok)

	// 6. CHANGED -> agent reverts back to baseline (X -> Y -> X) keeps notice live!
	baseline := s.changeID("planner")
	s.write(SaveRole(s.model(), codexAgent, "planner", baseline, &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "Temp change."}))
	notice, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok)
	assert.Equal(t, baseline, notice.Object.GetMemoryNotice().GetBaselineChangeId())

	s.write(SaveRole(s.model(), codexAgent, "planner", s.changeID("planner"), &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "User edited."}))
	notice, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	require.True(t, ok, "agent reverting to baseline must keep notice live")
	assert.Equal(t, baseline, notice.Object.GetMemoryNotice().GetBaselineChangeId())
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, notice.Object.GetMemoryNotice().GetKind())

	// 7. User net-zero save still clears the notice.
	objs, err := SaveRole(s.model(), theUser, "planner", s.changeID("planner"), &leapmuxv1.MemoryRole{Name: "Planner", Instructions: "User edited."})
	require.NoError(t, err)
	require.Len(t, objs, 1, "net-zero user save emits ClearNotice")
	assert.True(t, objs[0].GetDeleted())
	s.commit(objs)
	_, ok = s.model().NoticeFor(RoleNoticeTarget("planner"))
	assert.False(t, ok)
}

func TestNeedsEntryNotice_Boundaries(t *testing.T) {
	t.Parallel()
	s := newStore(t)

	// Routine unconfirmed Repo & Workspace -> no notice.
	s.must(codexAgent, add("repo-routine", repoLevel, "R", "Body"))
	s.must(codexAgent, add("ws-routine", workLevel, "W", "Body"))
	_, ok := s.model().NoticeFor(EntryNoticeTarget("repo-routine"))
	assert.False(t, ok)
	_, ok = s.model().NoticeFor(EntryNoticeTarget("ws-routine"))
	assert.False(t, ok)

	// High-impact: You, Role, move into You/Role.
	s.must(codexAgent, add("u-entry", userLevel, "U", "Body"))
	_, ok = s.model().NoticeFor(EntryNoticeTarget("u-entry"))
	assert.True(t, ok)

	s.must(codexAgent, add("r-entry", roleLevel, "R", "Body"))
	_, ok = s.model().NoticeFor(EntryNoticeTarget("r-entry"))
	assert.True(t, ok)

	s.must(codexAgent, move("repo-routine", userLevel))
	_, ok = s.model().NoticeFor(EntryNoticeTarget("repo-routine"))
	assert.True(t, ok)

	s.must(codexAgent, move("ws-routine", roleLevel))
	_, ok = s.model().NoticeFor(EntryNoticeTarget("ws-routine"))
	assert.True(t, ok)

	// Confirmed Repo entry edited -> becomes unconfirmed + creates notice.
	// Follow-up edit and delete on that now-unconfirmed Repo entry still update the live notice!
	s.entry("conf-repo", repoLevel, true)
	s.must(codexAgent, appendText("conf-repo", "Edit 1."))
	assert.False(t, s.get("conf-repo").Entry().GetConfirmed())
	n, ok := s.model().NoticeFor(EntryNoticeTarget("conf-repo"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, n.Object.GetMemoryNotice().GetKind())

	s.must(codexAgent, appendText("conf-repo", "Edit 2."))
	n, ok = s.model().NoticeFor(EntryNoticeTarget("conf-repo"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, n.Object.GetMemoryNotice().GetKind())

	s.must(codexAgent, remove("conf-repo"))
	n, ok = s.model().NoticeFor(EntryNoticeTarget("conf-repo"))
	require.True(t, ok)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, n.Object.GetMemoryNotice().GetKind())

	// 100-entry + 100-notice batch fits in MemoryLimitsObjectsPerChange (200).
	sBatch := newStore(t)
	var changes []*leapmuxv1.MemoryEntryChange
	for i := range contracts.MemoryLimitsChangesPerBatch {
		changes = append(changes, add(fmt.Sprintf("u%03d", i), userLevel, fmt.Sprintf("T%d", i), fmt.Sprintf("Body %d", i)))
	}
	applied, err := sBatch.apply(codexAgent, changes...)
	require.NoError(t, err)
	assert.Len(t, applied.Objects, 2*contracts.MemoryLimitsChangesPerBatch)
	assert.LessOrEqual(t, len(applied.Objects), contracts.MemoryLimitsObjectsPerChange)
}

func TestNoticeDifferences_AllTargets(t *testing.T) {
	t.Parallel()
	s := newStore(t)

	// 1. Role with Bypass permission warning and deletion.
	roleBefore := &leapmuxv1.MemoryRole{
		Name: "On call", Instructions: "Investigate.",
		Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}},
	}
	roleAfter := &leapmuxv1.MemoryRole{
		Name: "On call", Instructions: "Investigate fast.",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Model:       "gpt-5.5",
			Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS},
		}},
	}
	diffs := RoleDifferences(roleBefore, false, roleAfter, false)
	var hasInstr, hasAgentWarn bool
	for _, d := range diffs {
		if d.GetLabel() == "Instructions" {
			hasInstr = true
			assert.Equal(t, "Investigate.", d.GetOldValue())
			assert.Equal(t, "Investigate fast.", d.GetNewValue())
		}
		if d.GetLabel() == "Starts with" {
			hasAgentWarn = d.GetIsWarning()
			assert.Contains(t, d.GetNewValue(), "Bypass")
		}
	}
	assert.True(t, hasInstr)
	assert.True(t, hasAgentWarn, "Bypass permission must set IsWarning")

	// Never-asks provider also sets IsWarning.
	var neverAsksProvider leapmuxv1.AgentProvider
	for p, never := range contracts.ProviderNeverAsksForPermission {
		if never {
			neverAsksProvider = p
			break
		}
	}
	if neverAsksProvider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		naDiffs := RoleDifferences(nil, false, &leapmuxv1.MemoryRole{
			Name:   "Auto",
			Agents: []*leapmuxv1.RoleAgent{{Provider: neverAsksProvider}},
		}, false)
		var sawWarn bool
		for _, d := range naDiffs {
			if d.GetLabel() == "Starts with" && d.GetIsWarning() {
				sawWarn = true
			}
		}
		assert.True(t, sawWarn, "never-asks provider must set IsWarning")
	}

	// Deleted role with preserved body must show State: Active -> Deleted.
	delDiffs := RoleDifferences(roleBefore, false, roleBefore, true)
	require.Len(t, delDiffs, 1)
	assert.Equal(t, "State", delDiffs[0].GetLabel())
	assert.Equal(t, "Active", delDiffs[0].GetOldValue())
	assert.Equal(t, "Deleted", delDiffs[0].GetNewValue())

	// 2. Instructions set / edit / clear.
	iSet := InstructionsDifferences("", false, "Be concise.", false)
	require.Len(t, iSet, 1)
	assert.Equal(t, "", iSet[0].GetOldValue())
	assert.Equal(t, "Be concise.", iSet[0].GetNewValue())

	iClear := InstructionsDifferences("Be concise.", false, "", true)
	require.Len(t, iClear, 1)
	assert.Equal(t, "Be concise.", iClear[0].GetOldValue())
	assert.Equal(t, "", iClear[0].GetNewValue())

	// 3. Settings Off <-> On.
	setOn := SettingsDifferences(&leapmuxv1.MemorySettings{Enabled: false}, false, &leapmuxv1.MemorySettings{Enabled: true}, false)
	require.Len(t, setOn, 1)
	assert.Equal(t, "Off", setOn[0].GetOldValue())
	assert.Equal(t, "On", setOn[0].GetNewValue())

	// 4. LaunchDefaults with Bypass warning.
	ldBefore := NormalizeLaunchDefaults(nil)
	ldAfter := NormalizeLaunchDefaults(&leapmuxv1.LaunchDefaults{
		NewTabs: &leapmuxv1.LaunchDefault{
			Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
		},
	})
	ldDiffs := LaunchDefaultsDifferences(ldBefore, false, ldAfter, false)
	require.Len(t, ldDiffs, 1)
	assert.Equal(t, "New agent tabs", ldDiffs[0].GetLabel())
	assert.True(t, ldDiffs[0].GetIsWarning())
	assert.Contains(t, ldDiffs[0].GetNewValue(), "Bypass")

	// 5. Entry title / text / level / deleted.
	eBefore := &leapmuxv1.MemoryEntry{Title: "Port", Text: "7070", Level: repoLevel.Proto()}
	eAfter := &leapmuxv1.MemoryEntry{Title: "Order port", Text: "7081", Level: userLevel.Proto()}
	eDiffs := EntryDifferences(eBefore, false, eAfter, false, defaultLevelLabel(s.model()))
	assert.Len(t, eDiffs, 3)

	eDelDiffs := EntryDifferences(eBefore, false, eBefore, true, defaultLevelLabel(s.model()))
	require.Len(t, eDelDiffs, 1)
	assert.Equal(t, "State", eDelDiffs[0].GetLabel())
	assert.Equal(t, "Deleted", eDelDiffs[0].GetNewValue())
}

func TestBuildNoticeHistory_OrderingMultiObjectAndExpiry(t *testing.T) {
	t.Parallel()
	t.Run("same-ms timestamps sort ascending by Revision and hold >20 versions", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		// Create 24 agent edits on top of v1 with identical timestamp.
		fixedTime := s.now
		for i := range 24 {
			s.now = fixedTime.Add(-time.Minute) // commit adds 1m back to fixedTime
			s.write(SaveRole(s.model(), codexAgent, roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{
				Name: "On call", Instructions: fmt.Sprintf("Step %d.", i+1),
			}))
		}
		notice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		assert.False(t, hist.BaselineExpired)
		require.Len(t, hist.EarlierVersions, 24)
		for i, ev := range hist.EarlierVersions {
			assert.Equal(t, uint32(i+1), ev.Version.GetNumber())
		}
		// Cumulative TotalDifferences compares v1 ("Find the cause first.") to present ("Step 24.").
		require.Len(t, hist.TotalDifferences, 1)
		assert.Equal(t, "Find the cause first.", hist.TotalDifferences[0].GetOldValue())
		assert.Equal(t, "Step 24.", hist.TotalDifferences[0].GetNewValue())
	})

	t.Run("multi-object concurrent instructions and clear-then-recreate", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		one, err := SetInstructions(s.model(), theUser, userLevel.Proto(), "", "One.")
		require.NoError(t, err)
		two, err := SetInstructions(s.model(), theUser, userLevel.Proto(), "", "Two.")
		require.NoError(t, err)
		s.commit(one)
		s.commit(two)
		require.Equal(t, "One.\n\nTwo.", s.model().InstructionsOf(userLevel).Text)

		// Agent edits merged instructions, then clears them, then recreates them (reusing deleted object).
		s.write(SetInstructions(s.model(), codexAgent, userLevel.Proto(), s.model().InstructionsOf(userLevel).ChangeID, "Agent v1."))
		s.write(SetInstructions(s.model(), codexAgent, userLevel.Proto(), s.model().InstructionsOf(userLevel).ChangeID, ""))
		s.write(SetInstructions(s.model(), codexAgent, userLevel.Proto(), "", "Agent v2."))

		notice, ok := s.model().NoticeFor(InstructionsNoticeTarget(userLevel.Proto()))
		require.True(t, ok)
		assert.Len(t, notice.Object.GetMemoryNotice().GetBaselineRefs(), 2)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		assert.False(t, hist.BaselineExpired)
		require.Len(t, hist.TotalDifferences, 1)
		assert.Equal(t, "One.\n\nTwo.", hist.TotalDifferences[0].GetOldValue())
		assert.Equal(t, "Agent v2.", hist.TotalDifferences[0].GetNewValue())
		assert.GreaterOrEqual(t, len(hist.EarlierVersions), 3)
	})

	t.Run("30-day expired baseline sets BaselineExpired", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(SaveRole(s.model(), codexAgent, roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Updated."}))
		// Simulate retention pruning of v1 from history.
		s.history[seal.MemoryObjectPrefix+roleLevel.ID] = nil
		notice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		assert.True(t, hist.BaselineExpired)
		assert.Empty(t, hist.EarlierVersions)
	})

	t.Run("offline outbox-only entry builds single-version history", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.must(codexAgent, add("offline1", userLevel, "Offline fact", "Saved offline."))
		notice, ok := s.model().NoticeFor(EntryNoticeTarget("offline1"))
		require.True(t, ok)
		objects := make([]Version, 0, len(s.present))
		for _, v := range s.present {
			objects = append(objects, v)
		}
		mOffline := New(objects, Options{
			Now:      s.now,
			Versions: func(string) ([]Version, error) { return nil, nil },
		})
		hist, err := BuildNoticeHistory(mOffline, notice)
		require.NoError(t, err)
		assert.False(t, hist.BaselineExpired)
		assert.Empty(t, hist.EarlierVersions)
	})

	t.Run("DELETED role TotalDifferences compares v1 to last-live version", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(SaveRole(s.model(), codexAgent, roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Edited before delete."}))
		s.write(DeleteRole(s.model(), codexAgent, roleLevel.ID, ""))
		notice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		assert.False(t, hist.BaselineExpired)
		assert.Len(t, hist.EarlierVersions, 2)
		// Last-live version had "Edited before delete." vs baseline "Find the cause first."
		require.Len(t, hist.TotalDifferences, 1)
		assert.Equal(t, "Find the cause first.", hist.TotalDifferences[0].GetOldValue())
		assert.Equal(t, "Edited before delete.", hist.TotalDifferences[0].GetNewValue())
	})
}

func TestDeleteAndRestoreRole_EntriesAndConflicts(t *testing.T) {
	t.Parallel()
	t.Run("agent delete keeps per-entry notices intact and restore recovers entries skipping user-restored", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		for i := range 5 {
			s.entry(fmt.Sprintf("re%d", i), roleLevel, true)
		}
		// Agent edits re0 so it has an active per-entry notice.
		s.must(codexAgent, appendText("re0", "Agent edit."))
		_, ok := s.model().NoticeFor(EntryNoticeTarget("re0"))
		require.True(t, ok)

		// Agent deletes role -> keeps per-entry notice intact on disk and records 5 deleted_entry_ids.
		objs, err := DeleteRole(s.model(), codexAgent, roleLevel.ID, "")
		require.NoError(t, err)
		assert.Equal(t, seal.MemoryObjectPrefix+roleLevel.ID, objs[0].GetObjectId(), "role first")
		assert.Equal(t, seal.MemoryObjectPrefix+NoticeObjectID(NoticeID(RoleNoticeTarget(roleLevel.ID))), objs[1].GetObjectId(), "role notice second")
		s.commit(objs)

		roleNotice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		entryIDs := roleNotice.Object.GetMemoryNotice().GetDeletedEntryIds()
		assert.Len(t, entryIDs, 5)
		_, ok = s.model().NoticeFor(EntryNoticeTarget("re0"))
		assert.True(t, ok, "agent delete keeps per-entry notice intact")

		// User manually restores re1 elsewhere (to repoLevel) before restoring the role.
		applied, err := s.apply(theUser, restore("re1", ""), move("re1", repoLevel))
		require.NoError(t, err)
		require.Equal(t, saved, applied.Results[0].Outcome)

		// User restores the deleted role to its pre-delete version.
		preDelete := s.versions(roleLevel.ID)[1]
		restoreObjs, err := RestoreRole(s.model(), theUser, roleLevel.ID, "", preDelete, entryIDs)
		require.NoError(t, err)
		s.commit(restoreObjs)

		assert.False(t, s.get(roleLevel.ID).Object.GetDeleted())
		_, ok = s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		assert.False(t, ok, "user restore clears role notice")
		// re0, re2, re3, re4 are restored; re1 stays on repoLevel.
		for _, id := range []string{"re0", "re2", "re3", "re4"} {
			assert.False(t, s.get(id).Object.GetDeleted(), id)
		}
		lvl1, _ := LevelOf(s.get("re1").Entry().GetLevel())
		assert.Equal(t, repoLevel, lvl1, "user-restored entry must not be overwritten")
		_, ok = s.model().NoticeFor(EntryNoticeTarget("re0"))
		assert.True(t, ok, "per-entry notice resurfaces with restored role")
	})

	t.Run("user delete removes per-entry notices", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("re0", roleLevel, true)
		s.must(codexAgent, appendText("re0", "Agent edit."))
		_, ok := s.model().NoticeFor(EntryNoticeTarget("re0"))
		require.True(t, ok)

		objs, err := DeleteRole(s.model(), theUser, roleLevel.ID, "")
		require.NoError(t, err)
		s.commit(objs)
		_, ok = s.model().NoticeFor(EntryNoticeTarget("re0"))
		assert.False(t, ok, "user delete cleans up per-entry notices")
	})

	t.Run("250 entries batch cleanly across DeleteRole + DeleteRoleEntries and RestoreRole + RestoreRoleEntries", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		for i := range 250 {
			s.entry(fmt.Sprintf("re%03d", i), roleLevel, false)
		}

		// Delete Batch 1 (role + notice + 198 entries = 200) and Batch 2 (52 entries).
		batch1, err := DeleteRole(s.model(), codexAgent, roleLevel.ID, "")
		require.NoError(t, err)
		assert.Len(t, batch1, contracts.MemoryLimitsObjectsPerChange)
		s.commit(batch1)
		assert.True(t, s.get(roleLevel.ID).Object.GetDeleted())

		batch2 := DeleteRoleEntries(s.model(), codexAgent, roleLevel.ID)
		assert.Len(t, batch2, 52)
		s.commit(batch2)
		assert.Empty(t, DeleteRoleEntries(s.model(), codexAgent, roleLevel.ID))

		roleNotice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		entryIDs := roleNotice.Object.GetMemoryNotice().GetDeletedEntryIds()
		assert.Len(t, entryIDs, 250)

		// Restore Batch 1 (role + notice clear + 198 entries = 200) and Batch 2 (52 entries).
		preDelete := s.versions(roleLevel.ID)[1]
		rBatch1, err := RestoreRole(s.model(), theUser, roleLevel.ID, "", preDelete, entryIDs)
		require.NoError(t, err)
		assert.Len(t, rBatch1, contracts.MemoryLimitsObjectsPerChange)
		s.commit(rBatch1)

		rBatch2 := RestoreRoleEntries(s.model(), theUser, roleLevel.ID, entryIDs)
		assert.Len(t, rBatch2, 52)
		s.commit(rBatch2)

		assert.Empty(t, RestoreRoleEntries(s.model(), theUser, roleLevel.ID, entryIDs))
	})

	t.Run("name collision with live role returns AlreadyExists", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		preDelete := s.get(roleLevel.ID)
		s.write(DeleteRole(s.model(), codexAgent, roleLevel.ID, ""))
		s.write(SaveRole(s.model(), theUser, "other-role", "", &leapmuxv1.MemoryRole{Name: "On call"}))

		_, err := RestoreRole(s.model(), theUser, roleLevel.ID, "", preDelete, nil)
		assert.Equal(t, codes.AlreadyExists, codeOf(err))
	})

	t.Run("restoring a deleted baseline re-deletes the role", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(DeleteRole(s.model(), theUser, roleLevel.ID, ""))
		deletedBaseline := s.get(roleLevel.ID)
		// Agent restores the role, then user restores back to the deleted baseline.
		preDelete := s.versions(roleLevel.ID)[1]
		s.write(RestoreRole(s.model(), codexAgent, roleLevel.ID, "", preDelete, nil))
		assert.False(t, s.get(roleLevel.ID).Object.GetDeleted())

		s.write(RestoreRole(s.model(), theUser, roleLevel.ID, "", deletedBaseline, nil))
		assert.True(t, s.get(roleLevel.ID).Object.GetDeleted())
		_, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		assert.False(t, ok)
	})

	t.Run("agent restoring deleted baseline when role is already deleted preserves deleted_entry_ids", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.entry("re1", roleLevel, false)
		s.write(DeleteRole(s.model(), theUser, roleLevel.ID, ""))
		deletedBaseline := s.get(roleLevel.ID)
		preDelete := s.versions(roleLevel.ID)[1]
		s.write(RestoreRole(s.model(), codexAgent, roleLevel.ID, "", preDelete, []string{"re1"}))
		s.write(DeleteRole(s.model(), codexAgent, roleLevel.ID, ""))

		notice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		require.Equal(t, []string{"re1"}, notice.Object.GetMemoryNotice().GetDeletedEntryIds())

		// Snooze then agent restores targeting the earlier deleted baseline: wakes snooze and preserves deleted_entry_ids.
		s.write(SetNoticeAction(s.model(), ExternalNoticeID(notice.ID()), notice.ChangeID, false, &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(s.now.Add(time.Hour))}))
		s.write(RestoreRole(s.model(), codexAgent, roleLevel.ID, "", deletedBaseline, nil))

		after, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, after.Object.GetMemoryNotice().GetKind())
		assert.Nil(t, after.Object.GetMemoryNotice().GetSnoozedUntil())
		assert.Equal(t, []string{"re1"}, after.Object.GetMemoryNotice().GetDeletedEntryIds())
	})
}

func TestImport_ClearsActiveNoticesAndRespectsBatchLimit(t *testing.T) {
	t.Parallel()
	t.Run("ImportNotes clears active notice on updated entry", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		n := note("n1", "First.")
		s.importNotes(on(userLevel, n))
		id := s.entriesOf(n)[1].ID()
		s.must(codexAgent, appendText(id, "Agent edit."))
		_, ok := s.model().NoticeFor(EntryNoticeTarget(id))
		require.True(t, ok)

		s.importNotes(on(userLevel, note("n1", "Second.")))
		_, ok = s.model().NoticeFor(EntryNoticeTarget(id))
		assert.False(t, ok, "ImportNotes must clear active notice")
	})

	t.Run("ImportFile clears notices without splitting (target, ClearNotice) pairs across 200-object batches", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		var file strings.Builder
		file.WriteString(exportHeader + "1 -->\n\n## You\n")
		for i := range 110 {
			id := fmt.Sprintf("imp%03d", i)
			s.must(codexAgent, add(id, userLevel, fmt.Sprintf("Entry %d", i), "Agent text."))
			_, ok := s.model().NoticeFor(EntryNoticeTarget(id))
			require.True(t, ok)
			fmt.Fprintf(&file, "\n### Entry %d\n<!-- {\"id\":\"%s\",\"entry\":{\"level\":{\"user\":{}}}} -->\n```text\nFile text %d.\n```\n", i, id, i)
		}
		items := parsed(t, file.String())
		// Batch 1 should have 200 objects (100 entries + 100 ClearNotice pairs), never 199 + 1 split pair!
		batch1, err := ImportFile(s.model(), items, all(items))
		require.NoError(t, err)
		assert.LessOrEqual(t, len(batch1), contracts.MemoryLimitsObjectsPerChange)
		assert.Equal(t, 0, len(batch1)%2, "entry and ClearNotice must stay paired in a batch")
		s.commit(batch1)

		batch2, err := ImportFile(s.model(), items, all(items))
		require.NoError(t, err)
		assert.NotEmpty(t, batch2)
		s.commit(batch2)

		assert.Empty(t, s.model().Notices(), "all 110 entry notices cleared after ImportFile")
	})
}

func TestNotices_RegressionEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("Create -> Delete -> Restore keeps CREATED kind when baseline is empty", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(SaveRole(s.model(), codexAgent, "newrole", "", &leapmuxv1.MemoryRole{Name: "Temp", Instructions: "First."}))
		v1 := s.get("newrole")
		s.write(DeleteRole(s.model(), codexAgent, "newrole", ""))
		nDel, ok := s.model().NoticeFor(RoleNoticeTarget("newrole"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, nDel.Object.GetMemoryNotice().GetKind())

		s.write(RestoreRole(s.model(), codexAgent, "newrole", "", v1, nil))
		nRestored, ok := s.model().NoticeFor(RoleNoticeTarget("newrole"))
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, nRestored.Object.GetMemoryNotice().GetKind())
		assert.Empty(t, nRestored.Object.GetMemoryNotice().GetBaselineChangeId())
	})

	t.Run("UpsertNotice panics on empty target", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		assert.Panics(t, func() {
			UpsertNotice(s.model(), &leapmuxv1.MemoryNoticeTarget{}, codexAgent, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, "", NoticeUpdateOptions{})
		})
	})

	t.Run("EntryDifferences emits Confirmation diff when only Confirmed changes", func(t *testing.T) {
		t.Parallel()
		before := &leapmuxv1.MemoryEntry{Title: "DB", Text: "Use 5432.", Level: repoLevel.Proto(), Confirmed: true}
		after := &leapmuxv1.MemoryEntry{Title: "DB", Text: "Use 5432.", Level: repoLevel.Proto(), Confirmed: false}
		diffs := EntryDifferences(before, false, after, false, nil)
		require.Len(t, diffs, 1)
		assert.Equal(t, "Confirmation", diffs[0].GetLabel())
		assert.Equal(t, "Confirmed", diffs[0].GetOldValue())
		assert.Equal(t, "Unconfirmed", diffs[0].GetNewValue())
	})

	t.Run("nil tombstone resurrection avoids Not set field diffs", func(t *testing.T) {
		t.Parallel()
		roleDiffs := RoleDifferences(nil, true, &leapmuxv1.MemoryRole{Name: "Rev", Instructions: "Review."}, false)
		require.Len(t, roleDiffs, 1)
		assert.Equal(t, "State", roleDiffs[0].GetLabel())
		assert.Equal(t, "Deleted", roleDiffs[0].GetOldValue())
		assert.Equal(t, "Active", roleDiffs[0].GetNewValue())

		entryDiffs := EntryDifferences(nil, true, &leapmuxv1.MemoryEntry{Title: "Fact", Text: "Body.", Level: repoLevel.Proto()}, false, nil)
		require.Len(t, entryDiffs, 1)
		assert.Equal(t, "State", entryDiffs[0].GetLabel())
		assert.Equal(t, "Deleted", entryDiffs[0].GetOldValue())
		assert.Equal(t, "Active", entryDiffs[0].GetNewValue())
	})

	t.Run("DELETED notice whose Version 1 was already deleted does not emit inverted Deleted -> Active", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		s.write(DeleteRole(s.model(), theUser, roleLevel.ID, ""))
		preDelete := s.versions(roleLevel.ID)[1]
		// Agent restores the deleted role, then deletes it again.
		s.write(RestoreRole(s.model(), codexAgent, roleLevel.ID, "", preDelete, nil))
		s.write(DeleteRole(s.model(), codexAgent, roleLevel.ID, ""))
		notice, ok := s.model().NoticeFor(RoleNoticeTarget(roleLevel.ID))
		require.True(t, ok)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		for _, d := range hist.TotalDifferences {
			assert.False(t, d.GetLabel() == "State" && d.GetOldValue() == "Deleted" && d.GetNewValue() == "Active", "must not invert Deleted -> Active")
		}
	})

	t.Run("instructions history: Revision>1 without BaselineRefs expires, join order matches InstructionsOf, latest baselineChangeID chosen", func(t *testing.T) {
		t.Parallel()
		s := newStore(t)
		// Two concurrent instruction objects at the same level with timestamps out of lexicographic ID order.
		t1 := s.now.Add(-2 * time.Minute)
		t2 := s.now.Add(-1 * time.Minute)
		objA := &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "z-earlier", Revision: 1, ChangedBy: theUser.Proto(),
			Body: &leapmuxv1.StoredObject_MemoryInstructions{MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: userLevel.Proto(), Text: "First by time."}},
		}
		objB := &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "a-later", Revision: 1, ChangedBy: theUser.Proto(),
			Body: &leapmuxv1.StoredObject_MemoryInstructions{MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: userLevel.Proto(), Text: "Second by time."}},
		}
		s.now = t1
		s.commit([]*leapmuxv1.StoredObject{objA})
		s.now = t2
		s.commit([]*leapmuxv1.StoredObject{objB})
		wantBaseline := s.model().InstructionsOf(userLevel).Text
		require.Equal(t, "First by time.\n\nSecond by time.", wantBaseline)
		latestBaselineChangeID := s.get("a-later").ChangeID

		// Agent overwrites instructions twice, capturing both baseline refs.
		s.now = t2.Add(time.Minute)
		s.write(SetInstructions(s.model(), codexAgent, userLevel.Proto(), s.model().InstructionsOf(userLevel).ChangeID, "Agent v1."))
		s.now = s.now.Add(time.Minute)
		s.write(SetInstructions(s.model(), codexAgent, userLevel.Proto(), s.model().InstructionsOf(userLevel).ChangeID, "Agent replacement."))
		notice, ok := s.model().NoticeFor(InstructionsNoticeTarget(userLevel.Proto()))
		require.True(t, ok)
		hist, err := BuildNoticeHistory(s.model(), notice)
		require.NoError(t, err)
		require.Len(t, hist.TotalDifferences, 1)
		assert.Equal(t, wantBaseline, hist.TotalDifferences[0].GetOldValue())
		assert.Equal(t, "Agent replacement.", hist.TotalDifferences[0].GetNewValue())
		assert.Equal(t, hist.TotalDifferences, hist.NetDifferences())
		// Baseline version 1 should carry the latest baseline ref's ChangeID (a-later, at t2).
		require.NotEmpty(t, hist.EarlierVersions)
		v1 := hist.EarlierVersions[0]
		assert.Equal(t, latestBaselineChangeID, v1.Version.GetRestoreChangeId())

		// Prune history so only Revision 2 survives with no BaselineRefs -> must set BaselineExpired!
		s2 := newStore(t)
		s2.write(SetInstructions(s2.model(), codexAgent, userLevel.Proto(), "", "V1"))
		s2.write(SetInstructions(s2.model(), codexAgent, userLevel.Proto(), s2.model().InstructionsOf(userLevel).ChangeID, "V2"))
		n2, ok := s2.model().NoticeFor(InstructionsNoticeTarget(userLevel.Proto()))
		require.True(t, ok)
		// Keep only the present Revision=2 version of the instruction object (simulating retention pruning of Rev 1).
		instrID := n2.Object.GetMemoryNotice().GetInstructionsObjectIds()[0]
		require.EqualValues(t, 2, s2.present[instrID].Object.GetRevision())
		s2.history[instrID] = nil
		hist2, err := BuildNoticeHistory(s2.model(), n2)
		require.NoError(t, err)
		assert.True(t, hist2.BaselineExpired)
	})

	t.Run("never-asks permission warning wording and canonical Launch Defaults label", func(t *testing.T) {
		t.Parallel()
		// Pi with Smart/unset warns without claiming "Bypass".
		piRole := &leapmuxv1.MemoryRole{
			Name:   "Fast",
			Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI}},
		}
		hasWarn, w := RolePermissionWarning(piRole)
		assert.True(t, hasWarn)
		assert.NotEmpty(t, w)
		assert.NotContains(t, w, "Bypass")

		// Launch defaults with opened_by_agents uses "Agents that an agent opens" and distinguishes never-asks vs Bypass.
		ldPi := NormalizeLaunchDefaults(&leapmuxv1.LaunchDefaults{
			OpenedByAgents: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			},
		})
		hasLDWarn, ldWarn := LaunchDefaultsPermissionWarning(ldPi)
		assert.True(t, hasLDWarn)
		assert.Contains(t, ldWarn, "Agents that an agent opens")
		assert.NotContains(t, ldWarn, "Opened by agents")
		assert.NotContains(t, ldWarn, "Bypass")

		diffs := LaunchDefaultsDifferences(NormalizeLaunchDefaults(nil), false, ldPi, false)
		require.Len(t, diffs, 1)
		assert.Equal(t, "Agents that an agent opens", diffs[0].GetLabel())
	})
}
