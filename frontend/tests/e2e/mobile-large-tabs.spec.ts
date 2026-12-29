import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fromBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { accountStorageKey, KEY_LAYOUT_CHECKPOINT, storageAccountFor } from '~/lib/browserStorage'
import { generateId } from '~/lib/sync/id'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { LayoutSyncSchema } from '../../src/generated/proto/leapmux/v1/user_sync_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { observeProtocol, protocolSummary } from './helpers/protocolMetrics'
import { waitForStoredEntry } from './helpers/storage'
import { COARSE_POINTER_METRICS } from './helpers/touch'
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
  writeFileSync(join(dir, 'file-0.txt'), 'first file')
  writeFileSync(join(dir, `file-${count - 1}.txt`), 'last file')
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
  await using _observer = await observeProtocol(page, tabIds)
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  const chip = page.getByTestId('tab-chip')
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(count))
  await expect(chip).toContainText('file-0.txt')
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
  await expect.poll(async () => (await protocolSummary(page)).layouts.length).toBe(1)
  const cold = await protocolSummary(page, info, 'cold')
  expect(cold.responses.WatchWorkerPrivateEvents).toBeLessThan(25)
  expect(cold.payloads).toBe(count)
  expect(cold.firstPayloadMs).toBeGreaterThan(0)
  expect(cold.firstPayloadMs).toBeLessThanOrEqual(cold.metadataMs)
  expect(cold.layouts[0]?.bytes).toBeLessThan(180_000)
  expect(cold.layouts[0]?.matched).toBe(count)
  expect(cold.layouts[0]?.compressed).toBeGreaterThan(0)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, ['tab', 'pin', tabIds[0]!])
  await expect(page.getByTestId('tab-chip-pin')).toBeVisible()
  await runCLI(cli, ['tab', 'unpin', tabIds[0]!])
  await expect(page.getByTestId('tab-chip-pin')).not.toBeVisible()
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
  await page.evaluate(() => window.disconnectProtocol(false))
  await runCLI(cli, ['tab', 'pin', tabIds[0]!])
  await page.evaluate(() => window.releaseProtocol())
  await expect(page.getByTestId('tab-chip-pin')).toBeVisible()
  const missed = await protocolSummary(page, info, 'missed')
  expect(missed.layouts.at(-1)).toMatchObject({ patch: 1, tabs: 1, matched: 1 })
  await runCLI(cli, ['tab', 'unpin', tabIds[0]!])
  await expect(page.getByTestId('tab-chip-pin')).not.toBeVisible()
  expect(cold.workerCheckpoints).toBe(1)
  await page.evaluate(() => window.disconnectProtocol(true))
  await page.evaluate(() => window.releaseProtocol())
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(2)
  const resumed = await protocolSummary(page, info, 'private')
  expect(resumed.workerResumes).toBe(1)
  expect(resumed.payloads).toBe(count)
  await expect(chip).toContainText('file-0.txt')
  const rows = page.getByTestId('tab-sheet-row')
  const leaves = sidebarLeaves(page, workspaceId)
  await chip.tap()
  const selected = rows.getByRole('tab', { selected: true })
  await expect(selected).toBeFocused()
  expect(await rows.count()).toBeLessThan(60)
  await page.keyboard.press('End')
  const last = rows.filter({ hasText: `file-${count - 1}.txt` })
  await expect(last.getByRole('tab')).toBeFocused()
  await expect(last).toBeInViewport()
  await page.keyboard.press('Home')
  await expect(rows.filter({ hasText: 'file-0.txt' }).getByRole('tab')).toBeFocused()
  const scroller = page.getByTestId('tab-sheet-list').locator('..')
  await scroller.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  await expect(last).toBeInViewport()
  await last.tap()
  await expect(chip).toContainText(`file-${count - 1}.txt`)
  await chip.tap()
  await expect(selected).toBeInViewport()
  await expect(selected).toBeFocused()
  await expect(selected).toHaveAttribute('aria-posinset', String(count))
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
  const tree = workspaceChildren(page, workspaceId).getByTestId('workspace-tab-tree')
  await expect(tree).toBeInViewport()
  expect(await leaves.count()).toBeLessThan(60)
  const section = tree.locator('xpath=ancestor::*[@data-testid="sidebar-section-scroll"]')
  // The selected row can stay mounted outside the viewport. Check a different
  // row in the middle to prove that scrolling mounts new rows.
  await section.evaluate((el) => {
    el.scrollTop = el.scrollHeight / 2
  })
  await expect(leaves.filter({ hasText: 'file-1002.txt' })).toBeInViewport()
  await section.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  await expect(leaves.filter({ hasText: `file-${count - 1}.txt` })).toBeInViewport()
  expect(await leaves.count()).toBeLessThan(60)
  await section.evaluate((el) => {
    el.scrollTop = 0
  })
  const first = leaves.filter({ hasText: 'file-0.txt' })
  await expect(first).toBeInViewport()
  await first.tap()
  await expect(chip).toContainText('file-0.txt')
  const navigation = await protocolSummary(page, info, 'navigation')
  const account = storageAccountFor(new URL(hubUrl).origin, leapmuxServer.adminUserId)
  const key = accountStorageKey(account, KEY_LAYOUT_CHECKPOINT)
  await waitForStoredEntry(page, key, value => value instanceof Uint8Array
    && fromBinary(LayoutSyncSchema, value).rev === BigInt(navigation.layoutRevision), 'the last unpin must reach disk')
  await page.reload()
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(count))
  await expect(chip).toContainText('file-0.txt')
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
  const reload = await protocolSummary(page, info, 'reload')
  expect(reload.layouts).toHaveLength(1)
  expect(reload.payloads).toBe(count)
  expect(reload.workerResumes).toBe(0)
  if (reload.resumeRequests[0])
    expect(reload.layouts[0]).toMatchObject({ tabs: 0, patch: 1 })
  else
    expect(reload.layouts[0]).toMatchObject({ tabs: count, matched: count, patch: 0 })

  // Deny only this read. The account and Worker key store stay available.
  await page.addInitScript((key) => {
    const get = IDBObjectStore.prototype.get
    IDBObjectStore.prototype.get = function (query) {
      if (query === key)
        throw new DOMException('Storage denied', 'SecurityError')
      return get.call(this, query)
    }
  }, key)
  await page.reload()
  await expect(chip).toContainText('file-0.txt')
  await expect.poll(async () => (await protocolSummary(page)).barriers).toBe(1)
  const denied = await protocolSummary(page, info, 'denied')
  expect(denied.resumeRequests).toEqual([false])
  expect(denied.layouts).toMatchObject([{ tabs: count, matched: count, patch: 0 }])
  const variants = await page.evaluate(() => window.measureLayoutDecode())
  expect(variants.map(v => v.tabs)).toEqual([count, count, count])
  await info.attach('decode', { body: JSON.stringify(variants), contentType: 'application/json' })
})
