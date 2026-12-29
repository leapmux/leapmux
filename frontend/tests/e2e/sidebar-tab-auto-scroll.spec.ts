import { expect } from '@playwright/test'
import { test } from './fixtures'
import { dragSidebarLeafTo } from './helpers/drag'
import { settleTransitions } from './helpers/frames'
import { tabIdSelector } from './helpers/tabSelectors'
import { boxOf, sidebarLeafLabels, sidebarLeaves, sidebarSectionHeader, workspaceChildren } from './helpers/ui'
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
