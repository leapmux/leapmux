package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func (f *memoryFixture) notices(caller channel.Caller) []*leapmuxv1.MemoryNoticeView {
	f.t.Helper()
	resp := &leapmuxv1.ListMemoryNoticesResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, resp)
	return resp.GetNotices()
}

func (f *memoryFixture) getNotice(caller channel.Caller, noticeID string) *leapmuxv1.GetMemoryNoticeResponse {
	f.t.Helper()
	resp := &leapmuxv1.GetMemoryNoticeResponse{}
	f.call(caller, leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, &leapmuxv1.GetMemoryNoticeRequest{NoticeId: noticeID}, resp)
	return resp
}

func (f *memoryFixture) findNotice(caller channel.Caller, noticeID string) *leapmuxv1.MemoryNoticeView {
	f.t.Helper()
	for _, n := range f.notices(caller) {
		if n.GetNoticeId() == noticeID {
			return n
		}
	}
	return nil
}

func TestMemoryNotices_ImmediateApplyAllTargets(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	agent := agentTabCaller("agent-1")

	// 1. Agent enables Shared Memory immediately (even while Off).
	settingsResp := &leapmuxv1.SetMemorySettingsResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(true), ChangeId: f.nextChange(),
	}, settingsResp)
	assert.True(t, settingsResp.GetState().GetEnabled())
	settingsNotice := f.findNotice(direct(), memory.NoticeID(memory.SettingsNoticeTarget()))
	require.NotNil(t, settingsNotice)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, settingsNotice.GetNotice().GetKind())
	assert.Equal(t, uint32(1), settingsNotice.GetEarlierVersions())

	// 2. Agent creates and edits a Role immediately.
	saveResp := &leapmuxv1.SaveMemoryRoleResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "reviewer", Role: &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Check tests."}, ChangeId: f.nextChange(),
	}, saveResp)
	assert.Equal(t, "Reviewer", saveResp.GetRole().GetRole().GetName())
	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("reviewer"))
	roleNotice := f.findNotice(direct(), roleNoticeID)
	require.NotNil(t, roleNotice)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, roleNotice.GetNotice().GetKind())
	assert.Equal(t, uint32(0), roleNotice.GetEarlierVersions())

	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "reviewer", ExpectedChangeId: saveResp.GetRole().GetChangeId(),
		Role: &leapmuxv1.MemoryRole{
			Name: "Reviewer", Instructions: "Check races.",
			Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS}}},
		},
		ChangeId: f.nextChange(),
	}, saveResp)
	roleNotice = f.findNotice(direct(), roleNoticeID)
	require.NotNil(t, roleNotice)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CREATED, roleNotice.GetNotice().GetKind())
	assert.Equal(t, uint32(1), roleNotice.GetEarlierVersions())
	assert.True(t, roleNotice.GetHasPermissionWarning())
	assert.Contains(t, roleNotice.GetPermissionWarning(), "Bypass")

	// 3. Agent deletes a Role immediately.
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "to-delete", Role: &leapmuxv1.MemoryRole{Name: "To Delete"}, ChangeId: f.nextChange(),
	}, saveResp)
	delResp := &leapmuxv1.DeleteMemoryRoleResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
		RoleId: "to-delete", ExpectedChangeId: saveResp.GetRole().GetChangeId(), ChangeId: f.nextChange(),
	}, delResp)
	delNotice := f.findNotice(direct(), memory.NoticeID(memory.RoleNoticeTarget("to-delete")))
	require.NotNil(t, delNotice)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, delNotice.GetNotice().GetKind())

	// 4. Agent sets Instructions immediately.
	instrResp := &leapmuxv1.SetMemoryInstructionsResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Always run tests.", ChangeId: f.nextChange(),
	}, instrResp)
	assert.Equal(t, "Always run tests.", instrResp.GetInstructions().GetInstructions().GetText())
	instrNotice := f.findNotice(direct(), memory.NoticeID(memory.InstructionsNoticeTarget(onUser())))
	require.NotNil(t, instrNotice)
	assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, instrNotice.GetNotice().GetKind())

	// 5. Agent updates LaunchDefaults immediately.
	ldResp := &leapmuxv1.SetLaunchDefaultsResponse{}
	f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: f.nextChange(),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
		},
	}, ldResp)
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, ldResp.GetDefaults().GetNewTabs().GetPermission())
	ldNotice := f.findNotice(direct(), memory.NoticeID(memory.LaunchDefaultsNoticeTarget()))
	require.NotNil(t, ldNotice)
	assert.True(t, ldNotice.GetHasPermissionWarning())

	// 6. Agent creates a You entry and edits a Confirmed Repo entry immediately; routine unconfirmed Repo entry gets no notice.
	f.apply(direct(), addEntry("confirmed", onRepository(testRepositoryKey), "Port 5432."))
	res := f.apply(agent,
		addEntry("user-fact", onUser(), "Use tabs."),
		appendText("confirmed", "Or 5433."),
		addEntry("routine", onRepository(testRepositoryKey), "Local cache."),
	)
	for _, r := range res {
		assert.Equal(t, memorySaved, r.GetOutcome())
	}
	assert.NotNil(t, f.findNotice(direct(), memory.NoticeID(memory.EntryNoticeTarget("user-fact"))))
	assert.NotNil(t, f.findNotice(direct(), memory.NoticeID(memory.EntryNoticeTarget("confirmed"))))
	assert.Nil(t, f.findNotice(direct(), memory.NoticeID(memory.EntryNoticeTarget("routine"))))
}

func TestSetMemoryNotice_UserOnlyAndCAS(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	agent := agentTabCaller("agent-1")

	// Create role with a confirmed entry that the agent modifies (creating a per-entry notice), then agent deletes the role.
	roleResp := &leapmuxv1.SaveMemoryRoleResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "oncall", Role: &leapmuxv1.MemoryRole{Name: "On call"}, ChangeId: f.nextChange(),
	}, roleResp)
	f.apply(direct(), addEntry("r-entry", onRole("oncall"), "Check pager."))
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET role_id = 'oncall' WHERE id = 'agent-1'")
	require.NoError(t, err)
	f.apply(agent, appendText("r-entry", "Escalate in 5m."))
	entryNoticeID := memory.NoticeID(memory.EntryNoticeTarget("r-entry"))
	require.NotNil(t, f.findNotice(direct(), entryNoticeID))

	f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
		RoleId: "oncall", ExpectedChangeId: roleResp.GetRole().GetChangeId(), ChangeId: f.nextChange(),
	}, &leapmuxv1.DeleteMemoryRoleResponse{})
	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("oncall"))
	roleNotice := f.findNotice(direct(), roleNoticeID)
	require.NotNil(t, roleNotice)
	assert.Nil(t, f.findNotice(direct(), entryNoticeID), "entry notice is suppressed while its role is deleted")

	// Agent cannot dismiss or snooze.
	for name, action := range map[string]*leapmuxv1.SetMemoryNoticeRequest{
		"dismiss": {NoticeId: roleNoticeID, Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: f.nextChange()},
		"snooze":  {NoticeId: roleNoticeID, Action: &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(f.hub.Now.Add(time.Hour))}}, ChangeId: f.nextChange()},
	} {
		got := f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, action, &leapmuxv1.SetMemoryNoticeResponse{})
		assert.Equal(t, testError{code: codePermissionDenied, message: msgMemoryNotice}, got, name)
	}

	// Stale expected_change_id returns Aborted.
	got := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: roleNoticeID, ExpectedChangeId: "stale-id",
		Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	assert.Equal(t, codeAborted, got.code)

	// Snooze and unsnooze.
	until := f.hub.Now.Add(2 * time.Hour)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: roleNoticeID, ExpectedChangeId: roleNotice.GetChangeId(),
		Action: &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(until)}}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	snoozed := f.findNotice(direct(), roleNoticeID)
	require.NotNil(t, snoozed)
	require.NotNil(t, snoozed.GetNotice().GetSnoozedUntil())
	assert.Equal(t, until.Unix(), snoozed.GetNotice().GetSnoozedUntil().AsTime().Unix())

	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: roleNoticeID, ExpectedChangeId: snoozed.GetChangeId(),
		Action: &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: nil}}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	unsnoozed := f.findNotice(direct(), roleNoticeID)
	require.NotNil(t, unsnoozed)
	assert.Nil(t, unsnoozed.GetNotice().GetSnoozedUntil())

	// User dismiss deletes both the deleted Role notice and the hidden per-entry notice.
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: roleNoticeID, ExpectedChangeId: unsnoozed.GetChangeId(),
		Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	assert.Nil(t, f.findNotice(direct(), roleNoticeID))
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	assert.True(t, view.IsDeleted(seal.MemoryObjectPrefix+memory.NoticeObjectID(entryNoticeID)), "hidden entry notice must be deleted on role dismiss")
}

func TestRestoreMemoryRole_MultiBatchRetryAndErrors(t *testing.T) {
	t.Parallel()
	setupRole250 := func(t *testing.T) (*memoryFixture, *accountstore.Store, string, string) {
		f := newMemoryFixture(t)
		other := f.otherMachine(t, "worker-2")
		f.enable()
		agent := agentTabCaller("agent-1")
		roleResp := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "oncall", Role: &leapmuxv1.MemoryRole{Name: "On call", Instructions: "V1."}, ChangeId: f.nextChange(),
		}, roleResp)
		for start := 0; start < 250; start += 100 {
			var changes []*leapmuxv1.MemoryEntryChange
			for i := start; i < min(start+100, 250); i++ {
				changes = append(changes, addEntry(fmt.Sprintf("e%03d", i), onRole("oncall"), "x"))
			}
			f.apply(direct(), changes...)
		}
		_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET role_id = 'oncall' WHERE id = 'agent-1'")
		require.NoError(t, err)
		// Modify e000 as agent so it has an active per-entry notice before the role is deleted.
		f.apply(agent, appendText("e000", "Modified by agent."))
		require.NotNil(t, f.findNotice(direct(), memory.NoticeID(memory.EntryNoticeTarget("e000"))))

		f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "oncall", ExpectedChangeId: roleResp.GetRole().GetChangeId(), ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		return f, other, roleResp.GetRole().GetChangeId(), memory.NoticeID(memory.RoleNoticeTarget("oncall"))
	}

	t.Run("restore 249 entries skipping 1 manually restored elsewhere and resurface entry notice", func(t *testing.T) {
		t.Parallel()
		f, _, _, roleNoticeID := setupRole250(t)
		entryNoticeID := memory.NoticeID(memory.EntryNoticeTarget("e000"))
		assert.Nil(t, f.findNotice(direct(), entryNoticeID), "suppressed while role is deleted")

		// User manually restores e001 to repository level before restoring the role.
		f.apply(direct(),
			&leapmuxv1.MemoryEntryChange{EntryId: "e001", Change: &leapmuxv1.MemoryEntryChange_RestoreChangeId{}},
			moveEntry("e001", onRepository(testRepositoryKey)),
		)
		rolesDeleted := &leapmuxv1.ListMemoryRolesResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{IncludeDeleted: true}, rolesDeleted)
		require.Len(t, rolesDeleted.GetRoles(), 1)
		assert.True(t, rolesDeleted.GetRoles()[0].GetDeleted())

		resp := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: f.nextChange(),
		}, resp)
		assert.Equal(t, "On call", resp.GetRole().GetRole().GetName())
		assert.EqualValues(t, 249, resp.GetRestoredEntries())
		assert.EqualValues(t, 1, resp.GetSkippedEntries())
		assert.Nil(t, f.findNotice(direct(), roleNoticeID), "user restore clears role notice")
		assert.NotNil(t, f.findNotice(direct(), entryNoticeID), "suppressed entry notice resurfaces after role restore")
		assert.Equal(t, testRepositoryKey, f.get("e001").GetEntry().GetLevel().GetRepositoryKey(), "manually restored entry stays on repository")
	})

	t.Run("idempotent retry after Batch 1 commits and concurrent edit aborts", func(t *testing.T) {
		t.Parallel()
		f, other, _, _ := setupRole250(t)
		other.Refresh(t.Context())
		commits := 0
		f.calls.SetBefore(func(name string, _ proto.Message) error {
			if name == "CommitAccountChange" {
				if commits++; commits == 2 {
					return assert.AnError
				}
			}
			return nil
		})
		retryID := f.nextChange()
		failed := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: retryID,
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		require.NotZero(t, failed)
		f.calls.SetBefore(nil)

		// Retrying with the same ChangeID completes Batch 2 cleanly.
		resp := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: retryID,
		}, resp)
		assert.EqualValues(t, 250, resp.GetRole().GetEntries())

		// Now delete again with 450 entries and inject a concurrent edit between Batch 1 and Batch 2 of restore.
		for start := 250; start < 450; start += 100 {
			var changes []*leapmuxv1.MemoryEntryChange
			for i := start; i < min(start+100, 450); i++ {
				changes = append(changes, addEntry(fmt.Sprintf("e%03d", i), onRole("oncall"), "x"))
			}
			f.apply(direct(), changes...)
		}
		f.call(agentTabCaller("agent-1"), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "oncall", ExpectedChangeId: resp.GetRole().GetChangeId(), ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		other.Refresh(t.Context())
		commits = 0
		f.calls.SetBefore(func(name string, _ proto.Message) error {
			if name == "CommitAccountChange" {
				if commits++; commits == 2 {
					writeObjects(t, other, "concurrent-edit", &leapmuxv1.StoredObject{
						ObjectId: "memory/oncall", ChangedBy: changedByUser(),
						Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: "Concurrent"}},
					})
				}
			}
			return nil
		})
		aborted := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		assert.Equal(t, codeAborted, aborted.code)
	})

	t.Run("deleted-baseline re-delete, live restore, errors, and agent restore", func(t *testing.T) {
		t.Parallel()
		f, _, v1ChangeID, roleNoticeID := setupRole250(t)
		agent := agentTabCaller("agent-1")

		// Agent restores the deleted role: notice stays live (transitions to CHANGED) instead of clearing!
		agentResp := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: f.nextChange(),
		}, agentResp)
		assert.EqualValues(t, 250, agentResp.GetRestoredEntries())
		n := f.findNotice(direct(), roleNoticeID)
		require.NotNil(t, n)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED, n.GetNotice().GetKind())

		// Live role restore to V1 updates role without resurrecting an unrelated deleted entry.
		f.apply(direct(), deleteEntry("e002"))
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "oncall", ExpectedChangeId: agentResp.GetRole().GetChangeId(),
			Role: &leapmuxv1.MemoryRole{Name: "On call", Instructions: "V2."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		liveRestore := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", RestoreChangeId: v1ChangeID, ChangeId: f.nextChange(),
		}, liveRestore)
		assert.Equal(t, "V1.", liveRestore.GetRole().GetRole().GetInstructions())
		assert.EqualValues(t, 0, liveRestore.GetRestoredEntries())
		assert.True(t, f.get("e002").GetDeleted(), "live role restore must not resurrect unrelated deleted entries")

		// Deleted-baseline re-delete: user deletes role (no notice), agent restores it (baseline is the deleted version),
		// then user adds >200 entries and restores version 1 (re-deletes role + >200 entries across 2 batches).
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "oncall", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		for start := 0; start < 210; start += 100 {
			var changes []*leapmuxv1.MemoryEntryChange
			for i := start; i < min(start+100, 210); i++ {
				changes = append(changes, addEntry(fmt.Sprintf("re%03d", i), onRole("oncall"), "x"))
			}
			f.apply(direct(), changes...)
		}
		reDel := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", Version: 1, ChangeId: f.nextChange(),
		}, reDel)
		assert.EqualValues(t, 0, reDel.GetRestoredEntries())
		assert.True(t, reDel.GetRole().GetDeleted())
		assert.True(t, f.get("re000").GetDeleted(), "Batch 1 entry deleted during deleted-baseline re-delete")
		assert.True(t, f.get("re205").GetDeleted(), "Batch 2 entry deleted during deleted-baseline re-delete")
		assert.True(t, f.get("re209").GetDeleted(), "final Batch 2 entry deleted during deleted-baseline re-delete")

		// Already-deleted role restore (Deleted v1 -> agent restore -> agent re-delete -> restore to v1):
		// Agent call keeps DELETED notice, wakes snooze, and preserves deleted_entry_ids; user call clears notice.
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "already-del", Role: &leapmuxv1.MemoryRole{Name: "AlreadyDel", Instructions: "V1."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.apply(direct(), addEntry("already-del-e1", onRole("already-del"), "Keep tracked."))
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "already-del", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "already-del", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "already-del", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		alreadyDelNoticeID := memory.NoticeID(memory.RoleNoticeTarget("already-del"))
		delNotice := f.findNotice(direct(), alreadyDelNoticeID)
		require.NotNil(t, delNotice)
		require.Equal(t, []string{"already-del-e1"}, delNotice.GetNotice().GetDeletedEntryIds())
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: alreadyDelNoticeID, ExpectedChangeId: delNotice.GetChangeId(),
			Action:   &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(f.hub.Now.Add(time.Hour))}},
			ChangeId: f.nextChange(),
		}, &leapmuxv1.SetMemoryNoticeResponse{})

		alreadyDelAgentResp := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "already-del", Version: 1, ChangeId: f.nextChange(),
		}, alreadyDelAgentResp)
		assert.EqualValues(t, 0, alreadyDelAgentResp.GetRestoredEntries())
		assert.True(t, alreadyDelAgentResp.GetRole().GetDeleted())
		afterAgentDel := f.findNotice(direct(), alreadyDelNoticeID)
		require.NotNil(t, afterAgentDel)
		assert.Equal(t, leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED, afterAgentDel.GetNotice().GetKind())
		assert.Nil(t, afterAgentDel.GetNotice().GetSnoozedUntil(), "agent restore wakes snoozed DELETED notice")
		assert.Equal(t, []string{"already-del-e1"}, afterAgentDel.GetNotice().GetDeletedEntryIds(), "agent restore on already-deleted role preserves deleted_entry_ids")
		assert.EqualValues(t, 1, afterAgentDel.GetDeletedEntries())

		alreadyDelUserResp := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "already-del", Version: 1, ChangeId: f.nextChange(),
		}, alreadyDelUserResp)
		assert.EqualValues(t, 0, alreadyDelUserResp.GetRestoredEntries())
		assert.True(t, alreadyDelUserResp.GetRole().GetDeleted())
		assert.Nil(t, f.findNotice(direct(), alreadyDelNoticeID), "user restore on already-deleted role clears notice")

		// Error cases: stale expected_change_id, unknown restore_change_id, out-of-range version.
		assert.Equal(t, codeAborted, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", ExpectedChangeId: "wrong-change", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{}).code)
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", RestoreChangeId: "missing-change-id", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{}).code)
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "oncall", Version: 99, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{}).code)

		// Expired baseline on a CHANGED role notice with Version: 1 returns NotFound (not FailedPrecondition).
		expRoleResp := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "exp-role", Role: &leapmuxv1.MemoryRole{Name: "ExpiredRole", Instructions: "V1."}, ChangeId: f.nextChange(),
		}, expRoleResp)
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "exp-role", ExpectedChangeId: expRoleResp.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "ExpiredRole", Instructions: "V2."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.hub.Now = f.hub.Now.Add(31 * 24 * time.Hour)
		f.svc.AccountStore.Refresh(t.Context())
		expNoticeID := memory.NoticeID(memory.RoleNoticeTarget("exp-role"))
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "exp-role", Version: 1, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{}).code)
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
			NoticeId: expNoticeID, Version: 1, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)
	})
}

func TestRestoreMemoryNoticeTarget_AllTargetsSecurityAndErrors(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	agent := agentTabCaller("agent-1")

	// 1. Settings: absent baseline -> restore turns off and clears notice.
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(true), ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemorySettingsResponse{})
	settingsNoticeID := memory.NoticeID(memory.SettingsNoticeTarget())
	restoreID := f.nextChange()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: settingsNoticeID, ChangeId: restoreID,
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), settingsNoticeID))
	// Idempotent retry after notice cleared succeeds cleanly.
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: settingsNoticeID, ChangeId: restoreID,
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	stateResp := &leapmuxv1.GetMemoryStateResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, stateResp)
	assert.False(t, stateResp.GetState().GetEnabled())

	// Enable memory for subsequent tests.
	f.enable()

	// 2. LaunchDefaults: absent baseline -> restore returns all Smart; net-zero X->Y->X revert also clears notice.
	f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: f.nextChange(),
		Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS}},
	}, &leapmuxv1.SetLaunchDefaultsResponse{})
	f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: f.nextChange(),
		Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART}},
	}, &leapmuxv1.SetLaunchDefaultsResponse{})
	ldNoticeID := memory.NoticeID(memory.LaunchDefaultsNoticeTarget())
	require.NotNil(t, f.findNotice(direct(), ldNoticeID), "net-zero agent revert keeps notice live")
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: ldNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), ldNoticeID), "user restore of net-zero notice clears notice cleanly")

	// 3. Instructions: empty baseline -> cleared; reused deleted object cutoff.
	instr1 := &leapmuxv1.SetMemoryInstructionsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Old.", ChangeId: f.nextChange(),
	}, instr1)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), ExpectedChangeId: instr1.GetInstructions().GetChangeId(), Text: "", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	instrA1 := &leapmuxv1.SetMemoryInstructionsResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Agent V1.", ChangeId: f.nextChange(),
	}, instrA1)
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), ExpectedChangeId: instrA1.GetInstructions().GetChangeId(), Text: "Agent V2.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	instrNoticeID := memory.NoticeID(memory.InstructionsNoticeTarget(onUser()))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: instrNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), instrNoticeID))
	assert.Empty(t, f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetInstructions())

	// 4. Untouched CREATED notice returns FailedPrecondition; unknown notice_id returns NotFound.
	f.apply(agent, addEntry("new-u", onUser(), "Only one version."))
	newUNoticeID := memory.NoticeID(memory.EntryNoticeTarget("new-u"))
	assert.Equal(t, codeFailedPrecondition, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: newUNoticeID, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)
	assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: "e-doesnotexist", ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)

	// 5. Snoozed notice + agent RestoreMemoryNoticeTarget wakes notice (clears snoozed_until) and updates notice.
	f.apply(direct(), addEntry("conf", onRepository(testRepositoryKey), "Base."))
	f.apply(agent, appendText("conf", "Edit 1."))
	confNoticeID := memory.NoticeID(memory.EntryNoticeTarget("conf"))
	confNotice := f.findNotice(direct(), confNoticeID)
	require.NotNil(t, confNotice)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: confNoticeID, ExpectedChangeId: confNotice.GetChangeId(),
		Action:   &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(f.hub.Now.Add(time.Hour))}},
		ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: confNoticeID, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	afterAgentRestore := f.findNotice(direct(), confNoticeID)
	require.NotNil(t, afterAgentRestore)
	assert.Nil(t, afterAgentRestore.GetNotice().GetSnoozedUntil(), "agent restore wakes snoozed notice")
	assert.Equal(t, "Base.", f.get("conf").GetEntry().GetText())

	// 6. Agent cross-workspace restore is refused with PermissionDenied.
	f.agent("agent-ws2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws2", Title: "WS2"})
	f.apply(direct(), addEntry("ws2-e", onWorkspace("ws2"), "WS2 base."))
	f.apply(agentTabCaller("agent-ws2"), appendText("ws2-e", "WS2 edit."))
	ws2NoticeID := memory.NoticeID(memory.EntryNoticeTarget("ws2-e"))
	assert.Equal(t, codePermissionDenied, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: ws2NoticeID, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)

	// 7. Entry restore to an archived workspace fails checkTarget/checkRoom.
	f.apply(direct(), addEntry("ws1-e", onWorkspace("ws1"), "WS1 base."))
	f.apply(agent, deleteEntry("ws1-e"))
	ws1NoticeID := memory.NoticeID(memory.EntryNoticeTarget("ws1-e"))
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = 'agent-1'")
	require.NoError(t, err)
	assert.Equal(t, codeFailedPrecondition, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: ws1NoticeID, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)
	_, err = f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 0 WHERE id = 'agent-1'")
	require.NoError(t, err)

	// 8. Snoozed Role notice restore via RestoreMemoryNoticeTarget (CAS against notice.ChangeID, distinct from role.ChangeID)
	//    and Deleted Role restore via RestoreMemoryNoticeTarget (restoring role + deleted entries).
	roleNTCreate := &leapmuxv1.SaveMemoryRoleResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "role-nt", Role: &leapmuxv1.MemoryRole{Name: "RoleNT", Instructions: "Orig."}, ChangeId: f.nextChange(),
	}, roleNTCreate)
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "role-nt", ExpectedChangeId: roleNTCreate.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "RoleNT", Instructions: "Agent edit."}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SaveMemoryRoleResponse{})
	roleNTNoticeID := memory.NoticeID(memory.RoleNoticeTarget("role-nt"))
	roleNTNotice := f.findNotice(direct(), roleNTNoticeID)
	require.NotNil(t, roleNTNotice)
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: roleNTNoticeID, ExpectedChangeId: roleNTNotice.GetChangeId(),
		Action:   &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(f.hub.Now.Add(time.Hour))}},
		ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	snoozedRoleNotice := f.findNotice(direct(), roleNTNoticeID)
	require.NotNil(t, snoozedRoleNotice)
	require.NotEqual(t, snoozedRoleNotice.GetChangeId(), snoozedRoleNotice.GetPresentRole().GetChangeId())
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: roleNTNoticeID, ExpectedChangeId: snoozedRoleNotice.GetChangeId(), Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), roleNTNoticeID))
	assert.Equal(t, "Orig.", f.stored("role-nt").Object.GetMemoryRole().GetInstructions())

	// Deleted Role restore via RestoreMemoryNoticeTarget restores role + entries.
	f.apply(direct(), addEntry("rnt-e1", onRole("role-nt"), "Role entry."))
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
		RoleId: "role-nt", ChangeId: f.nextChange(),
	}, &leapmuxv1.DeleteMemoryRoleResponse{})
	delRoleNTResp := &leapmuxv1.RestoreMemoryNoticeTargetResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: roleNTNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, delRoleNTResp)
	assert.EqualValues(t, 1, delRoleNTResp.GetRestoredEntries())
	assert.False(t, f.stored("role-nt").Object.GetDeleted())
	assert.False(t, f.get("rnt-e1").GetDeleted())

	// 9. Net-zero X -> Y -> X reverts for Settings, Instructions, and Role clear notice cleanly.
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(false), ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemorySettingsResponse{})
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(true), ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemorySettingsResponse{})
	require.NotNil(t, f.findNotice(direct(), settingsNoticeID))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: settingsNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), settingsNoticeID), "net-zero Settings restore clears notice")

	nzInstr := &leapmuxv1.SetMemoryInstructionsResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Temp.", ChangeId: f.nextChange(),
	}, nzInstr)
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), ExpectedChangeId: nzInstr.GetInstructions().GetChangeId(), Text: "", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	require.NotNil(t, f.findNotice(direct(), instrNoticeID))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: instrNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), instrNoticeID), "net-zero Instructions restore clears notice")

	roleNTBeforeNZ := f.stored("role-nt").ChangeID
	nzRoleResp := &leapmuxv1.SaveMemoryRoleResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "role-nt", ExpectedChangeId: roleNTBeforeNZ, Role: &leapmuxv1.MemoryRole{Name: "RoleNT", Instructions: "Temp."}, ChangeId: f.nextChange(),
	}, nzRoleResp)
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "role-nt", ExpectedChangeId: nzRoleResp.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "RoleNT", Instructions: "Orig."}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SaveMemoryRoleResponse{})
	require.NotNil(t, f.findNotice(direct(), roleNTNoticeID))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: roleNTNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.Nil(t, f.findNotice(direct(), roleNTNoticeID), "net-zero Role restore clears notice")

	// 10. Entry: deleted entry restore to live, and deleted-baseline entry re-delete.
	f.apply(direct(), addEntry("del-e", onUser(), "User fact."))
	f.apply(agent, deleteEntry("del-e"))
	delENoticeID := memory.NoticeID(memory.EntryNoticeTarget("del-e"))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: delENoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.False(t, f.get("del-e").GetDeleted())
	assert.Nil(t, f.findNotice(direct(), delENoticeID))

	// User deletes entry, agent restores it (baseline is deleted), user restores notice v1 -> re-deleted.
	liveDelVer := f.get("del-e").GetChangeId()
	f.apply(direct(), deleteEntry("del-e"))
	f.apply(agent, &leapmuxv1.MemoryEntryChange{
		EntryId: "del-e",
		Change:  &leapmuxv1.MemoryEntryChange_RestoreChangeId{RestoreChangeId: liveDelVer},
	})
	assert.False(t, f.get("del-e").GetDeleted())
	require.NotNil(t, f.findNotice(direct(), delENoticeID))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: delENoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
	assert.True(t, f.get("del-e").GetDeleted(), "deleted-baseline entry restore re-deletes the entry")
	assert.Nil(t, f.findNotice(direct(), delENoticeID))

	// 11. Agent RestoreMemoryNoticeTarget on snoozed Settings, LaunchDefaults, and Instructions wakes snooze.
	snoozeAndAgentRestore := func(noticeID string) {
		t.Helper()
		n := f.findNotice(direct(), noticeID)
		require.NotNil(t, n, noticeID)
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: noticeID, ExpectedChangeId: n.GetChangeId(),
			Action:   &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: timestamppb.New(f.hub.Now.Add(time.Hour))}},
			ChangeId: f.nextChange(),
		}, &leapmuxv1.SetMemoryNoticeResponse{})
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
			NoticeId: noticeID, Version: 1, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
		after := f.findNotice(direct(), noticeID)
		require.NotNil(t, after, "agent restore keeps notice live for %s", noticeID)
		assert.Nil(t, after.GetNotice().GetSnoozedUntil(), "agent restore clears snoozed_until for %s", noticeID)
	}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(false), ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemorySettingsResponse{})
	snoozeAndAgentRestore(settingsNoticeID)
	f.enable()

	f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: f.nextChange(),
		Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS}},
	}, &leapmuxv1.SetLaunchDefaultsResponse{})
	snoozeAndAgentRestore(ldNoticeID)

	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Snoozed instr.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	snoozeAndAgentRestore(instrNoticeID)

	// 12. Agent cross-repository Entry restore and cross-level Instructions restore return PermissionDenied.
	otherRepo := "git.example.com/acme/other-repo"
	f.apply(direct(), addEntry("other-repo-e", onRepository(otherRepo), "Other repo base."))
	otherRepoBaseline := f.get("other-repo-e").GetChangeId()
	f.apply(direct(), appendText("other-repo-e", "Other repo edit."))
	// Create a notice on other-repo-e directly so an agent in testRepositoryKey attempts cross-repo restore.
	otherRepoNoticeID := memory.NoticeID(memory.EntryNoticeTarget("other-repo-e"))
	f.change(t, "other-repo-notice", &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + memory.NoticeObjectID(otherRepoNoticeID),
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: &leapmuxv1.MemoryNotice{
			Target:           memory.EntryNoticeTarget("other-repo-e"),
			Kind:             leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED,
			BaselineChangeId: otherRepoBaseline,
			EntryLevel:       onRepository(otherRepo),
			ChangedAt:        timestamppb.New(f.hub.Now),
		}},
	})
	assert.Equal(t, codePermissionDenied, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: otherRepoNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)

	f.call(agentTabCaller("agent-ws2"), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onWorkspace("ws2"), Text: "WS2 instr.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	ws2InstrNoticeID := memory.NoticeID(memory.InstructionsNoticeTarget(onWorkspace("ws2")))
	assert.Equal(t, codePermissionDenied, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
		NoticeId: ws2InstrNoticeID, Version: 1, ChangeId: f.nextChange(),
	}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)
}

func TestMemoryNotices_SharedMemoryOffGuards(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	agent := agentTabCaller("agent-1")

	// Create notices for all 5 targets, plus 105 versions on a role to verify default 20 and max 100 caps.
	pagedResp := &leapmuxv1.SaveMemoryRoleResponse{}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "paged", Role: &leapmuxv1.MemoryRole{Name: "Paged", Instructions: "v0"}, ChangeId: f.nextChange(),
	}, pagedResp)
	for i := 1; i <= 105; i++ {
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "paged", ExpectedChangeId: pagedResp.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "Paged", Instructions: fmt.Sprintf("v%d", i)}, ChangeId: f.nextChange(),
		}, pagedResp)
	}
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Secret user instructions.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: f.nextChange(), Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS}},
	}, &leapmuxv1.SetLaunchDefaultsResponse{})
	f.apply(agent, addEntry("u1", onUser(), "User entry."))

	// Turn Shared Memory Off (as agent so Settings notice also exists).
	f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
		Enabled: new(false), ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemorySettingsResponse{})

	roleNoticeID := memory.NoticeID(memory.RoleNoticeTarget("paged"))
	instrNoticeID := memory.NoticeID(memory.InstructionsNoticeTarget(onUser()))
	entryNoticeID := memory.NoticeID(memory.EntryNoticeTarget("u1"))
	settingsNoticeID := memory.NoticeID(memory.SettingsNoticeTarget())
	ldNoticeID := memory.NoticeID(memory.LaunchDefaultsNoticeTarget())

	// User sees all 5 notices.
	assert.Len(t, f.notices(direct()), 5)

	// Agent ListMemoryNotices omits Entry and Instructions, keeps Role, Settings, LaunchDefaults.
	agentNoticeIDs := make([]string, 0)
	for _, n := range f.notices(agent) {
		agentNoticeIDs = append(agentNoticeIDs, n.GetNoticeId())
	}
	assert.ElementsMatch(t, []string{roleNoticeID, settingsNoticeID, ldNoticeID}, agentNoticeIDs)

	// Agent GetMemoryNotice / ListMemoryNoticeVersions / RestoreMemoryNoticeTarget return ErrOff on Entry & Instructions.
	offErr := testError{code: codeFailedPrecondition, message: memory.ErrOff.Text}
	for _, nid := range []string{entryNoticeID, instrNoticeID} {
		assert.Equal(t, offErr, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, &leapmuxv1.GetMemoryNoticeRequest{NoticeId: nid}, &leapmuxv1.GetMemoryNoticeResponse{}), nid)
		assert.Equal(t, offErr, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{NoticeId: nid}, &leapmuxv1.ListMemoryNoticeVersionsResponse{}), nid)
		assert.Equal(t, offErr, f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{NoticeId: nid, ChangeId: f.nextChange()}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}), nid)
	}

	// Pagination on ListMemoryNoticeVersions: GetMemoryNotice returns newest 19 + v1 = 20, ListMemoryNoticeVersions enforces default 20 and max 100 caps.
	detail := f.getNotice(direct(), roleNoticeID)
	assert.Len(t, detail.GetEarlierVersions(), 20)
	assert.EqualValues(t, 105, detail.GetNotice().GetEarlierVersions())
	assert.EqualValues(t, 105, detail.GetEarlierVersions()[0].GetNumber())
	assert.EqualValues(t, 1, detail.GetEarlierVersions()[len(detail.GetEarlierVersions())-1].GetNumber())

	pageMax := &leapmuxv1.ListMemoryNoticeVersionsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{
		NoticeId: roleNoticeID, PageSize: 200,
	}, pageMax)
	assert.Len(t, pageMax.GetVersions(), 100, "page_size > 100 clamps to max 100")
	assert.True(t, pageMax.GetHasMore())

	pageTail := &leapmuxv1.ListMemoryNoticeVersionsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{
		NoticeId: roleNoticeID, BeforeVersion: pageMax.GetVersions()[len(pageMax.GetVersions())-1].GetNumber(), PageSize: 200,
	}, pageTail)
	assert.Len(t, pageTail.GetVersions(), 5)
	assert.False(t, pageTail.GetHasMore())

	page1 := &leapmuxv1.ListMemoryNoticeVersionsResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{
		NoticeId: roleNoticeID,
	}, page1)
	assert.Len(t, page1.GetVersions(), 20, "default page size is 20")
	assert.True(t, page1.GetHasMore())

	assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{
		NoticeId: "r-nonexistent",
	}, &leapmuxv1.ListMemoryNoticeVersionsResponse{}).code)

	// Agent SetMemoryInstructions with empty expected_change_id against existing instructions returns Aborted without leaking or overwriting.
	got := f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "Overwrite attempt.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	assert.Equal(t, codeAborted, got.code)
	assert.Equal(t, "Secret user instructions.", f.list(direct(), &leapmuxv1.ListMemoryRequest{}).GetInstructions()[0].GetInstructions().GetText())
}

func TestMemoryNotices_CrossLevelAgentRefused(t *testing.T) {
	t.Parallel()
	f := newMemoryFixture(t)
	f.enable()
	foreignRepo := initRepo(t)
	run(t, foreignRepo, "git", "remote", "add", "origin", "https://git.example.com/acme/other.git")
	agent := agentTabCaller("agent-1")

	for name, lvl := range map[string]*leapmuxv1.MemoryLevel{
		"other workspace":  onWorkspace("ws-other"),
		"other repository": onRepository("git.example.com/acme/other-repo"),
		"foreign path":     onPath(foreignRepo),
	} {
		got := f.callAs(t, agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
			Level: lvl, Text: "Cross-level.", ChangeId: f.nextChange(),
		}, &leapmuxv1.SetMemoryInstructionsResponse{})
		assert.Equal(t, codePermissionDenied, got.code, name)
	}

	// Own workspace when WithoutWorkspaceMemory is true.
	f.agent("agent-no-ws", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", WithoutWorkspaceMemory: true})
	got := f.callAs(t, agentTabCaller("agent-no-ws"), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onWorkspace(""), Text: "No workspace memory.", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})
	assert.Equal(t, codePermissionDenied, got.code, "WithoutWorkspaceMemory")
}

func TestMemoryNotices_OfflineAndMultiWorkerAndWorkspaceCleanup(t *testing.T) {
	t.Parallel()

	t.Run("offline addsOnly succeeds and offline mutations refuse", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		agent := agentTabCaller("agent-1")
		f.offline.Store(true)

		res := f.apply(agent, addEntry("off-u", onUser(), "Offline fact."))
		require.Equal(t, memorySaved, res[0].GetOutcome())
		assert.True(t, res[0].GetEntry().GetWaiting())
		nid := memory.NoticeID(memory.EntryNoticeTarget("off-u"))
		detail := f.getNotice(direct(), nid)
		assert.Equal(t, nid, detail.GetNotice().GetNoticeId())
		assert.Equal(t, "Offline fact.", detail.GetNotice().GetPresentEntry().GetEntry().GetText())

		// Offline Dismiss and Restore return Unavailable.
		assert.Equal(t, int32(codes.Unavailable), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: nid, Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SetMemoryNoticeResponse{}).code)
		assert.Equal(t, int32(codes.Unavailable), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
			NoticeId: nid, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{}).code)
	})

	t.Run("multi-worker sync, workspace cleanup, crashed role delete grace window, and import others count", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		other := f.otherMachine(t, "worker-2")
		f.enable()
		agent := agentTabCaller("agent-1")

		// Multi-worker sync: agent creates notice on worker-1, worker-2 sees it and dismisses it, worker-1 clears it on refresh.
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "synced-role", Role: &leapmuxv1.MemoryRole{Name: "Synced"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		syncedNoticeID := memory.NoticeID(memory.RoleNoticeTarget("synced-role"))
		syncedNoticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(syncedNoticeID)
		other.Refresh(t.Context())
		otherView, err := other.View(t.Context())
		require.NoError(t, err)
		_, ok := otherView.Object(syncedNoticeObjID)
		assert.True(t, ok, "worker-2 receives notice")

		_, err = other.Change(t.Context(), "other-dismiss-synced", func(_ accountstore.View) ([]*leapmuxv1.StoredObject, error) {
			return []*leapmuxv1.StoredObject{{
				ObjectId:  syncedNoticeObjID,
				Deleted:   true,
				ChangedBy: changedByUser(),
			}}, nil
		})
		require.NoError(t, err)
		f.svc.AccountStore.Refresh(t.Context())
		assert.Nil(t, f.findNotice(direct(), syncedNoticeID), "worker-1 clears notice dismissed on worker-2")

		// Delete workspace with active entry + instructions notices (including a forgotten >30d entry notice via entry_level).
		f.hub.CreateWorkspace("ws1")
		f.apply(direct(), addEntry("ws-e1", onWorkspace("ws1"), "WS1 entry."))
		f.apply(agent, appendText("ws-e1", "Agent edit."))
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
			Level: onWorkspace("ws1"), Text: "WS1 instr.", ChangeId: f.nextChange(),
		}, &leapmuxv1.SetMemoryInstructionsResponse{})
		// Synthetic orphaned notice for a forgotten >30d workspace entry whose EntryLevel is ws1.
		f.change(t, "orphan-ws-notice", &leapmuxv1.StoredObject{
			ObjectId:  seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget("forgotten-ws-entry"))),
			ChangedBy: changedByUser(),
			Body: &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: &leapmuxv1.MemoryNotice{
				Target:     memory.EntryNoticeTarget("forgotten-ws-entry"),
				Kind:       leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED,
				EntryLevel: onWorkspace("ws1"),
				ChangedAt:  timestamppb.New(f.hub.Now),
			}},
		})
		f.hub.DeleteWorkspace("ws1")
		view, err := f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		dels := accountKinds{}.DeletionsFor(t.Context(), view, []string{"ws1"})
		delIDs := make([]string, len(dels))
		for i, d := range dels {
			delIDs[i] = d.GetObjectId()
		}
		assert.Contains(t, delIDs, seal.MemoryObjectPrefix+memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget("ws-e1"))))
		assert.Contains(t, delIDs, seal.MemoryObjectPrefix+memory.NoticeObjectID(memory.NoticeID(memory.InstructionsNoticeTarget(onWorkspace("ws1")))))
		assert.Contains(t, delIDs, seal.MemoryObjectPrefix+memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget("forgotten-ws-entry"))))

		// Crashed multi-batch DeleteRole: 5-minute grace window protects live entries and orphan entry notices until >5m pass;
		// live DELETED role notice protects its per-entry notices even past 5 minutes.
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "crashed", Role: &leapmuxv1.MemoryRole{Name: "Crashed"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.apply(direct(), addEntry("crashed-e", onRole("crashed"), "Stranded."))
		_, err = f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET role_id = 'crashed' WHERE id = 'agent-1'")
		require.NoError(t, err)
		f.apply(agent, appendText("crashed-e", "Agent note."))
		crashedEntryNoticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget("crashed-e")))
		crashedRoleNoticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.RoleNoticeTarget("crashed")))

		// Simulate Batch 1 deleting the role with a live DELETED Role notice, leaving crashed-e and its entry notice stranded.
		f.change(t, "crash-del-role", &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "crashed", ChangedBy: changedByUser(), Deleted: true,
			Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: "Crashed"}},
		}, &leapmuxv1.StoredObject{
			ObjectId: crashedRoleNoticeObjID, ChangedBy: changedByUser(),
			Body: &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: &leapmuxv1.MemoryNotice{
				Target:          memory.RoleNoticeTarget("crashed"),
				Kind:            leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED,
				DeletedEntryIds: []string{"crashed-e"},
				ChangedAt:       timestamppb.New(f.hub.Now),
			}},
		})
		view, err = f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		delsDuringGrace := accountKinds{}.DeletionsFor(t.Context(), view, nil)
		for _, d := range delsDuringGrace {
			assert.NotEqual(t, seal.MemoryObjectPrefix+"crashed-e", d.GetObjectId(), "must not delete stranded role entry within 5-minute grace window")
			assert.NotEqual(t, crashedEntryNoticeObjID, d.GetObjectId(), "must not delete entry notice within 5-minute grace window")
		}
		assert.False(t, f.get("crashed-e").GetDeleted(), "must not delete stranded role entry within 5-minute grace window")

		// Past 5 minutes: stranded entry is cleaned up, while entry notice stays protected by the live DELETED role notice.
		f.hub.Now = f.hub.Now.Add(6 * time.Minute)
		f.svc.AccountStore.Refresh(t.Context())
		assert.True(t, f.get("crashed-e").GetDeleted(), "account store sync must clean up stranded role entry after 5-minute grace window")
		view, err = f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		entryNoticeV, entryNoticeExists := view.Object(crashedEntryNoticeObjID)
		assert.True(t, entryNoticeExists && !entryNoticeV.Object.GetDeleted(), "live DELETED role notice protects per-entry notices even past 5 minutes")

		// Once the DELETED role notice is removed, the orphaned per-entry notice is cleaned up past the 5-minute grace window.
		f.change(t, "drop-crashed-role-notice", &leapmuxv1.StoredObject{
			ObjectId: crashedRoleNoticeObjID, ChangedBy: changedByUser(), Deleted: true,
		})
		f.svc.AccountStore.Refresh(t.Context())
		view, err = f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		entryNoticeV, entryNoticeExists = view.Object(crashedEntryNoticeObjID)
		assert.True(t, !entryNoticeExists || entryNoticeV.Object.GetDeleted(), "orphan entry notice is deleted once DELETED role notice is gone past 5m")

		// >30-day forgotten deleted Role: DeletionsFor cleans up stranded entries and orphan entry notices immediately on sync.
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "forgotten-role", Role: &leapmuxv1.MemoryRole{Name: "Forgotten"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "forgotten-role", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		f.hub.Now = f.hub.Now.Add(31 * 24 * time.Hour)
		f.svc.AccountStore.Refresh(t.Context())
		view, err = f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		require.True(t, view.IsDeleted(seal.MemoryObjectPrefix+"forgotten-role"))
		_, roleStillStored := view.Object(seal.MemoryObjectPrefix + "forgotten-role")
		require.False(t, roleStillStored, "role aged out past 30 days should be forgotten")
		// Seed a stranded entry + orphan entry notice pointing at the forgotten deleted role; Store.write advances and cleans them up immediately (no 5-minute wait).
		forgottenEntryNoticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeID(memory.EntryNoticeTarget("forgotten-re")))
		f.change(t, "seed-forgotten-orphans", &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "forgotten-re", ChangedBy: changedByUser(),
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{
				Title: "Orphan", Text: "Stranded.", Level: onRole("forgotten-role"),
			}},
		}, &leapmuxv1.StoredObject{
			ObjectId: forgottenEntryNoticeObjID, ChangedBy: changedByUser(),
			Body: &leapmuxv1.StoredObject_MemoryNotice{MemoryNotice: &leapmuxv1.MemoryNotice{
				Target:     memory.EntryNoticeTarget("forgotten-re"),
				Kind:       leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_CHANGED,
				EntryLevel: onRole("forgotten-role"),
				ChangedAt:  timestamppb.New(f.hub.Now),
			}},
		})
		assert.True(t, f.get("forgotten-re").GetDeleted(), "forgotten deleted role cleans up stranded entry immediately")
		view, err = f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		forgottenNoticeV, forgottenNoticeExists := view.Object(forgottenEntryNoticeObjID)
		assert.True(t, !forgottenNoticeExists || forgottenNoticeV.Object.GetDeleted(), "forgotten deleted role cleans up orphan entry notice immediately")

		// ImportMemories clearing notices excludes cleared notices from resp.Others.
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "imp-role", Role: &leapmuxv1.MemoryRole{Name: "ImpRole", Instructions: "Old agent instructions."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		expResp := &leapmuxv1.ExportMemoryResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{}, expResp)
		updatedExport := strings.Replace(expResp.GetMarkdown(), "Old agent instructions.", "Imported user instructions.", 1)
		require.NotEqual(t, expResp.GetMarkdown(), updatedExport)
		impResp := &leapmuxv1.ImportMemoriesResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure,
			importRequest(f.nextChange(), exportOrigin(updatedExport), selectAll(updatedExport)...), impResp)
		assert.Nil(t, f.findNotice(direct(), memory.NoticeID(memory.RoleNoticeTarget("imp-role"))), "import clears notices for imported roles")
		assert.EqualValues(t, 1, impResp.GetOthers(), "only the modified role counts in Others, not the cleared notice")
	})
}

func TestMemoryNotices_ReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("single-edit Role and Launch Defaults summaries use NetDifferences", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		agent := agentTabCaller("agent-1")

		saveRev := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "rev", Role: &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Old."}, ChangeId: f.nextChange(),
		}, saveRev)
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "rev", ExpectedChangeId: saveRev.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "New."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		roleNotice := f.findNotice(direct(), memory.NoticeID(memory.RoleNoticeTarget("rev")))
		require.NotNil(t, roleNotice)
		assert.Contains(t, roleNotice.GetSummary(), "Instructions")

		f.call(agent, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
			Defaults: &leapmuxv1.LaunchDefaults{
				OpenedByAgents: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
			},
			ChangeId: f.nextChange(),
		}, &leapmuxv1.SetLaunchDefaultsResponse{})
		ldNotice := f.findNotice(direct(), memory.NoticeID(memory.LaunchDefaultsNoticeTarget()))
		require.NotNil(t, ldNotice)
		assert.Contains(t, ldNotice.GetSummary(), "Agents that an agent opens")
	})

	t.Run("Get and ListVersions reject suppressed deleted-role entry notices", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		agent := agentTabCaller("agent-1")

		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "sup-role", Role: &leapmuxv1.MemoryRole{Name: "Temp", Instructions: "Check."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.agent("sup-agent", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", RoleID: "sup-role"})
		f.apply(agentTabCaller("sup-agent"), addEntry("sup-e1", onRole("sup-role"), "Role entry."))
		entryNID := memory.NoticeID(memory.EntryNoticeTarget("sup-e1"))
		require.NotNil(t, f.findNotice(direct(), entryNID))

		// Agent deletes the role -> entry notice is suppressed from List, Get, and ListVersions.
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "sup-role", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		assert.Nil(t, f.findNotice(direct(), entryNID))
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, &leapmuxv1.GetMemoryNoticeRequest{
			NoticeId: entryNID,
		}, &leapmuxv1.GetMemoryNoticeResponse{}).code)
		assert.Equal(t, codeNotFound, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, &leapmuxv1.ListMemoryNoticeVersionsRequest{
			NoticeId: entryNID,
		}, &leapmuxv1.ListMemoryNoticeVersionsResponse{}).code)
	})

	t.Run("SetMemoryNotice snooze returns new change_id and empty change_id on no-op", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		agent := agentTabCaller("agent-1")
		f.apply(agent, addEntry("sn1", onUser(), "Fact."))
		nid := memory.NoticeID(memory.EntryNoticeTarget("sn1"))
		until := timestamppb.New(f.hub.Now.Add(time.Hour))

		resp1 := &leapmuxv1.SetMemoryNoticeResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: nid, Action: &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: until}}, ChangeId: f.nextChange(),
		}, resp1)
		assert.NotEmpty(t, resp1.GetChangeId())

		// No-op snooze with identical deadline returns empty ChangeId.
		resp2 := &leapmuxv1.SetMemoryNoticeResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: nid, ExpectedChangeId: resp1.GetChangeId(), Action: &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: until}}, ChangeId: f.nextChange(),
		}, resp2)
		assert.Empty(t, resp2.GetChangeId())
	})

	t.Run("RestoreMemoryRole rejects live role without version/baseline, rejects out-of-window restore_change_id, and populates deleted Entries", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		agent := agentTabCaller("agent-1")

		save1 := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "r-win", Role: &leapmuxv1.MemoryRole{Name: "Win", Instructions: "V1."}, ChangeId: f.nextChange(),
		}, save1)
		preBaselineChangeID := save1.GetRole().GetChangeId()
		save2 := &leapmuxv1.SaveMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "r-win", ExpectedChangeId: preBaselineChangeID, Role: &leapmuxv1.MemoryRole{Name: "Win", Instructions: "V2."}, ChangeId: f.nextChange(),
		}, save2)

		// Live role with no notice and no version/restore_change_id must not silently select the current revision.
		got := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "r-win", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		assert.Equal(t, int32(codes.FailedPrecondition), got.code)

		// Agent edits V2 -> V3: notice baseline is V2, so preBaselineChangeID (V1) is outside EarlierVersions.
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "r-win", ExpectedChangeId: save2.GetRole().GetChangeId(), Role: &leapmuxv1.MemoryRole{Name: "Win", Instructions: "V3."}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		nid := memory.NoticeID(memory.RoleNoticeTarget("r-win"))
		gotOutOfWindow := f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
			NoticeId: nid, RestoreChangeId: preBaselineChangeID, ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryNoticeTargetResponse{})
		assert.Equal(t, codeNotFound, gotOutOfWindow.code, "RestoreMemoryNoticeTarget must restrict role restore_change_id to EarlierVersions")

		// Restoring a role to a deleted baseline populates Role.Entries on the response.
		f.apply(direct(), addEntry("r-win-e1", onRole("r-win"), "Fact 1."), addEntry("r-win-e2", onRole("r-win"), "Fact 2."))
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "r-win", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		deletedChangeID := f.stored("r-win").ChangeID
		// Agent restores the deleted role, then user restores back to the deleted baseline.
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "r-win", ChangeId: f.nextChange(),
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		resToDeleted := &leapmuxv1.RestoreMemoryRoleResponse{}
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "r-win", RestoreChangeId: deletedChangeID, ChangeId: f.nextChange(),
		}, resToDeleted)
		assert.True(t, resToDeleted.GetRole().GetDeleted())
		assert.EqualValues(t, 2, resToDeleted.GetRole().GetEntries())
	})

	t.Run("cross-target change_id reuse is rejected", func(t *testing.T) {
		t.Parallel()
		f := newMemoryFixture(t)
		f.enable()
		reused := "reused-change-id-1"
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
			Level: onUser(), Text: "User rule.", ChangeId: reused,
		}, &leapmuxv1.SetMemoryInstructionsResponse{})

		// Reusing the same change_id for a different target must fail (not silently return the wrong object).
		assert.Equal(t, int32(codes.InvalidArgument), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, &leapmuxv1.SetMemorySettingsRequest{
			Enabled: new(false), ChangeId: reused,
		}, &leapmuxv1.SetMemorySettingsResponse{}).code)
		assert.Equal(t, int32(codes.InvalidArgument), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "other-role", Role: &leapmuxv1.MemoryRole{Name: "Other"}, ChangeId: reused,
		}, &leapmuxv1.SaveMemoryRoleResponse{}).code)
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "other-role", Role: &leapmuxv1.MemoryRole{Name: "Other"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "other-role-2", Role: &leapmuxv1.MemoryRole{Name: "Other 2"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		reusedDel := "reused-del-change-id"
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "other-role", ChangeId: reusedDel,
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		assert.Equal(t, int32(codes.InvalidArgument), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "other-role-2", ChangeId: reusedDel,
		}, &leapmuxv1.DeleteMemoryRoleResponse{}).code)
		assert.False(t, f.stored("other-role-2").Object.GetDeleted(), "rejected cross-target DeleteMemoryRole must not delete the second role")

		// Cross-target change_id reuse on SetMemoryNotice (role dismiss) must reject without dismissing the second notice.
		agent := agentTabCaller("agent-1")
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "role-a", Role: &leapmuxv1.MemoryRole{Name: "Role A"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		f.call(agent, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
			RoleId: "role-b", Role: &leapmuxv1.MemoryRole{Name: "Role B"}, ChangeId: f.nextChange(),
		}, &leapmuxv1.SaveMemoryRoleResponse{})
		nidA := memory.NoticeID(memory.RoleNoticeTarget("role-a"))
		nidB := memory.NoticeID(memory.RoleNoticeTarget("role-b"))
		reusedDismiss := "reused-dismiss-change-id"
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: nidA, Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: reusedDismiss,
		}, &leapmuxv1.SetMemoryNoticeResponse{})
		assert.Equal(t, int32(codes.InvalidArgument), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId: nidB, Action: &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}}, ChangeId: reusedDismiss,
		}, &leapmuxv1.SetMemoryNoticeResponse{}).code)
		assert.NotNil(t, f.findNotice(direct(), nidB), "rejected cross-target role notice dismiss must not dismiss the second notice")

		// Cross-target change_id reuse on RestoreMemoryRole must reject without restoring the second deleted role.
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "role-a", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: "role-b", ChangeId: f.nextChange(),
		}, &leapmuxv1.DeleteMemoryRoleResponse{})
		reusedRestore := "reused-restore-change-id"
		f.call(direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "role-a", ChangeId: reusedRestore,
		}, &leapmuxv1.RestoreMemoryRoleResponse{})
		assert.Equal(t, int32(codes.InvalidArgument), f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId: "role-b", ChangeId: reusedRestore,
		}, &leapmuxv1.RestoreMemoryRoleResponse{}).code)
		assert.True(t, f.stored("role-b").Object.GetDeleted(), "rejected cross-target RestoreMemoryRole must not restore the second role")
	})

	t.Run("RunningReaders is populated on notice PresentEntry", func(t *testing.T) {
		t.Parallel()
		f := newDeliveryFixture(t, agent.MemorySupport{StartText: agent.MemoryStartNative})
		f.enable()
		f.apply(direct(), addEntry("read-e", onUser(), "Read by running agent."))
		f.sendFirst("hello")
		f.apply(agentTabCaller("agent-1"), &leapmuxv1.MemoryEntryChange{
			EntryId: "read-e",
			Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: &leapmuxv1.MemoryTextEdit{
				Text: &leapmuxv1.MemoryTextEdit_Append{Append: "Changed by agent."},
			}},
		})
		nid := memory.NoticeID(memory.EntryNoticeTarget("read-e"))
		detail := f.getNotice(direct(), nid)
		assert.EqualValues(t, 1, detail.GetNotice().GetPresentEntry().GetRunningReaders())
	})
}
