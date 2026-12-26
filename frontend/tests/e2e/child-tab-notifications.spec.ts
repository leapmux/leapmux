import type { Locator, Page } from '@playwright/test'
import type { CLIConfigDir } from './helpers/cli'
import type { ModelScript } from './helpers/modelScriptFixture'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { openLocalDraft } from './helpers/localDraft'
import { askUserQuestionToolCall, bashToolCall } from './helpers/providerToolCalls'
import { backgroundTaskRows, expandBackgroundTasksSection } from './helpers/subagentRegistry'
import { tabIdSelector } from './helpers/tabSelectors'
import {
  armTurnEndSound,
  expectDoorbellCount,
  sendToolUsingTurn,
  soundReceiptCursor,
  TOOL_USING_PROMPT,
  waitForIdleSoundReceipt,
} from './helpers/turnEndSound'
import {
  clickContextMenuItem,
  controlBanner,
  loginViaToken,
  needsAttentionRows,
  openWorkspace,
  tabById,
  waitForControlBanner,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

function sidebarTab(page: Page, id: string): Locator {
  return page.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(id)}:visible`).first()
}

async function setTabAttentionViaMenu(
  page: Page,
  target: Locator,
  mode: 'normal' | 'delegated' | 'muted',
): Promise<void> {
  await expect(async () => {
    await target.click({ button: 'right' })
    const submenuTrigger = page.locator('[data-testid="tab-menu-attention"]:visible').first()
    await submenuTrigger.click()
    const option = page.locator(`[data-testid="tab-menu-attention-${mode}"]:visible`).first()
    await option.click()
  }).toPass()
}

let cliToolCallCounter = 0

async function sendCLIToolUsingTurn(
  page: Page,
  cli: CLIConfigDir,
  modelScript: ModelScript,
  agentId: string,
  gate?: string,
) {
  const after = await soundReceiptCursor(page)
  const callId = `pwd-call-${++cliToolCallCounter}`
  const start = await modelScript.queue(
    {
      toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, callId, 'pwd')],
    },
    {
      text: 'The working directory is above.',
      ...(gate === undefined ? {} : { gate }),
    },
  )
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt(TOOL_USING_PROMPT)])
  await modelScript.waitForSteps(start + 2)
  return { agentId, after }
}

async function waitForPendingRequest(cli: CLIConfigDir, agentId: string): Promise<string> {
  let requestId = ''
  await expect.poll(async () => {
    const { requests } = await runCLI(cli, ['agent', 'requests', agentId]) as {
      requests: Array<{ id: string }>
    }
    requestId = requests[0]?.id ?? ''
    return requests.length
  }).toBe(1)
  return requestId
}

test('defaults CLI children to delegated, fails open when parent goes idle, and clears escalated UI surfaces on CLI answer', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken, adminUserId, dataDir, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'child-notifications-delegated')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Delegated child notifications')
  const launchArgs = [
    '--worker',
    workerId,
    '--dir',
    repo,
    '--provider',
    'claude',
  ]
  const root = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    ...launchArgs,
    '--title',
    'Notification root',
  ]) as { id: string, attention_mode: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    root.id,
    ...launchArgs,
    '--title',
    'Notification child',
  ]) as { id: string, attention_mode: string }
  expect(root.attention_mode).toBe('normal')
  expect(child.attention_mode).toBe('delegated')
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')

  const rootTab = tabById(page, root.id)
  const childTab = tabById(page, child.id)
  const rootRow = sidebarTab(page, root.id)
  const childRow = sidebarTab(page, child.id)
  const disclosure = rootRow.getByRole('button', { name: 'Child Tabs of Notification root' })
  await expect(disclosure).toHaveAttribute('aria-expanded', 'true')
  await expect(childRow).toHaveAttribute('data-parent-tab-id', root.id)

  // Both WorkspaceTabTree and TabBar show the delegated indicator on the CLI child.
  await expect(childRow).toHaveAttribute('data-attention-mode', 'delegated')
  await expect(childRow.locator('[data-testid="tab-attention-mode"][data-attention-mode="delegated"]')).toBeVisible()
  await expect(childTab).toHaveAttribute('data-attention-mode', 'delegated')
  await expect(childTab.locator('[data-testid="tab-attention-mode"][data-attention-mode="delegated"]')).toBeVisible()
  await expect(rootRow.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)
  await expect(rootTab.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)

  // 1. CLI-driven completion stays quiet on all surfaces (no doorbell, dot, roll-up, or Needs Attention).
  await rootTab.click()
  await expect(rootTab).toHaveAttribute('aria-selected', 'true')
  await disclosure.click()
  await expect(disclosure).toHaveAttribute('aria-expanded', 'false')
  await expect(childRow).toHaveCount(0)

  const childGate = 'finish-delegated-child'
  try {
    const boundary = await sendCLIToolUsingTurn(page, cli, modelScript, child.id, childGate)
    await modelScript.releaseGate(childGate)
    await waitForIdleSoundReceipt(page, boundary)

    await expectDoorbellCount(page, 0)
    await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(needsAttentionRows(page).filter({ hasText: 'Notification child' })).toHaveCount(0)

    await disclosure.click()
    await expect(childRow).toBeVisible()
    await expect(childRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  }
  finally {
    await modelScript.releaseGateIfHeld(childGate)
  }

  // 2. Live question is suppressed while parent is WORKING, then fails open after parent settles to IDLE.
  const parentGate = 'keep-parent-working'
  try {
    await modelScript.queue({ text: 'Parent turn complete.', gate: parentGate })
    await runCLI(cli, ['agent', 'send', root.id, modelScript.prompt('Hold parent working while child asks.')])
    await modelScript.waitForGate(parentGate)

    await disclosure.click()
    await expect(disclosure).toHaveAttribute('aria-expanded', 'false')

    await modelScript.fallback({ text: 'Thanks for answering the question.' })
    await modelScript.queue({
      toolCalls: [
        askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'delegated-question', [
          {
            question: 'Which branch should I use?',
            header: 'Branch',
            options: [
              { label: 'Main', description: 'Use the main branch' },
              { label: 'Feature', description: 'Use the feature branch' },
            ],
          },
        ]),
      ],
    })
    await runCLI(cli, ['agent', 'send', child.id, modelScript.prompt('Ask which branch to use.')])
    const requestId = await waitForPendingRequest(cli, child.id)

    // While parent is WORKING: background task shows the live request, but human surfaces stay quiet.
    await expandBackgroundTasksSection(page)
    const childTask = backgroundTaskRows(page, { kind: 'subagent', taskId: `tab:${child.id}` }).first()
    await expect(childTask).toHaveAttribute('data-child-tab-id', child.id)
    await expect(childTask).toContainText('Waiting for input')
    await expectDoorbellCount(page, 0)
    await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(rootTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(needsAttentionRows(page).filter({ hasText: 'Notification child' })).toHaveCount(0)
    await expect(controlBanner(page)).toHaveCount(0)

    // Release parent turn so parent goes IDLE -> after 5s fail-open grace, live question surfaces and rings doorbell.
    await modelScript.releaseGate(parentGate)
    await expect(needsAttentionRows(page).filter({ hasText: 'Notification child' })).toBeVisible()
    await expect(childTab.getByTestId('tab-notification')).toBeVisible()
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toBeVisible()
    await expectDoorbellCount(page, 1)

    // Expanding parent moves the dot from the collapsed parent row to the child row.
    await disclosure.click()
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(childRow.getByTestId('sidebar-tab-notification')).toBeVisible()

    // Preserving a local draft while clicking the child's sidebar row or task row clears the draft overlay and reveals its live question banner.
    const local = await openLocalDraft(page, 'Preserve text while revealing a delegated fail-open child')
    await local.getByRole('tab').click()
    await expect(controlBanner(page)).toHaveCount(0)
    await childRow.click()
    await expect(childTab).toHaveAttribute('aria-selected', 'true')
    await expect(await waitForControlBanner(page)).toContainText('Which branch should I use?')
    await rootTab.click()
    await childTask.click()
    await expect(childTab).toHaveAttribute('aria-selected', 'true')
    await expect(await waitForControlBanner(page)).toContainText('Which branch should I use?')
    await local.getByRole('tab').click()
    await expect(controlBanner(page)).toHaveCount(0)

    // Answering via CLI clears the live request and leaves all UI notification surfaces clear.
    const afterAnswer = await soundReceiptCursor(page)
    await runCLI(cli, ['agent', 'answer', child.id, requestId, '--option', '1'])
    await waitForIdleSoundReceipt(page, { agentId: child.id, after: afterAnswer })
    await expect(needsAttentionRows(page).filter({ hasText: 'Notification child' })).toHaveCount(0)
    await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(childRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  }
  finally {
    await modelScript.releaseGateIfHeld(parentGate)
  }
})

test('promotes a delegated child to normal on direct UI input without flooding historical events', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken, adminUserId, dataDir, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'child-notifications-takeover')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Delegated takeover')
  const launchArgs = [
    '--worker',
    workerId,
    '--dir',
    repo,
    '--provider',
    'claude',
  ]
  const root = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    ...launchArgs,
    '--title',
    'Takeover root',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    root.id,
    ...launchArgs,
    '--title',
    'Takeover child',
  ]) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')

  const rootTab = tabById(page, root.id)
  const childTab = tabById(page, child.id)
  const childRow = sidebarTab(page, child.id)

  await expect(childRow).toHaveAttribute('data-attention-mode', 'delegated')
  await expect(childTab).toHaveAttribute('data-attention-mode', 'delegated')

  // Generate an unacked historical COMPLETED event while delegated and hidden.
  await rootTab.click()
  const historyBoundary = await sendCLIToolUsingTurn(page, cli, modelScript, child.id)
  await waitForIdleSoundReceipt(page, historyBoundary)
  await expectDoorbellCount(page, 0)
  await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)

  // Direct UI prompt promotes DELEGATED -> NORMAL and acks prior attentionSeq so no historical flood appears.
  await childTab.click()
  const takeoverGate = 'takeover-turn'
  try {
    const boundary = await sendToolUsingTurn(page, modelScript, { answerGate: takeoverGate })
    expect(boundary.agentId).toBe(child.id)

    await expect(childRow).toHaveAttribute('data-attention-mode', 'normal')
    await expect(childTab).toHaveAttribute('data-attention-mode', 'normal')
    await expect(childRow.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)
    await expect(childTab.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)

    // Hide the child while the turn is still in flight — historical CLI event must not resurface.
    await rootTab.click()
    await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(childRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(needsAttentionRows(page).filter({ hasText: 'Takeover child' })).toHaveCount(0)

    // Completing the promoted turn now rings the doorbell, sets the dot, and enters Needs Attention.
    await modelScript.releaseGate(takeoverGate)
    await waitForIdleSoundReceipt(page, boundary)
    await expectDoorbellCount(page, 1)
    await expect(childTab.getByTestId('tab-notification')).toBeVisible()
    await expect(childRow.getByTestId('sidebar-tab-notification')).toBeVisible()
    await expect(needsAttentionRows(page).filter({ hasText: 'Takeover child' })).toBeVisible()
  }
  finally {
    await modelScript.releaseGateIfHeld(takeoverGate)
  }
})

test('treats --attention normal and UI-opened children as normal and silences muted tabs unconditionally', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken, adminUserId, dataDir, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'child-notifications-normal-muted')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Normal and muted children')
  const launchArgs = [
    '--worker',
    workerId,
    '--dir',
    repo,
    '--provider',
    'claude',
  ]
  const root = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    ...launchArgs,
    '--title',
    'Policy root',
  ]) as { id: string }
  const normalChild = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    root.id,
    '--attention',
    'normal',
    ...launchArgs,
    '--title',
    'Normal child',
  ]) as { id: string, attention_mode: string }
  expect(normalChild.attention_mode).toBe('normal')
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')

  const rootTab = tabById(page, root.id)
  const normalChildTab = tabById(page, normalChild.id)
  const normalChildRow = sidebarTab(page, normalChild.id)

  await expect(normalChildRow).toHaveAttribute('data-attention-mode', 'normal')
  await expect(normalChildTab).toHaveAttribute('data-attention-mode', 'normal')
  await expect(normalChildRow.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)
  await expect(normalChildTab.locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)

  // Open a child tab via the UI context menu and confirm it defaults to NORMAL.
  await clickContextMenuItem(rootTab, page.getByRole('menuitem', { name: 'New Child Tab…' }))
  const launcher = page.locator('[data-testid="tab-launcher"]:visible')
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toBeHidden()
  const listedAfterUiChild = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as {
    tabs: Array<{ id: string, parent_tab_id: string, attention_mode: string }>
  }
  const uiChild = listedAfterUiChild.tabs.find(tab => tab.id !== root.id && tab.id !== normalChild.id)
  expect(uiChild).toMatchObject({ parent_tab_id: root.id, attention_mode: 'normal' })
  await expect(sidebarTab(page, uiChild!.id)).toHaveAttribute('data-attention-mode', 'normal')
  await expect(tabById(page, uiChild!.id)).toHaveAttribute('data-attention-mode', 'normal')
  await expect(sidebarTab(page, uiChild!.id).locator('[data-testid="tab-attention-mode"]')).toHaveCount(0)

  // 1. --attention normal child notifies normally on hidden completion.
  await rootTab.click()
  const normalBoundary = await sendCLIToolUsingTurn(page, cli, modelScript, normalChild.id)
  await waitForIdleSoundReceipt(page, normalBoundary)
  await expectDoorbellCount(page, 1)
  await expect(normalChildTab.getByTestId('tab-notification')).toBeVisible()
  await expect(normalChildRow.getByTestId('sidebar-tab-notification')).toBeVisible()
  await expect(needsAttentionRows(page).filter({ hasText: 'Normal child' })).toBeVisible()

  // 2. Switch to Muted via TabContextMenu (Notifications -> Muted).
  await setTabAttentionViaMenu(page, normalChildTab, 'muted')
  await expect(normalChildRow).toHaveAttribute('data-attention-mode', 'muted')
  await expect(normalChildRow.locator('[data-testid="tab-attention-mode"][data-attention-mode="muted"]')).toBeVisible()
  await expect(normalChildTab).toHaveAttribute('data-attention-mode', 'muted')
  await expect(normalChildTab.locator('[data-testid="tab-attention-mode"][data-attention-mode="muted"]')).toBeVisible()
  await expect(normalChildTab.getByTestId('tab-notification')).toHaveCount(0)
  await expect(normalChildRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  await expect(needsAttentionRows(page).filter({ hasText: 'Normal child' })).toHaveCount(0)

  // Reload to reset useAgentSettled's 60 s cooldown (spent by step 1) and the sound probe so step 3's
  // zero-doorbell assertion genuinely proves MUTED suppresses sound rather than cooldown throttling.
  await page.reload()
  await expect(rootTab).toBeVisible()
  await expect(normalChildRow).toHaveAttribute('data-attention-mode', 'muted')
  await expect(normalChildTab).toHaveAttribute('data-attention-mode', 'muted')
  await rootTab.click()

  // 3. Muted suppresses completion, Tier-2 error/exit, and live question unconditionally (no fail-open even with idle parent).
  const mutedCompletion = await sendCLIToolUsingTurn(page, cli, modelScript, normalChild.id)
  await waitForIdleSoundReceipt(page, mutedCompletion)
  await expectDoorbellCount(page, 0)
  await expect(normalChildTab.getByTestId('tab-notification')).toHaveCount(0)
  await expect(normalChildRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  await expect(needsAttentionRows(page).filter({ hasText: 'Normal child' })).toHaveCount(0)

  // Confirm the reloaded page's sound path is armed and the muted turn did not spend the 60 s cooldown.
  const rootCompletionAfterMute = await sendCLIToolUsingTurn(page, cli, modelScript, root.id)
  await waitForIdleSoundReceipt(page, rootCompletionAfterMute)
  await expectDoorbellCount(page, 1)

  // Tier-2 error/exit on a muted child terminal stays reported by CLI --attention while every UI surface stays silent.
  const mutedTerminal = await runCLI(cli, [
    'terminal',
    'open',
    '--parent',
    root.id,
    '--attention',
    'muted',
    '--worker',
    workerId,
    '--dir',
    repo,
    '--title',
    'Muted shell',
  ]) as { id: string, attention_mode: string }
  expect(mutedTerminal.attention_mode).toBe('muted')
  const mutedTerminalTab = tabById(page, mutedTerminal.id)
  const mutedTerminalRow = sidebarTab(page, mutedTerminal.id)
  await expect(mutedTerminalRow).toHaveAttribute('data-attention-mode', 'muted')
  await expect(mutedTerminalTab).toHaveAttribute('data-attention-mode', 'muted')
  await rootTab.click()
  await runCLI(cli, ['terminal', 'run', mutedTerminal.id, 'exit 1'])
  await expect.poll(async () => {
    const listed = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId, '--attention']) as {
      tabs: Array<{ id: string, attention_mode: string, attention_reason?: string }>
    }
    return listed.tabs.find(tab => tab.id === mutedTerminal.id)
  }).toMatchObject({ attention_mode: 'muted', attention_reason: 'exited' })
  // Wait for the browser to observe the terminal exit from the Worker stream
  // before asserting that all notification surfaces remain silent.
  await expect(mutedTerminalTab).toHaveAttribute('data-terminal-status', String(TerminalStatus.EXITED))
  await expect(mutedTerminalRow).toHaveAttribute('data-terminal-status', String(TerminalStatus.EXITED))
  await expect(mutedTerminalTab.getByTestId('tab-notification')).toHaveCount(0)
  await expect(mutedTerminalRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  await expect(needsAttentionRows(page).filter({ hasText: 'Muted shell' })).toHaveCount(0)

  await modelScript.fallback({ text: 'Muted question answered.' })
  await modelScript.queue({
    toolCalls: [
      askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'muted-question', [
        {
          question: 'Should a muted tab notify?',
          header: 'Muted',
          options: [
            { label: 'No', description: 'Stay silent' },
            { label: 'Still no', description: 'Stay silent' },
          ],
        },
      ]),
    ],
  })
  await runCLI(cli, ['agent', 'send', normalChild.id, modelScript.prompt('Ask a question while muted.')])
  const mutedRequestId = await waitForPendingRequest(cli, normalChild.id)
  // Wait for the browser to observe the muted child's live request on rootTab's Background Tasks row
  // before asserting that all human notification surfaces remain silent (even past parent idle).
  await expandBackgroundTasksSection(page)
  const mutedChildTask = backgroundTaskRows(page, { kind: 'subagent', taskId: `tab:${normalChild.id}` }).first()
  await expect(mutedChildTask).toHaveAttribute('data-child-tab-id', normalChild.id)
  await expect(mutedChildTask).toContainText('Waiting for input')
  await expect(normalChildTab.getByTestId('tab-notification')).toHaveCount(0)
  await expect(normalChildRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  await expect(needsAttentionRows(page).filter({ hasText: 'Normal child' })).toHaveCount(0)
  // Prove no fail-open occurs by also verifying a second idle parent check after a short real round-trip.
  const listedMuted = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as {
    tabs: Array<{ id: string, attention_mode: string }>
  }
  expect(listedMuted.tabs.find(tab => tab.id === normalChild.id)).toMatchObject({ attention_mode: 'muted' })
  await expect(normalChildTab.getByTestId('tab-notification')).toHaveCount(0)
  await expect(normalChildRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  await expect(needsAttentionRows(page).filter({ hasText: 'Normal child' })).toHaveCount(0)
  await runCLI(cli, ['agent', 'answer', normalChild.id, mutedRequestId, '--option', '1'])
})
