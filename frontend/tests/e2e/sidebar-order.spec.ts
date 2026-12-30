import type { Locator, Page } from '@playwright/test'
import type { UserSyncDelta } from '../../src/generated/proto/leapmux/v1/user_sync_pb'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { decodeLayoutRecords } from '~/lib/layout/layoutSync'
import { deferred } from '~/test-support/async'
import { WS_USER_EVENTS_ROUTE } from '../../src/generated/contracts/wire'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { AutomationChangeKind, AutomationPauseReason, AutomationRunStatus } from '../../src/generated/proto/leapmux/v1/automation_pb'
import { ExecuteLayoutCommandsRequestSchema, GetLayoutSnapshotRequestSchema } from '../../src/generated/proto/leapmux/v1/layout_pb'
import { test } from './fixtures'
import { callHub, createWorkspaceViaAPI, deleteWorkspaceViaAPI } from './helpers/api'
import { changeAutomationStateViaAPI, getAutomationViaAPI, listAutomationRunsViaAPI, runAutomationViaAPI, saveAutomationViaAPI } from './helpers/automations'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { decodeConnectMessage } from './helpers/connectCodec'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, mouseDragOnto, moveToTile, rowPoint } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { archiveWorkspaceViaUI, clickRowMenuItem, clickWorkspaceMenuItem, expandSidebarSection, expandWorkspaceRow, expectPlacePinned, gotoWorkspace, loginViaToken, openRowMenu, openWorkspace, openWorkspaceRowMenu, selectWorkspace, setInitialBrowserPref, sidebarLeafIds, sidebarLeaves, sidebarSectionHeader, tabById, workspaceChildren, workspaceRow } from './helpers/ui'
import { decodeUserEventsFrame } from './helpers/userEventsWatch'
import { listTabsForWorkspace } from './helpers/workerTabs'
import { createGitRepo, git } from './helpers/worktree'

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

async function observeArchiveTransport(page: Page, workspaceId: string) {
  const reads: string[][] = []
  const frames: UserSyncDelta[] = []
  let highestArchiveRev = 0n
  let waiting: Array<() => void> | undefined
  page.on('request', (request) => {
    if (request.url().endsWith('.LayoutService/GetLayoutSnapshot')) {
      const ids = decodeConnectMessage(GetLayoutSnapshotRequestSchema, request.postDataBuffer()!, request.headers()['content-type']).workspaceIds
      reads.push(ids)
    }
  })
  await page.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
    client.connectToServer().onMessage((message) => {
      const event = decodeUserEventsFrame(message)?.event
      if (event?.case === 'delta' || event?.case === 'bootstrap') {
        const rev = event.value.sections?.items.find(item => item.workspaceId === workspaceId)?.archivedLayoutRev ?? 0n
        if (rev > highestArchiveRev) {
          highestArchiveRev = rev
          if (event.case === 'delta')
            frames.push(event.value)
        }
      }
      if (waiting)
        waiting.push(() => client.send(message))
      else
        client.send(message)
    })
  })
  return {
    reads,
    frames,
    hold: () => { waiting = [] },
    release: () => {
      const messages = waiting ?? []
      waiting = undefined
      for (const send of messages)
        send()
    },
  }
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

test('preserves pinned children, empty folders and colliding checkout positions across tiles and a branch change', async ({ browser, page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, hubUrl, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(createTestDirectory('mixed-sidebar-'), 'shared-checkout')
  const dir = createTestDirectory('empty-sidebar-pin-')
  const open = async (worker: string, path: string, title: string) => (await runCLI(cli, [
    'terminal',
    'open',
    '--worker',
    worker,
    '--workspace',
    workspaceId,
    '--dir',
    path,
    '--title',
    title,
  ]) as { id: string }).id
  const tabs = () => listTabsForWorkspace(hubUrl, adminToken, workspaceId)
  const tabRanks = async () => (await tabs()).map(tab => ({
    id: tab.tab?.tabId,
    rank: tab.position,
    tile: tab.tileId,
    parent: tab.parentTabId,
    pinned: tab.pinned,
  }))
  const locationRanks = async () => {
    const { snapshot } = await callHub<{ snapshot: { workspaces: Array<{
      workspaceId: string
      locationRanks?: Array<{ workerId: string, locationId: string }>
    }> } }>(hubUrl, 'LayoutService/GetLayoutSnapshot', { workspaceIds: [workspaceId] }, {
      cookie: adminToken,
      operation: 'read saved sidebar locations',
    })
    return snapshot.workspaces.find(workspace => workspace.workspaceId === workspaceId)?.locationRanks ?? []
  }
  await withNativeWorker(leapmuxServer, { dataDirPrefix: 'sidebar-order-worker', workerName: 'Sidebar peer Worker' }, async ({ workerId: peerWorkerId }) => {
    const parent = await open(workerId, repo, 'Zulu parent')
    const alpha = await open(workerId, repo, 'Alpha peer')
    const child = await open(workerId, repo, 'Pinned child')
    // Both Workers read the same checkout path on the fixture host.
    const remote = await open(peerWorkerId, repo, 'Other Worker tab')
    const folderTab = await open(workerId, dir, 'Keep this folder')
    await runCLI(cli, ['tab', 'set-parent', child, parent])
    await runCLI(cli, ['tab', 'pin', child])
    const root = (await tabs()).find(tab => tab.tab?.tabId === alpha)!.tileId
    const { leaf_tile_with_existing_tabs_id: initialTile, leaf_tile_with_empty_tabs_id: otherTile }
      = await runCLI(cli, ['tile', 'split', root, '--direction', 'horizontal']) as {
        leaf_tile_with_existing_tabs_id: string
        leaf_tile_with_empty_tabs_id: string
      }

    await gotoWorkspace(page, adminToken, workspaceId)
    await moveToTile(tabById(page, alpha), otherTile)
    await moveToTile(tabById(page, child), otherTile)
    await retryUntilPass(async () => {
      expect((await tabs()).filter(tab => tab.tileId === otherTile).map(tab => tab.tab?.tabId).sort()).toEqual([alpha, child].sort())
    })
    const places = (client: Page) => workspaceChildren(client, workspaceId)
    const checkoutRows = (client: Page) => places(client).getByTestId('tab-tree-branch-group')
    const folder = places(page).getByTestId('tab-tree-directory-group')
    const placeKeys = (client: Page) => checkoutRows(client).or(places(client).getByTestId('tab-tree-directory-group')).evaluateAll(rows => rows.map(row => row.getAttribute('data-place')))
    const leaf = (client: Page, id: string) => sidebarLeaves(client, workspaceId).and(client.locator(tabIdSelector(id)))
    const strip = (client: Page, tile: string) => client.locator(`[data-tile-id="${cssAttributeValue(tile)}"] [data-testid="tab"]:visible`)
      .evaluateAll(rows => rows.map(row => row.getAttribute('data-tab-id')))
    await expect(checkoutRows(page).getByTestId('checkout-label')).toHaveText(['shared-checkout · main', 'shared-checkout · main'])
    await folder.click({ button: 'right' })
    await page.getByRole('menuitem', { name: 'Pin Folder', exact: true }).click()
    await expectPlacePinned(folder)
    await runCLI(cli, ['tab', 'close', folderTab])
    await expect(leaf(page, folderTab)).toHaveCount(0)
    await expectPlacePinned(folder)
    await expect(folder.getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
    const initialKeys = await placeKeys(page)
    expect(initialKeys).toHaveLength(3)
    expect(new Set(initialKeys).size).toBe(3)
    const [firstCheckout, secondCheckout, emptyFolder] = initialKeys
    const folderLabel = await folder.getAttribute('data-drop-label')
    if (!folderLabel)
      throw new Error('The pinned folder needs a visible label.')
    const localRankFirst = (await sidebarLeafIds(page, workspaceId))[0] === parent
    const groupedOrder = (local: string[], localFirst: boolean) => localFirst ? [...local, remote] : [remote, ...local]
    const initialTabRanks = await tabRanks()

    await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
      await gotoWorkspace(peer, adminToken, workspaceId)
      await expect.poll(() => placeKeys(peer)).toEqual(initialKeys)
      await sort(page, 'tab', 'title')
      await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual(groupedOrder([alpha, parent, child], localRankFirst))
      await expect.poll(() => sidebarLeafIds(peer, workspaceId)).toEqual(groupedOrder([parent, child, alpha], localRankFirst))
      await mouseDragOnto(page, {
        from: await boxCenter(folder.getByText(folderLabel, { exact: true })),
        to: await rowPoint(checkoutRows(page).first(), 0.18),
        beforeRelease: () => expect(checkoutRows(page).first()).toHaveAttribute('data-insert', 'before'),
      })
      await expect.poll(() => placeKeys(peer)).toEqual([emptyFolder, firstCheckout, secondCheckout])
      const afterFolder = await locationRanks()
      expect(afterFolder).toHaveLength(3)
      expect(afterFolder[0]?.workerId).toBe(workerId)
      expect(new Set(afterFolder.map(rank => rank.locationId)).size).toBe(3)
      await mouseDragOnto(page, {
        from: await boxCenter(checkoutRows(page).nth(1).getByTestId('checkout-label')),
        to: await rowPoint(checkoutRows(page).first(), 0.18),
        beforeRelease: () => expect(checkoutRows(page).first()).toHaveAttribute('data-insert', 'before'),
      })
      const arrangedKeys = [emptyFolder, secondCheckout, firstCheckout]
      const arrangedLocations = [afterFolder[0], afterFolder[2], afterFolder[1]]
      await expect.poll(() => placeKeys(peer)).toEqual(arrangedKeys)
      await retryUntilPass(async () => {
        expect(await locationRanks()).toEqual(arrangedLocations)
      })
      expect(await tabRanks()).toEqual(initialTabRanks)
      await expect.poll(() => strip(page, initialTile)).toEqual(localRankFirst ? [remote, parent] : [parent, remote])
      await expect.poll(() => strip(page, otherTile)).toEqual([child, alpha])
      await expect.poll(() => strip(peer, otherTile)).toEqual([child, alpha])

      await sort(page, 'tab', 'manual')
      await leaf(page, alpha).press('Alt+ArrowUp')
      const finalOrder = groupedOrder([alpha, parent, child], !localRankFirst)
      await expect.poll(() => sidebarLeafIds(peer, workspaceId)).toEqual(finalOrder)
      const finalTabRanks = await tabRanks()
      expect(finalTabRanks.find(tab => tab.id === alpha)).toMatchObject({ tile: otherTile, parent: '' })
      expect(finalTabRanks.find(tab => tab.id === alpha)?.rank).not.toEqual(initialTabRanks.find(tab => tab.id === alpha)?.rank)
      expect(finalTabRanks.filter(tab => tab.id !== alpha)).toEqual(initialTabRanks.filter(tab => tab.id !== alpha))

      git(repo, ['switch', '-c', 'arranged-branch'])
      await page.reload()
      // Each Worker refreshes its Git status when its tab is focused.
      for (const id of [remote, parent]) {
        await tabById(page, id).getByRole('tab').click()
        await expect(leaf(page, id)).toHaveAttribute('data-active', 'true')
        const group = checkoutRows(page).nth((id === remote) === localRankFirst ? 0 : 1)
        await expect(group.getByTestId('checkout-label')).toHaveText('shared-checkout · arranged-branch')
      }
      await expect.poll(() => placeKeys(page)).toEqual(arrangedKeys)
      await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual(finalOrder)
      await expect(leaf(page, child)).toHaveAttribute('data-parent-tab-id', parent)
      await expect(leaf(page, child)).toHaveAttribute('data-pinned', 'true')
      await expectPlacePinned(folder)
      await expect.poll(() => strip(page, otherTile)).toEqual([child, alpha])
      expect(await locationRanks()).toEqual(arrangedLocations)
      expect(await tabRanks()).toEqual(finalTabRanks)
    })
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

test('refreshes only the opened archive on another device and keeps a late reply out of live order', async ({ browser, emptyWorkspace, leapmuxServer }) => {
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
  const active = await createWorkspaceViaAPI(hubUrl, adminToken, 'Active target')
  const endpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
  try {
    await withExtraClients(browser, leapmuxServer, 2, async ([page, peer]) => {
      const sender = await observeArchiveTransport(page, workspaceId)
      await gotoWorkspace(page, adminToken, workspaceId)
      await archiveWorkspaceViaUI(page, cold)
      await archiveWorkspaceViaUI(page, workspaceId)
      await selectWorkspace(page, workspaceId)
      await expandWorkspaceRow(page, workspaceId)
      const receiver = await observeArchiveTransport(peer, workspaceId)
      await loginViaToken(peer, adminToken)
      await peer.goto('/')
      await expandSidebarSection(sidebarSectionHeader(peer, 'workspaces_archived'))
      await selectWorkspace(peer, workspaceId)
      await expandWorkspaceRow(peer, workspaceId)
      const order = (client: Page) => sidebarLeafIds(client, workspaceId)
      const restrictions: string[] = []
      for (const client of [page, peer]) {
        await expect.poll(() => order(client)).toEqual([a, b, c])
        const rows = sidebarLeaves(client, workspaceId)
        await expect(rows.getByTestId('workspace-tab-close')).toHaveCount(0)
        await expect(client.locator(':is([data-testid="new-tab-button"], [data-testid="new-terminal-button"], [data-testid="new-browser-button"]):visible')).toHaveCount(0)
        await expect(workspaceChildren(client, workspaceId).getByRole('button', { name: 'New Tab Here' })).toHaveCount(0)
        const source = rows.first()
        const target = workspaceRow(client, active)
        client.on('request', (request) => {
          if (request.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
            restrictions.push(request.url())
        })
        await source.click({ button: 'right' })
        await expect(client.getByRole('menuitem', { name: /^(?:New|Pin Tab|Unpin Tab|Move to Tile|Pop Out|Close|Change Tab Parent|Make Child Tab|Move to Top Level)/ })).toHaveCount(0)
        await client.keyboard.press('Escape')
        await mouseDragOnto(client, {
          from: await boxCenter(source.getByTestId('sidebar-tab-label')),
          to: target,
          beforeRelease: () => expect(client.getByTestId('sidebar-drag-preview')).toContainText('Choose a row in the same workspace.'),
        })
        expect(await order(client)).toEqual([a, b, c])
      }
      expect(restrictions).toEqual([])
      const writes: string[][] = []
      page.on('request', (req) => {
        if (!req.url().endsWith('.LayoutService/ExecuteLayoutCommands'))
          return
        const batch = decodeConnectMessage(ExecuteLayoutCommandsRequestSchema, req.postDataBuffer()!, req.headers()['content-type'])
        writes.push(batch.commands.map(command => command.command!.kind.case!))
      })
      const move = async (row: Locator, previous: string[], expected: string[], receiptFirst: boolean) => {
        const submit = deferred<void>()
        const releaseReply = deferred<void>()
        const senderReads = sender.reads.length
        const peerReads = receiver.reads.length
        const senderFrames = sender.frames.length
        const peerFrames = receiver.frames.length
        if (receiptFirst)
          sender.hold()
        await page.route(endpoint, async (route) => {
          await submit.promise
          const response = await route.fetch()
          await releaseReply.promise
          await route.fulfill({ response })
        }, { times: 1 })
        const reply = page.waitForResponse(endpoint)
        void reply.catch(() => {})
        try {
          await row.press('Alt+ArrowUp')
          await expect.poll(() => order(page)).toEqual(expected)
          expect(await order(peer)).toEqual(previous)
          submit.resolve()
          await expect.poll(() => order(peer)).toEqual(expected)
          await expect.poll(() => sender.frames.length).toBe(senderFrames + 1)
          await expect.poll(() => receiver.frames.length).toBe(peerFrames + 1)
          for (const frame of [sender.frames[senderFrames]!, receiver.frames[peerFrames]!]) {
            expect(frame.sections?.items.find(item => item.workspaceId === workspaceId)?.archivedLayoutRev).toBeGreaterThan(0n)
            const sync = frame.layoutSync!
            expect(sync.baseId).not.toBe('')
            const patch = await decodeLayoutRecords(sync)
            expect(patch.groups).toEqual([])
            expect(patch.removedTabIds).toEqual([])
            expect(patch.workspaces.map(workspace => workspace.workspaceId)).not.toContain(workspaceId)
          }
          expect(receiver.reads.slice(peerReads)).toEqual([[workspaceId]])
          expect(sender.reads.slice(senderReads)).toEqual([])
          if (receiptFirst) {
            releaseReply.resolve()
            expect((await reply).ok()).toBe(true)
            await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toBeVisible()
            expect(sender.reads.slice(senderReads)).toEqual([])
            sender.release()
            await settleFrames(page)
            expect(sender.reads.slice(senderReads)).toEqual([])
          }
          else {
            await peer.reload()
            await expandSidebarSection(sidebarSectionHeader(peer, 'workspaces_archived'))
            await selectWorkspace(peer, workspaceId)
            await expandWorkspaceRow(peer, workspaceId)
            await expect.poll(() => order(peer)).toEqual(expected)
            await clickWorkspaceMenuItem(peer, workspaceId, 'Unarchive')
            await expandWorkspaceRow(peer, workspaceId)
            await expandWorkspaceRow(page, workspaceId)
            await expect.poll(() => order(page)).toEqual(expected)
            await sidebarLeaves(peer, workspaceId).and(peer.locator(tabIdSelector(a))).press('Alt+ArrowUp')
            await expect.poll(() => order(page)).toEqual([c, a, b])
          }
        }
        finally {
          submit.resolve()
          releaseReply.resolve()
          sender.release()
        }
        const response = await reply
        expect(response.ok()).toBe(true)
        await response.finished()
        await settleFrames(page)
        await expect.poll(() => order(page)).toEqual(receiptFirst ? expected : [c, a, b])
      }
      await move(sidebarLeaves(page, workspaceId).nth(1), [a, b, c], [b, a, c], true)
      expect(writes).toEqual([['reorderTabs']])
      const header = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group').nth(1)
      await expect(header.getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
      await move(header.getByRole('button', { name: 'Toggle Group' }), [b, a, c], [c, b, a], false)
      expect(writes).toEqual([['reorderTabs'], ['moveLocation']])
      expect([...receiver.reads, ...sender.reads].flat()).not.toContain(cold)
      await peer.reload()
      await expect.poll(() => order(peer)).toEqual([c, a, b])
    })
  }
  finally {
    await Promise.all([deleteWorkspaceViaAPI(hubUrl, adminToken, cold), deleteWorkspaceViaAPI(hubUrl, adminToken, active)])
  }
})

test('reorders an archived Automation workspace while its run stays stopped', async ({ page, leapmuxServer, modelScript }) => {
  const { workerId, adminToken } = leapmuxServer
  const repo = createGitRepo(createTestDirectory('archived-automation-'), 'watch-repo')
  const gate = 'archive-automation-run'
  const marker = 'ARCHIVE_AUTOMATION_RUN'
  await modelScript.rule({ name: 'hold the Automation run', when: { body: marker }, respond: { text: 'Waiting until the workspace archives.', gate } })
  const laterUTC = new Date(Date.now() + 12 * 60 * 60 * 1000).toISOString().slice(11, 16)
  const automation = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Archive order Automation',
    launch: { agentProvider: AgentProvider.CLAUDE_CODE, workingDir: repo, permissionPreset: PermissionPresetKind.SMART },
    instruction: modelScript.prompt(marker),
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: `daily ${laterUTC}`, timeZone: 'UTC' } } }],
    runLimitMs: BigInt(30 * 60 * 1000),
  })
  const { automationId } = automation
  const workspaceId = automation.response.automation!.workspaceId
  try {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const open = async (title: string) => (await runCLI(cli, [
      'terminal',
      'open',
      '--worker',
      workerId,
      '--workspace',
      workspaceId,
      '--dir',
      repo,
      '--title',
      title,
    ]) as { id: string }).id
    const first = await open('First shell')
    const second = await open('Second shell')
    const { run } = await runAutomationViaAPI(leapmuxServer, automationId)
    await modelScript.waitForGate(gate)
    await gotoWorkspace(page, adminToken, workspaceId)
    const rows = sidebarLeaves(page, workspaceId)
    await expect(rows).toHaveCount(3)
    await archiveWorkspaceViaUI(page, workspaceId)
    await expandWorkspaceRow(page, workspaceId)
    const runStates = async () => (await listAutomationRunsViaAPI(leapmuxServer, automationId)).runs.map(row => ({
      id: row.runId,
      status: row.status,
    }))
    const stopped = [{ id: run!.runId, status: AutomationRunStatus.STOPPED }]
    await retryUntilPass(async () => {
      expect(await runStates()).toEqual(stopped)
    })
    await retryUntilPass(async () => {
      expect((await getAutomationViaAPI(leapmuxServer, automationId)).automation?.pauseReason).toBe(AutomationPauseReason.WORKSPACE_ARCHIVED)
    })
    await openWorkspaceRowMenu(page, workspaceId, 'Unarchive')
    await expect(page.getByRole('menuitem', { name: 'Run Now', exact: true })).toHaveCount(0)
    await page.keyboard.press('Escape')
    const order = () => sidebarLeafIds(page, workspaceId)
    const before = await order()
    expect(before.slice(0, 2)).toEqual([first, second])
    await rows.and(page.locator(tabIdSelector(second))).press('Alt+ArrowUp')
    await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toBeVisible()
    await expect.poll(order).toEqual([second, first, ...before.slice(2)])
    expect(await runStates()).toEqual(stopped)
    expect((await getAutomationViaAPI(leapmuxServer, automationId)).automation?.pauseReason).toBe(AutomationPauseReason.WORKSPACE_ARCHIVED)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
    await changeAutomationStateViaAPI(leapmuxServer, automationId, AutomationChangeKind.DELETE)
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

test('aligns sidebar sort trigger values before the chevron and keeps sort helper text smaller than choices', async ({ browser, page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, hubUrl } = leapmuxServer
  const measureSortTriggers = async (client: Page) => {
    const levels = ['workspace', 'location', 'tab'] as const
    const rows = []
    for (const level of levels) {
      const trigger = client.getByTestId(`sidebar-sort-${level}`).filter({ visible: true })
      await expect(trigger).toBeVisible()
      const geometry = await trigger.evaluate((button) => {
        const buttonRect = button.getBoundingClientRect()
        const chevron = button.querySelector('svg')
        const chevronRect = chevron?.getBoundingClientRect()
        const detail = [...button.querySelectorAll('span')].find(el => el.childElementCount === 0 && el.textContent?.trim() === 'Manual')
        const detailRect = detail?.getBoundingClientRect()
        const label = [...button.querySelectorAll('span')].find(el => el.childElementCount === 0 && el !== detail && (el.textContent?.trim().length ?? 0) > 0)
        const labelRect = label?.getBoundingClientRect()
        return {
          buttonRight: buttonRect.right,
          chevronLeft: chevronRect?.left ?? -1,
          chevronRight: chevronRect?.right ?? -1,
          detailRight: detailRect?.right ?? -1,
          detailLeft: detailRect?.left ?? -1,
          labelRight: labelRect?.right ?? -1,
        }
      })
      rows.push({ level, ...geometry })
    }
    return rows
  }

  const measureHintAndChoiceFontSize = async (client: Page) => {
    const choice = client.getByTestId('tab-sort-key-manual').filter({ visible: true })
    const hint = client.getByTestId('sidebar-sort-tab-panel').filter({ visible: true }).getByText('Drag tab rows in the sidebar to set their order.')
    await expect(choice).toBeVisible()
    await expect(hint).toBeVisible()
    const choiceSize = await choice.evaluate(el => Number.parseFloat(getComputedStyle(el).fontSize))
    const hintSize = await hint.evaluate(el => Number.parseFloat(getComputedStyle(el).fontSize))
    return { choiceSize, hintSize }
  }

  await gotoWorkspace(page, adminToken, workspaceId)
  const menu = sidebarSectionHeader(page, 'workspaces_in_progress')
  const triggerBtn = menu.getByTestId('sidebar-section-menu-workspaces_in_progress')
  await openRowMenu(null, triggerBtn, page.getByTestId('sidebar-sort-tab').filter({ visible: true }))

  const desktopRows = await measureSortTriggers(page)
  const [wsRow, locRow, tabRow] = desktopRows
  expect(wsRow!.detailRight).toBeGreaterThan(0)
  expect(Math.abs(wsRow!.detailRight - locRow!.detailRight)).toBeLessThanOrEqual(1)
  expect(Math.abs(tabRow!.detailRight - locRow!.detailRight)).toBeLessThanOrEqual(1)
  for (const row of desktopRows) {
    expect(row.chevronLeft - row.detailRight).toBeGreaterThanOrEqual(4)
    expect(row.chevronLeft - row.detailRight).toBeLessThanOrEqual(16)
    expect(row.chevronRight).toBeLessThanOrEqual(row.buttonRight)
  }

  await page.getByTestId('sidebar-sort-tab').filter({ visible: true }).click()
  const desktopFonts = await measureHintAndChoiceFontSize(page)
  expect(desktopFonts.hintSize).toBeLessThan(desktopFonts.choiceSize)
  await page.keyboard.press('Escape')

  // Narrow coarse-pointer phone viewport: right-aligned values before the chevron, clean truncation, smaller hint text.
  const phoneCtx = await browser.newContext({
    baseURL: hubUrl,
    ...COARSE_POINTER_METRICS,
    viewport: { width: 390, height: 844 },
  })
  try {
    const phone = await phoneCtx.newPage()
    await loginViaToken(phone, adminToken)
    await openWorkspace(phone, workspaceId)
    await phone.getByRole('button', { name: 'Toggle Workspaces' }).tap()
    const phoneTrigger = sidebarSectionHeader(phone, 'workspaces_in_progress').getByTestId('sidebar-section-menu-workspaces_in_progress')
    await openRowMenu(null, phoneTrigger, phone.getByTestId('sidebar-sort-tab').filter({ visible: true }))

    const phoneRows = await measureSortTriggers(phone)
    const [pWs, pLoc, pTab] = phoneRows
    expect(Math.abs(pWs!.detailRight - pLoc!.detailRight)).toBeLessThanOrEqual(1)
    expect(Math.abs(pTab!.detailRight - pLoc!.detailRight)).toBeLessThanOrEqual(1)
    for (const row of phoneRows) {
      expect(row.chevronLeft - row.detailRight).toBeGreaterThanOrEqual(4)
      expect(row.chevronLeft - row.detailRight).toBeLessThanOrEqual(16)
      expect(row.chevronRight).toBeLessThanOrEqual(row.buttonRight)
      expect(row.labelRight).toBeLessThanOrEqual(row.detailLeft)
    }

    await phone.getByTestId('sidebar-sort-tab').filter({ visible: true }).tap()
    const phoneFonts = await measureHintAndChoiceFontSize(phone)
    expect(phoneFonts.hintSize).toBeLessThan(phoneFonts.choiceSize)
    await phone.keyboard.press('Escape')

    // At a very narrow viewport, the long label truncates while Manual and the chevron remain intact and aligned.
    await phone.setViewportSize({ width: 240, height: 844 })
    await openRowMenu(null, phoneTrigger, phone.getByTestId('sidebar-sort-location').filter({ visible: true }))
    const narrowRows = await measureSortTriggers(phone)
    const [nWs, nLoc, nTab] = narrowRows
    expect(Math.abs(nWs!.detailRight - nLoc!.detailRight)).toBeLessThanOrEqual(1)
    expect(Math.abs(nTab!.detailRight - nLoc!.detailRight)).toBeLessThanOrEqual(1)
    for (const row of narrowRows) {
      expect(row.chevronLeft - row.detailRight).toBeGreaterThanOrEqual(4)
      expect(row.chevronLeft - row.detailRight).toBeLessThanOrEqual(16)
      expect(row.chevronRight).toBeLessThanOrEqual(row.buttonRight)
      expect(row.labelRight).toBeLessThanOrEqual(row.detailLeft)
    }
    const locTruncated = await phone.getByTestId('sidebar-sort-location').filter({ visible: true }).evaluate((button) => {
      const label = [...button.querySelectorAll('span')].find(el => el.childElementCount === 0 && el.textContent?.trim() === 'Checkouts and Folders')
      return label ? label.scrollWidth > label.clientWidth : false
    })
    expect(locTruncated).toBe(true)
  }
  finally {
    await phoneCtx.close()
  }
})
