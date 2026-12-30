import type { Locator, Page } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { deferred } from '~/test-support/async'
import { ExecuteLayoutCommandsRequestSchema, GetLayoutSnapshotRequestSchema } from '../../src/generated/proto/leapmux/v1/layout_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, mouseDragOnto, rowPoint } from './helpers/drag'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { archiveWorkspaceViaUI, clickRowMenuItem, clickWorkspaceMenuItem, expandSidebarSection, expandWorkspaceRow, gotoWorkspace, loginViaToken, openWorkspace, selectWorkspace, setInitialBrowserPref, sidebarLeafIds, sidebarLeaves, sidebarSectionHeader, tabById, workspaceChildren } from './helpers/ui'

async function sort(page: Page, level: string, key: string) {
  const menu = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, menu.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByTestId(`sidebar-sort-${level}`).filter({ visible: true }))
  await page.getByTestId(`${level}-sort-key-${key}`).filter({ visible: true }).click()
  if (key !== 'manual') {
    const trigger = await boxCenter(menu.getByTestId(`sidebar-sort-${level}`).filter({ visible: true }))
    const panel = await boxCenter(menu.getByTestId(`sidebar-sort-${level}-panel`).filter({ visible: true }))
    expect.soft(panel.x).toBeGreaterThan(trigger.x + 100)
  }
  if (key !== 'manual')
    await test.info().attach(`${level} sorting`, { body: await page.screenshot(), contentType: 'image/png' })
  await page.mouse.click(2, 2)
  await expect(menu.getByTestId('sidebar-section-menu-workspaces_in_progress')).toHaveAttribute('aria-expanded', 'false')
}

test('shares manual positions while two devices choose different automatic sorts', async ({ browser, page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, workerId, dataDir } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const open = async (dir: string, title: string) => {
    const path = join(dataDir, workspaceId, dir)
    mkdirSync(path, { recursive: true })
    return (await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', path, '--title', title]) as { id: string }).id
  }
  const z = await open('a', 'Zulu')
  const a = await open('a', 'Alpha')
  const b = await open('b', 'Bravo')
  const bar = (client: Page) => client.locator('[data-testid="tab"]:visible').evaluateAll(rows => rows.map(row => row.getAttribute('data-tab-id')))
  await gotoWorkspace(page, adminToken, workspaceId)
  const check = async (client: Page, ids: string[]) => {
    await expect.poll(() => sidebarLeafIds(client, workspaceId)).toEqual(ids)
    await expect.poll(() => bar(client)).toEqual(ids)
  }
  await expect(tabById(page, a)).toContainText('Alpha')
  await check(page, [z, a, b])
  const source = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(a)))
  const locations = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
  await expect(locations).toHaveCount(2)
  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await gotoWorkspace(peer, adminToken, workspaceId)
    await expect(tabById(peer, z)).toContainText('Zulu')
    await sort(page, 'workspace', 'name')
    await sort(page, 'tab', 'title')
    await check(page, [a, z, b])
    await check(peer, [z, a, b])
    const first = locations.first()
    const second = locations.nth(1)
    await expect(second.getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
    await mouseDragOnto(page, {
      from: await boxCenter(second),
      to: await rowPoint(first, 0.2),
      beforeRelease: async () => {
        await expect(first).toHaveAttribute('data-insert', 'before')
        const preview = page.getByTestId('sidebar-drag-preview')
        await expect.soft(preview).toContainText('…/b')
        expect.soft((await preview.boundingBox())!.x).toBeGreaterThanOrEqual(0)
        await test.info().attach('folder insertion', { body: await page.screenshot(), contentType: 'image/png' })
      },
    })
    await check(page, [b, a, z])
    await check(peer, [b, z, a])
    await sort(page, 'tab', 'manual')
    await sort(page, 'location', 'name')
    await check(page, [z, a, b])
    await source.press('Alt+ArrowUp')
    await expect(source).toBeFocused()
    await check(page, [a, z, b])
    await check(peer, [b, a, z])
    await sort(page, 'location', 'manual')
    await check(page, [b, a, z])
    await page.reload()
    await expect(tabById(page, b)).toContainText('Bravo')
    await check(page, [b, a, z])
  })
})

test('keeps an archived tab reorder after restoring the workspace', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const open = async (title: string) => (await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', leapmuxServer.workerId, '--title', title]) as { id: string }).id
  const a = await open('First')
  const b = await open('Second')
  await gotoWorkspace(page, leapmuxServer.adminToken, workspaceId)
  await expect(tabById(page, b)).toContainText('Second')
  await archiveWorkspaceViaUI(page, workspaceId)
  await expandWorkspaceRow(page, workspaceId)
  const rows = sidebarLeaves(page, workspaceId)
  await expect(rows).toHaveCount(2)
  await rows.and(page.locator(tabIdSelector(b))).press('Alt+ArrowUp')
  await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual([b, a])
  await expect(rows.getByTestId('workspace-tab-close')).toHaveCount(0)
  await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toBeVisible()
  await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
  await expandWorkspaceRow(page, workspaceId)
  await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual([b, a])
})

test('refreshes only the opened archive on another device and keeps a late reply out of live order', async ({ browser, page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const first = createTestDirectory('archive-a-')
  const second = createTestDirectory('archive-b-')
  const open = async (path: string, title: string) => (await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    path,
    '--title',
    title,
  ]) as { id: string }).id
  const a = await open(first, 'First')
  const b = await open(first, 'Second')
  const c = await open(second, 'Third')
  const cold = await createWorkspaceViaAPI(hubUrl, adminToken, 'Cold')
  const endpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
  try {
    await gotoWorkspace(page, adminToken, workspaceId)
    await archiveWorkspaceViaUI(page, cold)
    await archiveWorkspaceViaUI(page, workspaceId)
    await expandWorkspaceRow(page, workspaceId)
    await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
      const reads: string[][] = []
      peer.on('request', (req) => {
        if (req.url().endsWith('.LayoutService/GetLayoutSnapshot')) {
          const ids = req.headers()['content-type']?.includes('json')
            ? (req.postDataJSON() as { workspaceIds?: string[] }).workspaceIds ?? []
            : fromBinary(GetLayoutSnapshotRequestSchema, req.postDataBuffer()!).workspaceIds
          reads.push(ids)
        }
      })
      await loginViaToken(peer, adminToken)
      await peer.goto('/')
      await expandSidebarSection(sidebarSectionHeader(peer, 'workspaces_archived'))
      await selectWorkspace(peer, workspaceId)
      await expandWorkspaceRow(peer, workspaceId)
      const order = (client: Page) => sidebarLeafIds(client, workspaceId)
      for (const client of [page, peer]) {
        await expect.poll(() => order(client)).toEqual([a, b, c])
        await expect(sidebarLeaves(client, workspaceId).getByTestId('workspace-tab-close')).toHaveCount(0)
        await expect(workspaceChildren(client, workspaceId).getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
      }
      const commands: string[] = []
      const move = async (row: Locator, expected: string[], restore = false) => {
        const release = deferred<void>()
        const before = reads.length
        await page.route(endpoint, async (route) => {
          const req = route.request()
          const batch = req.headers()['content-type']?.includes('json')
            ? fromJsonString(ExecuteLayoutCommandsRequestSchema, req.postData()!)
            : fromBinary(ExecuteLayoutCommandsRequestSchema, req.postDataBuffer()!)
          commands.push(...batch.commands.map(command => command.command!.kind.case!))
          const response = await route.fetch()
          await release.promise
          await route.fulfill({ response })
        }, { times: 1 })
        const reply = page.waitForResponse(endpoint)
        try {
          await row.press('Alt+ArrowUp')
          await expect.poll(() => order(page)).toEqual(expected)
          await expect.poll(() => order(peer)).toEqual(expected)
          expect(reads.slice(before)).toEqual([[workspaceId]])
          if (restore) {
            await clickWorkspaceMenuItem(peer, workspaceId, 'Unarchive')
            await expandWorkspaceRow(peer, workspaceId)
            await expandWorkspaceRow(page, workspaceId)
            await expect.poll(() => order(page)).toEqual(expected)
          }
        }
        finally {
          release.resolve()
          await reply
        }
        await expect.poll(() => order(page)).toEqual(expected)
      }
      await move(sidebarLeaves(page, workspaceId).nth(1), [b, a, c])
      await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toBeVisible()
      const header = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group').nth(1)
      await expect(header.getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
      await move(header.getByRole('button', { name: 'Toggle Group' }), [c, b, a], true)
      expect(commands).toEqual(['reorderTabs', 'moveLocation'])
      expect(reads.flat()).not.toContain(cold)
      await peer.reload()
      await expect.poll(() => order(peer)).toEqual([c, b, a])
    })
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, adminToken, cold)
  }
})

test('cancels an insertion when a peer removes the anchor under a stationary pointer', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const ids: string[] = []
  for (const title of ['One', 'Anchor', 'Replacement', 'Source']) {
    const tab = await runCLI(cli, ['terminal', 'open', '--worker', workerId, '--workspace', workspaceId, '--title', title]) as { id: string }
    ids.push(tab.id)
  }
  await loginViaToken(page, adminToken)
  await page.goto('/icons/leapmux-icon-16.png')
  await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'showDevtoolsReminders', false)
  await openWorkspace(page, workspaceId)
  const rows = sidebarLeaves(page, workspaceId)
  const row = (name: string) => rows.filter({ hasText: name })
  await expect(row('Source')).toHaveAccessibleName('Source')
  await expect(row('Anchor')).toHaveAccessibleName('Anchor')
  const writes: string[] = []
  page.on('request', (request) => {
    if (request.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
      writes.push(request.url())
  })
  await mouseDragOnto(page, {
    dragged: { row: row('Source'), draggingClass: /leafDragging/ },
    from: await boxCenter(row('Source').getByTestId('sidebar-tab-label')),
    to: await rowPoint(row('Anchor'), 0.1),
    beforeRelease: async () => {
      await expect(row('Anchor')).toHaveAttribute('data-insert', 'before')
      await runCLI(cli, ['tab', 'close', ids[1]!])
      await expect(row('Anchor')).toHaveCount(0)
    },
  })
  await expect(page.getByRole('status').filter({ hasText: 'The row changed.' })).toBeVisible()
  expect(await sidebarLeafIds(page, workspaceId)).toEqual([ids[0], ids[2], ids[3]])
  expect(writes).toEqual([])
})
