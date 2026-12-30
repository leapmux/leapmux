/** The attention mode of a tab together with the snooze of its prompt and with the groups of the sidebar. */
import type { Page } from '@playwright/test'
import { realpathSync } from 'node:fs'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { attentionEntry } from './helpers/backgroundPrompt'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { askUserQuestionToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { clickRowMenuItem, openAppAs, openWorkspace, sidebarSectionHeader } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo, git } from './helpers/worktree'

async function groupByRepository(page: Page): Promise<void> {
  const header = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, header.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByTestId('sidebar-sort-workspace').filter({ visible: true }))
  await page.getByTestId('workspace-group-by-repository').click()
  await page.keyboard.press('Escape')
  await page.keyboard.press('Escape')
}

test('shows a delegated prompt and its dot only when the mode, the parent, and the snooze allow it', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = realpathSync(createGitRepo(createTestDirectory('attention-modes-'), 'payments-api'))
  git(repo, ['remote', 'add', 'origin', 'git@github.com:acme/payments-api.git'])
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Token refresh')
  const elsewhere = await createWorkspaceViaAPI(hubUrl, adminToken, 'A quick look')
  const open = async (title: string, ...place: string[]) => (await runCLI(cli, ['agent', 'open', ...place, '--worker', workerId, '--dir', repo, '--provider', 'claude', '--title', title]) as { id: string }).id
  const parent = await open('Planner', '--workspace', workspaceId)
  const child = await open('Reviewer', '--parent', parent)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  const setMode = (mode: 'normal' | 'delegated' | 'muted') => runCLI(cli, ['tab', 'set-attention', child, mode])

  // The user looks at another workspace, and the group of this one is closed.
  await openAppAs(page, adminToken)
  await openWorkspace(page, elsewhere)
  await groupByRepository(page)
  const group = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('workspace-repository-group').filter({ visible: true, hasText: 'payments-api' })
  const dot = group.getByTestId('sidebar-tab-notification')
  await group.getByRole('button').first().click()
  await expect(group.getByRole('button').first()).toHaveAttribute('aria-expanded', 'false')
  const entry = attentionEntry(page, child)

  const parentWorks = 'keep-the-planner-working'
  try {
    await modelScript.queue({ text: 'The plan is ready.', gate: parentWorks })
    await runCLI(cli, ['agent', 'send', parent, modelScript.prompt('Plan the change.')])
    await modelScript.waitForGate(parentWorks)
    await modelScript.fallback({ text: 'Thank you.' })
    await modelScript.queue({ toolCalls: [askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'which-branch', [{
      question: 'Which branch should I review?',
      header: 'Branch',
      options: [{ label: 'Main', description: 'The main branch' }, { label: 'Feature', description: 'The feature branch' }],
    }])] })
    await runCLI(cli, ['agent', 'send', child, modelScript.prompt('Ask which branch to review.')])
    await expect.poll(async () => (await runCLI(cli, ['agent', 'requests', child]) as { requests: unknown[] }).requests.length).toBe(1)

    // The parent works, so it answers for the child.
    await expect(entry).toHaveCount(0)
    await expect(dot).toHaveCount(0)

    await modelScript.releaseGate(parentWorks)
    await expect(entry).toBeVisible()
    // The parent finished, and its own dot would hide what the child does.
    const { tabs } = await runCLI(cli, ['tab', 'dismiss', parent]) as { tabs: { dismissed: boolean }[] }
    expect(tabs[0]!.dismissed).toBe(true)
    await expect(attentionEntry(page, parent)).toHaveCount(0)
    await expect(dot).toBeVisible()
  }
  finally {
    await modelScript.releaseGateIfHeld(parentWorks)
  }

  // A snooze hides the entry in the app and in the command line.
  await entry.getByRole('group', { name: 'Snooze' }).getByRole('button').first().click()
  await expect(entry).toHaveCount(0)
  const row = async () => (await runCLI(cli, ['tab', 'get', child]) as { attention_mode: string, snoozed_until?: string })
  expect(await row()).toMatchObject({ attention_mode: 'delegated', snoozed_until: expect.any(String) })

  // The snooze ends while the tab is muted, so the entry stays away until another mode shows it.
  await setMode('muted')
  await expect(dot).toHaveCount(0)
  await runCLI(cli, ['tab', 'snooze', child, '--duration', '1s'])
  await expect.poll(async () => (await row()).snoozed_until).toBeUndefined()
  await expect(entry).toHaveCount(0)
  await setMode('delegated')
  await expect(entry).toBeVisible()
  await expect(dot).toBeVisible()
})
