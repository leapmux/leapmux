import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { openLocalDraft } from './helpers/localDraft'
import { askQuestions } from './helpers/nativeQuestion'
import { backgroundTaskRows, expandBackgroundTasksSection } from './helpers/subagentRegistry'
import { tabIdSelector } from './helpers/tabSelectors'
import { armTurnEndSound, expectDoorbellCount, sendToolUsingTurn, waitForIdleSoundReceipt } from './helpers/turnEndSound'
import { controlBanner, loginViaToken, openWorkspace, tabById, waitForControlBanner } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

function sidebarTab(page: Page, id: string) {
  return page.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(id)}:visible`).first()
}

test('keeps completion quiet for a hidden child and shows its input attention', async ({ page, leapmuxServer, modelScript }) => {
  const { adminToken, adminUserId, dataDir, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'child-notifications')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Child notification policy')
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
  ]) as { id: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    root.id,
    ...launchArgs,
    '--title',
    'Notification child',
  ]) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')
  const rootTab = tabById(page, root.id)
  const childTab = tabById(page, child.id)
  const rootRow = sidebarTab(page, root.id)
  const childRow = sidebarTab(page, child.id)
  const disclosure = rootRow.getByRole('button', { name: 'Child tabs of Notification root' })
  await expect(disclosure).toHaveAttribute('aria-expanded', 'true')
  await expect(childRow).toHaveAttribute('data-parent-tab-id', root.id)

  await childTab.click()
  const childGate = 'finish-hidden-child'
  try {
    const boundary = await sendToolUsingTurn(page, modelScript, { answerGate: childGate })
    expect(boundary.agentId).toBe(child.id)
    await rootTab.click()
    await expect(rootTab).toHaveAttribute('aria-selected', 'true')
    await disclosure.click()
    await expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    await expect(childRow).toHaveCount(0)
    await modelScript.releaseGate(childGate)
    await waitForIdleSoundReceipt(page, boundary)

    await expectDoorbellCount(page, 0)
    await expect(childTab.getByTestId('tab-notification')).toHaveCount(0)
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await disclosure.click()
    await expect(childRow).toBeVisible()
    await expect(childRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
  }
  finally {
    await modelScript.releaseGateIfHeld(childGate)
  }

  const rootGate = 'finish-hidden-root'
  try {
    const boundary = await sendToolUsingTurn(page, modelScript, { answerGate: rootGate })
    expect(boundary.agentId).toBe(root.id)
    await childTab.click()
    await expect(childTab).toHaveAttribute('aria-selected', 'true')
    await modelScript.releaseGate(rootGate)
    await waitForIdleSoundReceipt(page, boundary)

    await expectDoorbellCount(page, 1)
    await expect(rootTab.getByTestId('tab-notification')).toBeVisible()
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toBeVisible()
  }
  finally {
    await modelScript.releaseGateIfHeld(rootGate)
  }

  const local = await openLocalDraft(page, 'Preserve text while revealing a child notification')
  await childTab.click()
  const promptGate = 'ask-hidden-child'
  try {
    await askQuestions({ page, modelScript, provider: AgentProvider.CLAUDE_CODE }, [
      {
        question: 'Which branch should I use?',
        header: 'Branch',
        options: [
          { label: 'Main', description: 'Use the main branch' },
          { label: 'Feature', description: 'Use the feature branch' },
        ],
      },
    ], { gate: promptGate })
    await rootTab.click()
    await expect(rootTab.getByTestId('tab-notification')).toHaveCount(0)
    await disclosure.click()
    await expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    await modelScript.releaseGate(promptGate)

    await expect(childTab.getByTestId('tab-notification')).toBeVisible()
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toBeVisible()
    await expect(controlBanner(page)).toHaveCount(0)
    await expandBackgroundTasksSection(page)
    const childTask = backgroundTaskRows(page, { kind: 'subagent', taskId: `tab:${child.id}` }).first()
    await expect(childTask).toHaveAttribute('data-child-tab-id', child.id)
    await expect(childTask).toContainText('Waiting for input')
    await expectDoorbellCount(page, 1)

    await disclosure.click()
    await expect(rootRow.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(childRow.getByTestId('sidebar-tab-notification')).toBeVisible()
    await childTask.click()
    await expect(childTab).toHaveAttribute('aria-selected', 'true')
    await expect(await waitForControlBanner(page)).toContainText('Which branch should I use?')

    await local.getByRole('tab').click()
    await expect(controlBanner(page)).toHaveCount(0)
    await childRow.click()
    await expect(local.getByRole('tab')).toHaveAttribute('aria-selected', 'false')
    await expect(childTab).toHaveAttribute('aria-selected', 'true')
    await expect(await waitForControlBanner(page)).toContainText('Which branch should I use?')
  }
  finally {
    await modelScript.releaseGateIfHeld(promptGate)
  }
})
