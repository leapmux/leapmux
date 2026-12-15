import { expect } from '@playwright/test'
import { test } from './fixtures'
import { withExtraClients } from './helpers/multiClient'
import { gotoWorkspace, tiles } from './helpers/ui'

/**
 * Multi-client layout convergence end-to-end test.
 *
 * Two browser contexts authenticate as the same admin user, navigate
 * to the same workspace, and exercise interleaved layout mutations.
 * Both contexts must converge to the same projected tree because
 * every mutation commits through `LayoutService` and broadcasts over
 * `/ws/userevents`.
 *
 * Spec: split-tile in client A → client B sees the new tile shape.
 * Then split-tile in client B → client A sees that, too. Both clients
 * end up with the same set of tile ids.
 */

test.describe('layout convergence', () => {
  test('two contexts split-tile interleaved → both converge', async ({ browser, emptyWorkspace, leapmuxServer }) => {
    const { adminToken } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, wsId),
        gotoWorkspace(pageB, adminToken, wsId),
      ])

      // Initial: each client sees one root leaf. Wait for both.
      await expect(tiles(pageA)).toHaveCount(1)
      await expect(tiles(pageB)).toHaveCount(1)

      // Client A: split horizontally. The tile's split-horizontal
      // button is mounted by `Tile.tsx` when `canSplit` is true.
      await pageA.locator('[data-testid="split-horizontal"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      // Client B should pick up the same tree via /ws/userevents.
      await expect(tiles(pageB)).toHaveCount(2)

      // Client B: split the right tile vertically. With two tiles
      // visible after the first split, the second `[data-testid=
      // "split-vertical"]` belongs to the right (newer) sibling.
      await pageB.locator('[data-testid="split-vertical"]').nth(1).click()
      await expect(tiles(pageB)).toHaveCount(3)
      await expect(tiles(pageA)).toHaveCount(3)

      // Reload checkpoint: the projection lives in Hub SQL, not in
      // sessionStorage, so a refresh must bootstrap from `UserSyncBootstrap`
      // and re-derive the same three-tile tree.
      await pageA.reload()
      await tiles(pageA).first().waitFor()
      await expect(tiles(pageA)).toHaveCount(3)
      await pageB.reload()
      await tiles(pageB).first().waitFor()
      await expect(tiles(pageB)).toHaveCount(3)
    })
  })

  test('close-tile from one client collapses in the other', async ({ browser, emptyWorkspace, leapmuxServer }) => {
    const { adminToken } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, wsId),
        gotoWorkspace(pageB, adminToken, wsId),
      ])

      // Set up: split into two tiles in A.
      await pageA.locator('[data-testid="split-horizontal"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      await expect(tiles(pageB)).toHaveCount(2)

      // Close-tile in B; the right-side tile carries `close-tile`
      // since its sibling is the close-anchor's sibling.
      await pageB.locator('[data-testid="close-tile"]').first().click()
      // After close, the projection's single-child SPLIT collapse
      // rule renders a single tile in both contexts.
      await expect(tiles(pageB)).toHaveCount(1)
      await expect(tiles(pageA)).toHaveCount(1)

      // Reload checkpoint: the close-tile undo-split path emits a
      // `CloseTileCommand` that collapses the parent SPLIT back to a LEAF
      // on the Hub. Reload re-derives the tree from the hub's confirmed state
      // and proves the LEAF collapse committed.
      await pageA.reload()
      await tiles(pageA).first().waitFor()
      await expect(tiles(pageA)).toHaveCount(1)
      await pageB.reload()
      await tiles(pageB).first().waitFor()
      await expect(tiles(pageB)).toHaveCount(1)
    })
  })
})
