import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, mouseDragOnto } from './helpers/drag'
import { tabIdSelector } from './helpers/tabSelectors'
import { boxOf, gotoWorkspace, tabById, tiles } from './helpers/ui'

/**
 * Docking a floating window's last tab back into a main tile.
 *
 * A floating window that holds one tile exists for the tabs in that tile. When
 * a drag takes its last tab into a main tile, the window has nothing left to
 * show and must close, rather than stay behind as an empty frame over the
 * layout.
 */

function tabListForTile(page: Page, tileId: string): Locator {
  return page.locator(`[data-tab-bar-tile-id="${cssAttributeValue(tileId)}"] [data-testid="tab-list"]`)
}

/** Drag the window by its title bar. */
async function moveWindow(page: Page, win: Locator, dx: number, dy: number): Promise<void> {
  const from = await boxCenter(win.getByTestId('floating-window-titlebar'))
  await mouseDragOnto(page, {
    from,
    to: { x: from.x + dx, y: from.y + dy },
  })
}

test.describe('floating window dock', () => {
  test('closes the window when its last tab is dragged into a main tile', async ({
    page,
    emptyWorkspace,
    leapmuxServer,
  }) => {
    const { adminToken, workerId } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const openShell = (title: string) => runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsId,
      '--worker',
      workerId,
      '--title',
      title,
    ]) as Promise<{ id: string }>
    const stay = await openShell('T1')
    const floated = await openShell('T2')

    await gotoWorkspace(page, adminToken, wsId)
    await expect(tiles(page)).toHaveCount(1)
    const mainTileId = await tiles(page).first().getAttribute('data-tile-id')
    expect(mainTileId).toBeTruthy()

    await tabById(page, floated.id).click()
    await tiles(page).first().getByTestId('pop-out-button').click()
    const win = page.getByTestId('floating-window')
    await expect(win).toHaveCount(1)
    await expect(win.locator(tabIdSelector(floated.id))).toBeVisible()

    await mouseDragOnto(page, {
      from: await boxCenter(win.locator(tabIdSelector(floated.id)).getByRole('tab')),
      to: await boxCenter(tabListForTile(page, mainTileId!)),
      // The page-wide row: the drop takes the tab out of the window, and the
      // check after the release must still find it.
      dragged: {
        row: tabById(page, floated.id),
        draggingClass: /tabDragging/,
      },
    })

    await expect(tabListForTile(page, mainTileId!).locator(tabIdSelector(floated.id))).toBeVisible()
    await expect(tabListForTile(page, mainTileId!).locator(tabIdSelector(stay.id))).toBeVisible()
    await expect(win).toHaveCount(0)
  })

  // The site clip moves the window and lowers its opacity before it docks, and
  // each of those writes the window's record. The dock must close the window
  // all the same.
  test('closes the window after it was moved and made translucent', async ({
    page,
    emptyWorkspace,
    leapmuxServer,
  }) => {
    const { adminToken, workerId } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const openShell = (title: string) => runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsId,
      '--worker',
      workerId,
      '--title',
      title,
    ]) as Promise<{ id: string }>
    await openShell('T1')
    const floated = await openShell('T2')

    await gotoWorkspace(page, adminToken, wsId)
    const mainTileId = await tiles(page).first().getAttribute('data-tile-id')
    expect(mainTileId).toBeTruthy()

    await tabById(page, floated.id).click()
    await tiles(page).first().getByTestId('pop-out-button').click()
    const win = page.getByTestId('floating-window')
    await expect(win).toHaveCount(1)

    await moveWindow(page, win, 160, 120)
    const titlebar = await boxOf(win.getByTestId('floating-window-titlebar'))
    await page.mouse.move(titlebar.x + titlebar.width * 0.35, titlebar.y + titlebar.height / 2)
    for (let i = 0; i < 4; i++)
      await page.mouse.wheel(0, 120)
    await expect.poll(async () => win.evaluate(el => Number.parseFloat(getComputedStyle(el).opacity))).toBeLessThan(1)

    await mouseDragOnto(page, {
      from: await boxCenter(win.locator(tabIdSelector(floated.id)).getByRole('tab')),
      to: await boxCenter(tabListForTile(page, mainTileId!)),
      // The page-wide row: the drop takes the tab out of the window, and the
      // check after the release must still find it.
      dragged: {
        row: tabById(page, floated.id),
        draggingClass: /tabDragging/,
      },
    })

    await expect(tabListForTile(page, mainTileId!).locator(tabIdSelector(floated.id))).toBeVisible()
    await expect(win).toHaveCount(0)
  })
})
