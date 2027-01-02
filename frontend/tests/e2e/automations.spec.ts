/**
 * Core Automations UI & lifecycle E2E tests:
 * - Create Automation with Up to 15 Minutes Later random delay, Run Now, "From the Automation", and edit conflicts
 * - agent send --at +5s keeping a run Working, program-close tooltip when Finished, outside agent waking same row
 * - A closed and reopened run tab without a program + user message continuing the same run
 * - Child agent under run + Stop stopping both + agent send waiting with hint + user message delivering both
 * - UI Run Now with Text… (first input as data, second text to working run as user message) and cleanup with keep_runs=1 + pinned run
 * - UI pause, resume, rename, archive, and delete
 * - Muted run tab asking a question ("Waits for you") and failing in a muted tab
 * - Quiet vs Tell Me alerts and turn-end sounds (`leapmux:turn-end-played`) across separate pages
 * - Item 37a Tidy Up Regularly… from the Memory tab -> tidy-next -> edit second repo + move question in Needs Attention.
 */

import type { Locator, Page } from '@playwright/test'
import { readFileSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { AutomationChangeKind, AutomationRunStatus } from '../../src/generated/proto/leapmux/v1/automation_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import {
  changeAutomationStateViaAPI,
  listAutomationRunsViaAPI,
  listAutomationsViaAPI,
  runAutomationViaAPI,
  saveAutomationViaAPI,
  setAutomationSettingsViaAPI,
  stopAutomationRunViaAPI,
} from './helpers/automations'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryEntryViaAPI, addMemoryRoleViaAPI, repositoryLevel, setMemoryViaAPI } from './helpers/memory'
import { withExtraClients } from './helpers/multiClient'
import { askUserQuestionToolCall, bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { waitForTerminalText } from './helpers/terminal'
import { armTurnEndSound, soundReceiptCursor, waitForIdleSoundReceipt } from './helpers/turnEndSound'
import {
  agentTabs,
  archiveWorkspaceViaUI,
  assistantBubbles,
  clickRowMenuItem,
  clickWorkspaceMenuItem,
  controlButton,
  expectAgentTabCount,
  expectSidebarBadgeAtRight,
  expectSidebarBadgeOverlay,
  gotoWorkspace,
  needsAttentionRows,
  openAppAs,
  openWorkspace,
  selectScratchFolder,
  sendMessage,
  sidebarLeafIds,
  sidebarLeaves,
  sidebarSectionHeader,
  userBubbles,
  visibleLauncher,
  visibleOnly,
  waitForAgentIdle,
  waitForControlBanner,
  waitForWorkspaceReady,
  workspaceRow,
  workspaceRowTitle,
} from './helpers/ui'
import { waitForActiveClient, waitForSubscriberClientId, watchUserEvents } from './helpers/userEventsWatch'
import { waitForAgentStartupViaAPI, waitForAgentStatusViaAPI } from './helpers/workerTabs'
import { createGitRepo, git } from './helpers/worktree'

function parseClockMinutes(clock: string): number {
  const match = /(\d{2}):(\d{2})/.exec(clock)
  if (!match)
    throw new Error(`Expected HH:MM in ${JSON.stringify(clock)}`)
  return Number(match[1]) * 60 + Number(match[2])
}

async function recordDing(page: Page): Promise<void> {
  await page.evaluate(() => {
    ;(window as unknown as { __leapmuxDings?: number }).__leapmuxDings = 0
    window.addEventListener('leapmux:turn-end-played', () => {
      const w = window as unknown as { __leapmuxDings?: number }
      w.__leapmuxDings = (w.__leapmuxDings ?? 0) + 1
    })
  })
}

async function readDings(page: Page): Promise<number> {
  return page.evaluate(() => (window as unknown as { __leapmuxDings?: number }).__leapmuxDings ?? 0)
}

function automationTab(page: Page, name: string): Locator {
  return page.getByTestId('automation-tab').filter({ visible: true, has: page.getByRole('heading', { name, exact: true }) })
}

function automationInstructionEditor(scope: Locator): Locator {
  return scope.locator('[data-testid="automation-text-editor"] .ProseMirror')
}

async function openArmedClient(page: Page, token: string, workspaceId: string, userId: string): Promise<void> {
  const watch = watchUserEvents(page)
  await gotoWorkspace(page, token, workspaceId)
  await armTurnEndSound(page, userId, 'ding-dong')
  await waitForWorkspaceReady(page)
  // Wait for the Worker private stream to finish bootstrapping before triggering an Automation run.
  await expect(page.getByTestId('workspace-automation-state').filter({ visible: true }).first()).toBeVisible()
  await recordDing(page)
  const clientId = await waitForSubscriberClientId(watch)
  await waitForActiveClient([watch], clientId)
}

test('creates an Automation with Up to 15 Minutes Later delay, runs manually showing From the Automation, and handles edit conflicts', async ({ page, browser, leapmuxServer, modelScript }) => {
  const { adminToken } = leapmuxServer
  const MANUAL_MARKER = 'AUTO_UI_MANUAL_RUN'

  await modelScript.rule({
    name: 'auto-ui-manual-reply',
    priority: 'high',
    when: { body: MANUAL_MARKER },
    respond: { text: 'Manual automation run completed.' },
  })

  await openAppAs(page, adminToken)

  // 1. Create via sidebar New Automation… with a time schedule + Up to 15 Minutes Later.
  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, section.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByRole('menuitem', { name: 'New Automation…' }))
  const dialog = page.getByTestId('automation-dialog')
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('Name').fill('Morning Digest')

  await dialog.getByTestId('automation-add-event').click()
  await page.getByRole('menuitem', { name: /Time/i }).click()

  // Pick Up to 15 Minutes Later from the SelectMenu and assert the form shows the range.
  await dialog.getByTestId('automation-time-start-trigger').click()
  await page.getByRole('menuitemradio', { name: 'Up to 15 Minutes Later', exact: true }).click()

  const nextRunLine = dialog.getByTestId('automation-next-run')
  await expect(nextRunLine).toContainText(/between \d{2}:\d{2} and \d{2}:\d{2}/)
  const rangeText = (await nextRunLine.textContent()) ?? ''
  const rangeMatch = /between (\d{2}:\d{2}) and (\d{2}:\d{2})/.exec(rangeText)
  expect(rangeMatch, `range line should include two clock times: ${rangeText}`).not.toBeNull()
  const fromMinutes = parseClockMinutes(rangeMatch![1]!)
  const toMinutes = parseClockMinutes(rangeMatch![2]!)

  await selectScratchFolder(dialog)
  await automationInstructionEditor(dialog).fill(modelScript.prompt(`Prepare morning digest (${MANUAL_MARKER}).`))
  await dialog.getByTestId('automation-save').click()
  await expect(dialog).toBeHidden()

  const autoRow = page.locator('[data-testid^="workspace-item-"]:visible').filter({ hasText: 'Morning Digest' }).first()
  await expect(autoRow).toBeVisible()

  // The sidebar row shows a concrete start time inside the 15-minute range.
  const sidebarState = autoRow.getByTestId('workspace-automation-state')
  await expect(sidebarState).toContainText(/\d{2}:\d{2}/)
  const sidebarTime = parseClockMinutes((await sidebarState.textContent()) ?? '')
  expect(sidebarTime).toBeGreaterThanOrEqual(fromMinutes)
  expect(sidebarTime).toBeLessThanOrEqual(toMinutes)

  // 2. Run Now, open the run tab via Show Runs…, and verify chat shows "From the Automation" and the reply.
  const created = (await listAutomationsViaAPI(leapmuxServer)).find(a => a.name === 'Morning Digest')!
  expect(created).toBeDefined()
  await workspaceRowTitle(page, created.workspaceId).click()
  const tab = automationTab(page, 'Morning Digest')
  await expect(tab.getByTestId('automation-runs-empty')).toBeVisible()
  await tab.getByRole('button', { name: 'Run Now', exact: true }).click()
  await expect(autoRow.locator('.lucide-dot')).toHaveCount(0)
  await expect(autoRow.getByTestId(`workspace-chevron-${created.workspaceId}`)).toBeVisible()
  await clickWorkspaceMenuItem(page, created.workspaceId, 'Show Runs…')
  await expect(tab).toBeVisible()
  const firstRunRow = tab.locator('[data-testid^="automation-run-row-"]').first()
  await expect(firstRunRow).toContainText('Manual automation run completed.')
  await firstRunRow.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(page.locator('[data-testid="automation-input"]:visible')).toContainText('From the Automation')
  await expect(assistantBubbles(page).filter({ hasText: 'Manual automation run completed.' })).toHaveCount(1)

  // 3. Two clients editing the same Automation -> conflict banner.
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await openAppAs(peer, adminToken)
    await expect(workspaceRow(peer, created.workspaceId)).toBeVisible()

    await clickWorkspaceMenuItem(page, created.workspaceId, 'Edit…')
    await clickWorkspaceMenuItem(peer, created.workspaceId, 'Edit…')

    const d1 = page.getByTestId('automation-configuration').filter({ visible: true })
    const d2 = peer.getByTestId('automation-configuration').filter({ visible: true })
    await expect(d1).toBeVisible()
    await expect(d2).toBeVisible()

    await d2.getByLabel('Name', { exact: true }).fill('Morning Digest B')
    await d1.getByLabel('Name', { exact: true }).fill('Morning Digest A')
    await d1.getByTestId('automation-save').click()
    await expect(d1).toBeHidden()

    await d2.getByTestId('automation-save').click()
    await expect(d2).toContainText('Somebody changed this Automation while you edited it.')
    await d2.getByRole('button', { name: 'Show Their Version' }).click()
    await expect(d2.getByLabel('Name', { exact: true })).toHaveValue('Morning Digest A')
  })
})

test('keeps a run Working during agent send --at +5s, shows program-close tooltip when Finished, and wakes the same row from an outside agent', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-at-wake-'), 'wake-repo'))
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['agent:write', 'worker:read', 'workspace:read'] })

  const START_MARKER = 'AUTO_SELF_AT_START'
  const FOLLOWUP_MARKER = 'AUTO_SELF_AT_FOLLOWUP'
  const OUTSIDE_MARKER = 'AUTO_OUTSIDE_WAKE_MSG'
  const OUTSIDE_AGENT_PROMPT = 'AUTO_OUTSIDE_AGENT_RUN'
  const WAKE_GATE = 'auto-outside-wake-gate'

  const followupPrompt = modelScript.prompt(`Run scheduled self follow-up (${FOLLOWUP_MARKER}).`)
  const outsidePrompt = modelScript.prompt(`Wake the finished run (${OUTSIDE_MARKER}).`)

  await modelScript.rule(
    {
      name: 'auto-outside-wake-reply',
      priority: 'high',
      when: { user: OUTSIDE_MARKER },
      respond: { text: 'Updated reply after outside wake.', gate: WAKE_GATE },
    },
    {
      name: 'auto-at-followup',
      priority: 'high',
      when: { user: FOLLOWUP_MARKER },
      respond: { text: 'Follow-up reply completed.' },
    },
    {
      name: 'auto-at-step2',
      priority: 'high',
      once: true,
      when: { body: 'call_auto_self_at' },
      respond: { text: 'Scheduled my own follow-up in 5 seconds.' },
    },
    {
      name: 'auto-at-start',
      priority: 'high',
      once: true,
      when: { body: START_MARKER },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_auto_self_at',
            `leapmux agent send "$LEAPMUX_CONTROL_TAB_ID" --at +5s ${JSON.stringify(followupPrompt)}`,
          ),
        ],
      },
    },
  )

  const auto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Delayed Wake Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Schedule a follow-up (${START_MARKER}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const autoWsId = auto.response.automation!.workspaceId

  try {
    await openAppAs(page, adminToken)
    // Wait for the Automation row to finish bootstrapping before triggering the
    // +5s run so initial splash hydration and layout shifts do not eat into the
    // 5-second window.
    await expect(workspaceRow(page, autoWsId).getByTestId('workspace-automation-state')).toBeVisible()
    const started = await runAutomationViaAPI(leapmuxServer, auto.automationId)
    const runId = started.run!.runId

    await clickWorkspaceMenuItem(page, autoWsId, 'Show Runs…')
    const runsTab = automationTab(page, 'Delayed Wake Job')
    await expect(runsTab).toBeVisible()
    const runRow = runsTab.getByTestId(`automation-run-row-${runId}`)
    await expect(runRow).toBeVisible()

    // After the first turn schedules --at +5s and finishes, the run must stay Working until the delayed message runs.
    await retryUntilPass(async () => {
      const status = await modelScript.status()
      expect(status.ruleMatches['auto-at-step2'] ?? 0).toBeGreaterThanOrEqual(1)
    })
    const statusMid = await modelScript.status()
    expect(statusMid.ruleMatches['auto-at-followup'] ?? 0).toBe(0)
    const midRuns = await listAutomationRunsViaAPI(leapmuxServer, auto.automationId, 10)
    const midRow = midRuns.runs.find(r => r.runId === runId)
    expect(midRow?.status).toBe(AutomationRunStatus.WORKING)
    await expect(runRow.getByTestId('automation-run-status')).toContainText(/^Working/)

    // Once the +5s message runs and replies, the run finishes and its tooltip states when its program closes.
    await expect(runRow.getByTestId('automation-run-status')).toContainText(/^Finished/)
    await expect(runRow).toContainText('Follow-up reply completed.')

    await runRow.getByTestId('automation-run-status').hover()
    await expect(page.getByRole('tooltip')).toContainText(/Its program closes at \d{2}:\d{2}\./)

    // Read the run's agent ID so an outside agent can wake it via `leapmux agent send`.
    const finishedRuns = await listAutomationRunsViaAPI(leapmuxServer, auto.automationId, 10)
    const runAgentId = finishedRuns.runs.find(r => r.runId === runId)!.agentId
    expect(runAgentId).toBeTruthy()

    await modelScript.rule(
      {
        name: 'auto-outside-agent-done',
        priority: 'high',
        when: { body: 'call_auto_outside_send' },
        respond: { text: 'Sent wake-up message to automation run.' },
      },
      {
        name: 'auto-outside-agent-send',
        priority: 'high',
        when: { body: OUTSIDE_AGENT_PROMPT },
        respond: {
          toolCalls: [
            bashToolCall(
              AgentProvider.CLAUDE_CODE,
              'call_auto_outside_send',
              `leapmux agent send ${JSON.stringify(runAgentId)} ${JSON.stringify(outsidePrompt)}`,
            ),
          ],
        },
      },
    )

    const outsideWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Outside Sender Workspace')
    const outsideId = await openAgentViaAPI(leapmuxServer, outsideWs, deliberateWorkingDir(repo, 'outside agent waking automation run'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
      title: 'Outside Agent',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, outsideWs, 1)
    await runCLI(cli, ['agent', 'send', outsideId, modelScript.prompt(`Wake automation run (${OUTSIDE_AGENT_PROMPT}).`)])

    // The same row returns to Working without creating a second row.
    await modelScript.waitForGate(WAKE_GATE)
    await expect(runsTab.locator('[data-testid^="automation-run-row-"]')).toHaveCount(1)
    await expect(runRow.getByTestId('automation-run-status')).toContainText(/^Working/)

    await modelScript.releaseGate(WAKE_GATE)
    await expect(runRow.getByTestId('automation-run-status')).toContainText(/^Finished/)
    await expect(runRow).toContainText('Updated reply after outside wake.')
    await expect(runsTab.locator('[data-testid^="automation-run-row-"]')).toHaveCount(1)
  }
  finally {
    await modelScript.releaseGateIfHeld(WAKE_GATE)
  }
})

test('shows opened child agents under a run, stops both on Stop, holds agent send with its hint, and delivers both on user message', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const dir = createTestDirectory('auto-stop-child-')
  const repo = realpathSync(createGitRepo(dir, 'stop-child-repo'))
  const sendOutFile = join(dir, 'send-to-stopped.txt')
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['agent:write', 'worker:read', 'workspace:read'] })

  const PARENT_START = 'AUTO_CHILD_STOP_PARENT'
  const CHILD_HOLD = 'AUTO_CHILD_STOP_CHILD'
  const QUEUED_AGENT_MARKER = 'AUTO_QUEUED_AFTER_STOP'
  const USER_CONTINUE_MARKER = 'AUTO_USER_CONTINUES_STOPPED'
  const SENDER_PROMPT = 'AUTO_SENDER_TO_STOPPED_RUN'
  const PARENT_GATE = 'auto-stop-parent-gate'
  const CHILD_GATE = 'auto-stop-child-gate'

  const childPrompt = modelScript.prompt(`Hold child open until stopped (${CHILD_HOLD}).`)
  const queuedAgentMsg = modelScript.prompt(`Follow-up from another agent (${QUEUED_AGENT_MARKER}).`)

  modelScript.allowUnconsumed('Stop cancels active parent and child turns')
  await modelScript.rule(
    {
      name: 'auto-stop-delivered-both',
      priority: 'high',
      once: true,
      when: { user: USER_CONTINUE_MARKER },
      respond: { text: 'Received user continuation after stop.' },
    },
    {
      name: 'auto-stop-delivered-queued',
      priority: 'high',
      once: true,
      when: { user: QUEUED_AGENT_MARKER },
      respond: { text: 'Received queued agent message after continuation.' },
    },
    {
      name: 'auto-stop-parent-hold',
      priority: 'high',
      once: true,
      when: { body: 'call_auto_open_child' },
      respond: { text: 'Parent held until Stop.', gate: PARENT_GATE },
    },
    {
      name: 'auto-stop-parent-open',
      priority: 'high',
      once: true,
      when: { body: PARENT_START },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_auto_open_child',
            `leapmux agent open --child --provider claude --dir "${repo}" --title "Run Child Worker" --message ${JSON.stringify(childPrompt)} -q`,
          ),
        ],
      },
    },
    {
      name: 'auto-stop-child-hold',
      priority: 'high',
      when: { body: CHILD_HOLD },
      respond: { text: 'Child held until Stop.', gate: CHILD_GATE },
    },
  )

  const auto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Child Stop Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Open a child agent and keep working (${PARENT_START}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const autoWsId = auto.response.automation!.workspaceId

  try {
    await openAppAs(page, adminToken)
    const started = await runAutomationViaAPI(leapmuxServer, auto.automationId)
    const runId = started.run!.runId

    await modelScript.waitForGate(PARENT_GATE)
    await modelScript.waitForGate(CHILD_GATE)

    // Load the Automation's workspace layout so tabView holds the run and child tabs, then open Show Runs….
    await openWorkspace(page, autoWsId)
    await clickWorkspaceMenuItem(page, autoWsId, 'Show Runs…')
    const runsTab = automationTab(page, 'Child Stop Job')
    await expect(runsTab).toBeVisible()
    const runRow = runsTab.getByTestId(`automation-run-row-${runId}`)
    const childrenSection = runRow.getByTestId('automation-run-children')
    await expect(childrenSection).toBeVisible()
    await expect(childrenSection).toContainText('Run Child Worker')
    await expect(childrenSection).toContainText('Working')

    await runRow.getByRole('button', { name: 'Stop', exact: true }).click()
    await expect(runRow.getByTestId('automation-run-status')).toContainText(/^Stopped/)

    // Both the run agent and its child stopped working.
    await expect(childrenSection).not.toContainText('Working')

    const stoppedRuns = await listAutomationRunsViaAPI(leapmuxServer, auto.automationId, 10)
    const runAgentId = stoppedRuns.runs.find(r => r.runId === runId)!.agentId
    expect(runAgentId).toBeTruthy()

    // Another agent sends a message to the stopped run: it queues with the RUN_ENDED hint.
    await modelScript.rule(
      {
        name: 'auto-sender-done',
        priority: 'high',
        when: { body: 'call_auto_send_stopped' },
        respond: { text: 'Attempted send to stopped run.' },
      },
      {
        name: 'auto-sender-start',
        priority: 'high',
        when: { body: SENDER_PROMPT },
        respond: {
          toolCalls: [
            bashToolCall(
              AgentProvider.CLAUDE_CODE,
              'call_auto_send_stopped',
              `leapmux agent send --format text ${JSON.stringify(runAgentId)} ${JSON.stringify(queuedAgentMsg)} > "${sendOutFile}" 2>&1`,
            ),
          ],
        },
      },
    )

    const otherWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Other Agent Workspace')
    const otherId = await openAgentViaAPI(leapmuxServer, otherWs, deliberateWorkingDir(repo, 'other agent sending to stopped run'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
      title: 'Other Agent',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, otherWs, 1)
    await runCLI(cli, ['agent', 'send', otherId, modelScript.prompt(`Send to stopped run (${SENDER_PROMPT}).`)])

    await retryUntilPass(async () => {
      const otherMsgs = await runCLI(cli, ['agent', 'messages', otherId, '--limit', '10']) as { messages: Array<{ text?: string }> }
      expect(JSON.stringify(otherMsgs)).toContain('Attempted send to stopped run.')
    })

    const sendHintText = readFileSync(sendOutFile, 'utf8')
    expect(sendHintText).toContain('This run has ended, and its agent reads this only when the user continues the run.')

    // Open the stopped run tab and send a user message -> both the queued agent message and the user message reach the agent.
    await runRow.getByRole('button', { name: 'Open', exact: true }).click()
    await sendMessage(page, modelScript.prompt(`Continue after stop (${USER_CONTINUE_MARKER}).`))

    await expect(assistantBubbles(page).filter({ hasText: 'Received queued agent message after continuation.' })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: 'Received user continuation after stop.' })).toHaveCount(1)
  }
  finally {
    await modelScript.releaseGateIfHeld(PARENT_GATE)
    await modelScript.releaseGateIfHeld(CHILD_GATE)
  }
})

test('reopens the closed tab of a run without starting its program, and continues the same run with a user message', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-reopen-'), 'reopen-repo'))
  const START = 'AUTO_REOPEN_START'
  const CONTINUE = 'AUTO_REOPEN_CONTINUE'
  const firstReply = 'The run did its work before the close.'
  const secondReply = 'The reopened run goes on.'
  await modelScript.rule(
    { name: 'auto-reopen-continue', priority: 'high', once: true, when: { user: CONTINUE }, respond: { text: secondReply } },
    { name: 'auto-reopen-start', priority: 'high', once: true, when: { body: START }, respond: { text: firstReply } },
  )
  const auto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Reopen Job',
    launch: { agentProvider: AgentProvider.CLAUDE_CODE, workingDir: repo, permissionPreset: PermissionPresetKind.BYPASS },
    instruction: modelScript.prompt(`Do the work (${START}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const workspaceId = auto.response.automation!.workspaceId
  const readRun = async () => {
    const { runs } = await listAutomationRunsViaAPI(leapmuxServer, auto.automationId)
    expect(runs).toHaveLength(1)
    return runs[0]!
  }

  await openAppAs(page, adminToken)
  const closedId = (await runAutomationViaAPI(leapmuxServer, auto.automationId)).run!.agentId
  await openWorkspace(page, workspaceId)
  await expectAgentTabCount(page, 1)
  await expect(assistantBubbles(page).filter({ hasText: firstReply })).toHaveCount(1)
  await waitForAgentIdle(page)

  await visibleOnly(agentTabs(page)).first().getByTestId('tab-close').click()
  await expectAgentTabCount(page, 0)
  await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
  await page.locator('menu[popover]:visible').getByTestId('menu-reopen-closed-tab').click()
  await expectAgentTabCount(page, 1)

  // The tab shows the conversation, and it belongs to the ended run. No program runs.
  await expect(assistantBubbles(page).filter({ hasText: firstReply })).toHaveCount(1)
  await expect(visibleOnly(page.getByTestId('queue-pause-banner'))).toContainText('This run has ended. Send a message to continue it.')
  const reopenedId = (await visibleOnly(agentTabs(page)).first().getAttribute('data-tab-id'))!
  expect(reopenedId).not.toBe(closedId)
  await waitForAgentStatusViaAPI(leapmuxServer, workspaceId, reopenedId, AgentStatus.INACTIVE)
  const ended = await readRun()
  expect(ended.agentId).toBe(reopenedId)
  expect(ended.endedAt).toBeDefined()
  expect(ended.programOpen).toBe(false)
  expect(ended.userWrote).toBe(false)

  await sendMessage(page, modelScript.prompt(`Go on (${CONTINUE}).`))
  await expect(assistantBubbles(page).filter({ hasText: secondReply })).toHaveCount(1)
  await waitForAgentStatusViaAPI(leapmuxServer, workspaceId, reopenedId, AgentStatus.ACTIVE)
  const continued = await readRun()
  expect(continued.runId).toBe(ended.runId)
  expect(continued.agentId).toBe(reopenedId)
  expect(continued.userWrote).toBe(true)
})

test('runs a terminal command, keeps its output, and shows when it started in both lists', async ({ page, leapmuxServer }) => {
  await openAppAs(page, leapmuxServer.adminToken)
  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, section.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByRole('menuitem', { name: 'New Automation…' }))
  const dialog = page.getByTestId('automation-dialog')
  await dialog.getByLabel('Name').fill('Terminal digest')
  await dialog.getByTestId('automation-add-event').click()
  await page.getByRole('menuitem', { name: /Time/i }).click()
  const type = dialog.getByRole('radiogroup', { name: 'Run type' })
  await type.getByRole('radio', { name: 'Terminal' }).click()
  await selectScratchFolder(dialog)
  await expect(dialog.getByTestId('terminal-command-box')).toHaveAttribute('data-theme', /light|dark/)
  const command = dialog.getByTestId('terminal-initial-command')
  await expect(dialog.getByTestId('automation-save')).toBeDisabled()
  await command.fill('echo AUTOMATION_TERMINAL_OK')
  await type.getByRole('radio', { name: 'Agent' }).click()
  await expect(automationInstructionEditor(dialog)).toBeVisible()
  await type.getByRole('radio', { name: 'Terminal' }).click()
  await expect(command).toHaveValue('echo AUTOMATION_TERMINAL_OK')
  await dialog.getByTestId('automation-save').click()
  await expect(dialog).toBeHidden()

  const created = (await listAutomationsViaAPI(leapmuxServer)).find(a => a.name === 'Terminal digest')!
  expect(created.terminal?.commandStart).toBe('echo AUTOMATION_TERMINAL_OK')
  const { workspaceId } = created
  await workspaceRowTitle(page, workspaceId).click()
  await clickWorkspaceMenuItem(page, workspaceId, 'Edit…')
  const history = automationTab(page, 'Terminal digest')
  const configuration = history.getByTestId('automation-configuration')
  await expect(configuration.getByTestId('terminal-initial-command')).toHaveValue('echo AUTOMATION_TERMINAL_OK')
  await configuration.getByRole('button', { name: 'Cancel' }).click()
  await clickWorkspaceMenuItem(page, workspaceId, 'Run Now')
  const finished = await retryUntilPass(async () => {
    const { runs } = await listAutomationRunsViaAPI(leapmuxServer, created.automationId)
    expect(runs).toHaveLength(1)
    expect(runs[0]?.status).toBe(AutomationRunStatus.FINISHED)
    return runs[0]!
  })
  expect(finished.commandExitCode).toBe(0)
  expect(finished.agentId).toBe('')
  expect(finished.terminalId).toBeTruthy()
  await expect(sidebarLeaves(page, workspaceId).getByTestId('run-start')).toBeVisible()
  await clickWorkspaceMenuItem(page, workspaceId, 'Show Runs…')
  const row = history.getByTestId(`automation-run-row-${finished.runId}`)
  await expect(row.getByTestId('run-start')).toContainText('ago')
  await expect(row).toContainText('Exit code 0')
  await row.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(history).toBeHidden()
  await waitForTerminalText(page, 'AUTOMATION_TERMINAL_OK')
})

test('puts the newest run first and marks a check blocked by a continued run', async ({ page, leapmuxServer, modelScript }) => {
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-order-'), 'repo'))
  const gate = 'hold-continued-run'
  await modelScript.rule(
    { name: 'continued-run', priority: 'high', when: { body: 'KEEP_RUNNING' }, respond: { text: 'Done.', gate } },
    { name: 'initial-run', when: { body: 'CHECK_ORDER' }, respond: { text: 'Checked.' } },
  )
  const { automationId, response } = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Check order',
    launch: { agentProvider: AgentProvider.CLAUDE_CODE, workingDir: repo, permissionPreset: PermissionPresetKind.BYPASS },
    instruction: modelScript.prompt('CHECK_ORDER'),
    events: [{ title: 'Look', kind: { case: 'check', value: { command: 'exit 0', intervalSeconds: 60 } } }],
    runLimitMs: 1800000n,
  })
  const workspaceId = response.automation!.workspaceId
  await changeAutomationStateViaAPI(leapmuxServer, automationId, AutomationChangeKind.PAUSE)
  await openAppAs(page, leapmuxServer.adminToken)
  const first = (await runAutomationViaAPI(leapmuxServer, automationId)).run!
  await retryUntilPass(async () => {
    const { runs } = await listAutomationRunsViaAPI(leapmuxServer, automationId)
    expect(runs.find(run => run.runId === first.runId)?.status).toBe(AutomationRunStatus.FINISHED)
  })
  const second = (await runAutomationViaAPI(leapmuxServer, automationId, 'KEEP_RUNNING')).run!
  try {
    await modelScript.waitForGate(gate)
    await openWorkspace(page, workspaceId)
    await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual([second.agentId, first.agentId])
    const starts = sidebarLeaves(page, workspaceId).getByTestId('run-start')
    await expect(starts).toHaveCount(2)
    await starts.first().hover()
    await expect(page.getByRole('tooltip')).toContainText('Started ')

    // Resume makes the check due immediately. A user message keeps the shared folder busy.
    await runAutomationViaAPI(leapmuxServer, automationId, modelScript.prompt('Continue this run.'))
    await changeAutomationStateViaAPI(leapmuxServer, automationId, AutomationChangeKind.RESUME)
    const badge = workspaceRow(page, workspaceId).getByTestId('workspace-automation-state')
    await expect(badge).toHaveText('Blocked')
    await expect(badge).toContainClass('badge compact')
    await expect(badge).toHaveAttribute('data-variant', 'warning')
  }
  finally {
    await stopAutomationRunViaAPI(leapmuxServer, second.runId)
    await modelScript.releaseGateIfHeld(gate)
  }
})

test('runs with text as data and delivers a second text to the working run as a user message, and cleans up old runs while keeping pinned runs', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-text-cleanup-'), 'text-cleanup-repo'))

  const TEXT_RUN_MARKER = 'AUTO_RUN_WITH_TEXT_FIRST'
  const SECOND_TEXT_PAYLOAD = 'Second user payload while working'
  const FIRST_TEXT_PAYLOAD = 'First structured payload from dialog'
  const TEXT_GATE = 'auto-run-text-working-gate'
  const CLEANUP_MARKER = 'AUTO_CLEANUP_KEEP_RUNS'

  await modelScript.rule(
    {
      name: 'auto-text-second-msg',
      priority: 'high',
      when: { body: SECOND_TEXT_PAYLOAD },
      respond: { text: 'Handled second text as user message.' },
    },
    {
      name: 'auto-text-first-msg',
      priority: 'high',
      when: { body: TEXT_RUN_MARKER },
      respond: { text: 'Handled first payload as data.', gate: TEXT_GATE },
    },
    {
      name: 'auto-cleanup-run-reply',
      priority: 'high',
      when: { body: CLEANUP_MARKER },
      respond: { text: 'Cleanup run finished.' },
    },
  )

  const textAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Run With Text Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Inspect incoming run text (${TEXT_RUN_MARKER}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
    notifyWhenDone: false,
  })
  const textAutoWsId = textAuto.response.automation!.workspaceId

  try {
    await openAppAs(page, adminToken)

    // 1. UI Run Now with Text… starts a run whose first input receives the text as data.
    await clickWorkspaceMenuItem(page, textAutoWsId, 'Run Now with Text…')
    const textDialog = page.getByTestId('run-with-text-dialog')
    await expect(textDialog).toBeVisible()
    await expect(textDialog).toContainText('The agent gets this text as data, beside the instruction.')
    await expect(textDialog.getByTestId('run-with-text-send')).toHaveText('Run Now')
    await textDialog.getByRole('textbox').fill(FIRST_TEXT_PAYLOAD)
    await textDialog.getByTestId('run-with-text-send').click()
    await expect(textDialog).toBeHidden()

    await modelScript.waitForGate(TEXT_GATE)
    const firstReq = (await modelScript.status()).requests.find(r => r.rule === 'auto-text-first-msg')
    expect(JSON.stringify(firstReq?.body)).toContain('<leapmux-event>')
    expect(JSON.stringify(firstReq?.body)).toContain(FIRST_TEXT_PAYLOAD)

    // 2. A second Run Now with Text… while the manual run still works delivers it as a user message to the same agent.
    await clickWorkspaceMenuItem(page, textAutoWsId, 'Run Now with Text…')
    await expect(textDialog).toBeVisible()
    await expect(textDialog).toContainText('A run that you started still works. Its agent gets this text as your message, and no time limit stops this run any more.')
    await expect(textDialog.getByTestId('run-with-text-send')).toHaveText('Send')
    await textDialog.getByRole('textbox').fill(modelScript.prompt(SECOND_TEXT_PAYLOAD))
    await textDialog.getByTestId('run-with-text-send').click()
    await expect(textDialog).toBeHidden()

    await modelScript.releaseGate(TEXT_GATE)

    // Open the run tab and confirm only one run started, first message is From the Automation, second is a user message.
    await clickWorkspaceMenuItem(page, textAutoWsId, 'Show Runs…')
    const runsTab = automationTab(page, 'Run With Text Job')
    await expect(runsTab).toBeVisible()
    await expect(runsTab.locator('[data-testid^="automation-run-row-"]')).toHaveCount(1)
    await runsTab.locator('[data-testid^="automation-run-row-"]').first().getByRole('button', { name: 'Open', exact: true }).click()

    await expect(page.locator('[data-testid="automation-input"]:visible')).toHaveCount(1)
    await expect(page.locator('[data-testid="automation-event"]:visible')).toContainText(FIRST_TEXT_PAYLOAD)
    await expect(userBubbles(page).filter({ hasText: SECOND_TEXT_PAYLOAD })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: 'Handled second text as user message.' })).toHaveCount(1)

    // 3. Cleanup with keep_runs=1 closes older unpinned finished runs while keeping a pinned run.
    const cleanupAuto = await saveAutomationViaAPI(leapmuxServer, {
      name: 'Cleanup Retention Job',
      launch: {
        agentProvider: AgentProvider.CLAUDE_CODE,
        workingDir: repo,
        permissionPreset: PermissionPresetKind.BYPASS,
      },
      instruction: modelScript.prompt(`Run cleanup check (${CLEANUP_MARKER}).`),
      events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
      runLimitMs: BigInt(30 * 60 * 1000),
      notifyWhenDone: false,
    })
    const cleanupWsId = cleanupAuto.response.automation!.workspaceId
    // Pause so finished runs immediately release their programs and become eligible for cleanup.
    await changeAutomationStateViaAPI(leapmuxServer, cleanupAuto.automationId, AutomationChangeKind.PAUSE)

    const run1 = await runAutomationViaAPI(leapmuxServer, cleanupAuto.automationId, 'run-1-pinned')
    const run1Id = run1.run!.runId
    await retryUntilPass(async () => {
      const runs = await listAutomationRunsViaAPI(leapmuxServer, cleanupAuto.automationId, 10)
      expect(runs.runs.some(r => r.runId === run1Id && r.status === AutomationRunStatus.FINISHED && !r.programOpen)).toBe(true)
    })

    // Load the Automation's workspace layout so tabView holds run1's tab, then pin run1's tab via the UI run row menu.
    await openWorkspace(page, cleanupWsId)
    await clickWorkspaceMenuItem(page, cleanupWsId, 'Show Runs…')
    const cleanupTab = automationTab(page, 'Cleanup Retention Job')
    await expect(cleanupTab).toBeVisible()
    const run1Row = cleanupTab.getByTestId(`automation-run-row-${run1Id}`)
    await run1Row.getByTestId(`automation-run-menu-${run1Id}`).click()
    await page.getByRole('menuitem', { name: 'Pin Tab', exact: true }).click()
    await expect(run1Row).toContainText('Stays: its tab is pinned.')

    // Run 2 (unpinned) finishes, then set keep_runs=1 and run 3 (unpinned) finishes.
    const run2 = await runAutomationViaAPI(leapmuxServer, cleanupAuto.automationId, 'run-2-old')
    const run2Id = run2.run!.runId
    await retryUntilPass(async () => {
      const runs = await listAutomationRunsViaAPI(leapmuxServer, cleanupAuto.automationId, 10)
      expect(runs.runs.some(r => r.runId === run2Id && r.status === AutomationRunStatus.FINISHED && !r.programOpen)).toBe(true)
    })

    await setAutomationSettingsViaAPI(leapmuxServer, 1)

    const run3 = await runAutomationViaAPI(leapmuxServer, cleanupAuto.automationId, 'run-3-newest')
    const run3Id = run3.run!.runId
    await retryUntilPass(async () => {
      const runs = await listAutomationRunsViaAPI(leapmuxServer, cleanupAuto.automationId, 10)
      const r1 = runs.runs.find(r => r.runId === run1Id)
      const r2 = runs.runs.find(r => r.runId === run2Id)
      const r3 = runs.runs.find(r => r.runId === run3Id)
      expect(r1?.agentId).not.toBe('')
      expect(r2?.agentId).toBe('')
      expect(r3?.status).toBe(AutomationRunStatus.FINISHED)
      expect(r3?.agentId).not.toBe('')
    })

    await expect(cleanupTab.getByTestId(`automation-run-row-${run2Id}`)).toContainText('Tab closed')
    await expect(cleanupTab.getByTestId(`automation-run-row-${run1Id}`)).toContainText('Stays: its tab is pinned.')
  }
  finally {
    await modelScript.releaseGateIfHeld(TEXT_GATE)
    await setAutomationSettingsViaAPI(leapmuxServer, 10)
  }
})

test('pauses, resumes, renames, archives, and deletes an Automation from the UI', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  // Keep the scheduled start away from the check that selecting the row starts no run.
  const hour = String((new Date().getUTCHours() + 2) % 24).padStart(2, '0')
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-crud-'), 'crud-repo'))

  const auto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Lifecycle Watch',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
    },
    instruction: modelScript.prompt('Lifecycle check.'),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: `daily ${hour}:00`, timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const wsId = auto.response.automation!.workspaceId

  await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toHaveAttribute('data-active', 'true')
  const row = workspaceRow(page, wsId)
  await expect(row).toHaveAttribute('data-active', 'false')

  const time = row.getByTestId('workspace-automation-state')
  await expect(time).toContainText(/\d{2}:\d{2}/)
  await page.mouse.move(0, 0)
  await test.info().attach('automation-schedule', { body: await row.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
  await expect(time).toHaveAttribute('data-variant', 'secondary')
  await expectSidebarBadgeAtRight(row, time)
  await expectSidebarBadgeOverlay(row, time, row.getByTestId('workspace-row-menu-trigger'))

  // Opening the Automation shows its schedule in the tab without starting a run.
  await expect(row.locator('.lucide-dot')).toBeVisible()
  await expect(visibleLauncher(page)).toHaveCount(0)
  await workspaceRowTitle(page, wsId).click()
  await expect(row).toHaveAttribute('data-active', 'true')
  const tab = page.getByTestId('automation-tab').filter({ visible: true })
  await expect(tab.getByRole('heading', { name: 'Lifecycle Watch' })).toBeVisible()
  await expect(visibleLauncher(page)).toHaveCount(0)
  await expect(tab).toContainText(`Daily at ${hour}:00`)
  await expect(tab).toContainText('UTC')
  await expect(tab).toContainText('Next run')
  await expect(tab).toContainText((await time.textContent())!.slice(-5))
  expect((await listAutomationRunsViaAPI(leapmuxServer, auto.automationId)).runs).toHaveLength(0)
  await page.mouse.move(0, 0)
  await expect(tab.getByTestId('automation-runs-empty')).toBeVisible()
  await expect(tab.getByRole('radio', { name: 'Runs' })).toBeChecked()
  const viewport = page.viewportSize()!
  const snapshot = async (name: string) => {
    expect(await tab.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await expect(tab.getByTestId('automation-summary')).toBeInViewport({ ratio: 1 })
    await expect(tab.getByRole('button', { name: 'Run Now', exact: true })).toBeInViewport({ ratio: 1 })
    await test.info().attach(name, { body: await tab.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
  }
  await snapshot('automation-workspace')
  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  const top = (await section.boundingBox())!
  const last = (await row.boundingBox())!
  await test.info().attach('automation-sidebar', {
    body: await page.screenshot({ clip: { ...top, height: last.y + last.height - top.y + 8 }, animations: 'disabled' }),
    contentType: 'image/png',
  })
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await snapshot('automation-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 320, height: 740 })
  await snapshot('automation-phone')
  await page.setViewportSize({ width: 320, height: 360 })
  await tab.getByTestId('automation-runs-footer').getByRole('button', { name: 'Change…' }).scrollIntoViewIfNeeded()
  await expect(tab.getByTestId('automation-runs-footer')).toBeInViewport()
  await tab.getByRole('radio', { name: 'Configuration' }).click()
  const form = tab.getByTestId('automation-configuration')
  await expect(form.getByLabel('Name', { exact: true })).toHaveValue('Lifecycle Watch')
  await form.getByRole('radio', { name: 'Tell Me' }).click()
  await expect(form.getByTestId('automation-save')).toBeInViewport({ ratio: 1 })
  await page.setViewportSize(viewport)
  await tab.getByRole('radio', { name: 'Versions' }).click()
  await expect(tab.getByTestId('automation-versions')).toContainText('No earlier versions.')
  await clickWorkspaceMenuItem(page, wsId, 'Edit…')
  await expect(form.getByRole('radio', { name: 'Tell Me' })).toBeChecked()
  await form.getByRole('button', { name: 'Cancel', exact: true }).click()
  await page.getByRole('dialog', { name: 'Discard Your Changes' }).getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(tab.getByRole('radio', { name: 'Runs' })).toBeChecked()

  // Pause
  await clickWorkspaceMenuItem(page, wsId, 'Pause')
  await expect(time).toHaveText('Paused')
  await expect(tab).toContainText('Paused')
  await expect(tab.getByRole('button', { name: 'Run Now' })).toBeEnabled()
  await test.info().attach('automation-paused', { body: await tab.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
  await expect(time).not.toHaveAttribute('data-variant', 'secondary')

  // Resume
  await clickWorkspaceMenuItem(page, wsId, 'Resume')
  await expect(time).toContainText(/\d{2}:\d{2}/)
  await expect(time).toHaveAttribute('data-variant', 'secondary')
  await expect(tab).not.toContainText('Paused')

  // Rename
  await clickWorkspaceMenuItem(page, wsId, 'Rename')
  const renameInput = row.locator('input')
  await renameInput.fill('Lifecycle Watch Renamed')
  await renameInput.press('Enter')
  await expect(workspaceRowTitle(page, wsId)).toHaveText('Lifecycle Watch Renamed')
  await expect(tab.getByRole('heading', { name: 'Lifecycle Watch Renamed' })).toBeVisible()

  // Archive
  await archiveWorkspaceViaUI(page, wsId)

  // Archived workspaces still offer a read-only dialog.
  await clickWorkspaceMenuItem(page, wsId, 'Show Runs…')
  const archived = page.getByRole('dialog', { name: 'Lifecycle Watch Renamed' })
  await expect(archived.getByTestId('automation-runs-empty')).toBeVisible()
  await expect(archived.getByRole('button', { name: 'Run Now' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(archived).toBeHidden()

  // Delete from Archived
  await clickWorkspaceMenuItem(page, wsId, 'Delete Automation…')
  const delDialog = page.getByTestId('delete-automation-dialog')
  await expect(delDialog).toBeVisible()
  await delDialog.getByRole('button', { name: 'Delete', exact: true }).click()
  await delDialog.getByRole('button', { name: 'Confirm?' }).click()
  await expect(delDialog).toBeHidden()
  await expect(workspaceRow(page, wsId)).toHaveCount(0)

  await retryUntilPass(async () => {
    const remaining = await listAutomationsViaAPI(leapmuxServer)
    expect(remaining.some(a => a.automationId === auto.automationId)).toBe(false)
  })
})

test('surfaces Waits for you and failed runs in Needs Attention for muted run tabs', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-muted-'), 'muted-repo'))

  const MUTED_ASK_START = 'AUTO_MUTED_ASK_START'
  const MUTED_FAIL_START = 'AUTO_MUTED_FAIL_START'

  await modelScript.rule(
    {
      name: 'auto-muted-ask-after-answer',
      priority: 'high',
      when: { body: 'call_auto_muted_question' },
      respond: { text: 'Answered muted question and finished.' },
    },
    {
      name: 'auto-muted-ask-question',
      priority: 'high',
      when: { body: 'call_auto_mute_for_ask' },
      respond: {
        toolCalls: [
          askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_muted_question', [
            {
              question: 'Should the muted automation proceed?',
              header: 'Proceed',
              options: [
                { label: 'Yes', description: 'Continue the run' },
                { label: 'No', description: 'Stop the run' },
              ],
            },
          ]),
        ],
      },
    },
    {
      name: 'auto-muted-ask-mute',
      priority: 'high',
      once: true,
      when: { body: MUTED_ASK_START },
      respond: {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_mute_for_ask', 'leapmux tab set-attention "id:$LEAPMUX_CONTROL_TAB_ID" muted'),
        ],
      },
    },
    {
      name: 'auto-muted-fail-error',
      priority: 'high',
      when: { body: 'call_auto_mute_for_fail' },
      respond: { error: { status: 400, code: 'invalid_request_error', message: 'Mock request error' } },
    },
    {
      name: 'auto-muted-fail-mute',
      priority: 'high',
      once: true,
      when: { body: MUTED_FAIL_START },
      respond: {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_mute_for_fail', 'leapmux tab set-attention "id:$LEAPMUX_CONTROL_TAB_ID" muted'),
        ],
      },
    },
  )

  const askAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Muted Question Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Mute self and ask the user (${MUTED_ASK_START}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })

  const failAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Muted Failing Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Mute self then fail (${MUTED_FAIL_START}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })

  const otherWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Focus Elsewhere')
  await gotoWorkspace(page, adminToken, otherWs)

  // 1. Muted run tab asking a question -> Needs Attention shows "Waits for you" at the Automation.
  await runAutomationViaAPI(leapmuxServer, askAuto.automationId)
  const waitsRow = needsAttentionRows(page).filter({ hasText: 'Muted Question Job' })
  await expect(waitsRow).toHaveCount(1)
  await expect(waitsRow).toContainText('Waits for you')

  await waitsRow.getByRole('button', { name: 'Open', exact: true }).click()
  const banner = await waitForControlBanner(page)
  await expect(banner).toContainText('Should the muted automation proceed?')
  await banner.getByTestId('question-option-Yes').click()
  await controlButton(page, 'submit').click()

  await expect(waitsRow).toHaveCount(0)
  await expect(assistantBubbles(page).filter({ hasText: 'Answered muted question and finished.' })).toHaveCount(1)

  // 2. Failed run in a muted tab -> one entry at the Automation, Open clears it.
  await gotoWorkspace(page, adminToken, otherWs)
  await runAutomationViaAPI(leapmuxServer, failAuto.automationId)
  const failedRow = needsAttentionRows(page).filter({ hasText: 'Muted Failing Job' })
  await expect(failedRow).toHaveCount(1)
  await expect(failedRow).toContainText('A run failed')

  await failedRow.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(failedRow).toHaveCount(0)
})

test('handles Quiet vs Tell Me alerts and turn-end sounds across separate pages', async ({ browser, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, adminUserId } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-sound-'), 'sound-repo'))
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['agent:write', 'worker:read', 'workspace:read'] })
  const otherWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Other Focus')

  const QUIET_FINISH_MARKER = 'AUTO_SOUND_QUIET_FINISH'
  const QUIET_USER_MSG = 'AUTO_SOUND_QUIET_USER_MSG'
  const QUIET_QUESTION_START = 'AUTO_SOUND_QUIET_ASK'
  const TELL_FINISH_MARKER = 'AUTO_SOUND_TELL_FINISH'

  await modelScript.rule(
    {
      name: 'auto-sound-quiet-user-reply',
      priority: 'high',
      once: true,
      when: { user: QUIET_USER_MSG },
      respond: { text: 'Answered user after quiet run.' },
    },
    {
      name: 'auto-sound-quiet-done',
      priority: 'high',
      once: true,
      when: { body: 'call_auto_sound_quiet' },
      respond: { text: 'Quiet run done.' },
    },
    {
      name: 'auto-sound-quiet',
      priority: 'high',
      once: true,
      when: { body: QUIET_FINISH_MARKER },
      respond: { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_sound_quiet', 'echo quiet')] },
    },
    {
      name: 'auto-sound-quiet-ask',
      priority: 'high',
      once: true,
      when: { body: QUIET_QUESTION_START },
      respond: {
        toolCalls: [
          askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_sound_ask', [
            {
              question: 'Confirm quiet run step?',
              header: 'Confirm',
              options: [
                { label: 'Proceed', description: 'Continue' },
                { label: 'Cancel', description: 'Abort' },
              ],
            },
          ]),
        ],
      },
    },
    {
      name: 'auto-sound-tell-done',
      priority: 'high',
      once: true,
      when: { body: 'call_auto_sound_tell' },
      respond: { text: 'Tell Me run done.' },
    },
    {
      name: 'auto-sound-tell',
      priority: 'high',
      once: true,
      when: { body: TELL_FINISH_MARKER },
      respond: { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'call_auto_sound_tell', 'echo tell')] },
    },
  )

  const quietAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Quiet Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Run quietly (${QUIET_FINISH_MARKER}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 08:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
    notifyWhenDone: false,
  })
  const quietQuestionAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Quiet Question Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Ask a question in a quiet run (${QUIET_QUESTION_START}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 08:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
    notifyWhenDone: false,
  })
  const tellAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Tell Me Job',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.BYPASS,
    },
    instruction: modelScript.prompt(`Tell me when done (${TELL_FINISH_MARKER}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 08:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
    notifyWhenDone: true,
  })

  // Page 1: Quiet run -> 0 sounds and 0 Ready alerts; after a user message -> Ready alert appears.
  await withExtraClients(browser, leapmuxServer, 1, async ([quietPage]) => {
    await openArmedClient(quietPage, adminToken, otherWs, adminUserId)
    const cursor = await soundReceiptCursor(quietPage)
    const run = await runAutomationViaAPI(leapmuxServer, quietAuto.automationId)
    let runAgentId = ''
    await retryUntilPass(async () => {
      const runs = await listAutomationRunsViaAPI(leapmuxServer, quietAuto.automationId, 10)
      const found = runs.runs.find(r => r.runId === run.run?.runId && r.endedAt)
      expect(found).toBeDefined()
      runAgentId = found!.agentId
    })
    await waitForIdleSoundReceipt(quietPage, { agentId: runAgentId, after: cursor })
    expect(await readDings(quietPage), 'quiet finished run plays no turn-end sound').toBe(0)
    await expect(needsAttentionRows(quietPage).filter({ hasText: 'Quiet Job' })).toHaveCount(0)

    // User writes to the quiet run's agent -> now it produces a Ready entry in Needs Attention.
    await runCLI(cli, ['agent', 'send', runAgentId, modelScript.prompt(`User follow-up (${QUIET_USER_MSG}).`), '--wait'])
    const readyAfterUser = needsAttentionRows(quietPage).filter({ hasText: 'Quiet Job' })
    await expect(readyAfterUser).toBeVisible()
    await expect(readyAfterUser).toContainText('Ready')
  })

  // Page 2: Quiet run asking a question -> 1 turn-end sound.
  await withExtraClients(browser, leapmuxServer, 1, async ([questionPage]) => {
    await openArmedClient(questionPage, adminToken, otherWs, adminUserId)
    const run = await runAutomationViaAPI(leapmuxServer, quietQuestionAuto.automationId)
    await expect.poll(() => readDings(questionPage)).toBe(1)
    await stopAutomationRunViaAPI(leapmuxServer, run.run!.runId)
  })

  // Page 3: Tell Me run -> 1 turn-end sound and a Ready entry in Needs Attention.
  await withExtraClients(browser, leapmuxServer, 1, async ([tellPage]) => {
    await openArmedClient(tellPage, adminToken, otherWs, adminUserId)
    const run = await runAutomationViaAPI(leapmuxServer, tellAuto.automationId)
    await retryUntilPass(async () => {
      const runs = await listAutomationRunsViaAPI(leapmuxServer, tellAuto.automationId, 10)
      expect(runs.runs.some(r => r.runId === run.run?.runId && r.endedAt)).toBe(true)
    })
    await expect.poll(() => readDings(tellPage)).toBe(1)
    const readyRow = needsAttentionRows(tellPage).filter({ hasText: 'Tell Me Job' })
    await expect(readyRow).toBeVisible()
    await expect(readyRow).toContainText('Ready')
  })
})

test('opens Tidy Up Regularly… from the Memory tab, saves Automation, and runs tidy-next across two repositories', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const baseDir = createTestDirectory('auto-tidy-ui-')
  const repoA = realpathSync(createGitRepo(baseDir, 'repo-alpha'))
  git(repoA, ['remote', 'add', 'origin', 'git@github.com:acme/repo-alpha.git'])
  const repoB = realpathSync(createGitRepo(baseDir, 'repo-beta'))
  git(repoB, ['remote', 'add', 'origin', 'git@github.com:acme/repo-beta.git'])

  await setMemoryViaAPI(leapmuxServer, true)
  const keyA = 'github.com/acme/repo-alpha'
  const keyB = 'github.com/acme/repo-beta'
  await addMemoryEntryViaAPI(leapmuxServer, 'Alpha note 1', 'Alpha fact one.', repositoryLevel(keyA))
  await addMemoryEntryViaAPI(leapmuxServer, 'Alpha note 2', 'Alpha fact two.', repositoryLevel(keyA))

  // Have an agent save an unconfirmed entry in repo-beta so the tidying agent can edit it directly.
  const helperWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Seed Beta')
  await modelScript.rule(
    {
      name: 'seed-beta-done',
      priority: 'high',
      when: { body: 'call_seed_beta_mem' },
      respond: { text: 'Saved unconfirmed beta entry.' },
    },
    {
      name: 'seed-beta-start',
      priority: 'high',
      when: { body: 'SEED_BETA_ENTRY_PROMPT' },
      respond: {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'call_seed_beta_mem', 'leapmux memory create "Old beta detail." --title "Beta unconfirmed" --level repository'),
        ],
      },
    },
  )
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['memory:write', 'automation:write', 'agent:write', 'worker:read', 'workspace:read'] })
  const seederId = await openAgentViaAPI(leapmuxServer, helperWs, deliberateWorkingDir(repoB, 'seed beta unconfirmed entry'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Beta Seeder',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, helperWs, 1)
  await runCLI(cli, ['agent', 'send', seederId, modelScript.prompt('Save beta fact (SEED_BETA_ENTRY_PROMPT).')])
  let betaEntryId = ''
  await retryUntilPass(async () => {
    const listed = await runCLI(cli, ['memory', 'list', '--level', `repository:${keyB}`]) as { entries: Array<{ id: string, title: string }> }
    const found = listed.entries.find(e => e.title === 'Beta unconfirmed')
    expect(found).toBeDefined()
    betaEntryId = found!.id
  })

  // Script the tidying run: call tidy-next, edit the unconfirmed beta entry, and propose moving it to user.
  await modelScript.rule(
    {
      name: 'tidy-run-finish',
      priority: 'high',
      when: { body: 'call_tidy_run_act' },
      respond: { text: 'Tidied memory and proposed move to You.' },
    },
    {
      name: 'tidy-run-start',
      priority: 'high',
      when: { body: 'tidy-next' },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_tidy_run_act',
            `leapmux memory tidy-next && leapmux memory edit ${betaEntryId.slice(0, 8)} --replace "Old beta detail." --with "Updated beta detail." && leapmux memory move ${betaEntryId.slice(0, 8)} --to user`,
          ),
        ],
      },
    },
  )

  await openAppAs(page, adminToken)
  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, section.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  const memory = page.getByTestId('memory-tab')
  await expect(memory).toBeVisible()
  const level = memory.getByTestId('memory-levels').getByRole('button', { name: /repo-alpha/ })
  await level.click()
  await expect(level).toHaveAttribute('aria-current', 'true')
  await memory.getByRole('button', { name: 'Tidy Up Regularly…' }).click()
  const autoDialog = page.getByTestId('automation-dialog')
  await expect(autoDialog).toBeVisible()
  // Append the modelScript prompt marker to the pre-filled instruction so the mock model routes the run to this test.
  const instructionBox = automationInstructionEditor(autoDialog)
  const currentInstruction = (await instructionBox.textContent()) ?? ''
  await instructionBox.fill(modelScript.prompt(currentInstruction))
  await autoDialog.getByTestId('automation-save').click()
  await expect(autoDialog).toBeHidden()
  await expect(memory).toBeVisible()
  await expect(level).toHaveAttribute('aria-current', 'true')

  const tidyRow = page.locator('[data-testid^="workspace-item-"]:visible').filter({ hasText: /Tidy up the memory/i }).first()
  await expect(tidyRow).toBeVisible()
  await expect(tidyRow.getByTestId('workspace-automation-state')).toContainText(/\d{2}:\d{2}/)

  const tidyAuto = (await listAutomationsViaAPI(leapmuxServer)).find(a => /Tidy up the memory/i.test(a.name))!
  expect(tidyAuto).toBeDefined()
  await clickWorkspaceMenuItem(page, tidyAuto.workspaceId, 'Run Now')

  // Verify the move question stands in Needs Attention and the edit took effect on repo-beta.
  await expect(needsAttentionRows(page).filter({ hasText: /Beta unconfirmed|Move/i })).toBeVisible()
  await retryUntilPass(async () => {
    const entry = await runCLI(cli, ['memory', 'get', betaEntryId]) as { text: string }
    expect(entry.text).toBe('Updated beta detail.')
  })
})

test('runs an Automation whose role has two agents by starting the first allowed agent', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('auto-two-agent-role-'), 'dual-role-repo'))
  const ROLE_MARKER = 'AUTO_DUAL_ROLE_MARKER'
  await setMemoryViaAPI(leapmuxServer, true)
  const roleId = await addMemoryRoleViaAPI(leapmuxServer, {
    name: 'Dual Checker',
    instructions: 'Check the build and report concisely.',
    agents: [
      {
        provider: AgentProvider.CLAUDE_CODE,
        effort: 'high',
        permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS },
      },
      {
        provider: AgentProvider.CODEX,
        effort: 'medium',
        permissions: { case: 'permissionPreset', value: PermissionPresetKind.BYPASS },
      },
    ],
  })

  await modelScript.rule({
    name: 'auto-dual-role-reply',
    priority: 'high',
    when: { body: ROLE_MARKER },
    respond: { text: 'First role agent completed the Automation run.' },
  })

  const auto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Dual Role Automation',
    launch: {
      agentProvider: AgentProvider.UNSPECIFIED,
      workingDir: repo,
      roleId,
    },
    instruction: modelScript.prompt(`Run the dual role check (${ROLE_MARKER}).`),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const autoWsId = auto.response.automation!.workspaceId

  await openAppAs(page, adminToken)
  const started = await runAutomationViaAPI(leapmuxServer, auto.automationId)
  const runId = started.run!.runId

  await retryUntilPass(async () => {
    const runs = await listAutomationRunsViaAPI(leapmuxServer, auto.automationId, 10)
    const row = runs.runs.find(r => r.runId === runId)
    expect(row?.status).toBe(AutomationRunStatus.FINISHED)
    expect(row?.lastReply).toContain('First role agent completed the Automation run.')
  })

  const status = await modelScript.status()
  const matched = status.requests.find(r => r.rule === 'auto-dual-role-reply')
  expect(matched).toBeDefined()
  expect(matched?.protocol).toBe('anthropic-messages')
  expect(JSON.stringify(matched?.body)).toContain('Check the build and report concisely.')

  await clickWorkspaceMenuItem(page, autoWsId, 'Show Runs…')
  const runsTab = automationTab(page, 'Dual Role Automation')
  await expect(runsTab.getByTestId(`automation-run-row-${runId}`)).toContainText('First role agent completed the Automation run.')
})
