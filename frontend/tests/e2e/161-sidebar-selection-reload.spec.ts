import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { activeTabKey, focusedTileKey, tileActiveTabsKey } from '../../src/components/shell/tabPersistenceKeys'
import { accountStorageKey, storageAccountFor } from '../../src/lib/browserStorage'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { readEntry } from './helpers/storage'
import { openTerminalViaUI, sidebarLeaves, tiles, waitForActiveTabContext, waitForWorkspaceReady, workspaceRow } from './helpers/ui'

/**
 * The sidebar tab tree and the tab bar read DIFFERENT pointers -- the tree asks
 * `activeKeyForWorkspace`, the bar asks `activeKeyForTile` -- so a reload is the
 * one moment they can disagree, and nothing exercised it.
 *
 * They used to disagree. `activeKeyForWorkspace` heals on read by synthesising
 * `mruHead` when nothing is chosen, and `mru` was never persisted, so every tab
 * came back scoring zero and the healed answer was always the FIRST tab.
 * `useTabPersistence` then had no ordering guarantee against
 * `restoreTabSelection`: on the ticks where the writer ran first it persisted
 * that synthesised first-tab answer over the real stored key, and the restore
 * read back its own clobbered value. The per-tile key was never synthesised, so
 * the bar stayed correct while the tree jumped to the first tab.
 *
 * That is now fixed at the root: `mru` is persisted to IndexedDB
 * (`KEY_TAB_MRU`, seeded eagerly by `createTabMetadataStore`), so the healed
 * head after a reload is the genuinely most-recent tab. `useTabPersistence`
 * also requires `isBootstrapped`, `hasProjectedTree`, and `isSettled` so it
 * cannot overwrite saved keys before restoration completes. This spec stays
 * as the end-to-end guard: both the bar and the tree must land on the tab the
 * user actually activated, not the first one.
 *
 * Only a real reload reproduces it -- the unit tests in
 * `useTabPersistence.test.ts` pin the window itself, this pins the symptom.
 */

const TAB_COUNT = 3

/** Tab-bar tabs, scoped to the rendered copy: the shell mounts the shell twice. */
function tabs(page: Page): Locator {
  return page.locator('[data-testid="tab"]:visible')
}

/**
 * The sidebar tab-tree row the tree reports as active, scoped to THIS
 * workspace's subtree.
 *
 * `sidebarLeaves` carries the scoping this needs and a bare
 * `[data-testid="tab-tree-leaf"]` locator does not: the app mounts the sidebar
 * twice, and every EXPANDED workspace publishes its own `data-active` row, so
 * an app-wide locator can resolve to two nodes and fail on a strict-mode
 * violation that has nothing to do with the selection under test.
 */
function activeSidebarRow(page: Page, workspaceId: string): Locator {
  return sidebarLeaves(page, workspaceId).and(page.locator('[data-active="true"]'))
}

test.describe('sidebar selection across a reload', () => {
  test('the sidebar tree and the tab bar agree on the active tab', async ({ page, authenticatedWorkspace }) => {
    const wsId = authenticatedWorkspace.workspaceId
    await waitForWorkspaceReady(page)

    // A fixed number of opens, each awaited to completion, rather than looping
    // on the count: `openTerminalViaUI` returns when the RPC resolves, which is
    // BEFORE the CRDT op projects the tab, so a count-driven loop reads a stale
    // total and clicks again -- landing four tabs and failing its own
    // assertion.
    const startingTabs = await tabs(page).count()
    for (let i = startingTabs; i < TAB_COUNT; i++) {
      await openTerminalViaUI(page)
      await expect(tabs(page)).toHaveCount(i + 1)
    }
    await expect(tabs(page)).toHaveCount(TAB_COUNT)

    // Activate the MIDDLE tab: first and last are what a broken fallback picks.
    await tabs(page).nth(1).click()
    await expect(tabs(page).nth(1)).toHaveAttribute('aria-selected', 'true')

    // Identify the tab by id, not by its rendered label. Two terminals can
    // carry the same title -- the shell's OSC title wins, and two shells in one
    // cwd report the same one -- so a text assertion would pass even if the
    // tree landed on the wrong terminal.
    const activeTabId = await tabs(page).nth(1).getAttribute('data-tab-id')
    expect(activeTabId).toBeTruthy()
    await expect(activeSidebarRow(page, wsId)).toHaveAttribute('data-tab-id', activeTabId!)

    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(tabs(page)).toHaveCount(TAB_COUNT)

    // The tab bar reads the per-tile pointer and always survived the reload.
    await expect(tabs(page).nth(1)).toHaveAttribute('aria-selected', 'true')
    await expect(tabs(page).nth(1)).toHaveAttribute('data-tab-id', activeTabId!)

    // The tree reads the per-workspace pointer, which is what the writer used
    // to overwrite with the first tab.
    await expect(activeSidebarRow(page, wsId)).toHaveCount(1)
    await expect(activeSidebarRow(page, wsId)).toHaveAttribute('data-tab-id', activeTabId!)
  })

  test('preserves active workspace, per-tile tabs, and focused tile in a fresh browser tab', async ({ page, leapmuxServer, authenticatedWorkspace }) => {
    const wsId = authenticatedWorkspace.workspaceId
    await waitForWorkspaceReady(page)
    await waitForActiveTabContext(page)

    const tileById = (targetPage: Page, tileId: string): Locator =>
      targetPage.locator(`[data-testid="tile"][data-tile-id="${cssAttributeValue(tileId)}"]:visible`)

    // Split into two tiles so we have non-trivial per-tile active tabs and a
    // non-first focused tile to restore in a brand-new tab with empty sessionStorage.
    await page.locator('[data-testid="split-horizontal"]:visible').first().click()
    await expect(tiles(page)).toHaveCount(2)

    const firstTileId = await tiles(page).nth(0).getAttribute('data-tile-id')
    const secondTileId = await tiles(page).nth(1).getAttribute('data-tile-id')
    expect(firstTileId).toBeTruthy()
    expect(secondTileId).toBeTruthy()
    expect(firstTileId).not.toBe(secondTileId)

    const firstTile = tileById(page, firstTileId!)
    const secondTile = tileById(page, secondTileId!)

    // Populate first tile to 3 tabs and activate its middle (non-first) tab.
    await firstTile.click()
    const firstTileTabs = firstTile.locator('[data-testid="tab"]:visible')
    const firstStarting = await firstTileTabs.count()
    for (let i = firstStarting; i < TAB_COUNT; i++) {
      await firstTile.locator('[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible').first().click()
      await page.locator('menu[popover]:visible [data-testid="menu-new-terminal-shell"]').first().click()
      await expect(firstTileTabs).toHaveCount(i + 1)
    }
    await firstTileTabs.nth(1).click()
    await expect(firstTileTabs.nth(1)).toHaveAttribute('aria-selected', 'true')
    const firstTileActiveTabId = await firstTileTabs.nth(1).getAttribute('data-tab-id')
    expect(firstTileActiveTabId).toBeTruthy()

    // Populate second tile to 3 tabs and activate its middle (non-first) tab,
    // which also leaves the second tile focused. An empty split tile has no
    // active tab context for one-click creation, so seed its terminals via CLI
    // and drive selection through the UI.
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const secondTileTabs = secondTile.locator('[data-testid="tab"]:visible')
    const secondStarting = await secondTileTabs.count()
    for (let i = secondStarting; i < TAB_COUNT; i++) {
      await runCLI(cli, [
        'terminal',
        'open',
        '--tile',
        secondTileId!,
        '--worker',
        leapmuxServer.workerId,
        '--dir',
        leapmuxServer.dataDir,
        '--title',
        `Second Tile ${i + 1}`,
      ])
      await expect(secondTileTabs).toHaveCount(i + 1)
    }
    await secondTileTabs.nth(1).click()
    await expect(secondTileTabs.nth(1)).toHaveAttribute('aria-selected', 'true')
    const secondTileActiveTabId = await secondTileTabs.nth(1).getAttribute('data-tab-id')
    expect(secondTileActiveTabId).toBeTruthy()
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(activeSidebarRow(page, wsId)).toHaveAttribute('data-tab-id', secondTileActiveTabId!)

    // Wait for IndexedDB write-behind to commit all three selection keys before
    // opening the fresh tab (which starts with an empty sessionStorage).
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
    const storedActiveTab = accountStorageKey(account, activeTabKey(wsId))
    const storedTileActives = accountStorageKey(account, tileActiveTabsKey(wsId))
    const storedFocusedTile = accountStorageKey(account, focusedTileKey(wsId))
    await expect.poll(async () => {
      const [activeRow, tilesRow, focusedRow] = await Promise.all([
        readEntry(page, storedActiveTab),
        readEntry(page, storedTileActives),
        readEntry(page, storedFocusedTile),
      ])
      if (typeof activeRow?.v !== 'string' || !activeRow.v.endsWith(`:${secondTileActiveTabId}`))
        return false
      if (focusedRow?.v !== secondTileId)
        return false
      if (typeof tilesRow?.v !== 'string')
        return false
      const parsed = JSON.parse(tilesRow.v) as Record<string, string>
      return parsed[firstTileId!]?.endsWith(`:${firstTileActiveTabId}`)
        && parsed[secondTileId!]?.endsWith(`:${secondTileActiveTabId}`)
    }, 'IndexedDB selection keys must commit before opening a fresh tab').toBe(true)

    // Open a brand-new browser tab (empty sessionStorage, shared IndexedDB),
    // simulating closing/reopening a tab or restarting the Tauri Desktop app.
    const second = await page.context().newPage()
    try {
      await second.goto('/')
      await waitForWorkspaceReady(second)

      await expect(workspaceRow(second, wsId)).toHaveAttribute('data-active', 'true')
      await expect(tiles(second)).toHaveCount(2)

      const secondFirstTile = tileById(second, firstTileId!)
      const secondSecondTile = tileById(second, secondTileId!)

      await expect(
        secondFirstTile.locator(`[data-testid="tab"][data-tab-id="${cssAttributeValue(firstTileActiveTabId!)}"]:visible`),
      ).toHaveAttribute('aria-selected', 'true')
      await expect(
        secondSecondTile.locator(`[data-testid="tab"][data-tab-id="${cssAttributeValue(secondTileActiveTabId!)}"]:visible`),
      ).toHaveAttribute('aria-selected', 'true')
      await expect(secondSecondTile.and(second.locator('[class*="tileFocused"]'))).toHaveCount(1)
      await expect(secondFirstTile.and(second.locator('[class*="tileFocused"]'))).toHaveCount(0)
      await expect(activeSidebarRow(second, wsId)).toHaveCount(1)
      await expect(activeSidebarRow(second, wsId)).toHaveAttribute('data-tab-id', secondTileActiveTabId!)
    }
    finally {
      await second.close()
    }
  })
})
