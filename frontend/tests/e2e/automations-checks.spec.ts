/**
 * Automation checks and Only if conditions:
 * - Test Check (problem, no problem, missing program) and Test Condition (both outcomes)
 * - Check failing 3 times in a row (surfaces "A check fails" alert in Needs Attention)
 * - Only if condition controlling a check (file absent -> "Condition not met"; file present -> run starts with check output shown in list and agent's first input)
 * - Condition exiting 2 -> Needs Attention error -> user fixes it via Edit… -> Try Again starts the run.
 */

import { realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerAutomationService } from '../../src/generated/proto/leapmux/v1/automation_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { listAutomationRunsViaAPI, saveAutomationViaAPI } from './helpers/automations'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { clickRowMenuItem, clickWorkspaceMenuItem, needsAttentionRows, openAppAs, sidebarSectionHeader } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test('tests check commands and Only if conditions in the form', async ({ page, leapmuxServer }) => {
  const dir = createTestDirectory('auto-test-form-')
  const condFile = join(dir, 'condition-ready.flag')

  await openAppAs(page, leapmuxServer.adminToken)

  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, section.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByRole('menuitem', { name: 'New Automation…' }))
  const dialog = page.getByTestId('automation-dialog')
  await expect(dialog).toBeVisible()

  await dialog.getByTestId('automation-add-event').click()
  await page.getByRole('menuitem', { name: /Check/i }).click()

  const cmdInput = dialog.getByTestId('automation-check-command')
  const testCheckBtn = dialog.getByRole('button', { name: 'Test Check', exact: true })

  // 1. Problem found (exit 1)
  await cmdInput.fill('echo "disk 95% full"; exit 1')
  await testCheckBtn.click()
  await expect(dialog.getByTestId('automation-test-output')).toContainText('disk 95% full')
  await expect(dialog).toContainText('The check found a problem. A run would start.')

  // 2. Healthy (exit 0)
  await cmdInput.fill('exit 0')
  await testCheckBtn.click()
  await expect(dialog).toContainText('The check found no problem. No run would start.')

  // 3. Missing program (exit 127)
  await cmdInput.fill('leapmux_nonexistent_binary_xyz_42')
  await testCheckBtn.click()
  await expect(dialog).toContainText('The check itself failed.')
  await expect(dialog).toContainText('127')

  // 4. Test Condition in Run Options for both absent file ("No run would start.") and present file ("A run would start.").
  await dialog.getByRole('button', { name: 'Change…', exact: true }).click()
  const optionsDialog = page.getByTestId('automation-options-dialog')
  await expect(optionsDialog).toBeVisible()

  const condInput = optionsDialog.getByTestId('automation-condition-command')
  const testCondBtn = optionsDialog.getByRole('button', { name: 'Test Condition', exact: true })
  await condInput.fill(`test -f "${condFile}"`)
  await testCondBtn.click()
  await expect(optionsDialog).toContainText('No run would start.')

  writeFileSync(condFile, 'ok\n')
  await testCondBtn.click()
  await expect(optionsDialog).toContainText('A run would start.')

  await optionsDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  const discard = page.getByRole('dialog', { name: 'Discard Your Changes' })
  await expect(discard).toBeVisible()
  await discard.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(optionsDialog).toBeHidden()
  await page.keyboard.press('Escape')
  rmSync(condFile, { force: true })
})

test('surfaces 3 consecutive check failures, shows Condition not met and check output, and recovers condition exit 2 via Edit…', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const dir = createTestDirectory('auto-checks-')
  const repo = realpathSync(createGitRepo(dir, 'checks-repo'))
  const gateFile = join(dir, 'allow-run.flag')

  const CHECK_OUTPUT_MARKER = 'CHECK_TRIGGER_MARKER_503'
  const GATE_PROMPT_MARKER = 'AUTO_CHECK_GATED_PROMPT'
  const COND_ERR_MARKER = 'AUTO_COND_RECOVER_PROMPT'

  await modelScript.rule(
    {
      name: 'auto-checks-gated-run',
      priority: 'high',
      when: { body: GATE_PROMPT_MARKER },
      respond: { text: 'Investigated the check output cleanly.' },
    },
    {
      name: 'auto-checks-cond-recover',
      priority: 'high',
      when: { body: COND_ERR_MARKER },
      respond: { text: 'Recovered after fixing the Only if condition.' },
    },
  )

  // 1. Check that exits 126 -> retry three times -> 3 failures in a row surface "A check fails" in Needs Attention.
  const failingCheck = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Broken Check',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
    },
    instruction: modelScript.prompt('Investigate broken check.'),
    events: [
      {
        title: 'API unreachable',
        kind: {
          case: 'check',
          value: {
            command: 'echo "auth expired" >&2; exit 126',
            intervalSeconds: 60,
          },
        },
      },
    ],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const eventId = failingCheck.response.automation!.events[0]!.eventId
  const channel = await getTestChannel(hubUrl, adminToken)
  for (let i = 0; i < 3; i++) {
    await channel.callWorker(workerId, WorkerAutomationService.method.retryAutomationEvent, {
      automationId: failingCheck.automationId,
      eventId,
    })
  }

  await openAppAs(page, adminToken)
  const brokenCheckCard = needsAttentionRows(page).filter({ hasText: 'Broken Check' })
  await expect(brokenCheckCard).toBeVisible()
  await expect(brokenCheckCard).toContainText('auth expired')

  // 2. Condition looking for gateFile: absent -> "Condition not met" in runs list; present -> run starts with check output.
  const gated = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Gated Check',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
    },
    instruction: modelScript.prompt(`Handle check output (${GATE_PROMPT_MARKER}).`),
    events: [
      {
        title: 'Health returned 503',
        kind: {
          case: 'check',
          value: {
            command: `echo "${CHECK_OUTPUT_MARKER}: HTTP 503"; exit 1`,
            intervalSeconds: 60,
          },
        },
      },
    ],
    onlyIf: {
      command: `test -f "${gateFile}"`,
    },
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const gatedWsId = gated.response.automation!.workspaceId
  const gatedEventId = gated.response.automation!.events[0]!.eventId
  await channel.callWorker(workerId, WorkerAutomationService.method.retryAutomationEvent, {
    automationId: gated.automationId,
    eventId: gatedEventId,
  })

  const runsBefore = await listAutomationRunsViaAPI(leapmuxServer, gated.automationId, 10)
  expect(runsBefore.runs.filter(r => r.agentId !== '')).toHaveLength(0)

  await clickWorkspaceMenuItem(page, gatedWsId, 'Show Runs…')
  const gatedRunsDialog = page.getByRole('dialog', { name: 'Gated Check' })
  await expect(gatedRunsDialog).toBeVisible()
  await expect(gatedRunsDialog.getByTestId('automation-runs-list')).toContainText('Condition not met')

  // Now create gateFile and trigger the check -> run starts, UI runs list shows check output, and agent's first input receives it.
  writeFileSync(gateFile, 'ok\n')
  await channel.callWorker(workerId, WorkerAutomationService.method.retryAutomationEvent, {
    automationId: gated.automationId,
    eventId: gatedEventId,
  })
  await retryUntilPass(async () => {
    const runsAfter = await listAutomationRunsViaAPI(leapmuxServer, gated.automationId, 10)
    expect(runsAfter.runs.some(r => r.agentId !== '' && r.text.includes(CHECK_OUTPUT_MARKER) && r.endedAt)).toBe(true)
  })
  await expect(gatedRunsDialog.getByTestId('automation-runs-list')).toContainText(`${CHECK_OUTPUT_MARKER}: HTTP 503`)
  await expect(gatedRunsDialog.getByTestId('automation-runs-list')).toContainText('Investigated the check output cleanly.')

  const gatedRequest = (await modelScript.status()).requests.find(r => r.rule === 'auto-checks-gated-run')
  expect(gatedRequest).toBeDefined()
  expect(JSON.stringify(gatedRequest?.body)).toContain(`${CHECK_OUTPUT_MARKER}: HTTP 503`)

  await page.keyboard.press('Escape')
  await expect(gatedRunsDialog).toBeHidden()

  // 3. Condition exiting 2 -> Needs Attention shows error -> user fixes it with Edit… -> Try Again starts the run.
  const brokenCond = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Broken Condition',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
    },
    instruction: modelScript.prompt(`Run after condition fix (${COND_ERR_MARKER}).`),
    events: [
      {
        title: 'Queue backed up',
        kind: {
          case: 'check',
          value: {
            command: 'echo "queue depth 99"; exit 1',
            intervalSeconds: 60,
          },
        },
      },
    ],
    onlyIf: {
      command: 'echo "gh auth missing" >&2; exit 2',
    },
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const brokenCondEventId = brokenCond.response.automation!.events[0]!.eventId
  await channel.callWorker(workerId, WorkerAutomationService.method.retryAutomationEvent, {
    automationId: brokenCond.automationId,
    eventId: brokenCondEventId,
  })

  const condCard = needsAttentionRows(page).filter({ hasText: 'Broken Condition' })
  await expect(condCard).toBeVisible()
  await expect(condCard).toContainText('The condition fails')
  await expect(condCard).toContainText('gh auth missing')

  // Correct the broken condition via Edit… -> Run Options -> Save, then click Try Again.
  await condCard.getByRole('button', { name: 'Edit…', exact: true }).click()
  const editDialog = page.getByTestId('automation-dialog')
  await expect(editDialog).toBeVisible()
  await editDialog.getByRole('button', { name: 'Change…', exact: true }).click()
  const optionsDialog = page.getByTestId('automation-options-dialog')
  await expect(optionsDialog).toBeVisible()
  await optionsDialog.getByTestId('automation-condition-command').fill(`test -f "${gateFile}"`)
  await optionsDialog.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(optionsDialog).toBeHidden()
  await expect(editDialog.getByTestId('automation-condition')).toContainText(`test -f "${gateFile}"`)
  await editDialog.getByTestId('automation-save').click()
  await expect(editDialog).toBeHidden()

  await condCard.getByRole('button', { name: 'Try Again', exact: true }).click()
  await retryUntilPass(async () => {
    const runs = await listAutomationRunsViaAPI(leapmuxServer, brokenCond.automationId, 10)
    expect(runs.runs.some(r => r.agentId !== '' && r.endedAt)).toBe(true)
  })
  await expect(condCard).toHaveCount(0)

  rmSync(gateFile, { force: true })
})
