import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { loginViaToken, openWorkspace, sidebarLeaves, workspaceChildren } from './helpers/ui'

test.use(COARSE_POINTER_METRICS)

test('keeps a large mobile tab list small while navigating to either end', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = emptyWorkspace
  const channel = await getTestChannel(hubUrl, adminToken)
  const count = 2000
  const prefix = crypto.randomUUID()
  const dir = join(leapmuxServer.agentEnv.HOME!, prefix)
  mkdirSync(dir)
  writeFileSync(join(dir, 'file-0.txt'), 'first file')
  writeFileSync(join(dir, `file-${count - 1}.txt`), 'last file')
  for (let index = 0; index < count; index++) {
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId: `${prefix}-${index}`,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      payload: fileTabPayload(join(dir, `file-${index}.txt`), dir),
    })
  }
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  const chip = page.getByTestId('tab-chip')
  await expect(page.getByTestId('tab-chip-count')).toHaveText(String(count))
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
})
