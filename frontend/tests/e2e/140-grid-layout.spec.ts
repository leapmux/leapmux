import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { agentTabs, expectAgentTabCount, openAgentViaUI, tiles } from './helpers/ui'

/**
 * Grid layout end-to-end tests. Each test starts from an authenticated
 * workspace with a single tile and exercises the click-driven flows the
 * unit tests can't cover (real DOM, real CSS Grid layout, real persistence
 * round-trip).
 *
 * Note: the authenticatedWorkspace fixture seeds an initial agent tab. Tests
 * that need a no-tab tile close that tab via the tab-close button first.
 */

async function makeGrid(page: Page, rows: number, cols: number) {
  await page.locator('[data-testid="make-grid"]').first().click()
  await expect(page.locator('[data-testid="grid-size-popover"]')).toBeVisible()
  await page.locator(`[data-testid="grid-size-cell-${rows - 1}-${cols - 1}"]`).click()
  await expect(page.locator('[data-testid="tile-grid"]')).toBeVisible()
}

test.describe('Grid layout', () => {
  test('Make a grid creates a 2×2 with close button only on top-right cell', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await makeGrid(page, 2, 2)

    await expect(tiles(page)).toHaveCount(4)

    const topRightCell = page.locator('[data-grid-row="0"][data-grid-col="1"]')
    await expect(topRightCell.locator('[data-testid="close-grid"]')).toBeVisible()

    await expect(page.locator('[data-testid="close-tile"]')).toHaveCount(0)
    await expect(page.locator('[data-testid="close-grid"]')).toHaveCount(1)
  })

  test('replaces the grid with a tile and preserves the agent tab on Move tabs', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // The fixture pre-seeds an agent tab; capture the count and use it as the
    // baseline so we don't depend on it being exactly 1.
    const baseline = await agentTabs(page).count()
    await openAgentViaUI(page)
    await expectAgentTabCount(page, baseline + 1)

    await makeGrid(page, 2, 2)

    await page.locator('[data-testid="close-grid"]').click()
    const closeTabs = page.getByRole('dialog', { name: 'Close tabs' })
    await expect(closeTabs).toBeVisible()
    await closeTabs.getByRole('button', { name: 'Move tabs' }).click()

    // Grid is gone, exactly one tile, agent tabs preserved.
    await expect(page.locator('[data-testid="tile-grid"]')).toHaveCount(0)
    await expect(tiles(page)).toHaveCount(1)
    await expectAgentTabCount(page, baseline + 1)
  })

  test('Make-grid popover Create button is disabled for out-of-range manual values', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.locator('[data-testid="make-grid"]').first().click()
    await expect(page.locator('[data-testid="grid-size-popover"]')).toBeVisible()
    const create = page.locator('[data-testid="grid-size-create-button"]')
    await expect(create).toBeDisabled()
    await page.locator('[data-testid="grid-size-rows-input"]').fill('21')
    await page.locator('[data-testid="grid-size-cols-input"]').fill('1')
    await expect(create).toBeDisabled()
    await page.locator('[data-testid="grid-size-rows-input"]').fill('8')
    await page.locator('[data-testid="grid-size-cols-input"]').fill('5')
    await expect(create).not.toBeDisabled()
    await create.click()
    await expect(tiles(page)).toHaveCount(40)
  })

  test('removes an empty grid at once and leaves the neighboring tab in place on Close grid', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await expect(tiles(page)).toHaveCount(1)
    const baseline = await agentTabs(page).count()
    // The seeded agent stays on the left tile, so the right tile starts empty.
    await page.locator('[data-testid="split-horizontal"]').first().click()
    await expect(tiles(page)).toHaveCount(2)

    await page.locator('[data-testid="make-grid"]').nth(1).click()
    await expect(page.locator('[data-testid="grid-size-popover"]')).toBeVisible()
    await page.locator('[data-testid="grid-size-cell-1-1"]').click()
    await expect(page.locator('[data-testid="tile-grid"]')).toBeVisible()
    await expect(tiles(page)).toHaveCount(5)

    // No tab sits in the grid, so the close commits at once and opens no dialog.
    await page.locator('[data-testid="close-grid"]').click()
    await expect(page.locator('[data-testid="tile-grid"]')).toHaveCount(0)
    await expect(page.getByRole('dialog', { name: 'Close tabs' })).toHaveCount(0)
    await expect(tiles(page)).toHaveCount(1)
    await expectAgentTabCount(page, baseline)
  })

  // Drag-resize has no e2e flow: it depends on Playwright pointer-event
  // synthesis for the column drag, which is environment-fragile in CI. The unit
  // tests of TilingLayout and GridRenderer cover setDragColRatios behaviour.
})
