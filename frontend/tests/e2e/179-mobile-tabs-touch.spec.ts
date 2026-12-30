import type { Locator, Page } from '@playwright/test'
import type { AgentServer } from './helpers/api'
import type { ModelScript } from './helpers/modelScriptFixture'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { motion } from '~/styles/tokens'
import { test } from './fixtures'
import { listWorkersViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, mouseDragOnto } from './helpers/drag'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { fixtureService, gatewayCommand, hasIsolatedGatewaySuite, withHermesGatewayFixture } from './helpers/hermesGatewayFixture'
import { prepareGatewayFleet } from './helpers/hermesGatewayUI'
import { readNativeQueueState } from './helpers/nativeInputQueueIdle'
import { withNativeWorker } from './helpers/nativeWorker'
import { expectRestartFits, expectRestartThemes, inspectRoot, observeRestartAttempts, restartDialog } from './helpers/restart'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { sayExactly, sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { activeXterm, getTerminalInputLog } from './helpers/terminal'
import { expectToastRecorded } from './helpers/toast'
import { COARSE_POINTER_METRICS, touchDown, touchDragGripOnto, touchHold, touchSwipe, touchTap } from './helpers/touch'
import { appMenuTrigger, assistantBubbles, branchGroupRow, chatScrollContainer, composerEditor, createEmptyWorkspace, expectSidebarBadgeAtRight, loginViaToken, openAppAs, openTerminalViaUI, openWorkspace, queuePauseButton, sendMessage, sidebarLeaves, sidebarSectionHeader, stableBox, visibleLauncher, waitForActiveTabContext, workspaceRow } from './helpers/ui'
import { listTabsForWorkspace, waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { createGitRepo } from './helpers/worktree'

/**
 * The mobile tab UI and the touch drag model.
 *
 * The sheet and strip select tabs. Only the sidebar offers grips for touch reordering.
 * A swipe elsewhere scrolls the list and a long press opens the row menu.
 *
 * The `workspace` fixture seeds one initial agent tab, and where a new tab
 * lands in the order is the app's business — so these specs never assert
 * absolute counts or a starting order. They find their own titled tabs and
 * compare ORDER.
 */

async function reorderWithGrip(page: Page, rows: Locator) {
  const source = rows.filter({ hasText: 'Alpha' })
  const destination = rows.filter({ hasText: 'Beta' })
  // The short phone drawer can clip the bottom quarter below Archived.
  await destination.scrollIntoViewIfNeeded()
  const grip = source.getByTestId('sidebar-tab-drag-handle')
  const box = await stableBox(grip)
  expect(box.width).toBe(36)
  expect(box.height).toBe(36)
  const target = await stableBox(destination)
  await touchDragGripOnto({
    page,
    grip: { x: box.x + box.width / 2, y: box.y + box.height / 2 },
    target: { x: target.x + target.width / 2, y: target.y + target.height * 0.875 },
    draggedRow: source,
    draggingClass: /leafDragging/,
    beforeRelease: () => expect(destination).toHaveAttribute('data-insert', 'after'),
  })
}

/** Open two titled agent tabs through the API. */
async function openTwoAgentTabs(server: AgentServer, workspaceId: string) {
  const alpha = await openAgentViaAPI(server, workspaceId, undefined, { title: 'Alpha' })
  const beta = await openAgentViaAPI(server, workspaceId, undefined, { title: 'Beta' })
  return [alpha, beta]
}

/** Position of the row/tab whose text contains `needle`, throwing if absent. */
async function textIndex(rows: Locator, needle: string): Promise<number> {
  const texts = await rows.allTextContents()
  const index = texts.findIndex(text => text.includes(needle))
  expect(index, `a row containing "${needle}" (have: ${texts.join(' | ')})`).toBeGreaterThanOrEqual(0)
  return index
}

/**
 * Wait until the row that contains `earlier` comes before the row that contains `later`.
 * The store confirms a reorder after the pointer lifts. `textIndex` throws for an absent row, and the wait retries that
 * read, so a row that the list draws late does not end the wait.
 */
async function expectRowBefore(rows: Locator, earlier: string, later: string): Promise<void> {
  await retryUntilPass(async () => {
    expect(await textIndex(rows, earlier), `the row of "${earlier}" comes before the row of "${later}"`).toBeLessThan(await textIndex(rows, later))
  })
}

/**
 * Open the sheet and wait until its rows are actually on screen AND sitting
 * still. The panel is always mounted and slides via transform, so "visible"
 * is true even closed — in-viewport is the real oracle for a finger. The
 * stillness matters too: the long-press gesture cancels itself when the
 * pressed row moves under the finger, which is exactly what the 200ms
 * slide-in does to a press that lands too early.
 */
async function openSheet(page: Page): Promise<Locator> {
  const chip = page.getByTestId('tab-chip')
  await chip.tap()
  await expect(chip).toHaveAttribute('aria-expanded', 'true')
  const rows = page.getByTestId('tab-sheet-row')
  await expect(rows.nth(0)).toBeInViewport()
  await stableBox(rows.nth(0))
  return rows
}

// A long press changes the menu text inside the row while the sheet stays open.
async function sheetOrder(rows: Locator) {
  const ids = await rows.evaluateAll(elements => elements.map(el => el.getAttribute('data-tab-id')))
  expect(ids.every(Boolean)).toBe(true)
  return ids
}

async function verticalCenterY(locator: Locator): Promise<number> {
  // A provider update can replace the chip icon after the chip becomes visible.
  const box = await stableBox(locator)
  return box.y + box.height / 2
}

async function openMobileTerminal(page: Page) {
  await page.getByTestId('collapsed-new-tab-button').tap()
  const shellItem = page.locator('menu[popover]:visible button:has(code)').first()
  await expect(shellItem).toBeVisible()
  await shellItem.tap()
  const xterm = activeXterm(page)
  await expect(xterm).toBeVisible()
  const helper = xterm.locator('textarea.xterm-helper-textarea')
  await expect(helper).toBeFocused()
  return { xterm, helper }
}

async function expectTerminalInputDelta(page: Page, baseLog: string, expected: string): Promise<void> {
  await expect.poll(async () => (await getTerminalInputLog(page)).slice(baseLog.length)).toBe(expected)
}

test.describe('mobile tab sheet (phone)', () => {
  // Phone metrics: mobile layout (<768px) with a coarse primary pointer.
  test.use(COARSE_POINTER_METRICS)

  test('the chip replaces the strip and its sheet switches tabs', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)

    // No strip on mobile — that is the point of the redesign.
    await expect(page.getByTestId('tab-list')).toHaveCount(0)
    const chip = page.getByTestId('tab-chip')
    await expect(chip).toBeVisible()
    await expect(chip).toHaveAttribute('aria-expanded', 'false')

    // Every top-bar control and the chip icon share the same vertical center.
    const menuCenter = await verticalCenterY(appMenuTrigger(page).locator('svg'))
    const leftCenter = await verticalCenterY(page.getByRole('button', { name: 'Toggle Workspaces' }).locator('svg'))
    const chipIconCenter = await verticalCenterY(chip.locator('svg').first())
    const addCenter = await verticalCenterY(page.getByTestId('collapsed-new-tab-button').locator('svg'))
    const rightCenter = await verticalCenterY(page.getByRole('button', { name: 'Toggle Files' }).locator('svg'))
    for (const other of [
      leftCenter,
      chipIconCenter,
      addCenter,
      rightCenter,
    ]) {
      expect(Math.abs(menuCenter - other)).toBeLessThanOrEqual(0.5)
    }

    const rows = await openSheet(page)
    // The count badge reports exactly as many tabs as the sheet lists.
    await expect(page.getByTestId('tab-chip-count')).toHaveText(String(await rows.count()))
    // The list is full-bleed: a row spans the panel's whole width.
    const panelBox = (await page.getByTestId('tab-sheet').boundingBox())!
    const rowBox = (await rows.nth(0).boundingBox())!
    expect(rowBox.width).toBeGreaterThanOrEqual(panelBox.width - 1)
    // Sheet row icon and close button sit on the row's vertical centerline.
    const rowCenter = rowBox.y + rowBox.height / 2
    const sheetIconCenter = await verticalCenterY(rows.nth(0).locator('svg').nth(1))
    const sheetCloseCenter = await verticalCenterY(rows.nth(0).locator('[data-testid="tab-close"] svg'))
    expect(Math.abs(sheetIconCenter - rowCenter)).toBeLessThanOrEqual(0.5)
    expect(Math.abs(sheetCloseCenter - rowCenter)).toBeLessThanOrEqual(0.5)
    // Exactly one row is the selected one (the attribute is on the row
    // itself, not a descendant).
    await expect(page.locator('[data-testid="tab-sheet-row"][aria-selected="true"]')).toHaveCount(1)

    await rows.filter({ hasText: 'Alpha' }).tap()
    await expect(chip).toHaveAttribute('aria-expanded', 'false')
    await expect(chip).toContainText('Alpha')
  })

  test('keeps the launcher without a workspace and a local launcher draft reachable on a narrow phone', async ({ page, leapmuxServer }) => {
    await page.setViewportSize({ width: 320, height: 520 })
    await openAppAs(page, leapmuxServer.adminToken)
    await createEmptyWorkspace(page, 'Mobile inline launch')
    await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
    await page.locator('[data-testid="workspace-new-workspace"]:visible').first().tap()
    const launcher = visibleLauncher(page)
    await expect(launcher.getByTestId('launcher-new-workspace-note')).toBeVisible()
    // The prompt can take focus before the check and scroll the greeting out of view.
    const greeting = launcher.getByTestId('draft-greeting')
    await greeting.scrollIntoViewIfNeeded()
    await expect(greeting).toBeInViewport()
    const start = launcher.getByTestId('launch-agent')
    await start.scrollIntoViewIfNeeded()
    await expect(start).toBeInViewport()

    await page.getByRole('button', { name: 'Toggle Workspaces' }).tap()
    await page.getByTestId('workspace-title').filter({ visible: true, hasText: 'Mobile inline launch' }).tap()
    await expect(launcher.getByTestId('launcher-new-workspace-note')).toBeHidden()
    await expect(page.getByTestId('tab')).toHaveCount(0)

    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.fill('Keep this launch local')
    const chip = page.getByTestId('tab-chip')
    await chip.tap()
    await expect(chip).toHaveAttribute('aria-expanded', 'true')
    const draft = page.getByTestId('tab-sheet').getByRole('tab', { name: 'Keep this launch local', selected: true })
    await expect(draft).toBeInViewport()
    await expect(page.getByTestId('tab-sheet-arrange')).toHaveCount(0)
    await draft.tap()
    await expect(prompt).toHaveText('Keep this launch local')
    await expect(page.getByTestId('tab')).toHaveCount(0)
  })

  test('scrolls a long drawer outside aligned grips without moving tabs', async ({ page, emptyWorkspace, leapmuxServer }, info) => {
    const { workspaceId } = emptyWorkspace
    const { workerId, hubUrl, adminToken } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await page.setViewportSize({ width: 390, height: 740 })
    const ids: string[] = []
    for (let n = 0; n < 20; n++) {
      const dir = join(leapmuxServer.dataDir, workspaceId, String(Math.floor(n / 5)))
      mkdirSync(dir, { recursive: true })
      const tab = await runCLI(cli, ['terminal', 'open', '--worker', workerId, '--workspace', workspaceId, '--dir', dir, '--title', `Detailed terminal entry with a very long title ${n}`]) as { id: string }
      ids.push(tab.id)
    }
    const [root, parent, child] = ids as [string, string, string, ...string[]]
    await runCLI(cli, ['tab', 'set-parent', parent, root])
    await runCLI(cli, ['tab', 'set-parent', child, parent])
    await withNativeWorker(leapmuxServer, { dataDirPrefix: 'drawer-pin-worker', workerName: 'Drawer pin Worker' }, async ({ workerId: pinWorkerId }, stop) => {
      const repo = createGitRepo(createTestDirectory('drawer-pin-'), 'offline-checkout')
      const checkoutTab = await runCLI(cli, [
        'terminal',
        'open',
        '--worker',
        pinWorkerId,
        '--workspace',
        workspaceId,
        '--dir',
        repo,
        '--title',
        'Pin this checkout',
      ]) as { id: string }
      const drawer = page.getByRole('button', { name: 'Toggle Workspaces' })
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      await drawer.tap()
      const checkout = branchGroupRow(page, workspaceId)
      await expect(checkout).toContainText('offline-checkout')
      await checkout.click({ button: 'right' })
      await page.getByRole('menuitem', { name: 'Pin Checkout', exact: true }).click()
      const pin = checkout.getByRole('img', { name: 'Pinned', exact: true })
      await expect(pin).toBeVisible()
      await runCLI(cli, ['tab', 'close', checkoutTab.id])
      const leaves = sidebarLeaves(page, workspaceId)
      const leaf = (id: string) => leaves.and(page.locator(tabIdSelector(id)))
      await expect(leaf(checkoutTab.id)).toHaveCount(0)
      await expect(leaf(child)).toHaveAttribute('data-parent-tab-id', parent)
      await leaf(root).tap()
      await drawer.tap()
      await expect(leaf(root)).toHaveAttribute('data-active', 'true')
      await runCLI(cli, ['terminal', 'send', child, 'printf "\\a"', '--key', 'enter'])
      const dot = leaf(child).getByTestId('sidebar-tab-notification')
      await expect(dot).toBeVisible()
      const section = sidebarSectionHeader(page, 'workspaces_in_progress')
      const list = section.getByTestId('sidebar-section-scroll')
      await stop()
      await retryUntilPass(async () => {
        expect((await listWorkersViaAPI(hubUrl, adminToken)).find(worker => worker.id === pinWorkerId)?.online).toBe(false)
      })
      const offline = checkout.getByText('Offline', { exact: true })
      await expect(offline).toBeVisible()
      await expect(pin).toBeVisible()
      const workspace = workspaceRow(page, workspaceId)
      const workspaceGrip = workspace.getByTestId('workspace-drag-handle')
      const checkoutGrip = checkout.getByTestId('sidebar-location-drag-handle')
      const childGrip = leaf(child).getByTestId('sidebar-tab-drag-handle')
      await expectSidebarBadgeAtRight(workspace, workspace.locator('[data-tab-count="20"]'), workspaceGrip)
      await expectSidebarBadgeAtRight(checkout, offline, checkoutGrip)
      await expectSidebarBadgeAtRight(leaf(child), dot.locator('..'), childGrip)
      const label = leaf(child).getByTestId('sidebar-tab-label')
      expect(await label.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true)
      const labelBox = await stableBox(label)
      expect(labelBox.x + labelBox.width).toBeLessThan((await stableBox(dot)).x)

      await expect(leaves).toHaveCount(20)
      await expect(section.getByTestId('sidebar-location-drag-handle')).toHaveCount(5)
      const grips = list.locator('[data-drag-handle]:visible')
      const column = await stableBox(workspaceGrip)
      const geometry = await grips.evaluateAll(elements => elements.map((el) => {
        const box = el.getBoundingClientRect()
        const overlaps = Array.from(el.parentElement!.querySelectorAll('button')).some((button) => {
          const rect = button.getBoundingClientRect()
          return rect.width > 0 && rect.right > box.left && !button.contains(el) && !el.contains(button)
        })
        const icon = el.querySelector('svg')!.getBoundingClientRect()
        return { x: box.x, width: box.width, height: box.height, centerOffset: icon.x + icon.width / 2 - (box.x + box.width / 2), iconWidth: icon.width, overlaps }
      }))
      expect(geometry.length).toBeGreaterThanOrEqual(26)
      for (const grip of geometry)
        expect(grip).toEqual({ x: column.x, width: 36, height: 36, centerOffset: 0, iconWidth: 14, overlaps: false })
      await info.attach('phone drawer', { body: await page.screenshot(), contentType: 'image/png' })
      const positions = async () => (await listTabsForWorkspace(hubUrl, adminToken, workspaceId)).map(row => [row.tab?.tabId, row.position, row.parentTabId])
      const original = await positions()
      const start = await list.evaluate(el => el.scrollTop)
      const swipeLabel = leaves.nth(3).getByTestId('sidebar-tab-label')
      await expect(swipeLabel).toBeInViewport()
      const point = await boxCenter(swipeLabel)
      const finger = await touchDown(page, point.x, point.y)
      try {
        for (let step = 1; step <= 5; step++) {
          await finger.moveTo(point.x, point.y - 24 * step)
          expect(await page.getByTestId('sidebar-drag-preview').count()).toBe(0)
        }
        await expect.poll(() => list.evaluate(el => el.scrollTop)).toBeGreaterThan(start)
        expect(await page.getByTestId('sidebar-drag-preview').count()).toBe(0)
      }
      finally {
        await finger.end()
      }
      expect(await positions()).toEqual(original)
    })
  })

  test('reorders from the sidebar after a sheet swipe preserves order', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)
    const rows = await openSheet(page)
    const alphaRow = rows.filter({ hasText: 'Alpha' })
    await expect(alphaRow).toBeInViewport()

    // A press on the ROW BODY that travels is the scroller's, never a drag —
    // the activators there are mouse-only. Order must survive the swipe.
    const before = await rows.allTextContents()
    const bodyBox = (await alphaRow.boundingBox())!
    const swipe = await touchDown(page, bodyBox.x + bodyBox.width / 2, bodyBox.y + bodyBox.height / 2)
    await swipe.moveTo(bodyBox.x + bodyBox.width / 2, bodyBox.y + bodyBox.height / 2 + 60)
    await swipe.end()
    expect(await rows.allTextContents()).toEqual(before)

    await expect(rows.locator('[data-drag-handle]')).toHaveCount(0)
    await test.info().attach('sheet arrangement', { body: await page.screenshot(), contentType: 'image/png' })
    await page.getByTestId('tab-sheet-arrange').tap()
    const leaves = sidebarLeaves(page, authenticatedWorkspace.workspaceId)
    await expect(leaves.and(page.locator('[data-active="true"]')).first()).toBeInViewport()
    await reorderWithGrip(page, leaves)
    await expectRowBefore(leaves, 'Beta', 'Alpha')
    const menu = sidebarSectionHeader(page, 'workspaces_in_progress')
    await menu.getByTestId('sidebar-section-menu-workspaces_in_progress').tap()
    await menu.getByTestId('sidebar-sort-tab').tap()
    const panel = menu.getByTestId('sidebar-sort-tab-panel')
    await expect(panel.getByTestId('tab-sort-key-manual')).toBeInViewport()
    await expect(menu.getByTestId('sidebar-sort-workspace')).toHaveCount(0)
    await test.info().attach('phone tab sorting', { body: await page.screenshot(), contentType: 'image/png' })
  })

  test('a long press on a sheet row body opens its menu, not an unintended drag', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)
    const rows = await openSheet(page)
    const alphaRow = rows.filter({ hasText: 'Alpha' })
    await expect(alphaRow).toBeInViewport()
    const before = await sheetOrder(rows)

    // Hold past the 500ms long-press threshold on the row BODY. Before the
    // activator split, the sensor's own 250ms hold timer started a drag under
    // the finger with no movement, and the menu opened over a stuck overlay.
    const box = (await alphaRow.boundingBox())!
    const hold = await touchDown(page, box.x + box.width / 2, box.y + box.height / 2)

    // WHILE the finger is still down: the hold is the confirmation, so the menu
    // belongs to it and not to the lift that follows.
    const menu = page.locator('[data-testid="tab-sheet-row-menu"]:popover-open')
    await expect(menu).toBeVisible()

    // ...and the lift leaves it up. A `popover="auto"` shown under a finger is
    // the case the HTML light-dismiss pass acts on, so this is the assertion
    // that the release does not take the menu with it.
    await hold.end()
    await expect(menu).toBeVisible()

    // The hold did not also reorder anything.
    expect(await sheetOrder(rows)).toEqual(before)

    // Inline rename stays reachable from the row context menu after removing the 250 ms tap delay.
    // Re-key by data-tab-id because the text span is replaced by <input> during inline rename.
    const alphaId = (await alphaRow.getAttribute('data-tab-id'))!
    const alphaById = rows.and(page.locator(tabIdSelector(alphaId)))
    await menu.getByRole('menuitem', { name: 'Rename' }).tap()
    const renameInput = alphaById.getByTestId('tab-rename-input')
    await expect(renameInput).toBeVisible()
    await renameInput.fill('Alpha Renamed')
    await renameInput.press('Enter')
    await expect(alphaById).toContainText('Alpha Renamed')
  })

  async function heldMenu(page: Page, agentId: string) {
    const chip = page.getByTestId('tab-chip')
    const rows = await chip.getAttribute('aria-expanded') === 'true'
      ? page.getByTestId('tab-sheet-row')
      : await openSheet(page)
    const source = rows.and(page.locator(tabIdSelector(agentId)))
    const before = await sheetOrder(rows)
    const box = await stableBox(source)
    const hold = await touchDown(page, box.x + box.width / 2, box.y + box.height / 2)
    const menu = page.locator('[data-testid="tab-sheet-row-menu"]:popover-open')
    try {
      await expect(menu).toBeVisible()
    }
    finally {
      await hold.end()
    }
    await expect(menu).toBeVisible()
    expect(await sheetOrder(rows)).toEqual(before)
    return menu
  }

  async function queueBeforeReview(page: Page, server: AgentServer, agentId: string) {
    const pending = 'Retain this phone input.'
    await queuePauseButton(page).tap()
    await expect(queuePauseButton(page)).toHaveAttribute('aria-label', 'Resume Queue')
    await sendMessage(page, pending)
    await expect(page.getByTestId('agent-input-queue')).toContainText(pending)
    return readNativeQueueState(server, agentId)
  }

  async function expectPhoneSelection(page: Page, agentId: string) {
    const chip = page.getByTestId('tab-chip')
    const rows = await chip.getAttribute('aria-expanded') === 'true'
      ? page.getByTestId('tab-sheet-row')
      : await openSheet(page)
    const row = rows.and(page.locator(tabIdSelector(agentId)))
    await expect(row).toHaveAttribute('aria-selected', 'true')
  }

  async function expectCanceledReview(page: Page, agentId: string) {
    const chip = page.getByTestId('tab-chip')
    if (await chip.getAttribute('aria-expanded') === 'true') {
      const row = page.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(agentId)))
      await expect(row.getByRole('tab')).toBeFocused()
    }
    else {
      await expect(composerEditor(page)).toBeFocused()
    }
    await expectPhoneSelection(page, agentId)
  }

  test('reviews an agent by long press and confirms from the composer', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    await sendScriptedTurn(page, modelScript, sayExactly('Mobile restart history.'))
    const { agentId, workspaceId } = authenticatedWorkspace
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
    const queue = await queueBeforeReview(page, leapmuxServer, agentId)
    const attempts = await observeRestartAttempts(page)
    const before = await inspectRoot(leapmuxServer, agentId)
    await (await heldMenu(page, agentId)).getByRole('menuitem', { name: 'Restart Agent…' }).tap()
    const dialog = await restartDialog(page)
    await expect(dialog).toContainText('Manual pauses stay in place')
    await expectRestartFits(dialog)
    await dialog.getByRole('button', { name: 'Cancel' }).tap()
    await expectCanceledReview(page, agentId)
    expect(await readNativeQueueState(leapmuxServer, agentId)).toEqual(queue)
    expect(await inspectRoot(leapmuxServer, agentId)).toEqual(before)
    expect(await attempts()).toBe(0)
    const chip = page.getByTestId('tab-chip')
    if (await chip.getAttribute('aria-expanded') === 'true')
      await page.keyboard.press('Escape')
    await page.getByTestId('composer-plus-trigger').tap()
    await page.getByRole('menuitem', { name: 'Restart Agent…' }).tap()
    await dialog.getByRole('button', { name: 'Restart Tab' }).tap()
    await expectToastRecorded(page, /Restarted /)
    expect((await inspectRoot(leapmuxServer, agentId)).processInstanceId).not.toBe(before.processInstanceId)
    await expect(chip).toHaveAttribute('aria-expanded', 'false')
    await expectPhoneSelection(page, agentId)
    expect((await readNativeQueueState(leapmuxServer, agentId)).items).toEqual(queue.items)
    expect(await attempts()).toBe(1)
  })

  test('keeps scope choices and exclusions usable at 320 pixels', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId, workspaceId } = authenticatedWorkspace
    const others = await openTwoAgentTabs(leapmuxServer, workspaceId)
    await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId, 3)
    const queue = await queueBeforeReview(page, leapmuxServer, agentId)
    const observe = () => Promise.all([agentId, ...others].map(id => inspectRoot(leapmuxServer, id)))
    const original = await observe()
    const attempts = await observeRestartAttempts(page)
    await page.setViewportSize({ width: 320, height: 480 })
    await (await heldMenu(page, agentId)).getByRole('menuitem', { name: 'Restart Agent…' }).tap()
    const dialog = await restartDialog(page)
    for (const scope of [/This Worker/, /All Workers/])
      await dialog.getByRole('radio', { name: scope }).tap()
    await dialog.getByText('View Affected Tabs').tap()
    await dialog.getByRole('checkbox', { name: /Alpha/ }).tap()
    await expect(dialog.getByRole('button', { name: 'Restart 2 Tabs' })).toBeInViewport()
    await expectRestartThemes(dialog)
    await dialog.getByRole('button', { name: 'Cancel' }).tap()
    await expectCanceledReview(page, agentId)
    expect(await readNativeQueueState(leapmuxServer, agentId)).toEqual(queue)
    expect(await observe()).toEqual(original)
    expect(await attempts()).toBe(0)
  })

  test('reviews Hermes gateways by touch without restarting a viewer', setupFixtureRequired, async ({ page, emptyWorkspace, leapmuxServer }) => {
    test.skip(!hasIsolatedGatewaySuite(), gatewayCommand)
    await withHermesGatewayFixture(leapmuxServer, [
      {
        name: 'Studio',
        service: fixtureService(),
      },
      {
        name: 'Laptop',
        service: fixtureService('REVIEWED_LAUNCH_AGENT'),
      },
    ], async (workers) => {
      await page.setViewportSize({ width: 1100, height: 780 })
      const open = await prepareGatewayFleet(page, leapmuxServer, emptyWorkspace.workspaceId, workers)
      const id = await open(workers[0]!)
      await open(workers[1]!)
      await page.setViewportSize({ width: 320, height: 440 })
      await (await heldMenu(page, id)).getByRole('menuitem', { name: 'Restart Hermes Gateway…' }).tap()
      const dialog = await restartDialog(page, true)
      await dialog.getByRole('radio', { name: /All Workers/ }).tap()
      await expect(dialog).toContainText('2 gateways selected · 6 profiles')
      await expect(dialog.getByText(/Shared cleanup on Studio/)).toBeInViewport({ ratio: 1 })
      await expectRestartThemes(dialog)
      const details = dialog.locator('details')
      await expect(details).not.toHaveAttribute('open')
      await dialog.getByText('View Affected Gateways').tap()
      const studio = details.getByRole('listitem').filter({ hasText: 'Studio' })
      const laptop = details.getByRole('listitem').filter({ hasText: 'Laptop' })
      await expect(studio.getByText('Profiles · default, ops, work', { exact: true })).toBeVisible()
      await expect(laptop.getByText('Profiles · default, ops, work', { exact: true })).toBeVisible()
      const studioSelection = studio.getByRole('checkbox', { name: /Studio/ })
      const laptopSelection = laptop.getByRole('checkbox', { name: /Laptop/ })
      await expect(studioSelection).toBeChecked()
      await expect(laptopSelection).toBeChecked()
      await studioSelection.tap()
      await expect(studioSelection).not.toBeChecked()
      await expect(laptopSelection).toBeChecked()
      await expect(dialog).toContainText('1 gateway selected · 3 profiles')
      await expect(dialog).not.toContainText('Shared cleanup')
      await expectRestartFits(dialog)
      await dialog.getByRole('button', { name: 'Cancel' }).tap()
      expect(workers.map(w => w.restarts)).toEqual([0, 0])
    })
  })

  test('reveals a new tab with the same settings after a long press in the sheet', async ({ page, authenticatedWorkspace }) => {
    const rows = await openSheet(page)
    const source = rows.and(page.locator(tabIdSelector(authenticatedWorkspace.agentId)))
    await touchHold(page, await boxCenter(source), motion.longPress + 100)
    await page.getByRole('menuitem', { name: 'New Tab with Same Settings' }).tap()
    await expect(page.getByTestId('tab-chip-count')).toHaveText('2')
    await expect(page.getByTestId('tab-chip')).toHaveAttribute('aria-expanded', 'false')
    // The rows unmount with the sheet, so only a sheet that is open again shows which tab is active.
    await openSheet(page)
    await expect(source).toHaveAttribute('aria-selected', 'false')
    await expect(rows.and(page.locator('[aria-selected="true"]'))).toHaveCount(1)
  })

  test('closing a tab from the sheet removes its row and updates the chip count', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)
    const rows = await openSheet(page)
    const before = await rows.count()

    const betaRow = rows.filter({ hasText: 'Beta' })
    const closeBtn = betaRow.locator('[data-testid="tab-close"]')
    const closeBox = (await closeBtn.boundingBox())!
    const rowBox = (await betaRow.boundingBox())!
    // Touch-friendly close target inside the 44px sheet row, aligned to its trailing edge.
    expect(closeBox.width).toBeGreaterThanOrEqual(32)
    expect(closeBox.height).toBeGreaterThanOrEqual(32)
    expect(closeBox.x + closeBox.width).toBeGreaterThanOrEqual(rowBox.x + rowBox.width - 20)

    await closeBtn.tap()

    // The row is gone, the count badges agree, and the sheet stays up over
    // the remaining tabs — closing one tab is not a reason to hide the rest.
    await expect(rows.filter({ hasText: 'Beta' })).toHaveCount(0)
    await expect(rows).toHaveCount(before - 1)
    await expect(page.getByTestId('tab-chip-count')).toHaveText(String(before - 1))
    await expect(page.getByTestId('tab-chip')).toHaveAttribute('aria-expanded', 'true')
  })

  test('the overlay tap and the Escape key close the sheet', async ({ page, authenticatedWorkspace }) => {
    const chip = page.getByTestId('tab-chip')
    await openSheet(page)

    const panel = page.getByTestId('tab-sheet')
    await panel.press('Escape')
    await expect(chip).toHaveAttribute('aria-expanded', 'false')

    await chip.tap()
    await expect(page.getByTestId('tab-sheet-row').nth(0)).toBeInViewport()
    // The scrim starts below the tab bar (the bar stays undimmed and
    // tappable), so tap it near the BOTTOM — the sheet panel owns the top.
    const scrim = page.getByTestId('tab-sheet-overlay')
    const scrimBox = (await scrim.boundingBox())!
    const barBox = (await page.getByTestId('tab-bar').boundingBox())!
    expect(scrimBox.y).toBeGreaterThanOrEqual(barBox.y + barBox.height - 1)
    await scrim.tap({
      position: { x: 10, y: scrimBox.height - 30 },
    })
    await expect(chip).toHaveAttribute('aria-expanded', 'false')
  })
})

test.describe('mobile drawers (phone)', () => {
  test.use(COARSE_POINTER_METRICS)

  test('the workspace grip follows the title and leaves the chevron at the indent edge', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, undefined, { title: 'Sibling' })
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()

    const row = workspaceRow(page, authenticatedWorkspace.workspaceId)
    const grip = row.getByTestId('workspace-drag-handle')
    await expect(row).toBeVisible()
    await expect(grip).toBeVisible()
    // A new browser shows no title until a Worker gives it.
    await expect(row.getByTestId('workspace-title')).not.toBeEmpty()

    const geometry = await row.evaluate((rowEl, workspaceId) => {
      const chevron = rowEl.querySelector(`[data-testid="workspace-chevron-${workspaceId}"]`)
      const grip = rowEl.querySelector('[data-testid="workspace-drag-handle"]')
      if (!(chevron instanceof HTMLButtonElement) || !(grip instanceof HTMLElement))
        return null

      const follows = (first: Node, second: Node) =>
        Boolean(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING)
      const title = Array.from(rowEl.querySelectorAll('span')).find(candidate =>
        candidate.childElementCount === 0
        && candidate.textContent?.trim()
        && follows(chevron, candidate)
        && follows(candidate, grip),
      )
      if (!title)
        return null

      const box = (el: Element) => {
        const rect = el.getBoundingClientRect()
        return { left: rect.left, right: rect.right }
      }
      return {
        chevron: box(chevron),
        title: box(title),
        grip: box(grip),
      }
    }, authenticatedWorkspace.workspaceId)

    expect(geometry, 'the workspace chevron, title, and grip').not.toBeNull()
    expect(geometry!.chevron.right).toBeLessThanOrEqual(geometry!.title.left)
    expect(geometry!.title.right).toBeLessThanOrEqual(geometry!.grip.left)
    const handle = await stableBox(grip)
    const leaf = await stableBox(sidebarLeaves(page, authenticatedWorkspace.workspaceId).first().getByTestId('sidebar-tab-drag-handle'))
    expect(handle.width).toBe(36)
    expect(handle.height).toBe(36)
    expect(Math.abs(handle.x - leaf.x)).toBeLessThanOrEqual(0.5)
  })

  test('hides the workspace list tab close button on coarse pointers and closes the drawer when selecting a tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, undefined, { title: 'KeepMe' })

    const workspacesToggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    await workspacesToggle.click()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    const drawer = page.getByTestId('mobile-drawer-left')
    const leaves = drawer.locator('[data-testid="tab-tree-leaf"]')
    const keepLeaf = leaves.filter({ hasText: 'KeepMe' })
    await expect(keepLeaf).toBeVisible()

    // Hidden on both active and inactive tab leaves on coarse pointers.
    await expect(leaves.first().getByTestId('workspace-tab-close')).toBeHidden()
    await expect(keepLeaf.getByTestId('workspace-tab-close')).toBeHidden()

    await expect(keepLeaf.getByTestId('workspace-tab-menu-trigger')).toHaveCSS('display', 'none')
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId).locator('.badge[data-variant="secondary"][data-tab-count="2"]')).toHaveCSS('opacity', '1')

    // Right-click and long-press must open the context menu without dismissing the drawer.
    await expect(keepLeaf).toBeInViewport()
    await keepLeaf.click({ button: 'right' })
    const leafMenu = keepLeaf.getByTestId('tab-tree-leaf-menu')
    await expect(leafMenu).toBeVisible()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    await page.keyboard.press('Escape')
    await expect(leafMenu).toBeHidden()

    const box = await stableBox(keepLeaf)
    await touchHold(page, { x: box.x + box.width / 2, y: box.y + box.height / 2 }, motion.longPress + 100)
    await expect(leafMenu).toBeVisible()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    // Dismiss the context menu by tapping outside it on empty drawer space.
    const drawerBox = await stableBox(drawer)
    await touchTap(page, { x: drawerBox.x + 12, y: drawerBox.y + drawerBox.height - 12 })
    await expect(leafMenu).toBeHidden()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')

    // The grip is for dragging. A tap on the row beside it selects the tab.
    const countBefore = await leaves.count()
    const grip = keepLeaf.getByTestId('sidebar-tab-drag-handle')
    await grip.tap()
    await expect(keepLeaf).toHaveAttribute('data-active', 'false')
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    const gripBox = await stableBox(grip)
    // Chromium redirects a touch just outside the grip to the grip. Leave one grip width of clearance.
    await touchTap(page, { x: gripBox.x - gripBox.width, y: gripBox.y + gripBox.height / 2 })
    await expect(leaves).toHaveCount(countBefore)
    await expect(keepLeaf).toHaveAttribute('data-active', 'true')
    await expect(keepLeaf.getByTestId('workspace-tab-close')).toBeHidden()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
    await expect(page.getByTestId('tab-chip')).toContainText('KeepMe')
  })

  test('switches workspaces and closes the mobile drawer on a single workspace-row tap', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const second = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Second Mobile Workspace', {
      agentTitles: ['Second Tab'],
    })

    const workspacesToggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    await workspacesToggle.tap()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')

    const drawer = page.getByTestId('mobile-drawer-left')
    await expect(drawer).toBeInViewport()
    await stableBox(drawer)

    const firstRow = drawer.getByTestId(`workspace-item-${authenticatedWorkspace.workspaceId}`)
    const secondRow = drawer.getByTestId(`workspace-item-${second.workspaceId}`)
    await expect(firstRow).toHaveAttribute('data-active', 'true')
    await expect(secondRow).toHaveAttribute('data-active', 'false')

    await secondRow.scrollIntoViewIfNeeded()
    const secondTitle = secondRow.getByTestId('workspace-title')
    await expect(secondTitle).toBeInViewport()
    const secondTitleBox = await stableBox(secondTitle)
    await touchTap(page, {
      x: secondTitleBox.x + secondTitleBox.width / 2,
      y: secondTitleBox.y + secondTitleBox.height / 2,
    })

    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
    await expect(secondRow).toHaveAttribute('data-active', 'true')
    await expect(firstRow).toHaveAttribute('data-active', 'false')
    await expect(page.getByTestId('tab-chip')).toContainText('Second Tab')
  })

  test('closes the drawer when opening Usage from the header or the limits summary', async ({ page, authenticatedWorkspace }) => {
    const toggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    const drawer = page.getByTestId('mobile-drawer-left')
    const usage = page.getByTestId('usage-tab-view')

    await toggle.tap()
    await drawer.getByTestId('sidebar-open-usage-tab').tap()
    await expect(usage).toHaveAttribute('data-mode', 'overview')
    await expect(drawer).not.toBeInViewport()

    await toggle.tap()
    await drawer.getByTestId('usage-sidebar-strip-trigger').tap()
    const summary = page.getByTestId('usage-quick-popover')
    await expect(summary).toBeVisible()
    await expect(drawer).toBeInViewport()
    await summary.getByTestId('usage-popover-open-tab').tap()
    await expect(usage).toHaveAttribute('data-mode', 'limits')
    await expect(drawer).not.toBeInViewport()

    await toggle.tap()
    await drawer.getByTestId('sidebar-open-usage-tab').tap()
    await expect(usage).toHaveAttribute('data-mode', 'overview')
    await expect(drawer).not.toBeInViewport()
  })

  async function openTableArtifact(page: Page, modelScript: ModelScript) {
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show a table.',
      answer: 'Mobile summary\n\n```csv\nMetric,Value\nChecks,42\n```',
    })
    await assistantBubbles(page).filter({ hasText: 'Mobile summary' }).getByRole('button', { name: 'Turn into Artifact' }).click()
  }

  test('closes the drawer when expanding Artifacts into the Library', async ({ page, authenticatedWorkspace, modelScript }) => {
    await openTableArtifact(page, modelScript)
    const drawer = page.getByTestId('mobile-drawer-right')
    await page.getByRole('button', { name: 'Toggle Files' }).tap()
    await drawer.getByTestId('sidebar-artifacts-expand').tap()
    await expect(page.getByTestId('artifacts-library-tab')).toBeInViewport()
    await expect(drawer).not.toBeInViewport()
  })

  test('leaves the drawer closed after jumping to the source agent', async ({ page, authenticatedWorkspace, modelScript }) => {
    await openTableArtifact(page, modelScript)
    const toggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    await toggle.click()
    const drawer = page.getByTestId('mobile-drawer-left')
    const viewer = drawer.getByTestId('tab-tree-leaf').filter({ hasText: 'CSV table' })
    // A scroll closes a menu that a press opened. The click would scroll to the row itself, and the event of that
    // scroll arrives only after the menu opened.
    await viewer.scrollIntoViewIfNeeded()
    await expect(viewer).toBeInViewport({ ratio: 1 })
    await stableBox(viewer)
    await viewer.click({ button: 'right' })
    await viewer.getByTestId('tab-menu-jump-source-agent').click()
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await expect(composerEditor(page)).toBeVisible()
  })

  test('dismisses the mobile sidebar when tapping a Needs Attention tab but not on right-click or long-press', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const workDir = join(leapmuxServer.dataDir, 'mobile-attention-dir')
    mkdirSync(workDir, { recursive: true })

    // Open a background terminal in the same workspace and exit it while the initial agent tab stays active.
    const bgShell = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--dir',
      workDir,
      '--title',
      'Alert shell',
    ]) as { id: string }

    // Ensure the initial agent tab is active so exiting Alert shell creates a Needs Attention entry.
    const workspacesToggle = page.getByRole('button', { name: 'Toggle Workspaces' })
    await workspacesToggle.click()
    const drawer = page.getByTestId('mobile-drawer-left')
    // The second folder gives each folder a row of its own, which moves the tabs down. Wait for both rows before the measurement.
    await expect(drawer.locator('[data-testid="tab-tree-directory-group"]:visible')).toHaveCount(2)
    const firstAgent = drawer.locator('[data-testid="tab-tree-leaf"]').filter({ hasNotText: 'Alert shell' }).first()
    // The section is short on a phone, and it scrolls. A touch outside of its visible part hits the next section.
    await firstAgent.scrollIntoViewIfNeeded()
    await expect(firstAgent).toBeInViewport({ ratio: 1 })
    const firstAgentLabel = firstAgent.getByTestId('sidebar-tab-label')
    const firstAgentBox = await stableBox(firstAgentLabel)
    await touchTap(page, { x: firstAgentBox.x + firstAgentBox.width / 2, y: firstAgentBox.y + firstAgentBox.height / 2 })
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')

    await runCLI(cli, [
      'terminal',
      'send',
      bgShell.id,
      'exit',
      '--key',
      'enter',
    ])

    await workspacesToggle.click()
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    const attentionRow = drawer.locator('[data-testid="needs-attention-row"]').filter({ hasText: 'Alert shell' })
    await expect(attentionRow).toBeInViewport()
    const dismiss = await stableBox(attentionRow.getByTestId('needs-attention-dismiss'))
    const titleY = await verticalCenterY(attentionRow.getByText('Alert shell', { exact: true }))
    expect(Math.abs(dismiss.y + dismiss.height / 2 - titleY)).toBeLessThanOrEqual(1)
    expect(dismiss.height).toBeGreaterThanOrEqual(32)
    expect(dismiss.y).toBeGreaterThanOrEqual((await stableBox(attentionRow)).y)

    // Right-click must not select or dismiss the mobile sidebar.
    await attentionRow.click({ button: 'right' })
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')

    // Long-press must not select or dismiss the mobile sidebar.
    const box = await stableBox(attentionRow)
    const center = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
    await touchHold(page, center, motion.longPress + 100)
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
    await expect(attentionRow).toBeVisible()

    // A normal tap switches to Alert shell and dismisses the mobile sidebar.
    await touchTap(page, center)
    await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
    await expect(page.getByTestId('tab-chip')).toContainText('Alert shell')
  })

  test('provides touch reorder and edit controls for font lists in Preferences', async ({ page, authenticatedWorkspace }) => {
    await appMenuTrigger(page).tap()
    const menu = page.getByTestId('app-menu')
    await menu.getByRole('menuitem', { name: /Preferences/ }).tap()

    const dialog = page.getByRole('dialog', { name: 'Preferences' })
    await expect(dialog).toBeVisible()

    // Switch from Account to Appearance where the font-stack lists live.
    await dialog.getByTestId('preferences-nav').tap()
    await page.getByTestId('preferences-nav-appearance').tap()

    // Enable Custom UI fonts to reveal the UI font StringListControl.
    const customUiFonts = dialog.getByRole('switch', { name: 'Custom UI fonts' })
    await customUiFonts.scrollIntoViewIfNeeded()
    await customUiFonts.tap()

    const addInput = dialog.getByRole('textbox', { name: 'Add UI Font' })
    await addInput.scrollIntoViewIfNeeded()
    await addInput.fill('Inter')
    await dialog.getByRole('button', { name: 'Add UI Font' }).tap()
    await addInput.fill('Roboto')
    await dialog.getByRole('button', { name: 'Add UI Font' }).tap()

    const moveUpButtons = dialog.getByRole('button', { name: 'Move Up' })
    const moveDownButtons = dialog.getByRole('button', { name: 'Move Down' })
    const editButtons = dialog.getByRole('button', { name: 'Edit' })
    await expect(moveUpButtons).toHaveCount(2)
    await expect(moveDownButtons).toHaveCount(2)
    await expect(editButtons).toHaveCount(2)

    // HTML5 drag handles are hidden on coarse pointers; boundary move buttons are disabled.
    await expect(dialog.locator('span[aria-hidden="true"]', { hasText: '\u283F' }).first()).toBeHidden()
    await expect(moveUpButtons.nth(0)).toBeDisabled()
    await expect(moveDownButtons.nth(1)).toBeDisabled()

    // Row action buttons have touch-friendly 32px targets on coarse pointers.
    const moveUpBox = (await moveUpButtons.nth(1).boundingBox())!
    expect(moveUpBox.width).toBeGreaterThanOrEqual(32)
    expect(moveUpBox.height).toBeGreaterThanOrEqual(32)

    // Move Roboto above Inter via the touch button.
    await moveUpButtons.nth(1).tap()
    const renameButtons = dialog.getByRole('button', { name: /^Rename / })
    await expect(renameButtons.nth(0)).toHaveText('Roboto')
    await expect(renameButtons.nth(1)).toHaveText('Inter')

    // Edit button starts inline rename on touch without double-click.
    await editButtons.nth(0).tap()
    const renameInput = dialog.getByRole('textbox', { name: /Rename / })
    await expect(renameInput).toBeVisible()
    await renameInput.fill('IBM Plex Sans')
    await renameInput.press('Enter')
    await expect(renameButtons.nth(0)).toHaveText('IBM Plex Sans')
  })

  test('exposes the app menu on mobile when the account has no workspaces or tabs', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    await expect(page.getByTestId('no-workspace-empty-state')).toBeVisible()
    await expect(page.getByTestId('collapsed-new-tab-button')).toBeHidden()
    await expect(page.getByTestId('tab-chip')).toBeHidden()

    const trigger = appMenuTrigger(page)
    await expect(trigger).toBeVisible()
    await trigger.tap()

    const menu = page.getByTestId('app-menu')
    await expect(menu.getByRole('menuitem', { name: /Preferences/ })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Log Out…' })).toBeVisible()

    await menu.getByRole('menuitem', { name: /Preferences/ }).tap()
    await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeVisible()
  })

  test('the drawer starts below the tab bar, leaving the Files header actions reachable', async ({ page, authenticatedWorkspace }) => {
    await page.getByRole('button', { name: 'Toggle Files' }).click()

    // The Files section header itself — the band the tab bar used to cover —
    // and the action buttons that live in it.
    const header = page.getByText('Files', { exact: true })
    const sort = page.getByTestId('files-sort-toggle')
    const refresh = page.getByTestId('files-refresh')
    await expect(header).toBeVisible()
    await expect(sort).toBeVisible()
    await expect(refresh).toBeVisible()

    // Reachable is not just visible: their top edge must sit at or below the
    // tab bar's bottom edge, and a tap must land.
    const barBox = (await page.getByTestId('tab-bar').boundingBox())!
    const headerBox = (await header.boundingBox())!
    const sortBox = (await sort.boundingBox())!
    expect(headerBox.y).toBeGreaterThanOrEqual(barBox.y + barBox.height - 1)
    expect(sortBox.y).toBeGreaterThanOrEqual(barBox.y + barBox.height - 1)

    // Full bleed: the drawer is an overlay panel spanning the viewport width
    // — no dimmed strip is left outside it to tap.
    const drawerWidth = await page.evaluate(() => {
      let el = document.querySelector('[data-testid="files-refresh"]') as HTMLElement | null
      while (el && getComputedStyle(el).position !== 'fixed' && getComputedStyle(el).position !== 'absolute')
        el = el.parentElement
      return el
        ? el.getBoundingClientRect().width
        : 0
    })
    expect(drawerWidth).toBeGreaterThanOrEqual(page.viewportSize()!.width - 1)

    await refresh.tap()
    // The sort toggle is a popover trigger: opening it proves the tap routed.
    await sort.tap()
    await expect(page.locator('[data-testid="files-sort-menu"]:popover-open')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.locator('[data-testid="files-sort-menu"]:popover-open')).toBeHidden()
  })
})

/**
 * The two halves of the soft-keyboard layout contract, each of which is one
 * string that a careless edit drops silently.
 *
 * The displacement they correct cannot be driven from here: Playwright raises
 * no soft keyboard, and the visual-viewport offset this compensates is WebKit
 * behaviour on a real iOS device. What IS testable is that the wiring holds --
 * the meta key Chromium reads, and that the body consumes the property the
 * hook publishes under the name it publishes it under.
 */
test.describe('soft-keyboard viewport contract (phone)', () => {
  test.use(COARSE_POINTER_METRICS)

  test('the viewport meta asks Chromium to resize the layout viewport for the keyboard', async ({ page, authenticatedWorkspace }) => {
    // Without this key Chromium defaults to `resizes-visual`: the layout
    // viewport keeps its full height, `100dvh` reports it, and the composer
    // sits behind the keyboard.
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute(
      'content',
      /interactive-widget=resizes-content/,
    )
  })

  // The bar has nothing reachable while the keyboard is up, and the body is
  // pinned to the visible region then, so a bar left in place re-seats itself
  // at the top of the screen on every focus and blur.
  test('the tab bar leaves the layout only while the keyboard takes screen space', async ({ page, authenticatedWorkspace }) => {
    const bar = page.getByTestId('tab-bar')
    await expect(bar).toBeVisible()

    const editor = composerEditor(page)
    await editor.click()
    await expect(editor).toBeFocused()

    // FOCUS ALONE MUST NOT HIDE IT. `MarkdownEditor` focuses the composer
    // whenever it is enabled, so a chat that merely opens holds focus with no
    // keyboard anywhere -- keying on focus alone hid the bar on open.
    await expect(bar).toBeVisible()

    // The keyboard, as Chromium models it under
    // `interactive-widget=resizes-content`: the viewport loses its height.
    const size = page.viewportSize()!
    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(bar).toBeHidden()

    // ...and it returns, intact, when that height comes back.
    await page.setViewportSize(size)
    await expect(bar).toBeVisible()
    await expect(page.getByTestId('tab-chip')).toBeVisible()
  })

  // A completed send gives the screen back, but ONLY when a keyboard is taking
  // it. `handleSend` used to call `focusEditor()` on every path, which brought
  // the keyboard straight back after a tap on Send -- the tap does not move
  // focus on iOS, so the editor kept it.
  //
  // Both halves in one spec because they are one rule. A coarse pointer does
  // not imply an on-screen keyboard: this viewport reports one throughout, and
  // the first half is the phone-with-a-hardware-keyboard case, where dropping
  // the caret would reclaim nothing.
  test('a send releases focus only while the keyboard takes screen space', async ({ page, authenticatedWorkspace }) => {
    const editor = composerEditor(page)
    const size = page.viewportSize()!

    await editor.click()
    await page.keyboard.type('hardware')
    await page.getByTestId('send-button').tap()
    // The editor emptying is the app's acknowledgement that the send committed,
    // so each assertion below is about the SUCCESS path, not a refused send.
    await expect(editor).toHaveText('')
    await expect(editor).toBeFocused()

    // Now a keyboard really is in the way, as Chromium models it under
    // `interactive-widget=resizes-content`: the viewport loses its height.
    // Wait for `useVisualViewportInset`'s rAF-coalesced listener to register it.
    await page.keyboard.type('soft')
    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(page.getByTestId('tab-bar')).toBeHidden()
    await page.getByTestId('send-button').tap()
    await expect(editor).toHaveText('')
    await expect(editor).not.toBeFocused()

    await page.setViewportSize(size)
  })

  // Reaching for the transcript is the user asking to read it, and the
  // keyboard is covering half of it. WebKit does not blur an editing host for
  // a tap on a plain region, so the app has to say so itself.
  //
  // DISPATCHED pointer events, not a real tap, and both halves of that matter.
  // Chromium blurs an editing host natively on a tap outside it, so a real tap
  // would pass whether or not the handler exists; synthetic events run no
  // default action, which leaves the handler as the only thing that can
  // release the composer. They also skip hit-testing, which an empty
  // conversation makes unreliable -- the transcript is then shorter than the
  // composer that overlays its centre. Hit-testing is the browser's job; what
  // is ours is what the handler makes of the gesture.
  test('a tap on the transcript releases the composer only while the keyboard takes screen space', async ({ page, authenticatedWorkspace }) => {
    const editor = composerEditor(page)
    const transcript = chatScrollContainer(page)
    const size = page.viewportSize()!

    /**
     * A tap: down and up at one point. `dx` drags instead, past the slop.
     *
     * BOTH events go out in ONE evaluate. The recognizer refuses a press that
     * lasts `motion.longPress` (500ms) or more, because that gesture belongs to
     * text selection -- and two `dispatchEvent` calls are two CDP round trips,
     * which under load spend that entire budget before the release arrives. The
     * tap then reads as a long press and the keyboard stays up: a failure of the
     * driving, not of the app. One evaluate puts the two events microseconds
     * apart, however much load the machine carries.
     *
     * `pointerId` and `isPrimary` are explicit for the same reason -- the
     * recognizer keys its press on both, and neither has a useful default on
     * `PointerEvent`.
     */
    const tapTranscript = async (dx = 0) => {
      await transcript.evaluate((el, moveX) => {
        const shared = {
          bubbles: true,
          isPrimary: true,
          pointerId: 1,
          clientY: 100,
        }
        el.dispatchEvent(new PointerEvent('pointerdown', { ...shared, clientX: 100 }))
        el.dispatchEvent(new PointerEvent('pointerup', { ...shared, clientX: 100 + moveX }))
      }, dx)
    }

    await editor.click()
    await expect(editor).toBeFocused()

    // No keyboard in the way: nothing to reclaim, so the caret stays.
    await tapTranscript()
    await expect(editor).toBeFocused()

    // With the viewport shortened -- Chromium's model of a keyboard under
    // `interactive-widget=resizes-content` -- the same tap gives the screen back.
    // Wait for `useVisualViewportInset`'s rAF-coalesced listener to register it.
    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(page.getByTestId('tab-bar')).toBeHidden()
    await expect(editor).toBeFocused()

    // A DRAG past the slop is a scroll, not a tap: the caret survives it, or
    // every flick over the transcript would close the keyboard mid-scroll.
    await tapTranscript(40)
    await expect(editor).toBeFocused()

    await tapTranscript()
    await expect(editor).not.toBeFocused()

    await page.setViewportSize(size)
  })

  test('the body takes its size from --vvh and its place from --vv-shift', async ({ page, authenticatedWorkspace }) => {
    const measured = await page.evaluate(() => {
      const read = () => {
        const style = getComputedStyle(document.body)
        return { height: style.height, transform: style.transform }
      }
      const idle = read()
      // What the hook publishes together while the keyboard is up.
      document.documentElement.style.setProperty('--vvh', '321px')
      document.documentElement.style.setProperty('--vv-shift', '17px')
      const keyboardUp = read()
      document.documentElement.style.removeProperty('--vvh')
      document.documentElement.style.removeProperty('--vv-shift')
      return { idle, keyboardUp, viewport: window.innerHeight }
    })

    // Identity, NOT `none`: the fallback keeps a transform on the body at all
    // times, which is what makes it the containing block SelectionQuotePopover
    // counter-translates against.
    expect(measured.idle.transform).toBe('matrix(1, 0, 0, 1, 0, 0)')
    // No `--vvh` → the `100dvh` fallback, which on this desktop-engine phone
    // emulation is the full viewport.
    expect(measured.idle.height).toBe(`${measured.viewport}px`)

    // Both published names reach the layout, the shift with its sign intact.
    expect(measured.keyboardUp.height).toBe('321px')
    expect(measured.keyboardUp.transform).toBe('matrix(1, 0, 0, 1, 0, 17)')
  })

  // Opening a terminal on mobile primes the soft keyboard synchronously during
  // the user gesture and hands focus into xterm once mounted. Tapping terminal
  // content keeps the keyboard open while the key bar is visible, and Hide
  // Keyboard dismisses focus explicitly.
  test('opening a terminal primes the soft keyboard, shows the key bar, keeps the keyboard open on terminal taps, and dismisses via Hide Keyboard', async ({ page, authenticatedWorkspace }) => {
    const size = page.viewportSize()!
    const bar = page.getByTestId('tab-bar')
    const keyBar = page.getByTestId('terminal-key-bar')

    await page.evaluate(() => {
      const log: string[] = []
      ;(window as unknown as Record<string, unknown>).__e2eTerminalFocusLog = log
      document.addEventListener('focusin', (event) => {
        const target = event.target
        if (!(target instanceof HTMLElement))
          return
        if (target.hasAttribute('data-soft-keyboard-bridge'))
          log.push('bridge')
        else if (target.classList.contains('xterm-helper-textarea'))
          log.push('xterm')
      }, true)
    })

    // Open a terminal from the mobile "+" menu via a real tap.
    const { xterm, helper } = await openMobileTerminal(page)

    // The focus bridge captured the synchronous tap gesture and handed focus
    // off into xterm's helper textarea once mounted.
    const focusLog = await page.evaluate(
      () => (window as unknown as Record<string, unknown>).__e2eTerminalFocusLog as string[],
    )
    expect(focusLog).toContain('bridge')
    expect(focusLog[focusLog.length - 1]).toBe('xterm')

    // Before the soft keyboard shrinks the viewport, the key bar stays hidden.
    await expect(keyBar).not.toBeVisible()

    // Model the soft keyboard appearing: viewport loses height, tab bar hides,
    // and the 38 px terminal key bar docks above the keyboard.
    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(bar).toBeHidden()
    await expect(keyBar).toBeVisible()
    const keyBarBox = (await keyBar.boundingBox())!
    expect(keyBarBox.height).toBeGreaterThanOrEqual(36)
    expect(keyBarBox.height).toBeLessThanOrEqual(40)
    await expect(helper).toBeFocused()

    // Tapping terminal content while the soft keyboard is up keeps focus and
    // leaves the key bar open instead of toggling the keyboard closed.
    const screen = xterm.locator('.xterm-screen')
    const screenBox = (await screen.boundingBox())!
    const center = { x: screenBox.x + screenBox.width / 2, y: screenBox.y + screenBox.height / 2 }
    await touchTap(page, center)
    await expect(helper).toBeFocused()
    await expect(keyBar).toBeVisible()

    // Send Esc, Tab, ^C, and one-shot Ctrl+l through the key bar without losing focus.
    const baseLog = await getTerminalInputLog(page)
    await page.getByTestId('terminal-key-esc').tap()
    await page.getByTestId('terminal-key-tab').tap()
    await page.getByTestId('terminal-key-ctrl-c').tap()
    const ctrlBtn = page.getByTestId('terminal-key-ctrl')
    await ctrlBtn.tap()
    await expect(ctrlBtn).toHaveAttribute('aria-pressed', 'true')
    await page.keyboard.type('l')
    await expect(ctrlBtn).toHaveAttribute('aria-pressed', 'false')
    await expect(helper).toBeFocused()
    await expectTerminalInputDelta(page, baseLog, '\x1B\t\x03\x0C')

    // Explicit Hide Keyboard dismisses focus and hides the key bar.
    await page.getByTestId('terminal-key-bar-hide').tap()
    await expect(helper).not.toBeFocused()
    await expect(keyBar).not.toBeVisible()

    // Model the keyboard hiding; the tab bar returns.
    await page.setViewportSize(size)
    await expect(bar).toBeVisible()

    // A vertical touch scroll over terminal content must not pop the keyboard up.
    const fullScreenBox = (await screen.boundingBox())!
    const scrollCenter = {
      x: fullScreenBox.x + fullScreenBox.width / 2,
      y: fullScreenBox.y + fullScreenBox.height / 2,
    }
    await touchSwipe(page, {
      from: { x: scrollCenter.x, y: scrollCenter.y + 40 },
      to: { x: scrollCenter.x, y: scrollCenter.y - 40 },
    })
    await expect(helper).not.toBeFocused()

    // A real touch tap on terminal content focuses xterm again to bring the
    // soft keyboard back up, despite xterm's Gesture preventing mousedown.
    await touchTap(page, scrollCenter)
    await expect(helper).toBeFocused()
  })

  test('hides the terminal key bar while a mobile overlay is open and restores it when closed', async ({ page, authenticatedWorkspace }) => {
    const size = page.viewportSize()!
    const keyBar = page.getByTestId('terminal-key-bar')
    const { helper } = await openMobileTerminal(page)

    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(keyBar).toBeVisible()
    await expect(helper).toBeFocused()

    const swipeBand = page.getByTestId('mobile-swipe-band')
    const leftDrawer = page.getByTestId('mobile-drawer-left')
    const bandBox = (await swipeBand.boundingBox())!
    const swipeY = bandBox.y + bandBox.height / 2

    // Swiping right opens the workspaces drawer overlay, which hides the key bar.
    await touchSwipe(page, {
      from: { x: bandBox.x + bandBox.width * 0.25, y: swipeY },
      to: { x: bandBox.x + bandBox.width * 0.75, y: swipeY },
    })
    await expect(leftDrawer).toBeInViewport()
    await expect(keyBar).not.toBeVisible()

    // Wait for the drawer slide transition to settle before swiping it closed
    // across its lower region, keeping the terminal focused and viewport shrunk.
    const drawerBox = await stableBox(leftDrawer)
    const closeY = drawerBox.y + drawerBox.height - 24
    await touchSwipe(page, {
      from: { x: drawerBox.x + drawerBox.width * 0.75, y: closeY },
      to: { x: drawerBox.x + drawerBox.width * 0.15, y: closeY },
    })
    await expect(leftDrawer).not.toBeInViewport()
    await expect(helper).toBeFocused()
    await expect(keyBar).toBeVisible()

    await page.setViewportSize(size)
  })

  test('scrolls the key strip on a 320 px viewport while keeping Hide Keyboard pinned', async ({ page, authenticatedWorkspace }) => {
    await page.setViewportSize({ width: 320, height: 520 })
    const { helper } = await openMobileTerminal(page)

    await page.setViewportSize({ width: 320, height: 220 })
    const keyBar = page.getByTestId('terminal-key-bar')
    const strip = page.getByTestId('terminal-key-bar-scroll')
    const hideBtn = page.getByTestId('terminal-key-bar-hide')
    await expect(keyBar).toBeVisible()

    const hideBefore = (await hideBtn.boundingBox())!
    expect(hideBefore.x).toBeGreaterThanOrEqual(0)
    expect(hideBefore.x + hideBefore.width).toBeLessThanOrEqual(320.5)

    const overflow = await strip.evaluate(el => ({
      scrollWidth: el.scrollWidth,
      clientWidth: el.clientWidth,
    }))
    expect(overflow.scrollWidth).toBeGreaterThan(overflow.clientWidth)

    await strip.evaluate((el) => {
      el.scrollLeft = el.scrollWidth
    })

    const hideAfter = (await hideBtn.boundingBox())!
    expect(Math.abs(hideAfter.x - hideBefore.x)).toBeLessThanOrEqual(1)
    expect(hideAfter.x + hideAfter.width).toBeLessThanOrEqual(320.5)

    const tildeBtn = page.getByTestId('terminal-key-tilde')
    await expect(tildeBtn).toBeInViewport()
    const baseLog = await getTerminalInputLog(page)
    await tildeBtn.tap()
    await expect(helper).toBeFocused()
    await expectTerminalInputDelta(page, baseLog, '~')
  })

  test('keeps the terminal key bar hidden on a touch phone when no soft keyboard shrinks the viewport', async ({ page, authenticatedWorkspace }) => {
    const bar = page.getByTestId('tab-bar')
    const keyBar = page.getByTestId('terminal-key-bar')
    const { xterm, helper } = await openMobileTerminal(page)

    await expect(keyBar).not.toBeVisible()
    await expect(bar).toBeVisible()

    const screen = xterm.locator('.xterm-screen')
    const screenBox = (await screen.boundingBox())!
    await touchTap(page, { x: screenBox.x + screenBox.width / 2, y: screenBox.y + screenBox.height / 2 })
    const baseLog = await getTerminalInputLog(page)
    await page.keyboard.type('a')

    await expectTerminalInputDelta(page, baseLog, 'a')
    await expect(helper).toBeFocused()
    await expect(keyBar).not.toBeVisible()
    await expect(bar).toBeVisible()
  })

  test('shows the terminal key bar for the Quake terminal on mobile and dismisses focus via Hide Keyboard', async ({ page, authenticatedWorkspace }) => {
    const size = page.viewportSize()!
    const keyBar = page.getByTestId('terminal-key-bar')

    await waitForActiveTabContext(page)
    await page.keyboard.press('Control+Backquote')

    const quakePanel = page.getByTestId('quake-panel')
    await expect(quakePanel).toBeInViewport()
    const helper = quakePanel.locator('textarea.xterm-helper-textarea')
    await expect(helper).toBeFocused()

    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(keyBar).toBeVisible()

    const baseLog = await getTerminalInputLog(page)
    await page.getByTestId('terminal-key-esc').tap()
    await expect(helper).toBeFocused()
    await expectTerminalInputDelta(page, baseLog, '\x1B')

    await page.getByTestId('terminal-key-bar-hide').tap()
    await expect(helper).not.toBeFocused()
    await expect(keyBar).not.toBeVisible()

    await page.setViewportSize(size)
  })
})

test.describe('tablet touch (desktop layout)', () => {
  // iPad-like metrics: wide enough for the DESKTOP tiling layout (>=768px)
  // but mobile metrics throughout, so Blink reports a coarse primary pointer
  // and NO fine one — the one configuration where the strip's grips show.
  test.use({
    viewport: { width: 820, height: 1180 },
    deviceScaleFactor: 2,
    isMobile: true,
    hasTouch: true,
  })

  test('keeps the strip order during a mouse drag', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)

    await expect(page.getByTestId('tab-list')).toBeVisible()
    const tabs = page.locator('[data-testid="tab"]')
    const alphaTab = tabs.filter({ hasText: 'Alpha' })
    const betaTab = tabs.filter({ hasText: 'Beta' })
    await expect(alphaTab).toBeVisible()
    await expect(betaTab).toBeVisible()
    expect(await textIndex(tabs, 'Alpha')).not.toBe(await textIndex(tabs, 'Beta'))

    const before = await tabs.allTextContents()
    await mouseDragOnto(page, {
      from: await boxCenter(alphaTab),
      to: await boxCenter(betaTab),
      beforeRelease: () => expect(page.getByTestId('sidebar-drag-preview')).toHaveCount(0),
    })
    expect(await tabs.allTextContents()).toEqual(before)
  })

  test('a touch drag from a grip reorders', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)

    await expect(page.getByTestId('tab-list')).toBeVisible()
    const tabs = page.locator('[data-testid="tab"]')
    const alphaTab = tabs.filter({ hasText: 'Alpha' })
    const betaTab = tabs.filter({ hasText: 'Beta' })
    await expect(alphaTab).toBeVisible()
    await expect(betaTab).toBeVisible()
    expect(await textIndex(tabs, 'Alpha')).not.toBe(await textIndex(tabs, 'Beta'))

    await expect(tabs.locator('[data-drag-handle]')).toHaveCount(0)
    await reorderWithGrip(page, sidebarLeaves(page, authenticatedWorkspace.workspaceId))
    await expectRowBefore(tabs, 'Beta', 'Alpha')
  })

  test('hides inactive tab close buttons and enlarges the active tab close button on coarse pointers', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTwoAgentTabs(leapmuxServer, authenticatedWorkspace.workspaceId)

    await expect(page.getByTestId('tab-list')).toBeVisible()
    const tabs = page.locator('[data-testid="tab"]')
    const alphaTab = tabs.filter({ hasText: 'Alpha' })
    const betaTab = tabs.filter({ hasText: 'Beta' })
    await expect(alphaTab).toBeVisible()
    await expect(betaTab).toBeVisible()

    // Select Alpha explicitly so we know which tab is active and which is inactive.
    await alphaTab.getByRole('tab').tap()
    await expect(alphaTab).toHaveAttribute('aria-selected', 'true')
    await expect(betaTab).toHaveAttribute('aria-selected', 'false')

    const alphaClose = alphaTab.locator('[data-testid="tab-close"]')
    const betaClose = betaTab.locator('[data-testid="tab-close"]')
    await expect(alphaClose).toBeVisible()
    await expect(betaClose).toBeHidden()

    const alphaCloseBox = (await alphaClose.boundingBox())!
    expect(alphaCloseBox.width).toBeGreaterThanOrEqual(28)
    expect(alphaCloseBox.height).toBeGreaterThanOrEqual(28)

    // Switching to Beta reveals Beta's close button and hides Alpha's.
    await betaTab.getByRole('tab').tap()
    await expect(betaTab).toHaveAttribute('aria-selected', 'true')
    await expect(betaClose).toBeVisible()
    await expect(alphaClose).toBeHidden()

    // Desktop CustomTitlebar menu and sidebar toggles share the same vertical center.
    const menuCenter = await verticalCenterY(appMenuTrigger(page).locator('svg'))
    const leftSidebarCenter = await verticalCenterY(page.getByRole('button', { name: /Toggle Left Sidebar/ }).locator('svg'))
    const rightSidebarCenter = await verticalCenterY(page.getByRole('button', { name: /Toggle Right Sidebar/ }).locator('svg'))
    expect(Math.abs(menuCenter - leftSidebarCenter)).toBeLessThanOrEqual(0.5)
    expect(Math.abs(menuCenter - rightSidebarCenter)).toBeLessThanOrEqual(0.5)
  })

  test('shows the terminal key bar on a tablet only when the soft keyboard shrinks the viewport', async ({ page, authenticatedWorkspace }) => {
    const size = page.viewportSize()!
    const keyBar = page.getByTestId('terminal-key-bar')

    await openTerminalViaUI(page)
    const xterm = activeXterm(page)
    await expect(xterm).toBeVisible()
    const helper = xterm.locator('textarea.xterm-helper-textarea')
    await expect(helper).toBeFocused()

    // Hardware keyboard / unshrunk viewport: key bar remains hidden.
    await expect(keyBar).not.toBeVisible()

    // Soft keyboard visible: key bar appears and emits Esc without dropping focus.
    await page.setViewportSize({ width: size.width, height: size.height - 300 })
    await expect(keyBar).toBeVisible()

    const baseLog = await getTerminalInputLog(page)
    await page.getByTestId('terminal-key-esc').tap()
    await expect(helper).toBeFocused()
    await expectTerminalInputDelta(page, baseLog, '\x1B')

    await page.setViewportSize(size)
  })
})
