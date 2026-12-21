import type { Locator, Page } from '@playwright/test'
import { rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, mouseDragOnto } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import {
  assistantBubbles,
  boxOf,
  gotoWorkspace,
  openFileInDiffMode,
  selectedTabRow,
  tabById,
  tiles,
  visibleOnly,
} from './helpers/ui'
import { commitFile, initGitRepo } from './helpers/worktree'

/**
 * Multi-client layout convergence end-to-end tests.
 *
 * Two browser contexts authenticate as the same admin user, navigate
 * to the same workspace, and exercise interleaved layout mutations:
 * split, close-tile, grid creation, split/grid ratio resize, tab move,
 * floating window move and opacity, and file/artifact view-mode changes.
 * Both contexts must converge identically in real time through
 * `LayoutService` + `/ws/userevents` and match after reload.
 */

const CSV_VIEWER_TITLE = 'CSV table'
const CSV_SOURCE = 'Metric,Value\nLatency,42'

async function readHandlePercent(handle: Locator, axis: 'left' | 'top'): Promise<number> {
  return handle.evaluate((el, prop) => Number.parseFloat((el as HTMLElement).style[prop]), axis)
}

async function dragResizeHandle(
  page: Page,
  handle: Locator,
  axis: 'col' | 'row',
  delta: number,
): Promise<void> {
  const box = await boxOf(handle)
  // Grab at 25% along the handle's span so a grid column handle never lands on
  // the 50% row handle intersection (and vice versa).
  const origin = axis === 'col'
    ? { x: box.x + box.width / 2, y: box.y + box.height * 0.25 }
    : { x: box.x + box.width * 0.25, y: box.y + box.height / 2 }
  const target = axis === 'col'
    ? { x: origin.x + delta, y: origin.y }
    : { x: origin.x, y: origin.y + delta }
  await page.mouse.move(origin.x, origin.y)
  await page.mouse.down()
  try {
    await page.mouse.move(target.x, target.y, { steps: 10 })
    await settleFrames(page)
  }
  finally {
    await page.mouse.up()
  }
}

async function readFloatingWindowState(win: Locator): Promise<{ id: string, left: number, top: number, opacity: number }> {
  return win.evaluate((el) => {
    const html = el as HTMLElement
    return {
      id: html.dataset.windowId ?? '',
      left: Number.parseFloat(html.style.left),
      top: Number.parseFloat(html.style.top),
      opacity: Number.parseFloat(html.style.opacity),
    }
  })
}

async function dragFloatingWindow(page: Page, win: Locator, dx: number, dy: number): Promise<void> {
  const titlebar = win.getByTestId('floating-window-titlebar')
  const box = await boxOf(titlebar)
  // Grab the left-center of the titlebar so pointerdown never lands on the close button.
  const startX = box.x + box.width * 0.35
  const startY = box.y + box.height / 2
  await page.mouse.move(startX, startY)
  await page.mouse.down()
  try {
    await page.mouse.move(startX + dx, startY + dy, { steps: 10 })
    await settleFrames(page)
  }
  finally {
    await page.mouse.up()
  }
}

async function readPrimaryColor(page: Page): Promise<string> {
  return page.evaluate(() => {
    const probe = document.createElement('div')
    probe.style.backgroundColor = 'var(--primary)'
    document.body.append(probe)
    const color = getComputedStyle(probe).backgroundColor
    probe.remove()
    return color
  })
}

function artifactViewer(page: Page): Locator {
  return visibleOnly(page.getByRole('region', { name: CSV_VIEWER_TITLE, exact: true }))
}

function artifactViewRadio(page: Page, name: 'Preview' | 'Source'): Locator {
  return artifactViewer(page)
    .getByRole('radiogroup', { name: 'Artifact view' })
    .getByRole('radio', { name, exact: true })
}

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

  test('converges interleaved grid creation and split/grid ratio resizes across clients and reload', async ({
    browser,
    emptyWorkspace,
    leapmuxServer,
  }) => {
    const { adminToken } = leapmuxServer
    const wsId = emptyWorkspace.workspaceId

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, wsId),
        gotoWorkspace(pageB, adminToken, wsId),
      ])

      await expect(tiles(pageA)).toHaveCount(1)
      await expect(tiles(pageB)).toHaveCount(1)

      // Client A splits vertically (side-by-side) and resizes the split divider rightward.
      await pageA.locator('[data-testid="split-vertical"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      await expect(tiles(pageB)).toHaveCount(2)

      const splitHandleA = pageA.locator('[data-testid="tile-resize-handle"]').first()
      const splitHandleB = pageB.locator('[data-testid="tile-resize-handle"]').first()
      await expect(splitHandleA).toBeVisible()
      await expect(splitHandleB).toBeVisible()

      await dragResizeHandle(pageA, splitHandleA, 'col', 120)
      await expect.poll(() => readHandlePercent(splitHandleA, 'left')).toBeGreaterThan(55)
      const expectedSplitLeft = await readHandlePercent(splitHandleA, 'left')
      await expect.poll(() => readHandlePercent(splitHandleB, 'left')).toBeCloseTo(expectedSplitLeft, 1)

      // Client B turns the right tile into a 2x2 grid.
      await pageB.locator('[data-testid="make-grid"]').nth(1).click()
      await expect(pageB.locator('[data-testid="grid-size-popover"]')).toBeVisible()
      await pageB.locator('[data-testid="grid-size-cell-1-1"]').click()

      await expect(pageB.locator('[data-testid="tile-grid"]')).toBeVisible()
      await expect(pageA.locator('[data-testid="tile-grid"]')).toBeVisible()
      await expect(tiles(pageB)).toHaveCount(5)
      await expect(tiles(pageA)).toHaveCount(5)

      // Client B drags the grid column handle; client A drags the grid row handle.
      const colHandleA = pageA.locator('[data-testid="grid-resize-handle"][data-axis="col"]').first()
      const colHandleB = pageB.locator('[data-testid="grid-resize-handle"][data-axis="col"]').first()
      const rowHandleA = pageA.locator('[data-testid="grid-resize-handle"][data-axis="row"]').first()
      const rowHandleB = pageB.locator('[data-testid="grid-resize-handle"][data-axis="row"]').first()

      await dragResizeHandle(pageB, colHandleB, 'col', -60)
      await expect.poll(() => readHandlePercent(colHandleB, 'left')).toBeLessThan(45)
      const expectedColLeft = await readHandlePercent(colHandleB, 'left')
      await expect.poll(() => readHandlePercent(colHandleA, 'left')).toBeCloseTo(expectedColLeft, 1)

      await dragResizeHandle(pageA, rowHandleA, 'row', 80)
      await expect.poll(() => readHandlePercent(rowHandleA, 'top')).toBeGreaterThan(55)
      const expectedRowTop = await readHandlePercent(rowHandleA, 'top')
      await expect.poll(() => readHandlePercent(rowHandleB, 'top')).toBeCloseTo(expectedRowTop, 1)

      // Reload both clients and verify the split ratio, 2x2 grid, and grid ratios persist identically.
      await Promise.all([
        pageA.reload(),
        pageB.reload(),
      ])
      for (const page of [pageA, pageB]) {
        await expect(page.locator('[data-testid="tile-grid"]')).toBeVisible()
        await expect(tiles(page)).toHaveCount(5)
        await expect.poll(() => readHandlePercent(page.locator('[data-testid="tile-resize-handle"]').first(), 'left'))
          .toBeCloseTo(expectedSplitLeft, 1)
        await expect.poll(() => readHandlePercent(page.locator('[data-testid="grid-resize-handle"][data-axis="col"]').first(), 'left'))
          .toBeCloseTo(expectedColLeft, 1)
        await expect.poll(() => readHandlePercent(page.locator('[data-testid="grid-resize-handle"][data-axis="row"]').first(), 'top'))
          .toBeCloseTo(expectedRowTop, 1)
      }
    })
  })

  test('converges interleaved tab moves and floating window move and opacity across clients and reload', async ({
    browser,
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

    // Short titles keep all three tabs unclipped inside the split tile's tab strip.
    const alpha = await openShell('T1')
    const beta = await openShell('T2')
    const gamma = await openShell('T3')

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, wsId),
        gotoWorkspace(pageB, adminToken, wsId),
      ])

      // The layout can show three generic Terminal tabs before the Worker sends
      // the titles. Shorter titles move the drag targets under the pointer.
      for (const page of [pageA, pageB]) {
        for (const [tab, title] of [
          [alpha, 'T1'],
          [beta, 'T2'],
          [gamma, 'T3'],
        ] as const)
          await expect(tabById(page, tab.id).getByRole('tab', { name: title, exact: true })).toBeVisible()
      }

      // Client A splits vertically so tabs can move between two main tiles.
      await pageA.locator('[data-testid="split-vertical"]').first().click()
      await expect(tiles(pageA)).toHaveCount(2)
      await expect(tiles(pageB)).toHaveCount(2)

      const leftTileId = await tiles(pageA).nth(0).getAttribute('data-tile-id')
      const rightTileId = await tiles(pageA).nth(1).getAttribute('data-tile-id')
      expect(leftTileId).toBeTruthy()
      expect(rightTileId).toBeTruthy()
      await expect(tiles(pageB).nth(0)).toHaveAttribute('data-tile-id', leftTileId!)
      await expect(tiles(pageB).nth(1)).toHaveAttribute('data-tile-id', rightTileId!)

      const tileById = (page: Page, id: string) => page.locator(`[data-testid="tile"][data-tile-id="${cssAttributeValue(id)}"]`)
      const tabListForTile = (page: Page, id: string) =>
        page.locator(`[data-tab-bar-tile-id="${cssAttributeValue(id)}"] [data-testid="tab-list"]`)

      // Interleaved tab moves: client A drags beta to the right tile, then client B drags gamma there too.
      await mouseDragOnto(pageA, {
        from: await boxCenter(tabById(pageA, beta.id).getByRole('tab')),
        to: await boxCenter(tabListForTile(pageA, rightTileId!)),
        dragged: {
          row: tabById(pageA, beta.id),
          draggingClass: /tabDragging/,
        },
      })
      await expect(tileById(pageA, rightTileId!).locator(tabIdSelector(beta.id))).toBeVisible()
      await expect(tileById(pageB, rightTileId!).locator(tabIdSelector(beta.id))).toBeVisible()

      await mouseDragOnto(pageB, {
        from: await boxCenter(tabById(pageB, gamma.id).getByRole('tab')),
        to: await boxCenter(tabListForTile(pageB, rightTileId!)),
        dragged: {
          row: tabById(pageB, gamma.id),
          draggingClass: /tabDragging/,
        },
      })
      await expect(tileById(pageB, rightTileId!).locator(tabIdSelector(gamma.id))).toBeVisible()
      await expect(tileById(pageA, rightTileId!).locator(tabIdSelector(gamma.id))).toBeVisible()

      // Client B pops gamma out into a floating window while beta remains in the right tile.
      await tabById(pageB, gamma.id).click()
      await tileById(pageB, rightTileId!).getByTestId('pop-out-button').click()

      const winA = pageA.getByTestId('floating-window')
      const winB = pageB.getByTestId('floating-window')
      await expect(winB).toHaveCount(1)
      await expect(winA).toHaveCount(1)
      await expect(winA.locator(tabIdSelector(gamma.id))).toBeVisible()
      await expect(winB.locator(tabIdSelector(gamma.id))).toBeVisible()

      const initialWin = await readFloatingWindowState(winA)
      expect(initialWin.id).toBeTruthy()
      await expect(winB).toHaveAttribute('data-window-id', initialWin.id)

      // Client A moves the floating window by dragging its titlebar.
      await dragFloatingWindow(pageA, winA, 100, 70)
      await expect.poll(async () => (await readFloatingWindowState(winA)).left).toBeGreaterThan(initialWin.left + 3)
      await expect.poll(async () => (await readFloatingWindowState(winA)).top).toBeGreaterThan(initialWin.top + 3)

      const movedWin = await readFloatingWindowState(winA)
      await expect.poll(async () => (await readFloatingWindowState(winB)).left).toBeCloseTo(movedWin.left, 1)
      await expect.poll(async () => (await readFloatingWindowState(winB)).top).toBeCloseTo(movedWin.top, 1)

      // Client B lowers floating window opacity via titlebar wheel ticks.
      const titlebarBoxB = await boxOf(winB.getByTestId('floating-window-titlebar'))
      await pageB.mouse.move(titlebarBoxB.x + titlebarBoxB.width * 0.35, titlebarBoxB.y + titlebarBoxB.height / 2)
      for (let tick = 0; tick < 3; tick++)
        await pageB.mouse.wheel(0, 120)

      await expect.poll(async () => (await readFloatingWindowState(winB)).opacity).toBeCloseTo(0.85, 2)
      await expect.poll(async () => (await readFloatingWindowState(winA)).opacity).toBeCloseTo(0.85, 2)

      // Reload both clients and assert tab placement, window geometry, and opacity converge identically.
      await Promise.all([
        pageA.reload(),
        pageB.reload(),
      ])
      for (const page of [pageA, pageB]) {
        await expect(tileById(page, leftTileId!).locator(tabIdSelector(alpha.id))).toBeVisible()
        await expect(tileById(page, rightTileId!).locator(tabIdSelector(beta.id))).toBeVisible()
        const win = page.getByTestId('floating-window')
        await expect(win).toHaveCount(1)
        await expect(win).toHaveAttribute('data-window-id', initialWin.id)
        await expect(win.locator(tabIdSelector(gamma.id))).toBeVisible()
        await expect.poll(async () => (await readFloatingWindowState(win)).left).toBeCloseTo(movedWin.left, 1)
        await expect.poll(async () => (await readFloatingWindowState(win)).top).toBeCloseTo(movedWin.top, 1)
        await expect.poll(async () => (await readFloatingWindowState(win)).opacity).toBeCloseTo(0.85, 2)
      }

      // Reload after the local edit, before waiting for the other client to receive it.
      const titlebar = await boxOf(winB.getByTestId('floating-window-titlebar'))
      await pageB.mouse.move(titlebar.x + titlebar.width * 0.35, titlebar.y + titlebar.height / 2)
      await pageB.mouse.wheel(0, 120)
      await expect.poll(async () => (await readFloatingWindowState(winB)).opacity).toBeCloseTo(0.8, 2)
      await pageB.reload()
      await expect(winB).toHaveAttribute('data-window-id', initialWin.id)
      for (const win of [winA, winB])
        await expect.poll(async () => (await readFloatingWindowState(win)).opacity).toBeCloseTo(0.8, 2)
    })
  })
})

test.describe('file and artifact view-mode convergence', () => {
  test.use({
    // eslint-disable-next-line no-empty-pattern -- Playwright requires a destructuring pattern for the fixture argument
    agentWorkingDir: async ({}, use) => {
      const dir = createTestDirectory('leapmux-e2e-viewmode-sync-')
      initGitRepo(dir)
      commitFile(dir, 'notes.txt', 'original head line\n', 'initial commit')
      writeFileSync(join(dir, 'notes.txt'), 'modified working line\nadded second line\n')
      try {
        await use(dir)
      }
      finally {
        rmSync(dir, { recursive: true, force: true })
      }
    },
  })

  test('converges interleaved file and artifact view-mode changes across clients and reload', async ({
    browser,
    workspace,
    leapmuxServer,
    modelScript,
  }) => {
    const { workspaceId, agentId } = workspace
    const { adminToken } = leapmuxServer

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, workspaceId),
        gotoWorkspace(pageB, adminToken, workspaceId),
      ])

      await expect(tabById(pageA, agentId)).toBeVisible()
      await expect(tabById(pageB, agentId)).toBeVisible()

      const [primaryA, primaryB] = await Promise.all([
        readPrimaryColor(pageA),
        readPrimaryColor(pageB),
      ])

      // 1. File view-mode convergence: open modified git file in diff mode on client A.
      await expect(pageA.locator('[data-testid="tree-root-node"]')).toBeVisible()
      await openFileInDiffMode(pageA, 'changed', 'notes.txt')
      const fileTabId = await pageA.locator('[data-testid="tab"][data-tab-type="file"]').first().getAttribute('data-tab-id')
      expect(fileTabId).toBeTruthy()

      // Select the synced file tab on client B so both clients display the FileViewer toolbar.
      await expect(tabById(pageB, fileTabId!)).toBeVisible()
      await tabById(pageB, fileTabId!).click()
      await expect(pageB.locator('[data-testid="diff-mode-toolbar"]')).toBeVisible()
      await expect(pageA.getByTestId('diff-mode-unified')).toHaveCSS('background-color', primaryA)
      await expect(pageB.getByTestId('diff-mode-unified')).toHaveCSS('background-color', primaryB)

      // Client A switches to Split diff -> client B converges live.
      await pageA.getByTestId('diff-mode-split').click()
      // Move pointer off the button so `:hover` (`--primary-hover`) does not mask `--primary`.
      await pageA.mouse.move(0, 0)
      await expect(pageA.getByTestId('diff-mode-split')).toHaveCSS('background-color', primaryA)
      await expect(pageB.getByTestId('diff-mode-split')).toHaveCSS('background-color', primaryB)

      // Client B switches to HEAD view -> client A converges live and shows HEAD text.
      await pageB.getByTestId('diff-mode-head').click()
      await pageB.mouse.move(0, 0)
      await expect(pageB.getByTestId('diff-mode-head')).toHaveCSS('background-color', primaryB)
      await expect(pageA.getByTestId('diff-mode-head')).toHaveCSS('background-color', primaryA)
      await expect(pageA.getByTestId('file-viewer-content')).toContainText('original head line')
      await expect(pageB.getByTestId('file-viewer-content')).toContainText('original head line')

      // 2. Artifact view-mode convergence: create a CSV artifact tab from client A.
      await tabById(pageA, agentId).click()
      await sendScriptedMarkdownTurn(pageA, modelScript, {
        prompt: 'Show a CSV artifact for view-mode sync.',
        answer: `Synced CSV fixture\n\n\`\`\`csv\n${CSV_SOURCE}\n\`\`\``,
      })
      await assistantBubbles(pageA)
        .filter({ hasText: 'Synced CSV fixture' })
        .getByRole('button', { name: 'Turn into Artifact' })
        .click()
      await expect(artifactViewer(pageA).getByRole('cell', { name: '42' })).toBeVisible()

      const artifactTabId = await selectedTabRow(pageA, CSV_VIEWER_TITLE).getAttribute('data-tab-id')
      expect(artifactTabId).toBeTruthy()

      await expect(tabById(pageB, artifactTabId!)).toBeVisible()
      await tabById(pageB, artifactTabId!).click()
      await expect(artifactViewRadio(pageA, 'Preview')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewRadio(pageB, 'Preview')).toHaveAttribute('aria-checked', 'true')

      // Client A switches artifact view to Source -> client B converges live.
      await artifactViewRadio(pageA, 'Source').click()
      await expect(artifactViewRadio(pageA, 'Source')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewRadio(pageB, 'Source')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewer(pageB).locator('pre')).toContainText('Metric,Value')

      // Client B switches back to Preview -> client A converges live, then B sets Source for reload verification.
      await artifactViewRadio(pageB, 'Preview').click()
      await expect(artifactViewRadio(pageB, 'Preview')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewRadio(pageA, 'Preview')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewer(pageA).getByRole('cell', { name: '42' })).toBeVisible()

      await artifactViewRadio(pageB, 'Source').click()
      await expect(artifactViewRadio(pageB, 'Source')).toHaveAttribute('aria-checked', 'true')
      await expect(artifactViewRadio(pageA, 'Source')).toHaveAttribute('aria-checked', 'true')

      // 3. Reload checkpoint: both non-default view modes survive reload on both clients.
      await Promise.all([
        pageA.reload(),
        pageB.reload(),
      ])
      const reloadedClients = [
        [pageA, primaryA],
        [pageB, primaryB],
      ] as const
      for (const [page, primary] of reloadedClients) {
        await expect(tabById(page, artifactTabId!)).toBeVisible()
        await tabById(page, artifactTabId!).click()
        await expect(artifactViewRadio(page, 'Source')).toHaveAttribute('aria-checked', 'true')
        await expect(artifactViewer(page).locator('pre')).toContainText('Metric,Value')

        await expect(tabById(page, fileTabId!)).toBeVisible()
        await tabById(page, fileTabId!).click()
        await expect(page.locator('[data-testid="diff-mode-toolbar"]')).toBeVisible()
        await expect(page.getByTestId('diff-mode-head')).toHaveCSS('background-color', primary)
        await expect(page.getByTestId('file-viewer-content')).toContainText('original head line')
      }
    })
  })
})
