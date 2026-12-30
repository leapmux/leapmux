import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, mouseDragOnto, rowPoint } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { archiveWorkspaceViaUI, expandSidebarSection, expandWorkspaceRow, gotoWorkspace, loginViaToken, openWorkspace, selectWorkspace, setInitialBrowserPref, sidebarLeafIds, sidebarLeaves, sidebarSectionHeader, tabById, workspaceChildren, workspaceRow } from './helpers/ui'
import { ensureWorkerOnline, processTest, stopWorker, waitForWorkerOffline } from './process-control-fixtures'

test('holds the sidebar order during a peer rank edit and hides the preview over the tab bar', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, adminUserId, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  async function open(title: string) {
    const tab = await runCLI(cli, ['terminal', 'open', '--worker', workerId, '--workspace', workspaceId, '--title', title]) as { id: string }
    return tab.id
  }
  const first = await open('First')
  const anchorId = await open('Anchor')
  const peer = await open('Peer')
  const sourceId = await open('Source')
  const initialOrder = [first, anchorId, peer, sourceId]
  await loginViaToken(page, adminToken)
  await page.goto('/icons/leapmux-icon-16.png')
  await setInitialBrowserPref(page, adminUserId, 'showDevtoolsReminders', false)
  await openWorkspace(page, workspaceId)
  const row = (id: string) => sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
  const anchor = row(anchorId)
  const source = row(sourceId)
  const preview = page.getByTestId('sidebar-drag-preview')
  const sidebarOrder = () => sidebarLeafIds(page, workspaceId)
  const stripOrder = () => page.getByTestId('tab').filter({ visible: true }).evaluateAll(rows => rows.map(row => row.getAttribute('data-tab-id')))
  await expect(source).toHaveAccessibleName('Source')
  await expect(anchor).toHaveAccessibleName('Anchor')
  await expect(workspaceChildren(page, workspaceId).getByTestId('tab-tree-pending-group')).toHaveCount(0)
  await expect.poll(sidebarOrder).toEqual(initialOrder)
  const target = await rowPoint(anchor, 0.1)
  const tabBar = await boxCenter(tabById(page, anchorId))
  await mouseDragOnto(page, {
    dragged: { row: source, draggingClass: /leafDragging/ },
    from: await boxCenter(source.getByTestId('sidebar-tab-label')),
    to: target,
    beforeRelease: async () => {
      await expect(preview).toHaveText('Source · Before Anchor')
      await runCLI(cli, ['tab', 'move', peer, '--before', anchorId])
      await expect.poll(stripOrder).toEqual([first, peer, anchorId, sourceId])
      expect(await sidebarOrder()).toEqual(initialOrder)
      await page.mouse.move(tabBar.x, tabBar.y)
      await expect(preview).toHaveCount(0)
      await expect(anchor).not.toHaveAttribute('data-insert')
      await page.mouse.move(target.x, target.y)
      await expect(preview).toHaveText('Source · Before Anchor')
      await expect(anchor).toHaveAttribute('data-insert', 'before')
    },
  })
  await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toBeVisible()
  await expect.poll(sidebarOrder).toEqual([first, peer, sourceId, anchorId])
})

processTest('reorders known folders offline after another browser archives an inactive workspace', async ({ browser, page, separateHubWorker: server }) => {
  await ensureWorkerOnline(server)
  const { adminToken, hubUrl, workerId } = server
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Offline archive')
  const otherId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Active workspace')
  try {
    const cli = await mintCLITokenForAdmin(server)
    const open = async (dir: string, title: string) => (await runCLI(cli, [
      'terminal',
      'open',
      '--worker',
      workerId,
      '--workspace',
      workspaceId,
      '--dir',
      dir,
      '--title',
      title,
    ]) as { id: string }).id
    const first = await open(createTestDirectory('inactive-archive-a-'), 'First')
    const second = await open(createTestDirectory('inactive-archive-b-'), 'Second')
    await gotoWorkspace(page, adminToken, workspaceId)
    const folders = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
    const order = () => sidebarLeafIds(page, workspaceId)
    await expect.poll(order).toEqual([first, second])
    await expect(folders.getByTestId('sidebar-location-drag-handle')).toHaveCount(2)
    await selectWorkspace(page, otherId)
    const archived = sidebarSectionHeader(page, 'workspaces_archived')
    await expect(archived).toHaveAttribute('data-closed')

    await withExtraClients(browser, server, 1, async ([peer]) => {
      await gotoWorkspace(peer, adminToken, workspaceId)
      await archiveWorkspaceViaUI(peer, workspaceId)
    })
    await expect(workspaceRow(page, workspaceId)).toHaveCount(0)
    await expect(archived).toHaveAttribute('data-closed')
    await stopWorker(server)
    await waitForWorkerOffline(server)

    await expandSidebarSection(archived)
    await selectWorkspace(page, workspaceId)
    await expandWorkspaceRow(page, workspaceId)
    await expect(folders.getByTestId('sidebar-location-drag-handle')).toHaveCount(2)
    await folders.nth(1).getByRole('button', { name: 'Toggle Group' }).press('Alt+ArrowUp')
    await expect(page.getByRole('status').filter({ hasText: 'Location moved.' })).toBeVisible()
    await expect.poll(order).toEqual([second, first])
  }
  finally {
    await ensureWorkerOnline(server)
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
    await deleteWorkspaceViaAPI(hubUrl, adminToken, otherId)
  }
})
