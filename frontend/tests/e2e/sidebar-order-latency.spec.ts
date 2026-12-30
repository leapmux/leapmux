import type { Page, Request } from '@playwright/test'
import { expect } from '@playwright/test'
import { WS_USER_EVENTS_ROUTE } from '~/generated/contracts/wire'
import { deferred } from '~/test-support/async'
import { ExecuteLayoutCommandsRequestSchema } from '../../src/generated/proto/leapmux/v1/layout_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, freshAdminSessionViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { decodeConnectMessage } from './helpers/connectCodec'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, mouseDragOnto, moveToTile, rowPoint } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { installRpcListeners } from './helpers/timingFixture'
import { PHONE_METRICS } from './helpers/touch'
import { clickContextMenuItem, gotoWorkspace, launcherForTile, loginViaToken, logoutViaUI, openWorkspace, setInitialBrowserPref, sidebarLeafIds, sidebarLeaves, tabById, tiles, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { decodeUserEventsFrame } from './helpers/userEventsWatch'
import { listTabsForWorkspace } from './helpers/workerTabs'

const layoutEndpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'

function decodeWrite(request: Request) {
  return decodeConnectMessage(ExecuteLayoutCommandsRequestSchema, request.postDataBuffer()!, request.headers()['content-type'])
}

async function expectNoDiscovery(page: Page) {
  const lookups = await page.evaluate(() => {
    const marks = Reflect.get(window, '__rpcMarks') as { type: string, method: string }[]
    return marks.filter(mark => mark.type === 'rpc-send' && /\/(?:ResolveSidebarLocations|ResolveCheckoutRoots|GetGitInfo)$/.test(mark.method))
  })
  expect(lookups).toEqual([])
}

async function hold(page: Page, kind: string) {
  const blocked = deferred<void>()
  const release = deferred<void>()
  const keys: string[] = []
  const commands: ReturnType<typeof decodeWrite>['commands'] = []
  const requests: Request[] = []
  await page.route(layoutEndpoint, async (route) => {
    requests.push(route.request())
    const batch = decodeWrite(route.request())
    commands.push(...batch.commands)
    const matching = batch.commands.filter(env => env.command?.kind.case === kind)
    if (matching.length) {
      keys.push(...matching.map(env => env.idempotencyKey))
      blocked.resolve()
      await release.promise
    }
    await route.fallback()
  })
  return { blocked: blocked.promise, release: () => release.resolve(), keys, commands, requests }
}

async function observeFrames(page: Page, event: 'pointerup' | 'keydown' | 'click', selector = '[data-testid="tab"]') {
  await page.evaluate(({ type, selector }) => {
    const frames: string[][] = []
    const rows: string[][] = []
    Reflect.set(window, 'sidebarGeometry', rows)
    Reflect.set(window, 'sidebarOrderFrames', frames)
    const sample = () => {
      const tabs = Array.from(document.querySelectorAll<HTMLElement>(selector)).filter(row => row.getClientRects().length && !row.closest('[inert]'))
      const sidebar = Array.from(document.querySelectorAll<HTMLElement>('[data-testid="tab-tree-leaf"]'))
        .filter(row => row.getClientRects().length && !row.closest('[inert]'))
        .sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top)
      rows.push(sidebar.map(el => el.dataset.tabId!))
      frames.push(tabs.map(row => row.dataset.tabId ?? row.dataset.testid!.slice('workspace-item-'.length)))
      if (frames.length < 2)
        requestAnimationFrame(sample)
    }
    function record(event: Event) {
      if (event instanceof KeyboardEvent && event.key === 'Alt')
        return
      document.removeEventListener(type, record, true)
      requestAnimationFrame(sample)
    }
    document.addEventListener(type, record, true)
  }, { type: event, selector })
}

test('shows consecutive pointer and keyboard changes before the first request reaches the Hub', async ({ page, emptyWorkspace, leapmuxServer }, info) => {
  const { workspaceId } = emptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const ids: string[] = []
  for (const title of ['A', 'B', 'C', 'D']) {
    const { id } = await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', leapmuxServer.workerId, '--title', title]) as { id: string }
    ids.push(id)
  }
  const [a, b, c, d] = ids as [string, string, string, string]
  await gotoWorkspace(page, leapmuxServer.adminToken, workspaceId)
  const row = (id: string) => sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
  await expect(row(d)).toHaveAccessibleName('D')
  await installRpcListeners(page)
  const held = await hold(page, 'reorderTabs')
  const check = async (expected: string[]) => {
    await settleFrames(page)
    const frames = await page.evaluate(() => Reflect.get(window, 'sidebarOrderFrames') as string[][])
    expect(frames).toEqual([expected, expected])
    expect(await page.evaluate(() => Reflect.get(window, 'sidebarGeometry'))).toEqual([expected, expected])
    expect(await sidebarLeafIds(page, workspaceId)).toEqual(expected)
    await info.attach('tab order in the first two frames', { body: JSON.stringify(frames.map(frame => frame.map(id => ids.indexOf(id)))), contentType: 'application/json' })
  }
  try {
    await observeFrames(page, 'pointerup')
    await mouseDragOnto(page, { from: await boxCenter(row(d).getByTestId('sidebar-tab-label')), to: await rowPoint(row(a), 0.125) })
    await check([d, a, b, c])
    await held.blocked
    await row(c).focus()
    await observeFrames(page, 'keydown')
    await page.keyboard.press('Alt+ArrowUp')
    await check([d, a, c, b])
    await expect(row(c)).toBeFocused()
    expect(held.keys).toHaveLength(1)
  }
  finally {
    held.release()
  }
  await expect.poll(() => held.keys.length).toBe(2)
  expect(new Set(held.keys).size).toBe(2)
  expect(held.commands.map(c => c.command?.kind)).toMatchObject([
    { case: 'reorderTabs', value: { workspaceId, source: { tab: { tabId: d } }, anchor: { tab: { tabId: a } }, after: false } },
    { case: 'reorderTabs', value: { workspaceId, source: { tab: { tabId: c } }, anchor: { tab: { tabId: b } }, after: false } },
  ])
  await expectNoDiscovery(page)
  await expect.poll(async () => {
    const list = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as { tabs: { id: string }[] }
    return list.tabs.map(t => t.id)
  }).toEqual([d, a, c, b])
})

test('moves to another tile and pops out without waiting for the Hub', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { agentId, workspaceId } = authenticatedWorkspace
  const stored = async () => {
    const rows = await listTabsForWorkspace(leapmuxServer.hubUrl, leapmuxServer.adminToken, workspaceId)
    return rows.find(row => row.tab?.tabId === agentId)!
  }
  const [split] = await Promise.all([
    page.waitForResponse(layoutEndpoint),
    page.getByTestId('split-horizontal').first().click(),
  ])
  expect(split.ok()).toBe(true)
  await split.finished()
  await expect(tiles(page)).toHaveCount(2)
  const right = tiles(page).nth(1)
  const id = await right.getAttribute('data-tile-id')
  expect(id).toBeTruthy()
  const before = await stored()
  expect(before.tileId).toBe(await tiles(page).first().getAttribute('data-tile-id'))
  expect(before.position).not.toBe('')
  const moved = await hold(page, 'moveTab')
  try {
    await clickContextMenuItem(tabById(page, agentId), page.getByTestId('tab-menu-move-to-tile').filter({ visible: true }))
    const destination = page.locator(`[data-tile-destination="${cssAttributeValue(id!)}"]:visible`)
    await expect(destination).toContainText('Bottom tile')
    await test.info().attach('tile menu', { body: await page.screenshot(), contentType: 'image/png' })
    await observeFrames(page, 'click', `[data-tile-id="${cssAttributeValue(id!)}"] [data-testid="tab"]`)
    await destination.click()
    await settleFrames(page)
    expect(await page.evaluate(() => Reflect.get(window, 'sidebarOrderFrames'))).toEqual([[agentId], [agentId]])
    await expect(right.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
    await moved.blocked
    expect(moved.keys).toHaveLength(1)
    const response = page.waitForResponse(layoutEndpoint)
    moved.release()
    const reply = await response
    expect(reply.ok()).toBe(true)
    await reply.finished()
    await settleFrames(page)
    expect(await stored()).toMatchObject({ tileId: id, position: before.position })
    expect(moved.requests).toHaveLength(1)
    expect(moved.requests[0]).toBe(reply.request())
    expect(moved.commands.map(c => c.command?.kind)).toMatchObject([
      { case: 'moveTab', value: { tab: { tabId: agentId }, sourceTileId: before.tileId, targetTileId: id } },
    ])
  }
  finally {
    moved.release()
  }
  const pop = await hold(page, 'addFloatingWindow')
  try {
    await right.getByTestId('pop-out-button').click()
    await expect(page.getByTestId('floating-window').getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
    await pop.blocked
    expect(pop.keys).toHaveLength(1)
  }
  finally {
    pop.release()
  }
})

test('keeps a composing editor connected across a speculative split', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await page.setViewportSize({ width: 1800, height: 1300 })
  await page.getByTestId('new-tab-button').first().click()
  const draft = await launcherForTile(tiles(page).first())
  const input = draft.locator('.ProseMirror').first()
  await input.fill('Keep this text')
  const editor = await input.elementHandle()
  const held = await hold(page, 'splitTile')
  const cdp = await page.context().newCDPSession(page)
  try {
    await cdp.send('Input.imeSetComposition', { text: 'draft', selectionStart: 2, selectionEnd: 4 })
    await page.getByTestId('split-horizontal').first().dispatchEvent('click')
    await expect(tiles(page)).toHaveCount(2)
    await held.blocked
    expect(await editor!.evaluate(el => el.isConnected && el === document.activeElement)).toBe(true)
    expect(await page.evaluate(() => document.getSelection()?.toString())).toBe('af')
  }
  finally {
    held.release()
  }
  await cdp.send('Input.insertText', { text: 'Done' })
  await cdp.detach()
  await expect((await launcherForTile(tiles(page).first())).locator('.ProseMirror').first()).toContainText('Done')
})

for (const keyboardFirst of [false, true]) {
  test(`orders two workspace moves with ${keyboardFirst ? 'keyboard' : 'mouse'} first while delivery waits`, async ({ page, emptyWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken } = leapmuxServer
    await loginViaToken(page, adminToken)
    await page.goto('/icons/leapmux-icon-16.png')
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'showDevtoolsReminders', false)
    await openWorkspace(page, emptyWorkspace.workspaceId)
    const created: string[] = []
    const release = deferred<void>()
    const delivered: string[] = []
    try {
      for (const name of ['One', 'Two', 'Three'])
        created.push(await createWorkspaceViaAPI(hubUrl, adminToken, name))
      const group = [emptyWorkspace.workspaceId, ...created]
      const rows = page.locator('[data-testid^="workspace-item-"][data-active]:visible')
      const sequence = () => rows.evaluateAll((els, ids) => els.map(el => el.getAttribute('data-testid')!.slice('workspace-item-'.length)).filter(id => ids.includes(id)), group)
      await expect.poll(sequence).toHaveLength(4)
      const [a, b, c, d] = await sequence() as [string, string, string, string]
      const body = (id: string) => workspaceRow(page, id).locator('[data-drag-row-body]').first()
      await page.route('**/leapmux.v1.WorkspaceService/MoveWorkspace', async (route) => {
        const request = route.request().postDataJSON() as { workspaceId: string }
        delivered.push(request.workspaceId)
        if (delivered.length === 1) {
          await release.promise
          if (keyboardFirst) {
            await route.fulfill({ status: 400, json: { code: 'failed_precondition', message: 'Order changed' } })
            return
          }
        }
        await route.continue()
      })
      const move = async (keyboard: boolean, id: string, target: string, expected: string[]) => {
        const row = body(id)
        if (keyboard)
          await row.focus()
        await observeFrames(page, keyboard ? 'keydown' : 'pointerup', '[data-testid^="workspace-item-"][data-active]')
        if (keyboard)
          await page.keyboard.press('Alt+ArrowUp')
        else
          await mouseDragOnto(page, { from: await boxCenter(workspaceRowTitle(page, id)), to: await boxCenter(workspaceRow(page, target)), dragged: { row: workspaceRow(page, id), draggingClass: /itemDragging/ } })
        await settleFrames(page)
        const frames = await page.evaluate(() => Reflect.get(window, 'sidebarOrderFrames') as string[][])
        expect(frames.map(frame => frame.filter(id => group.includes(id)))).toEqual([expected, expected])
        expect(await sequence()).toEqual(expected)
        if (keyboard)
          await expect(row).toBeFocused()
        await expect(row).toBeEnabled()
        await expect(workspaceRow(page, id).getByRole('status')).toHaveCount(0)
      }
      await move(keyboardFirst, d, c, [a, b, d, c])
      await expect.poll(() => delivered).toEqual([d])
      await move(!keyboardFirst, b, a, [b, a, d, c])
      expect(delivered).toEqual([d])
      const saved = page.waitForResponse(res => res.url().endsWith('.WorkspaceService/MoveWorkspace') && res.ok())
      release.resolve()
      await saved
      await expect.poll(() => delivered).toEqual([d, b])
      const result = keyboardFirst ? [b, a, c, d] : [b, a, d, c]
      await expect.poll(sequence).toEqual(result)
      await page.reload()
      await expect.poll(sequence).toEqual(result)
    }
    finally {
      release.resolve()
      for (const id of created)
        await deleteWorkspaceViaAPI(hubUrl, adminToken, id)
    }
  })
}

for (const source of ['tile', 'window', 'grid'] as const) {
  test(`shows the reviewed ${source} merge before sending it`, async ({ page, authenticatedWorkspace }) => {
    const { agentId } = authenticatedWorkspace
    const first = tiles(page).first()
    if (source === 'grid') {
      await first.getByTestId('make-grid').click()
      await page.getByTestId('grid-size-cell-1-1').click()
      await expect(tiles(page)).toHaveCount(4)
    }
    else if (source === 'window') {
      await first.getByTestId('pop-out-button').click()
      await expect(page.getByTestId('floating-window').getByTestId('tab')).toBeVisible()
    }
    else {
      await first.getByTestId('split-horizontal').click()
      await expect(tiles(page)).toHaveCount(2)
    }
    const button = source === 'window' ? 'floating-window-close' : `close-${source}`
    await page.getByTestId(button).first().click()
    const move = page.getByRole('dialog', { name: 'Close Tabs' }).getByRole('button', { name: 'Move Tabs' })
    await expect(move).toBeVisible()
    const held = await hold(page, 'moveTabsAndClose')
    try {
      await move.click()
      await expect(tiles(page)).toHaveCount(1)
      await expect(page.getByTestId('floating-window')).toHaveCount(0)
      await expect(first.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
      await held.blocked
      expect(held.keys).toHaveLength(1)
    }
    finally {
      held.release()
    }
    await expect(page.getByRole('dialog', { name: 'Close Tabs' })).toHaveCount(0)
  })
}

test('projects both location gestures while the first move is waiting for delivery', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  for (const name of ['a', 'b', 'c']) {
    const dir = createTestDirectory(`order-${name}-`)
    await runCLI(cli, ['terminal', 'open', '--worker', workerId, '--workspace', workspaceId, '--dir', dir, '--title', name])
  }
  await gotoWorkspace(page, adminToken, workspaceId)
  const headers = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
  await expect(headers.getByTestId('sidebar-location-drag-handle')).toHaveCount(3)
  const [a, b, c] = await sidebarLeafIds(page, workspaceId) as [string, string, string]
  await installRpcListeners(page)
  const held = await hold(page, 'moveLocation')
  const check = async (expected: string[]) => {
    await settleFrames(page)
    expect(await page.evaluate(() => Reflect.get(window, 'sidebarOrderFrames'))).toEqual([expected, expected])
    expect(await page.evaluate(() => Reflect.get(window, 'sidebarGeometry'))).toEqual([expected, expected])
    expect(await sidebarLeafIds(page, workspaceId)).toEqual(expected)
  }
  try {
    await observeFrames(page, 'pointerup')
    await mouseDragOnto(page, { from: await boxCenter(headers.nth(2)), to: await rowPoint(headers.first(), 0.2) })
    await check([c, a, b])
    await held.blocked
    await headers.nth(2).getByRole('button', { name: 'Toggle Group' }).focus()
    await observeFrames(page, 'keydown')
    await page.keyboard.press('Alt+ArrowUp')
    await check([c, b, a])
    expect(held.keys).toHaveLength(1)
  }
  finally {
    held.release()
  }
  await expect.poll(() => held.keys.length).toBe(2)
  await expect(page.getByRole('status').filter({ hasText: /moved/i })).toBeVisible()
  expect(held.commands).toHaveLength(2)
  const [initial, next] = held.commands.map(c => c.command?.kind)
  if (initial?.case !== 'moveLocation' || next?.case !== 'moveLocation')
    throw new Error('Expected two location moves.')
  expect(initial.value.inventory?.addedLocations).toHaveLength(3)
  expect(initial.value.movableLocationIds).toHaveLength(3)
  expect(next.value.inventory).toBeUndefined()
  expect(next.value.movableLocationIds).toHaveLength(3)
  await expectNoDiscovery(page)
  await page.reload()
  await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual([c, b, a])
})

for (const bulk of [false, true]) {
  test(`a concurrent arrival ${bulk ? 'refuses the reviewed merge' : 'keeps the window while docking its original tab'}`, async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId, workspaceId } = authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const main = await tiles(page).first().getAttribute('data-tile-id')
    const endpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
    const saved = page.waitForResponse(endpoint)
    await tiles(page).first().getByTestId('pop-out-button').click()
    await saved
    const win = page.getByTestId('floating-window')
    const source = await win.getByTestId('tile').getAttribute('data-tile-id')
    const held = await hold(page, bulk ? 'moveTabsAndClose' : 'moveTab')
    let incoming: string
    try {
      if (bulk) {
        await win.getByTestId('floating-window-close').click()
        await page.getByRole('dialog', { name: 'Close Tabs' }).getByRole('button', { name: 'Move Tabs' }).click()
      }
      else {
        await moveToTile(tabById(page, agentId), main!)
      }
      await expect(win).toHaveCount(0)
      await expect(tiles(page).first().getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
      await held.blocked
      const arrival = await runCLI(cli, ['terminal', 'open', '--worker', leapmuxServer.workerId, '--tile', source!, '--title', 'Concurrent']) as { id: string }
      incoming = arrival.id
      await expect(win.locator(tabIdSelector(incoming))).toBeVisible()
      const response = page.waitForResponse(endpoint)
      held.release()
      await response
    }
    finally {
      held.release()
    }
    const placements = async () => {
      const { tabs } = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as { tabs: { id: string, tile_id: string }[] }
      return Object.fromEntries(tabs.map(t => [t.id, t.tile_id]))
    }
    await expect.poll(placements).toEqual({ [agentId]: bulk ? source : main, [incoming]: source })
    await page.reload()
    await expect(win.locator(tabIdSelector(incoming))).toBeVisible()
    await expect(win.locator(tabIdSelector(agentId))).toHaveCount(bulk ? 1 : 0)
    expect(held.keys).toHaveLength(1)
  })
}

test('keeps a tab in a peer workspace when an old tile move arrives late', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const { agentId } = authenticatedWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const peer = await createWorkspaceViaAPI(hubUrl, adminToken, 'New owner')
  const endpoint = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
  const saved = page.waitForResponse(endpoint)
  await tiles(page).first().getByTestId('split-horizontal').click()
  await saved
  const destination = await tiles(page).nth(1).getAttribute('data-tile-id')
  const held = await hold(page, 'moveTab')
  try {
    await moveToTile(tabById(page, agentId), destination!)
    await held.blocked
    await runCLI(cli, ['tab', 'move', agentId, '--workspace', peer])
    const response = page.waitForResponse(endpoint)
    held.release()
    await response
    await expect(tabById(page, agentId)).toHaveCount(0)
    const list = await runCLI(cli, ['tab', 'list', '--workspace', peer]) as { tabs: { id: string }[] }
    expect(list.tabs.map(t => t.id)).toEqual([agentId])
  }
  finally {
    held.release()
    await deleteWorkspaceViaAPI(hubUrl, adminToken, peer)
  }
})

for (const finish of ['retry', 'logout', 'reload'] as const) {
  test(`keeps one acknowledged reorder through page hide and ${finish}`, async ({ page, emptyWorkspace, leapmuxServer }) => {
    const { workspaceId } = emptyWorkspace
    const { hubUrl, workerId, adminToken } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const ids: string[] = []
    for (const title of ['Earlier', 'Later']) {
      const tab = await runCLI(cli, ['terminal', 'open', '--worker', workerId, '--workspace', workspaceId, '--title', title]) as { id: string }
      ids.push(tab.id)
    }
    let acknowledged = 0n
    page.on('websocket', (socket) => {
      if (new URL(socket.url()).pathname !== WS_USER_EVENTS_ROUTE)
        return
      socket.on('framereceived', ({ payload }) => {
        const event = decodeUserEventsFrame(payload)?.event
        if (event?.case === 'delta' && event.value.ackedClientSeqs.layout)
          acknowledged = event.value.ackedClientSeqs.layout
      })
    })
    await gotoWorkspace(page, await freshAdminSessionViaAPI(hubUrl), workspaceId)
    const row = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(ids[1]!)))
    await expect(row).toHaveAccessibleName('Later')
    const release = deferred<void>()
    const writes: Request[] = []
    await page.route(layoutEndpoint, async (route) => {
      const request = route.request()
      if (!decodeWrite(request).commands.some(c => c.command?.kind.case === 'reorderTabs')) {
        await route.fallback()
        return
      }
      writes.push(request)
      if (writes.length > 1) {
        await route.continue()
        return
      }
      // Hold only the reply. The real Hub already committed and sent its stream update.
      const response = await route.fetch()
      await expect(response).toBeOK()
      await release.promise
      if (finish === 'retry')
        await route.abort()
      else
        await route.fulfill({ response })
    })
    const notice = page.getByRole('status').filter({ hasText: 'Tab moved.' })
    const order = () => sidebarLeafIds(page, workspaceId)
    try {
      await row.press('Alt+ArrowUp')
      await expect.poll(order).toEqual(ids.toReversed())
      await expect.poll(() => writes.length).toBe(1)
      const command = decodeWrite(writes[0]!).commands[0]!
      await expect.poll(() => acknowledged).toBe(command.clientSeq)
      await page.evaluate(() => {
        for (let n = 0; n < 2; n++)
          window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }))
      })
      await settleFrames(page)
      await expect(notice).toHaveCount(0)
      expect(writes).toHaveLength(1)
      if (finish === 'logout')
        await logoutViaUI(page)
      else if (finish === 'reload')
        await page.reload()
      release.resolve()
      if (finish === 'retry') {
        await expect(notice).toHaveCount(1)
        expect(writes).toHaveLength(2)
        expect(writes[1]!.postDataBuffer()).toEqual(writes[0]!.postDataBuffer())
        await page.reload()
      }
      else if (finish === 'logout') {
        await gotoWorkspace(page, adminToken, workspaceId)
      }
      await expect.poll(order).toEqual(ids.toReversed())
      await expect(notice).toHaveCount(0)
      expect(writes).toHaveLength(finish === 'retry' ? 2 : 1)
    }
    finally {
      release.resolve()
    }
  })
}

test.describe('projected order on a phone', () => {
  test.use(PHONE_METRICS)

  test('shows the reordered drawer and sheet before the write reaches the Hub', async ({ page, emptyWorkspace, leapmuxServer }) => {
    const { workspaceId } = emptyWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const ids: string[] = []
    for (const title of ['First', 'Second']) {
      const tab = await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', leapmuxServer.workerId, '--title', title]) as { id: string }
      ids.push(tab.id)
    }
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    const toggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    await toggle.tap()
    const row = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(ids[1]!)))
    await expect(row).toHaveAccessibleName('Second')
    const held = await hold(page, 'reorderTabs')
    const sheetOrder = () => page.getByTestId('tab-sheet-row').evaluateAll(rows => rows.map(r => r.dataset.tabId))
    try {
      await row.press('Alt+ArrowUp')
      await held.blocked
      expect(await sidebarLeafIds(page, workspaceId)).toEqual(ids.toReversed())
      await toggle.tap()
      await page.getByTestId('tab-chip').tap()
      await expect.poll(sheetOrder).toEqual(ids.toReversed())
      const saved = page.waitForResponse(layoutEndpoint)
      held.release()
      await saved
      await settleFrames(page)
      expect(await sheetOrder()).toEqual(ids.toReversed())
      expect(held.commands).toHaveLength(1)
    }
    finally {
      held.release()
    }
  })
})

test('keeps the projected floating strip stable through a settings update and confirmation', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const win = await runCLI(cli, ['window', 'create', workspaceId, '--x', '0.1', '--y', '0.1', '--width', '0.5', '--height', '0.5']) as { root_node_id: string }
  const ids: string[] = []
  for (const title of ['Top', 'Bottom']) {
    const tab = await runCLI(cli, ['terminal', 'open', '--tile', win.root_node_id, '--worker', leapmuxServer.workerId, '--title', title]) as { id: string }
    ids.push(tab.id)
  }
  await gotoWorkspace(page, leapmuxServer.adminToken, workspaceId)
  const row = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(ids[1]!)))
  await expect(row).toHaveAccessibleName('Bottom')
  const held = await hold(page, 'reorderTabs')
  const setting = 'compact_indentation'
  const prior = await runCLI(cli, ['settings', 'get', setting]) as { customized: boolean, effective_json: boolean }
  const strip = page.getByTestId('floating-window').getByTestId('tab')
  const order = () => strip.evaluateAll(tabs => tabs.map(tab => tab.dataset.tabId))
  try {
    await observeFrames(page, 'keydown', '[data-testid="floating-window"] [data-testid="tab"]')
    await row.press('Alt+ArrowUp')
    await held.blocked
    await settleFrames(page)
    expect(await page.evaluate(() => Reflect.get(window, 'sidebarOrderFrames'))).toEqual([ids.toReversed(), ids.toReversed()])
    await runCLI(cli, ['settings', 'set', setting, String(!prior.effective_json)])
    expect(await order()).toEqual(ids.toReversed())
    await strip.first().evaluate((tab) => {
      const list = tab.parentElement!
      const changes: string[][] = []
      Reflect.set(window, 'stripChanges', changes)
      new MutationObserver(() => changes.push(Array.from(list.children, row => row.getAttribute('data-tab-id') ?? '').filter(Boolean)))
        .observe(list, { childList: true })
    })
    held.release()
    await expect(page.getByRole('status').filter({ hasText: 'Tab moved.' })).toHaveCount(1)
    await settleFrames(page)
    expect(await order()).toEqual(ids.toReversed())
    const changes = await page.evaluate(() => Reflect.get(window, 'stripChanges') as string[][])
    for (const change of changes)
      expect(change).toEqual(ids.toReversed())
    expect(held.commands).toHaveLength(1)
  }
  finally {
    held.release()
    await runCLI(cli, prior.customized ? ['settings', 'set', setting, String(prior.effective_json)] : ['settings', 'reset', setting])
  }
})
