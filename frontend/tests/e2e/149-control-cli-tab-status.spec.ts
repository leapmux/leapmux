/**
 * End-to-end coverage of `leapmux control tab status`.
 *
 * Go tests cover the request, the validation and the Worker's store. This spec
 * runs the CLI against the real Hub and Worker, and observes the status beside
 * the tab's title in the tab bar and in the sidebar, across a reload, which
 * the Worker answers from its bootstrap replay, and after a clear.
 */

import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { tabIdSelector } from './helpers/tabSelectors'
import { tabById, waitForWorkspaceReady, workspaceChildren } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'

/** The sidebar row of one tab, below the visible row of its workspace. */
function sidebarLeaf(page: Page, workspaceId: string, tabId: string) {
  return workspaceChildren(page, workspaceId).locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(tabId)}`)
}

test.describe('control CLI tab status', () => {
  test('keeps the progress wash across the tab and the status badge beside a long title and the close button', async ({ page, leapmuxServer }) => {
    const { agentIds } = await showWorkspaceWithAgents(page, leapmuxServer, 'Tab progress', {
      agentTitles: [
        '#783 feat(agent): Restore the workspace after a long interruption',
        'CI Fix Loop',
        'Agent Wyatt',
        'Workspaces, badges and completed messages',
        'Smart watch UI',
      ],
    })
    const agentId = agentIds[0]!
    const tab = tabById(page, agentId)
    await tab.click()
    await page.mouse.move(0, 0)
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Running the tests',
      '--progress',
      '60',
    ])
    const wash = tab.getByRole('progressbar')
    await expect(wash).toBeVisible()
    await expect(wash).toHaveAttribute('aria-valuenow', '60')
    const row = page.getByTestId('tab-bar').filter({ has: tab }).locator('../..')
    for (const width of [1280, 1645]) {
      await page.setViewportSize({ width, height: 800 })
      await test.info().attach(`tab-strip-${width}`, { body: await row.screenshot(), contentType: 'image/png' })
      const tabBox = await tab.boundingBox()
      const badge = await tab.getByTestId('tab-status').boundingBox()
      const progress = await wash.boundingBox()
      const close = await tab.getByTestId('tab-close').boundingBox()
      if (!tabBox || !badge || !progress || !close)
        throw new Error('The tab must show its badge, progress and close button.')
      expect(progress.x).toBeGreaterThanOrEqual(tabBox.x - 1)
      expect(progress.x + progress.width).toBeLessThanOrEqual(tabBox.x + tabBox.width + 1)
      expect(badge.x + badge.width).toBeLessThan(close.x)
    }
  })

  test('shows the status and its progress on the tab, and clear removes it', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const tab = tabById(page, agentId)
    const leaf = sidebarLeaf(page, workspaceId, agentId)
    await expect(tab).toBeVisible()

    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Running the tests',
      '--progress',
      '40',
      '--tone',
      'warning',
    ])

    for (const row of [tab, leaf]) {
      const status = row.getByTestId('tab-status')
      await expect(status.getByTestId('tab-status-text')).toHaveText('Running the tests')
      await expect(status).toHaveAttribute('data-tone', 'warning')
      await expect(status).toHaveAttribute('data-variant', 'warning')
      await test.info().attach(row === tab
        ? 'status-tab'
        : 'status-leaf', { body: await row.screenshot(), contentType: 'image/png' })
      const progress = row.getByRole('progressbar')
      await expect(progress).toHaveAttribute('aria-valuenow', '40')
      await expect(progress).toHaveAttribute('data-tone', 'warning')
    }

    // A window that opens later shows the status too: the Worker replays each
    // status that is set when the window subscribes.
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Running the tests')

    // A new status replaces the old one whole: no progress, another tone.
    await runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Tests passed',
      '--tone',
      'success',
    ])
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Tests passed')
    await expect(tab.getByTestId('tab-status')).toHaveAttribute('data-tone', 'success')
    await expect(tab.getByRole('progressbar')).toHaveCount(0)

    await runCLI(cli, ['tab', 'status', 'clear', agentId])
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    await expect(leaf.getByTestId('tab-status')).toHaveCount(0)

    // Reloading after clear must keep the status absent, and invalid bounds/tones must fail with usage.
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    await expect(runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Out of bounds',
      '--progress',
      '101',
    ])).rejects.toMatchObject({ code: 'usage' })
    await expect(runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      'Bad tone',
      '--tone',
      'nonexistent',
    ])).rejects.toMatchObject({ code: 'usage' })
  })

  test('keeps independent status keys through reconnect and clear', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const tab = tabById(page, agentId)
    const leaf = sidebarLeaf(page, workspaceId, agentId)
    await expect(tab).toBeVisible()

    const set = async (key: string, text: string) => runCLI(cli, [
      'tab',
      'status',
      'set',
      agentId,
      text,
      '--key',
      key,
    ])
    const clear = async (key: string) => runCLI(cli, [
      'tab',
      'status',
      'clear',
      agentId,
      '--key',
      key,
    ])
    const list = async () => runCLI(cli, [
      'tab',
      'status',
      'list',
      agentId,
    ])

    await set('build', 'Compiling the project')
    await set('test', 'Running browser tests')
    expect(await list()).toEqual({
      id: agentId,
      statuses: [
        { key: 'test', text: 'Running browser tests', tone: 'neutral' },
        { key: 'build', text: 'Compiling the project', tone: 'neutral' },
      ],
    })
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tab.getByTestId('tab-status-text')).toHaveText('Running browser tests')

    await clear('test')
    for (const row of [tab, leaf])
      await expect(row.getByTestId('tab-status-text')).toHaveText('Compiling the project')
    expect(await list()).toEqual({
      id: agentId,
      statuses: [
        { key: 'build', text: 'Compiling the project', tone: 'neutral' },
      ],
    })
    await clear('build')
    await expect(tab.getByTestId('tab-status')).toHaveCount(0)
    expect(await list()).toEqual({ id: agentId, statuses: [] })
  })
})
