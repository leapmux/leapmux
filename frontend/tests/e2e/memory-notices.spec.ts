/**
 * Unified post-change review & restore model for Roles, Instructions, Memory Settings, Launch Defaults, and high-impact Entries:
 * - Preferences -> Memory omits Smart/Bypass mode controls
 * - Agent writes apply immediately (even while Shared Memory is Off for Roles, Instructions, Settings, Launch Defaults)
 * - Needs Attention cards support Review…, Snooze, Delete (CREATED), 1-click Restore (1 version), Restore… (>1 versions),
 *   Deleted Role restoring both the Role and all its deleted entries, and Dismiss
 * - Exercises new CLI leaves (`memory notices`, `memory dismiss`, `memory revert`, `role restore`)
 */

import type { Locator, Page } from '@playwright/test'
import { realpathSync } from 'node:fs'
import { expect } from '@playwright/test'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import {
  addMemoryEntryViaAPI,
  addMemoryRoleViaAPI,
  readMemoryViaAPI,
  resetMemoryViaAPI,
  roleLevel,
  setLaunchDefaultsViaAPI,
  setMemoryViaAPI,
} from './helpers/memory'
import { bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { clickRowMenuItem, needsAttentionRows, openAppAs, openPreferencesDialog, openWorkspace, sidebarSectionHeader, tabById } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

async function openMemoryLevel(page: Page, levelName: string): Promise<Locator> {
  const item = page.getByTestId('sidebar-open-memory').filter({ visible: true })
  await clickRowMenuItem(null, sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-menu-workspaces_in_progress'), item)
  const dialog = page.getByTestId('memory-tab')
  await expect(dialog).toBeVisible()
  const row = dialog.getByTestId('memory-levels').getByRole('button', { name: levelName })
  await row.click()
  await expect(row).toHaveAttribute('aria-current', 'true')
  return dialog
}

test('applies agent changes immediately, reviews and restores notices in Needs Attention, and restores deleted roles with entries', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const dir = createTestDirectory('mem-notices-')
  const repo = realpathSync(createGitRepo(dir, 'notices-repo'))

  await resetMemoryViaAPI(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  const smartRow = { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.SMART }
  await setLaunchDefaultsViaAPI(leapmuxServer, {
    newTabs: smartRow,
    openedByAgents: smartRow,
    newAutomations: smartRow,
  })

  // Seed two roles: Reviewer (will be edited twice -> 2 earlier versions + Bypass) and On call (with 2 entries -> deleted).
  await addMemoryRoleViaAPI(leapmuxServer, {
    name: 'Reviewer',
    whenToUse: 'A second opinion on a plan or pull request.',
    instructions: 'Read the whole change. Report only defects you can prove.',
    agents: [{ provider: AgentProvider.CLAUDE_CODE, permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }],
  })
  const onCallId = await addMemoryRoleViaAPI(leapmuxServer, {
    name: 'On call',
    instructions: 'Find the root cause before proposing a rollback.',
    agents: [{ provider: AgentProvider.CLAUDE_CODE, permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART } }],
  })
  await addMemoryEntryViaAPI(leapmuxServer, 'Pager uses UTC', 'Always correlate alerts in UTC.', roleLevel(onCallId))
  await addMemoryEntryViaAPI(leapmuxServer, 'Check deploys first', 'Inspect the last three deploys before reverting.', roleLevel(onCallId))

  const ws = await createWorkspaceViaAPI(hubUrl, adminToken, 'Notices Workspace')
  const cli = await mintCLITokenForAdmin(leapmuxServer)

  const RUN_PROMPT = 'APPLY_ALL_AGENT_CHANGES'
  await modelScript.rule(
    {
      name: 'notices-done',
      priority: 'high',
      once: true,
      when: { body: 'call_apply_all' },
      respond: { text: 'Applied all changes.' },
    },
    {
      name: 'notices-run',
      priority: 'high',
      once: true,
      when: { body: RUN_PROMPT },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_apply_all',
            [
              'leapmux role create "Triage" --when "Classify new issues." --instructions "Triage incoming issues." --provider codex --permissions smart',
              'leapmux role edit Reviewer --when "Review plans, pull requests, or CI failures." --instructions "Read the whole change and **CI logs**." --provider codex --permissions smart',
              'leapmux role edit Reviewer --provider codex --permissions bypass',
              'leapmux role delete "On call"',
              'leapmux agent defaults --context new-automations --provider codex --permissions bypass',
              'leapmux memory instructions edit user "Keep pull request summaries concise."',
              'leapmux memory create "Rotate the token of the test user on the first day of each month." --title "Token rotation" --level user',
              'leapmux memory disable',
            ].join(' && '),
          ),
        ],
      },
    },
  )

  const agentId = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'notices agent'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Notices Agent',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, ws, 1)

  await openAppAs(page, adminToken)
  await openWorkspace(page, ws)

  // Verify Preferences -> Memory omits Smart/Bypass mode controls.
  await openPreferencesDialog(page, 'memory')
  const prefs = page.getByTestId('preferences-tab')
  await expect(prefs).toBeVisible()
  await expect(prefs.getByRole('switch', { name: 'Shared memory' })).toBeVisible()
  await expect(prefs.getByText('When an agent changes the memory')).toHaveCount(0)
  await expect(prefs.getByRole('radio', { name: 'Bypass' })).toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(prefs).toBeVisible()
  await prefs.getByLabel('Close', { exact: true }).click()
  await expect(prefs).toBeHidden()

  // Trigger all 7 agent mutations.
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt(`Run all changes (${RUN_PROMPT}).`)])
  await retryUntilPass(async () => {
    const msgs = await runCLI(cli, ['agent', 'messages', agentId, '--limit', '10']) as { messages: Array<{ text?: string }> }
    expect(JSON.stringify(msgs)).toContain('Applied all changes.')
  })

  // Confirm immediate apply (On call deleted, Triage created, Reviewer updated, instructions & You entry saved, memory disabled).
  const afterApply = await readMemoryViaAPI(leapmuxServer)
  expect(afterApply.roles.map(r => r.role?.name).toSorted()).toEqual(['Reviewer', 'Triage'])
  expect(afterApply.instructions.map(i => i.text)).toEqual(['Keep pull request summaries concise.'])
  expect(afterApply.entries.map(e => e.title)).toEqual(['Token rotation'])
  const memStatus = await runCLI(cli, ['memory', 'status']) as { enabled: boolean }
  expect(memStatus.enabled).toBe(false)

  // Expand overflow so all 7 review cards are visible (even while Shared Memory is Off).
  const showMore = page.getByTestId('needs-attention-show-more')
  await expect(showMore).toBeVisible()
  await showMore.click()
  await expect(needsAttentionRows(page)).toHaveCount(7)

  const reviewDialog = page.getByTestId('memory-notice-review')

  // 0. Changed Memory Settings -> 1-click Restore turns Shared Memory back On.
  const settingsRow = needsAttentionRows(page).filter({ hasText: 'Changed Memory Settings' })
  await expect(settingsRow).toContainText('Shared memory: On → Off')
  await expect(settingsRow.getByTestId('needs-attention-restore')).toHaveText('Restore')
  await expect(settingsRow.getByTestId('needs-attention-restore')).not.toHaveAttribute('aria-disabled', 'true')
  await settingsRow.getByTestId('needs-attention-restore').click()
  await expect(settingsRow).toHaveCount(0)
  await retryUntilPass(async () => {
    const restoredStatus = await runCLI(cli, ['memory', 'status']) as { enabled: boolean }
    expect(restoredStatus.enabled).toBe(true)
  })

  // 1. Changed Role: Reviewer (2 earlier versions + Bypass) -> Restore… opens dialog -> verify diffs -> Restore Version 1.
  const reviewerRow = needsAttentionRows(page).filter({ hasText: 'Changed Role: Reviewer' })
  await expect(reviewerRow).toContainText('Bypass')
  await expect(reviewerRow).toContainText('2 earlier versions')
  await expect(reviewerRow.getByTestId('needs-attention-restore')).toHaveText('Restore…')
  await expect(reviewerRow.getByTestId('needs-attention-restore')).not.toHaveAttribute('aria-disabled', 'true')
  await reviewerRow.getByTestId('needs-attention-restore').click()
  await expect(reviewDialog).toBeVisible()
  await expect(reviewDialog.getByTestId('memory-notice-permission-warning')).toBeVisible()
  await expect(reviewDialog.getByText('Changes since version 1')).toBeVisible()
  await expect(reviewDialog.getByRole('heading', { name: 'Earlier versions' })).toBeVisible()
  await expect(reviewDialog.locator('strong').filter({ hasText: 'CI logs' }).first()).toBeVisible()
  await expect(reviewDialog.getByRole('button', { name: 'Acknowledge' })).toBeVisible()
  const restoreV1 = reviewDialog.getByRole('button', { name: 'Restore Version 1' })
  await expect(restoreV1).not.toHaveAttribute('aria-disabled', 'true')
  await restoreV1.click()
  await expect(reviewDialog).toBeHidden()
  await expect(reviewerRow).toHaveCount(0)

  // 2. Deleted Role: On call (with 2 deleted entries) -> inspect dialog, then 1-click Restore brings back role + both entries in Memory…!
  const deletedRoleRow = needsAttentionRows(page).filter({ hasText: 'Deleted Role: On call' })
  await expect(deletedRoleRow).toContainText('Had 2 entries')
  await expect(deletedRoleRow.getByTestId('needs-attention-restore')).toHaveText('Restore')
  await expect(deletedRoleRow.getByTestId('needs-attention-review')).not.toHaveAttribute('aria-disabled', 'true')
  await deletedRoleRow.getByTestId('needs-attention-review').click()
  await expect(reviewDialog).toBeVisible()
  await expect(reviewDialog.getByTestId('memory-notice-deleted-role-info')).toContainText('2 entries')
  await page.keyboard.press('Escape')
  await expect(reviewDialog).toBeHidden()
  await expect(deletedRoleRow.getByTestId('needs-attention-restore')).not.toHaveAttribute('aria-disabled', 'true')
  await deletedRoleRow.getByTestId('needs-attention-restore').click()
  await expect(deletedRoleRow).toHaveCount(0)
  await retryUntilPass(async () => {
    const restoredMem = await readMemoryViaAPI(leapmuxServer)
    expect(restoredMem.roles.map(r => r.role?.name)).toContain('On call')
    expect(restoredMem.entries.map(e => e.title)).toEqual(expect.arrayContaining(['Pager uses UTC', 'Check deploys first']))
  })
  const memDialog = await openMemoryLevel(page, 'On call')
  await expect(memDialog.locator('[data-memory-entry]').and(memDialog.getByRole('listitem', { name: 'Pager uses UTC', exact: true }))).toBeVisible()
  await expect(memDialog.locator('[data-memory-entry]').and(memDialog.getByRole('listitem', { name: 'Check deploys first', exact: true }))).toBeVisible()
  await memDialog.getByRole('button', { name: 'Versions' }).click()
  await page.getByRole('menuitem', { name: 'Changed Launch Defaults' }).click()
  const versions = memDialog.getByTestId('memory-versions')
  await expect(versions.getByTestId('memory-notice-launch-defaults-table')).toBeVisible()
  await expect(versions.getByRole('heading', { name: 'Earlier versions' })).toBeVisible()
  await expect(reviewDialog).toHaveCount(0)
  await versions.getByRole('button', { name: 'Close' }).click()
  await expect(versions).toBeHidden()

  // 3. Changed Launch Defaults -> inspect dialog -> Dismiss via header × (keeps Bypass).
  const defaultsRow = needsAttentionRows(page).filter({ hasText: 'Changed Launch Defaults' })
  await expect(defaultsRow).toContainText('Bypass')
  await expect(defaultsRow.getByTestId('needs-attention-review')).not.toHaveAttribute('aria-disabled', 'true')
  await defaultsRow.getByTestId('needs-attention-review').click()
  await expect(reviewDialog).toBeVisible()
  await expect(reviewDialog.getByTestId('memory-notice-launch-defaults-table')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(reviewDialog).toBeHidden()
  await expect(defaultsRow.getByTestId('needs-attention-dismiss')).not.toHaveAttribute('aria-disabled', 'true')
  await defaultsRow.getByTestId('needs-attention-dismiss').click()
  await expect(defaultsRow).toHaveCount(0)

  // 4. New Role: Triage (0 entries, 0 earlier versions) -> direct Delete removes the role and card.
  const newRoleRow = needsAttentionRows(page).filter({ hasText: 'New Role: Triage' })
  await expect(newRoleRow.getByTestId('needs-attention-delete')).not.toHaveAttribute('aria-disabled', 'true')
  await newRoleRow.getByTestId('needs-attention-delete').click()
  await expect(newRoleRow).toHaveCount(0)

  // 5. New Entry: Token rotation -> direct Delete removes the entry and card.
  const newEntryRow = needsAttentionRows(page).filter({ hasText: 'New Entry: Token rotation' })
  await expect(newEntryRow.getByTestId('needs-attention-delete')).not.toHaveAttribute('aria-disabled', 'true')
  await newEntryRow.getByTestId('needs-attention-delete').click()
  await expect(newEntryRow).toHaveCount(0)

  // 6. Changed Instructions: You -> card Snooze hides it from the sidebar.
  const instrRow = needsAttentionRows(page).filter({ hasText: 'Changed Instructions: You' })
  await expect(instrRow.getByTestId('needs-attention-snooze')).not.toHaveAttribute('aria-disabled', 'true')
  await instrRow.getByTestId('needs-attention-snooze').click()
  await expect(needsAttentionRows(page)).toHaveCount(0)

  // Verify CLI notice & role-restore commands end-to-end.
  const listedNotices = await runCLI(cli, ['memory', 'notices']) as { notices: Array<{ id: string }> }
  expect(listedNotices.notices).toHaveLength(1)
  const instrNoticeId = listedNotices.notices[0]!.id
  const detail = await runCLI(cli, ['memory', 'notices', instrNoticeId]) as { id: string }
  expect(detail.id).toBe(instrNoticeId)
  await runCLI(cli, ['memory', 'revert', instrNoticeId, '--version', '1'])
  expect((await readMemoryViaAPI(leapmuxServer)).instructions).toEqual([])

  // Test CLI `role list --deleted`, `role restore`, and `memory dismiss` on a fresh agent-deleted role.
  const DEL_PROMPT = 'DELETE_ONCALL_AGAIN'
  await modelScript.rule(
    {
      name: 'del-oncall-done',
      priority: 'high',
      once: true,
      when: { body: 'call_del_oncall_2' },
      respond: { text: 'Deleted On call again.' },
    },
    {
      name: 'del-oncall-run',
      priority: 'high',
      once: true,
      when: { body: DEL_PROMPT },
      respond: {
        toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_del_oncall_2', 'leapmux role delete "On call"')],
      },
    },
  )
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt(`Delete On call again (${DEL_PROMPT}).`)])
  await retryUntilPass(async () => {
    const msgs = await runCLI(cli, ['agent', 'messages', agentId, '--limit', '10']) as { messages: Array<{ text?: string }> }
    expect(JSON.stringify(msgs)).toContain('Deleted On call again.')
  })
  const deletedRoles = await runCLI(cli, ['role', 'list', '--deleted']) as { roles: Array<{ name: string, deleted?: boolean }> }
  expect(deletedRoles.roles.some(r => r.name === 'On call' && r.deleted)).toBe(true)
  const noticesAfterDel = await runCLI(cli, ['memory', 'notices']) as { notices: Array<{ id: string }> }
  expect(noticesAfterDel.notices).toHaveLength(1)
  await runCLI(cli, ['memory', 'dismiss', noticesAfterDel.notices[0]!.id])
  const restored = await runCLI(cli, ['role', 'restore', 'On call']) as { name: string, restored_entries: number }
  expect(restored.name).toBe('On call')
  expect(restored.restored_entries).toBe(2)

  await resetMemoryViaAPI(leapmuxServer)
})
