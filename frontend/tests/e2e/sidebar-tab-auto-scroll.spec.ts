import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { generateId } from '~/lib/sync/id'
import { fileTabPayload } from '~/lib/tabPayload'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { dragSidebarLeafTo } from './helpers/drag'
import { settleTransitions } from './helpers/frames'
import { createTestDirectory } from './helpers/runDirectory'
import { tabIdSelector } from './helpers/tabSelectors'
import { boxOf, gotoWorkspace, sidebarLeafLabels, sidebarLeaves, sidebarSectionHeader, workspaceChildren } from './helpers/ui'
import { listTabsForWorkspace } from './helpers/workerTabs'
import { showWorkspaceWithAgents } from './helpers/workspace'

test('keeps the tab preview under a stationary pointer as Workspaces scrolls at either edge', async ({ page, leapmuxServer }) => {
  await page.setViewportSize({ width: 1280, height: 420 })
  const agentTitles = Array.from({ length: 16 }, (_, i) => `Scroll row ${i + 1}`)
  const { workspaceId } = await showWorkspaceWithAgents(page, leapmuxServer, 'Drag across rows', { agentTitles })
  const rows = sidebarLeaves(page, workspaceId)
  // Wait for the Worker to populate the rows. Moving a pending tab into its
  // directory replaces the draggable and can interrupt a held drag.
  await expect.poll(() => sidebarLeafLabels(page, workspaceId)).toEqual(expect.arrayContaining(agentTitles))
  await settleTransitions(workspaceChildren(page, workspaceId))
  const list = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-scroll')
  const viewport = await boxOf(list)
  const distance = await list.evaluate((el) => {
    el.scrollTop = el.scrollHeight
    return el.scrollTop
  })
  expect(distance).toBeGreaterThan(100)

  // Start at the opposite end so each hold scrolls past several possible parents.
  const child = await rows.nth(1).getAttribute('data-tab-id')
  const parent = await rows.last().getAttribute('data-tab-id')
  if (!child || !parent)
    throw new Error('The sidebar rows need tab IDs.')
  for (const direction of ['up', 'down']) {
    const up = direction === 'up'
    const source = up ? rows.nth(-3) : rows.nth(1)
    await expect(source).toBeInViewport()
    const box = await boxOf(source)
    const edge = up ? viewport.y + 24 : viewport.y + viewport.height - 24
    // A fractional translation exposes rounding that accumulates on each frame.
    const center = box.y + box.height / 2
    const y = center + Math.round(edge - center) + 0.5
    const x = box.x + box.width / 2
    await dragSidebarLeafTo(source, { x, y }, false, async () => {
      await expect.poll(() => list.evaluate(el => el.scrollTop)).toBe(up ? 0 : distance)
      const preview = await boxOf(page.locator('[class*="dragOverlayAboveFloating"]'))
      expect.soft(Math.abs(preview.y + preview.height / 2 - y)).toBeLessThanOrEqual(1)
      if (up) {
        await page.keyboard.press('Escape')
        return
      }
      const last = await boxOf(rows.last())
      expect(y).toBeGreaterThan(last.y)
      expect(y).toBeLessThan(last.y + last.height)
      await expect(rows.last()).toHaveAttribute('data-parent-drop')
    })
  }
  await expect(rows.and(page.locator(tabIdSelector(child)))).toHaveAttribute('data-parent-tab-id', parent)
})

test('starts a mouse drag on the visible label and drops the tab on its parent', async ({ page, leapmuxServer }) => {
  const agentTitles = ['Parent', 'Child']
  const { workspaceId } = await showWorkspaceWithAgents(page, leapmuxServer, 'Drag from a label', { agentTitles })
  await expect.poll(() => sidebarLeafLabels(page, workspaceId)).toEqual(expect.arrayContaining(agentTitles))
  await settleTransitions(workspaceChildren(page, workspaceId))
  const rows = sidebarLeaves(page, workspaceId)
  const child = rows.filter({ has: page.getByTestId('sidebar-tab-label').filter({ hasText: /^Child$/ }) })
  const parent = rows.filter({ has: page.getByTestId('sidebar-tab-label').filter({ hasText: /^Parent$/ }) })
  const parentId = await parent.getAttribute('data-tab-id')
  if (!parentId)
    throw new Error('The parent needs a tab ID.')
  const label = child.getByTestId('sidebar-tab-label')
  const box = await boxOf(label)
  const target = await boxOf(parent)
  const x = box.x + box.width / 2
  const y = box.y + box.height / 2
  const hit = await label.evaluate((el, point) => {
    const element = document.elementFromPoint(point.x, point.y)
    return { tag: element?.tagName, className: element?.className, onLabel: el.contains(element) }
  }, { x, y })
  expect.soft(hit).toMatchObject({ onLabel: true })
  await page.mouse.move(x, y)
  await page.mouse.down()
  try {
    await page.mouse.move(x, y - 10)
    await page.mouse.move(x, target.y + target.height / 2)
    await expect(page.locator('[class*="dragOverlayAboveFloating"]')).toContainText('Make Child of Parent')
    await expect(parent).toHaveAttribute('data-parent-drop')
  }
  finally {
    await page.mouse.up()
  }
  await expect(child).toHaveAttribute('data-parent-tab-id', parentId)
})

test('keeps a fractional insertion cue while a long sidebar replaces the original target', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { workerId, hubUrl, adminToken } = leapmuxServer
  const channel = await getTestChannel(hubUrl, adminToken)
  const dir = createTestDirectory('long-sidebar-')
  const ids = Array.from({ length: 96 }, () => generateId())
  for (const [index, tabId] of ids.entries()) {
    const file = join(dir, `row-${index}.txt`)
    writeFileSync(file, String(index))
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId,
        placement: { workspaceId, insertion: TabInsertion.LAST, destination: { case: 'firstLeaf', value: {} } },
      },
      payload: fileTabPayload(file, dir),
    })
  }
  await page.setViewportSize({ width: 1280, height: 540 })
  await gotoWorkspace(page, adminToken, workspaceId)
  const row = (index: number) => sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(ids[index]!)))
  await expect(row(2)).toHaveAccessibleName('row-2.txt')
  await settleTransitions(workspaceChildren(page, workspaceId))
  const scroller = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-scroll')
  const view = await boxOf(scroller)
  const bottom = await scroller.evaluate(el => el.scrollHeight - el.clientHeight)
  const maxIndex = ids.length - 1
  expect(await sidebarLeaves(page, workspaceId).count()).toBeLessThan(60)
  for (const direction of ['up', 'down'] as const) {
    const down = direction === 'down'
    if (!down) {
      await scroller.evaluate((el) => {
        el.scrollTop = el.scrollHeight
      })
    }
    const from = down ? row(2) : row(maxIndex - 1)
    await expect(from).toBeInViewport()
    const box = await boxOf(from)
    const edge = down ? view.y + view.height - 15 : view.y + 20
    const y = Math.floor(edge) + 0.5
    await dragSidebarLeafTo(from, { x: box.x + box.width / 2, y }, false, async () => {
      await expect.poll(() => scroller.evaluate(el => el.scrollTop)).toBe(down ? bottom : 0)
      const preview = await boxOf(page.locator('[class*="dragOverlayAboveFloating"]'))
      expect(Math.abs(preview.y + preview.height / 2 - y)).toBeLessThanOrEqual(1)
      await expect(row(down ? 5 : maxIndex - 5)).toHaveCount(0)
      if (!down) {
        await page.keyboard.press('Escape')
        return
      }
      const cue = sidebarLeaves(page, workspaceId).and(page.locator('[data-insert]'))
      await expect(cue).toHaveCount(1)
      const target = await boxOf(cue)
      expect(y).toBeGreaterThanOrEqual(target.y)
      expect(y).toBeLessThan(target.y + target.height)
    })
  }
  await expect.poll(async () => (await listTabsForWorkspace(hubUrl, adminToken, workspaceId)).slice(-2).map(t => t.tab?.tabId)).toEqual([ids[maxIndex], ids[2]])
})

test('moves an expanded folder after a collapsed folder across a windowed sidebar', async ({ page, emptyWorkspace, leapmuxServer }) => {
  const { workspaceId } = emptyWorkspace
  const { workerId, hubUrl, adminToken } = leapmuxServer
  const channel = await getTestChannel(hubUrl, adminToken)
  const root = createTestDirectory('many-places-')
  const ids = Array.from({ length: 72 }, () => generateId())
  for (const [index, tabId] of ids.entries()) {
    const dir = join(root, `column-${String(index).padStart(2, '0')}`)
    mkdirSync(dir)
    const file = join(dir, `row-${index}.txt`)
    writeFileSync(file, String(index))
    await channel.callWorker(workerId, WorkerPrivateService.method.registerTabPayload, {
      creation: {
        tabId,
        placement: { workspaceId, insertion: TabInsertion.LAST, destination: { case: 'firstLeaf', value: {} } },
      },
      payload: fileTabPayload(file, dir),
    })
  }
  await page.setViewportSize({ width: 1280, height: 540 })
  await gotoWorkspace(page, adminToken, workspaceId)
  const headers = workspaceChildren(page, workspaceId).getByTestId('tab-tree-directory-group')
  const source = headers.filter({ hasText: 'column-01' })
  await expect(source.getByTestId('sidebar-location-drag-handle')).toHaveCount(1)
  expect(await headers.count()).toBeLessThan(40)
  const list = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-scroll')
  await list.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  const last = headers.filter({ hasText: 'column-71' })
  const disclosure = last.getByRole('button', { name: 'Toggle Group' })
  await disclosure.click()
  await expect(disclosure).toHaveAttribute('aria-expanded', 'false')
  await settleTransitions(workspaceChildren(page, workspaceId))
  await list.evaluate((el) => {
    el.scrollTop = el.scrollHeight
  })
  const target = await boxOf(last)
  const y = Math.floor(target.y + target.height * 0.8) + 0.5
  await list.evaluate((el) => {
    el.scrollTop = 0
  })
  await expect(source).toBeInViewport()
  const box = await boxOf(source)
  await dragSidebarLeafTo(source, { x: box.x + box.width / 2, y }, false, async () => {
    await expect(last).toHaveAttribute('data-insert', 'after')
    await expect(headers.and(page.locator('[data-insert]'))).toHaveCount(1)
    const preview = await boxOf(page.locator('[class*="dragOverlayAboveFloating"]'))
    expect(Math.abs(preview.y + preview.height / 2 - y)).toBeLessThanOrEqual(1)
    await expect(headers.filter({ hasText: 'column-04' })).toHaveCount(0)
  })
  const bar = page.locator('[data-testid="tab"]:visible')
  await expect(bar.last()).toHaveAttribute('data-tab-id', ids[1]!)
  await expect(page.getByRole('status').filter({ hasText: 'Location moved.' })).toBeVisible()
  await page.reload()
  await expect(bar.last()).toHaveAttribute('data-tab-id', ids[1]!)
})
