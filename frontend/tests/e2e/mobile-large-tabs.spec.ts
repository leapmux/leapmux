import type { ProtocolActionSamples } from './helpers/protocolMetrics'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fromBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { accountStorageKey, KEY_LAYOUT_CHECKPOINT, KEY_WORKSPACE_MRU, storageAccountFor } from '~/lib/browserStorage'
import { generateId } from '~/lib/sync/id'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { LayoutSyncSchema } from '../../src/generated/proto/leapmux/v1/user_sync_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { measureLocationMoves } from './helpers/locationMeasurements'
import { measureProtocolAction, observeProtocol, protocolActionStatistics, protocolSummary } from './helpers/protocolMetrics'
import { holdStorageHydrationUntilCheckpointRead, readEntry, waitForStoredEntry, writeEntry } from './helpers/storage'
import { tabIdSelector } from './helpers/tabSelectors'
import { COARSE_POINTER_METRICS, PHONE_METRICS } from './helpers/touch'
import { loginViaToken, openWorkspace, sidebarLeaves, workspaceChildren } from './helpers/ui'

test.use(COARSE_POINTER_METRICS)

test('keeps a large mobile tab list small while navigating to either end', async ({ page, emptyWorkspace, leapmuxServer }, info) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = emptyWorkspace
  const channel = await getTestChannel(hubUrl, adminToken)
  const count = 2000
  const tabIds = Array.from({ length: count }, () => generateId())
  const prefix = crypto.randomUUID()
  const dir = join(leapmuxServer.agentEnv.HOME!, prefix)
  mkdirSync(dir)
  const firstFileText = 'first file'
  const lastFileText = 'last file'
  writeFileSync(join(dir, 'file-0.txt'), firstFileText)
  writeFileSync(join(dir, `file-${count - 1}.txt`), lastFileText)
  for (let index = 0; index < count; index++) {
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId: tabIds[index]!,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      payload: fileTabPayload(join(dir, `file-${index}.txt`), dir),
    })
  }
  const account = storageAccountFor(new URL(hubUrl).origin, leapmuxServer.adminUserId)
  const workspaceMruKey = accountStorageKey(account, KEY_WORKSPACE_MRU)
  await loginViaToken(page, adminToken)
  // Set the starting workspace without loading the app or warming file metadata.
  await page.goto('/icons/leapmux-icon-16.png')
  await writeEntry(page, workspaceMruKey, [workspaceId], Date.now() + 60_000)
  await using _observer = await observeProtocol(page, {
    expectedIds: tabIds,
    content: { kind: 'file', text: firstFileText },
    holdPrivateSnapshot: true,
  })
  await openWorkspace(page, workspaceId)
  const chip = page.getByTestId('tab-chip')
  const fileContent = page.getByTestId('file-viewer-content').filter({ visible: true })
  const firstFile = fileContent.getByText(firstFileText, { exact: true }).filter({ visible: true }).first()
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(count))
  try {
    await expect.poll(async () => (await protocolSummary(page)).privateSnapshotPauses).toBe(1)
    await expect.poll(async () => (await protocolSummary(page)).privateBatches).toBeGreaterThan(1)
    await expect(chip).toContainText('file-0.txt')
    const priority = await protocolSummary(page)
    expect(priority.firstPrivateBatchPayloads).toBe(1)
    expect(priority.reconciliations).toBe(0)
  }
  finally {
    await page.evaluate(() => window.releasePrivateSnapshot())
  }
  await expect(firstFile).toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).contentMs).toBeGreaterThan(0)
  await expect.poll(async () => (await protocolSummary(page)).reconciliations).toBe(1)
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(1)
  const cold = await protocolSummary(page, info, 'cold with paused private snapshot dispatch')
  expect(cold.responses.WatchWorkerPrivateEvents).toBeLessThan(25)
  expect(cold.payloads).toBe(count)
  expect(cold.metadataMs).toBeGreaterThan(0)
  expect(cold.barriers).toBe(1)
  expect(cold.layouts[0]?.bytes).toBeLessThan(180_000)
  expect(cold.layouts[0]).toMatchObject({ matched: count, encodingsMatch: true })
  expect(cold.layouts[0]?.compressed).toBeGreaterThan(0)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, ['tab', 'pin', tabIds[0]!])
  await expect(page.getByTestId('tab-chip-pin')).toBeVisible()
  await runCLI(cli, ['tab', 'unpin', tabIds[0]!])
  await expect(page.getByTestId('tab-chip-pin')).not.toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(3)
  const edits = await protocolSummary(page, info, 'edits')
  expect(edits.layouts).toHaveLength(3)
  for (const edit of edits.layouts.slice(1)) {
    expect(edit.bytes).toBeLessThan(2048)
    expect(edit.tabs).toBe(1)
    expect(edit.matched).toBe(1)
  }
  await page.evaluate(() => window.disconnectProtocol(false))
  await page.evaluate(() => window.releaseProtocol())
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(4)
  const reconnect = await protocolSummary(page, info, 'unchanged')
  expect(reconnect.resumeRequests).toEqual([false, true])
  expect(reconnect.layouts.at(-1)).toMatchObject({ patch: 1, tabs: 0 })
  const rows = page.getByTestId('tab-sheet-row')
  const firstSheetRow = rows.and(page.locator(tabIdSelector(tabIds[0]!)))
  const firstRow = firstSheetRow.getByRole('tab')
  const secondRow = rows.and(page.locator(tabIdSelector(tabIds[1]!)))
  const secondTab = secondRow.getByRole('tab')
  await chip.tap()
  await expect(firstRow).toHaveAttribute('aria-posinset', '1')
  await expect(secondTab).toHaveAttribute('aria-posinset', '2')
  await page.evaluate(() => window.disconnectProtocol(false))
  await runCLI(cli, ['tab', 'pin', tabIds[1]!])
  await expect(secondTab).toHaveAttribute('aria-posinset', '2')
  await page.evaluate(() => window.releaseProtocol())
  await expect(secondRow.getByTestId('tab-pin')).toBeVisible()
  await expect(firstRow).toHaveAttribute('aria-posinset', '2')
  await expect(secondTab).toHaveAttribute('aria-posinset', '1')
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(5)
  const missed = await protocolSummary(page, info, 'missed')
  expect(missed.layouts.at(-1)).toMatchObject({ patch: 1, tabs: 1 })
  await runCLI(cli, ['tab', 'unpin', tabIds[1]!])
  await expect(secondRow.getByTestId('tab-pin')).not.toBeVisible()
  // An unpinned tab goes first among unpinned tabs. Restore the original
  // order for the navigation and reload measurements.
  await expect(secondTab).toHaveAttribute('aria-posinset', '1')
  const firstRowPin = firstSheetRow.getByTestId('tab-pin')
  await runCLI(cli, ['tab', 'pin', tabIds[0]!])
  await expect(firstRowPin).toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(7)
  await runCLI(cli, ['tab', 'unpin', tabIds[0]!])
  await expect(firstRowPin).not.toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(8)
  await expect(firstRow).toHaveAttribute('aria-posinset', '1')
  await expect(secondTab).toHaveAttribute('aria-posinset', '2')
  await page.getByTestId('tab-sheet').press('Escape')
  await expect(chip).toHaveAttribute('aria-expanded', 'false')
  expect(cold.workerCheckpoints).toBe(1)
  await page.evaluate(() => window.disconnectProtocol(true))
  await page.evaluate(() => window.releaseProtocol())
  await expect.poll(async () => (await protocolSummary(page)).reconciliations).toBe(2)
  const resumed = await protocolSummary(page, info, 'private')
  expect(resumed.barriers).toBe(2)
  expect(resumed.workerResumes).toBe(1)
  expect(resumed.payloads).toBe(count)
  await expect(chip).toContainText('file-0.txt')
  const leaves = sidebarLeaves(page, workspaceId)
  const selected = rows.getByRole('tab', { selected: true })
  const last = rows.filter({ hasText: `file-${count - 1}.txt` })
  const sampleCount = 5
  const actionSamples: Record<string, ProtocolActionSamples> = {}
  async function measure(action: string, run: () => Promise<void>) {
    const samples = actionSamples[action] ??= { inputQueueMs: [], inputDispatchMs: [], inputToFrameMs: [] }
    await measureProtocolAction(page, samples, run)
  }
  for (let sample = 0; sample < sampleCount; sample++) {
    await measure('open tab sheet', () => chip.tap())
    await expect(selected).toBeFocused()
    expect(await rows.count()).toBeLessThan(60)
    await measure('focus last tab', () => page.keyboard.press('End'))
    await expect(last.getByRole('tab')).toBeFocused()
    await expect(last).toBeInViewport()
    await measure('focus first tab', () => page.keyboard.press('Home'))
    await expect(firstRow).toBeFocused()
    if (sample + 1 < sampleCount) {
      await measure('close tab sheet', () => page.keyboard.press('Escape'))
      await expect(chip).toHaveAttribute('aria-expanded', 'false')
    }
  }
  const scroller = page.getByTestId('tab-sheet-list').locator('..')
  await scroller.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  await expect(last).toBeInViewport()
  await last.tap()
  await expect(chip).toContainText(`file-${count - 1}.txt`)
  await expect(fileContent.getByText(lastFileText, { exact: true }).filter({ visible: true }).first()).toBeVisible()
  await chip.tap()
  await expect(selected).toBeInViewport()
  await expect(selected).toBeFocused()
  await expect(selected).toHaveAttribute('aria-posinset', String(count))
  await measure('close tab sheet', () => page.keyboard.press('Escape'))
  const timings = Object.fromEntries(Object.entries(actionSamples).map(([action, samples]) =>
    [action, protocolActionStatistics(samples)]))
  for (const [action, phases] of Object.entries(timings)) {
    expect(phases.inputQueueMs.count, action).toBe(sampleCount)
    expect(phases.inputDispatchMs.count, action).toBe(sampleCount)
    expect(phases.inputToFrameMs.count, action).toBe(sampleCount)
  }
  await info.attach('interaction timing', { body: JSON.stringify(timings), contentType: 'application/json' })
  await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
  const tree = workspaceChildren(page, workspaceId).getByTestId('workspace-tab-tree')
  await expect(tree).toBeInViewport()
  expect(await leaves.count()).toBeLessThan(60)
  const mountedLeaves = await leaves.count()
  const focused = leaves.filter({ hasText: 'file-1002.txt' })
  await expect(leaves.first()).toHaveCSS('height', '36px')
  const section = tree.locator('xpath=ancestor::*[@data-testid="sidebar-section-scroll"]')
  // The selected row can stay mounted outside the viewport. Check a different
  // row in the middle to prove that scrolling mounts new rows.
  await section.evaluate((el) => {
    el.scrollTop = el.scrollHeight / 2
  })
  await expect(focused).toBeInViewport()
  await focused.focus()
  await section.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  await expect(leaves.filter({ hasText: `file-${count - 1}.txt` })).toBeInViewport()
  await expect(focused).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  const preceding = leaves.filter({ hasText: 'file-1001.txt' })
  await expect(preceding).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(focused).toBeFocused()
  expect(await leaves.count()).toBeLessThan(60)
  await section.evaluate((el) => {
    el.scrollTop = 0
  })
  const first = leaves.filter({ hasText: 'file-0.txt' })
  await expect(first).toBeInViewport()
  await first.tap()
  await expect(chip).toContainText('file-0.txt')
  const navigation = await protocolSummary(page, info, 'navigation')
  const key = accountStorageKey(account, KEY_LAYOUT_CHECKPOINT)
  let savedSnapshotId = ''
  await waitForStoredEntry(page, key, (value) => {
    if (!(value instanceof Uint8Array))
      return false
    const stored = fromBinary(LayoutSyncSchema, value)
    if (stored.rev !== BigInt(navigation.layoutRevision))
      return false
    savedSnapshotId = stored.snapshotId
    return true
  }, 'the last unpin must reach disk')
  expect(savedSnapshotId).toHaveLength(48)
  async function reloadMeasurements(label: string) {
    await page.reload()
    await expect(page.getByTestId('tab-chip-count')).toHaveText(String(count))
    await expect(chip).toContainText('file-0.txt')
    await expect(firstFile).toBeVisible()
    await expect.poll(async () => (await protocolSummary(page)).contentMs).toBeGreaterThan(0)
    await expect.poll(async () => (await protocolSummary(page)).reconciliations).toBe(1)
    await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(1)
    const result = await protocolSummary(page, info, label)
    expect(result.payloads).toBe(count)
    expect(result.workerResumes).toBe(0)
    return result
  }
  const reload = await reloadMeasurements('reload')
  if (reload.resumeRequests[0]) {
    expect(await page.evaluate(id => window.matchesFirstProtocolResume(id), savedSnapshotId)).toBe(true)
    expect(reload.layouts[0]).toMatchObject({ tabs: 0, patch: 1 })
  }
  else {
    expect(reload.layouts[0]).toMatchObject({ tabs: count, matched: count, patch: 0 })
  }

  const readySnapshot = (await readEntry(page, key))?.v
  expect(readySnapshot).toBeInstanceOf(Uint8Array)
  const readySnapshotId = fromBinary(LayoutSyncSchema, readySnapshot as Uint8Array).snapshotId
  const controlledRead = await holdStorageHydrationUntilCheckpointRead(page, key, workspaceMruKey)
  try {
    const ready = await reloadMeasurements('reload with ready checkpoint')
    expect(ready.resumeRequests).toEqual([true])
    expect(await page.evaluate(id => window.matchesFirstProtocolResume(id), readySnapshotId)).toBe(true)
    expect(ready.layouts[0]).toMatchObject({ tabs: 0, patch: 1 })
  }
  finally {
    await controlledRead.dispose()
  }

  // Deny only this read. The account and Worker key store stay available.
  await page.addInitScript((key) => {
    const get = IDBObjectStore.prototype.get
    IDBObjectStore.prototype.get = function (query) {
      if (query === key)
        throw new DOMException('Storage denied', 'SecurityError')
      return get.call(this, query)
    }
  }, key)
  const denied = await reloadMeasurements('denied')
  expect(denied.resumeRequests).toEqual([false])
  expect(denied.layouts).toMatchObject([{ tabs: count, matched: count, patch: 0 }])
  const variants = await page.evaluate(() => window.measureLayoutDecode())
  expect(variants.map(v => v.tabs)).toEqual([count, count, count])
  await info.attach('decode', { body: JSON.stringify(variants), contentType: 'application/json' })
  await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
  await leaves.and(page.locator(tabIdSelector(tabIds[1]!))).press('Alt+ArrowUp')
  await expect(leaves.first()).toHaveAttribute('data-tab-id', tabIds[1]!)
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBeGreaterThan(1)
  await page.reload()
  await chip.tap()
  await expect(secondTab).toHaveAttribute('aria-posinset', '1')
  await info.attach('single folder', { body: JSON.stringify({ mountedLeaves, mountedSheetRows: await rows.count() }), contentType: 'application/json' })
})

test('measures checkout discovery and compact layout across 2,000 directories', async ({ page, emptyWorkspace, leapmuxServer }, info) => {
  // Use the same full phone viewport for both directory populations.
  await page.setViewportSize(PHONE_METRICS.viewport)
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = emptyWorkspace
  const channel = await getTestChannel(hubUrl, adminToken)
  const prefix = crypto.randomUUID()
  const ids = Array.from({ length: 2000 }, (_, i) => i === 0 ? `${prefix}-0` : generateId())
  for (const [index, tabId] of ids.entries()) {
    const dir = join(leapmuxServer.agentEnv.HOME!, prefix, String(index))
    mkdirSync(dir, { recursive: true })
    const path = join(dir, `file-${index}.txt`)
    writeFileSync(path, 'test')
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      payload: fileTabPayload(path, dir),
    })
  }
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string, tabs_by_tile: Record<string, { id: string }[]> }
  expect(layout.tabs_by_tile[layout.root_node_id]?.map(row => row.id)).toEqual(ids)
  await using _observer = await observeProtocol(page, {
    expectedIds: ids,
    content: { kind: 'file', text: 'test' },
  })
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(ids.length))
  await expect(page.getByTestId('tab-chip')).toContainText('file-0.txt')
  await expect.poll(async () => (await protocolSummary(page)).reconciliations).toBe(1)
  await expect(page.getByTestId('file-viewer-content').getByText('test', { exact: true }).filter({ visible: true }).first()).toBeVisible()
  await expect.poll(async () => (await protocolSummary(page)).contentMs).toBeGreaterThan(0)
  await expect.poll(async () => (await protocolSummary(page)).checkoutResults).toBe(ids.length)
  await measureLocationMoves(page, info, leapmuxServer, workspaceId, cli, ids)
})
