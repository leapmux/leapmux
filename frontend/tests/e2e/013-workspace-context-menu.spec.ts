import type { Locator, Page } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { expect } from '@playwright/test'
import { motion } from '../../src/styles/tokens'
import { colorAlpha } from '../../src/test-support/color'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { createTestDirectory } from './helpers/runDirectory'
import { COARSE_POINTER_METRICS, touchDown, touchHold, touchTap } from './helpers/touch'
import { branchGroupRow, clickWorkspaceMenuItem, deleteWorkspaceViaUI, directoryGroupRow, expectSidebarBadgeOverlay, loginViaToken, openWorkspace, openWorkspaceRowMenu, resolvedColor, setInitialBrowserPref, sidebarLeaves, stableBox, useQueuedSendByDefault, visibleLauncher, workspaceRow } from './helpers/ui'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI } from './helpers/worktree'

// A setup reminder can move the whole sidebar between measurements or during a hold.
async function openWorkspaceWithoutReminders(page: Page, server: ServerInfo, workspaceId: string) {
  await loginViaToken(page, server.adminToken)
  await useQueuedSendByDefault(page, server)
  await setInitialBrowserPref(page, server.adminUserId, 'showDevtoolsReminders', false)
  await openWorkspace(page, workspaceId)
}

async function expectTranslucentTray(row: Locator, button: Locator) {
  const style = await button.evaluate((el) => {
    const tray = getComputedStyle(el.closest('div')!)
    return { color: tray.backgroundColor, filter: tray.backdropFilter, pointerEvents: tray.pointerEvents }
  })
  expect(colorAlpha(style.color)).toBeGreaterThan(0)
  expect(colorAlpha(style.color)).toBeLessThan(1)
  const surface = await row.evaluate(el => getComputedStyle(el).backgroundColor)
  expect(style.color).toBe(await resolvedColor(row.page(), `color-mix(in oklab, ${surface}, transparent)`))
  expect(style.filter).toContain('blur(')
  expect(style.pointerEvents).toBe('auto')
}

/**
 * The workspace row menu carries an INFO BLOCK and, once the workspace spans
 * more than one repository, a row named after each repository. Playwright
 * matches an accessible name by SUBSTRING unless told otherwise -- so
 * `{ name: 'Delete' }` also matched the info block, whose name is every row of
 * it joined, and a repository named after a branch matched the branch items.
 * Every lookup below is `exact`.
 */

/**
 * The context menu's item visibility (Rename / Share / Archive vs. Unarchive /
 * Delete / Move-to) and the owner-only filter are unit-tested in
 * `src/components/workspace/WorkspaceContextMenu.test.tsx`. This e2e exercises
 * the parts that need a real session + backend round-trip: inline rename
 * persisting via UpdateWorkspace, and the two-step Delete dialog actually
 * removing the workspace from the sidebar after the server processes it.
 */
test.describe('Workspace Context Menu', () => {
  // The unit tests assert the CLASS each button carries. Only a browser resolves
  // that class to pixels, so this asserts the computed box alone and leaves the
  // icon attributes to `moreHorizontalTrigger.test.tsx` and
  // `WorkspaceTabTree.interactions.test.tsx`, which already read them.
  //
  // It also asserts the row RHYTHM, which no unit test can reach: a row has no
  // height of its own, so a 24px action button decides it, and a row that draws
  // no action must reserve the same height or the list looks ragged.
  test('sidebar row actions use a 24px button without changing the row height', async ({ page, workspace, leapmuxServer }) => {
    await openWorkspaceWithoutReminders(page, leapmuxServer, workspace.workspaceId)
    const workspaceItem = workspaceRow(page, workspace.workspaceId)
    await expect(workspaceItem).toBeVisible()
    const count = workspaceItem.locator('.badge[data-variant="secondary"][data-tab-count="1"]')
    await expect(count).toHaveCSS('opacity', '1')
    await expect(workspaceItem.getByTestId('workspace-title')).toHaveCSS('font-weight', '600')
    const menuButton = workspaceItem.getByTestId('workspace-row-menu-trigger')
    await expectSidebarBadgeOverlay(workspaceItem, count, menuButton)
    await expect(menuButton).toHaveCSS('width', '24px')
    await expect(menuButton).toHaveCSS('height', '24px')

    const tabRow = sidebarLeaves(page, workspace.workspaceId).first()
    await expect(tabRow).toBeVisible()
    const closeButton = tabRow.getByTestId('workspace-tab-close')
    const tabMenuButton = tabRow.getByTestId('workspace-tab-menu-trigger')
    await expect(tabMenuButton).toHaveCSS('opacity', '0')
    await tabRow.hover()
    await expect(count).toHaveCSS('opacity', '1')
    for (const button of [closeButton, tabMenuButton]) {
      await expect(button).toHaveCSS('opacity', '1')
      await expect(button).toHaveCSS('width', '24px')
      await expect(button).toHaveCSS('height', '24px')
    }
    const closeBox = await stableBox(closeButton)
    const menuBox = await stableBox(tabMenuButton)
    expect(closeBox.x + closeBox.width).toBeLessThanOrEqual(menuBox.x)
    await expectTranslucentTray(tabRow, closeButton)
    await tabMenuButton.click()
    const menu = tabRow.getByTestId('tab-tree-leaf-menu')
    await expect(menu.getByRole('menuitem', { name: 'Close', exact: true })).toBeVisible()
    await page.mouse.move(0, 0)
    await expect(closeButton).toHaveCSS('opacity', '1')
    await expectTranslucentTray(tabRow, closeButton)
    await page.keyboard.press('Escape')
    await expect(menu).toBeHidden()

    // Row actions float over the right edge instead of taking flex width away
    // from the row title. `<DropdownMenu>` wraps the kebab in `<ot-dropdown>`
    // (`display: contents`), so inspect the enclosing `sidebarActions` `<div>`.
    const workspaceActionsPos = await menuButton.evaluate(el => getComputedStyle(el.closest('div')!).position)
    const tabActionsPos = await closeButton.evaluate(el => getComputedStyle(el.closest('div')!).position)
    expect(workspaceActionsPos).toBe('absolute')
    expect(tabActionsPos).toBe('absolute')

    // A second action must not change the row height.
    const workspaceHeight = (await workspaceItem.boundingBox())!.height
    // Labelled, because the bare count this used to compare named neither the
    // heights nor the row that broke the rhythm.
    const leafHeights = await sidebarLeaves(page, workspace.workspaceId)
      .evaluateAll(rows => rows.map(row => ({
        label: (row.textContent ?? '').trim().slice(0, 40),
        height: row.getBoundingClientRect().height,
      })))
    expect(leafHeights.length).toBeGreaterThan(0)
    const rhythm = [
      { label: 'the workspace row', height: workspaceHeight },
      ...leafHeights,
    ]
    expect(new Set(rhythm.map(row => row.height)), `every sidebar row must measure the same: ${JSON.stringify(rhythm)}`)
      .toEqual(new Set([workspaceHeight]))
  })

  test('keeps the Empty badge fixed when the keyboard reveals and opens the workspace menu', async ({ page, emptyWorkspace, leapmuxServer }) => {
    await openWorkspaceWithoutReminders(page, leapmuxServer, emptyWorkspace.workspaceId)
    const row = workspaceRow(page, emptyWorkspace.workspaceId)
    const badge = row.getByText('Empty', { exact: true })
    const trigger = row.getByTestId('workspace-row-menu-trigger')
    await page.mouse.move(0, 0)
    await expect(trigger).toHaveCSS('opacity', '0')
    const restingBadge = await stableBox(badge)
    const restingTrigger = await stableBox(trigger)
    expect(restingBadge.x + restingBadge.width).toBeCloseTo(restingTrigger.x + restingTrigger.width, 0)

    async function expectFixedOverlay() {
      await expect(trigger).toHaveCSS('opacity', '1')
      await expect(badge).toHaveCSS('opacity', '1')
      expect(await stableBox(badge)).toEqual(restingBadge)
      expect(await stableBox(trigger)).toEqual(restingTrigger)
    }

    await row.locator('button:has([data-testid="workspace-title"])').press('Tab')
    await expect(trigger).toBeFocused()
    await expectFixedOverlay()

    await page.keyboard.press('Enter')
    await expect(row.getByRole('menuitem', { name: 'Rename', exact: true })).toBeVisible()
    await expectFixedOverlay()
  })

  test('shows the full branch beside a short repository when the row has space', async ({ page, leapmuxServer }, testInfo) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Workspaces',
      createGitRepo(dataDir, 'vms'),
      'trustin/ram-2',
    )
    // A second place gives the checkout a row of its own, with its repository.
    await openAgentViaAPI(leapmuxServer, workspaceId, createTestDirectory('checkout-label-notes-'))
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const row = branchGroupRow(page, workspaceId)
    const label = row.getByTestId('checkout-label')
    await expect(label).toHaveText('vms · trustin/ram-2')
    await testInfo.attach('short-repository', { body: await row.screenshot(), contentType: 'image/png' })
    expect(await label.locator('span').evaluateAll(parts => parts.map(part => part.scrollWidth > part.clientWidth)))
      .toEqual([false, false])
  })

  test('truncates a long repository before the branch and preserves the full checkout label', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repo = 'payments-api-with-a-long-repository-name-that-will-not-fit'
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Checkout width',
      createGitRepo(dataDir, repo),
      'retry-jitter',
    )
    await openAgentViaAPI(leapmuxServer, workspaceId, createTestDirectory('checkout-label-notes-'))
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const row = branchGroupRow(page, workspaceId)
    const label = row.getByTestId('checkout-label')
    await expect(label).toHaveText(`${repo} · retry-jitter`)
    const clipped = await label.locator('span').evaluateAll(parts => parts.map(part => part.scrollWidth > part.clientWidth))
    expect(clipped).toEqual([true, false])
    await expect(row.getByRole('button', { name: 'Toggle Group' })).toHaveCSS('width', '24px')
    await label.hover()
    await expect(page.getByRole('tooltip')).toContainText('retry-jitter')
  })

  test('branch hover action tray reveals + beside ⋯ without overlap on a long branch name', async ({ page, leapmuxServer }, testInfo) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'long-branch-tray-repo')
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Long Branch Tray WS',
      repoDir,
      'feature/very-long-branch-name-that-reaches-the-trailing-edge-of-sidebar',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const branchRow = branchGroupRow(page)
    await expect(branchRow).toBeVisible()
    await branchRow.hover()

    const plusButton = branchRow.getByRole('button', { name: 'New Tab Here' })
    const menuButton = branchRow.locator('[data-dropdown-trigger]')
    await expect(plusButton).toHaveCSS('width', '24px')
    await expect(plusButton).toHaveCSS('height', '24px')
    await expect(menuButton).toHaveCSS('width', '24px')
    await expect(menuButton).toHaveCSS('height', '24px')

    const plusBox = (await plusButton.boundingBox())!
    const menuBox = (await menuButton.boundingBox())!
    expect(plusBox.x + plusBox.width, '+ must sit to the left of ⋯ with no overlap').toBeLessThanOrEqual(menuBox.x + 1)

    await plusButton.hover()
    await expect(plusButton).toHaveCSS('opacity', '1')
    await expectTranslucentTray(branchRow, plusButton)
    await testInfo.attach('branch-hover', { body: await branchRow.screenshot(), contentType: 'image/png' })

    await plusButton.click()
    await expect(page.getByTestId('tab-launcher')).toBeVisible()
  })

  test('rename via context menu and delete via two-step confirm round-trip the backend', async ({ page, authenticatedWorkspace }) => {
    const { workspaceId } = authenticatedWorkspace
    const workspaceItem = workspaceRow(page, workspaceId)
    await expect(workspaceItem).toBeVisible()

    // ── Rename ──────────────────────────────────────────────────────────────
    await clickWorkspaceMenuItem(page, workspaceId, 'Rename')

    const renameInput = workspaceItem.locator('input')
    await expect(renameInput).toBeVisible()
    await expect(renameInput).toBeFocused()
    await renameInput.fill('Renamed Workspace')
    await renameInput.press('Enter')

    await expect(renameInput).not.toBeVisible()
    await expect(workspaceItem).toContainText('Renamed Workspace')

    // ── Delete (two-step) ───────────────────────────────────────────────────
    // Navigate to the dashboard so the workspace can be safely deleted.
    await page.goto('/')
    await expect(workspaceItem).toBeVisible()

    // The helper requires the row to be gone after the confirm.
    await deleteWorkspaceViaUI(page, workspaceId)
  })

  /**
   * The menu asks WHICH REPOSITORY first, and hangs every action on it.
   *
   * One repository renders flat, because a submenu holding the only choice is
   * a click nobody should have to make -- and the two start items then name
   * the repository themselves, which is why no header sits above them.
   *
   * A browser session has no local Worker, so `Reveal in file manager` and the
   * `Open in ...` rows are hidden by design. The two clipboard items are what
   * a browser really shows.
   */
  test('one repository renders its start items and its repository block flat', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'ws-menu-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'WS Menu Repo',
      repoDir,
      'ws-menu-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await openWorkspaceRowMenu(page, workspaceId)

    const menu = page.locator('menu[popover]:visible')
    // Flat: no `Repositories` header, and no submenu to walk into.
    await expect(menu.getByText('Repositories', { exact: true })).toHaveCount(0)

    // The start items name the repository, which is today's label unchanged.
    await expect(menu.getByRole('menuitem', { name: /^New Agent in .+…$/ })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: /^New Terminal in .+…$/ })).toBeVisible()
    // ...so the no-target pair, which means "follow the current tab context",
    // must not also appear. A workspace that HAS a repository never falls back
    // to it: that would start an agent on a machine the user never picked.
    await expect(menu.getByRole('menuitem', { name: 'New Agent…', exact: true })).toHaveCount(0)
    await expect(menu.getByRole('menuitem', { name: 'New Terminal…', exact: true })).toHaveCount(0)

    // The shared repository block, the same one the branch and repository rows
    // render.
    await expect(menu.getByText('Repository', { exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Copy Repository Path', exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Reveal in File Manager', exact: true })).toHaveCount(0)

    // Everything below the repository block is untouched by the restructure.
    await expect(menu.getByRole('menuitem', { name: 'Rename', exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Archive', exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Delete', exact: true })).toBeVisible()
  })

  /**
   * A workspace with no checkout at all is the row that most needs a way in,
   * so the two items still open with no target -- meaning "follow the current
   * tab context" -- and no repository block is rendered above them.
   *
   * A workspace of its OWN, not the shared fixture's: that one holds an agent
   * in a repository, so its menu names the repository instead. Only a
   * workspace with no tab has no checkout.
   */
  test('a workspace with no repository keeps the no-target start items', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const emptyId = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'No Repo WS')
    // Both rows are on screen, and the menu below belongs to the empty one.
    // The fixture's workspace holds a repository, so its own menu names it --
    // which is what made this row necessary.
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()
    await expect(workspaceRow(page, emptyId)).toBeVisible()
    await openWorkspaceRowMenu(page, emptyId, 'New Agent…')

    const menu = page.locator('menu[popover]:visible')
    await expect(menu.getByRole('menuitem', { name: 'New Agent…', exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'New Terminal…', exact: true })).toBeVisible()
    await expect(menu.getByText('Repository', { exact: true })).toHaveCount(0)
    await expect(menu.getByText('Repositories', { exact: true })).toHaveCount(0)
  })

  /**
   * The two inputs that reach the menu without a hover. The item set itself is
   * covered above and in the unit tests; what needs a real browser here is the
   * platform behaviour the gesture works around -- popover light dismiss on the
   * pointer release, and the row's own click.
   */
  test('right-click opens the menu at the cursor without selecting the row', async ({ page, authenticatedWorkspace }) => {
    const workspaceItem = workspaceRow(page, authenticatedWorkspace.workspaceId)
    await expect(workspaceItem).toBeVisible()

    const before = await workspaceItem.getAttribute('data-active')
    const box = (await workspaceItem.boundingBox())!
    const x = box.x + box.width / 2
    const y = box.y + box.height / 2

    await page.mouse.move(x, y)
    await page.mouse.down({ button: 'right' })
    await page.mouse.up({ button: 'right' })

    // Scoped to THIS row: the popover belongs to the row that owns it, and
    // every row on screen carries one.
    const renameItem = workspaceItem.getByRole('menuitem', { name: 'Rename', exact: true })
    await expect(renameItem).toBeVisible()

    // Still visible a moment later: the menu opens after the release, so the
    // release's own light-dismiss pass cannot take it back down again.
    await expect(renameItem).toBeVisible()

    // Read geometry after Oat's opening transform finishes.
    const menu = page.locator('menu:popover-open')
    await menu.evaluate(async (element) => {
      await Promise.all(element.getAnimations().map(animation => animation.finished))
    })
    const menuBox = (await menu.boundingBox())!
    expect(Math.abs(menuBox.x - x)).toBeLessThan(4)

    // A secondary click reads the row; it must not select it.
    expect(await workspaceItem.getAttribute('data-active')).toBe(before)
  })

  test.describe('touch long press', () => {
    // A desktop viewport keeps the sidebar docked, which keeps `workspaceRow`
    // simple. `hasTouch` alone is enough here because the gesture branches on
    // `pointerType` in JS, not on a `(pointer: coarse)` media query.
    test.use({ hasTouch: true })

    test('a long press opens the menu; a press that scrolls away does not', async ({ page, workspace, leapmuxServer }) => {
      await openWorkspaceWithoutReminders(page, leapmuxServer, workspace.workspaceId)
      const workspaceItem = workspaceRow(page, workspace.workspaceId)
      await expect(workspaceItem).toBeVisible()

      const before = await workspaceItem.getAttribute('data-active')
      const box = (await workspaceItem.boundingBox())!
      const x = box.x + box.width / 2
      const y = box.y + box.height / 2

      // Scoped to THIS row, not to the page. The menu's popover is a DOM child
      // of the row that owns it, and every other row on screen has one too --
      // so a page-global lookup answers for whichever row happens to have a
      // menu open, which is not what either assertion below means.
      const renameItem = workspaceItem.getByRole('menuitem', { name: 'Rename', exact: true })

      // ── A press that travels is a scroll, not a menu ────────────────────────
      const scrolling = await touchDown(page, x, y)
      await scrolling.moveTo(x, y + 60)
      await scrolling.end()
      await expect(renameItem).toBeHidden()
      await expect(workspaceItem).not.toHaveAttribute('data-press-hold')

      // ── A press that stays put opens the menu, while it is still down ───────
      const holding = await touchDown(page, x, y)
      // The indicator is armed while the finger is still down, which is the only
      // thing telling the user a menu is coming.
      await expect(workspaceItem).toHaveAttribute('data-press-hold', '')

      // The menu is the oracle for the hold completing: it opens ON the hold,
      // with the finger still on the glass. (This used to wait for the accent
      // tint to reach full instead, which is no longer a state that lasts --
      // the tint yields the moment the menu it was promising arrives.)
      await expect(renameItem).toBeVisible()
      await expect(workspaceItem).not.toHaveAttribute('data-press-hold')

      // The lift leaves the menu up. A `popover="auto"` shown under a finger is
      // what the HTML light-dismiss pass acts on, so this pins the repair that
      // keeps it -- and keeps it without a blink, since the menu never closes.
      await holding.end()
      await expect(renameItem).toBeVisible()
      // The press must not also fire the row's own click.
      expect(await workspaceItem.getAttribute('data-active')).toBe(before)

      // A press-opened menu is `popover="manual"`, so the platform's own light
      // dismiss never touches it -- which is exactly why the release cannot take
      // it either. Closing on a press outside is the job that comes with that,
      // and this is the assertion that it was actually done.
      await page.locator('body').dispatchEvent('pointerdown')
      await expect(renameItem).toBeHidden()
    })
  })

  test.describe('coarse pointer', () => {
    // Hiding row action buttons is a `(pointer: coarse)` media rule, and Blink
    // derives the primary pointer type from the MOBILE VIEWPORT, not from
    // `hasTouch` -- so the full device metrics are what make this test test
    // anything.
    test.use(COARSE_POINTER_METRICS)

    test('hides row action buttons on mobile and opens the workspace menu on long press', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      // A SECOND workspace, so both selected and unselected rows are checked.
      const otherId = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Unselected')
      // The mobile layout keeps the sidebar in a drawer.
      await page.getByRole('button', { name: 'Toggle Workspaces' }).click()

      const selected = workspaceRow(page, authenticatedWorkspace.workspaceId)
      const unselected = workspaceRow(page, otherId)
      await expect(selected).toBeVisible()
      await expect(unselected).toBeVisible()
      await expect(selected).toHaveAttribute('data-active', 'true')
      await expect(selected).toHaveCSS('height', '36px')
      const toggle = selected.getByTestId(`workspace-chevron-${authenticatedWorkspace.workspaceId}`)
      await expect(toggle).toHaveCSS('width', '32px')
      await expect(toggle).toHaveCSS('height', '32px')
      await expect(unselected).toHaveAttribute('data-active', 'false')

      // Neither selected nor unselected workspace rows show the three-dot button on mobile.
      await expect(selected.getByTestId('workspace-row-menu-trigger')).toBeHidden()
      await expect(unselected.getByTestId('workspace-row-menu-trigger')).toBeHidden()

      // On place rows (`~`), the three-dot button hides on mobile while + stays visible in-flow.
      const placeRow = directoryGroupRow(page)
      await expect(placeRow).toBeVisible()
      const placePlus = placeRow.getByRole('button', { name: 'New Tab Here' })
      await expect(placeRow.locator('[data-dropdown-trigger]')).toBeHidden()
      await expect(placePlus).toBeVisible()
      await expect(placePlus).toHaveCSS('width', '24px')
      await expect(placePlus).toHaveCSS('height', '24px')
      const trayPos = await placePlus.evaluate(el => getComputedStyle(el.closest('div')!).position)
      expect(trayPos).toBe('static')

      // Tap-and-hold opens the workspace context menu on mobile without selecting the row.
      await expect(unselected).toBeInViewport()
      const unselectedBox = await stableBox(unselected)
      await touchHold(page, { x: unselectedBox.x + unselectedBox.width / 2, y: unselectedBox.y + unselectedBox.height / 2 }, motion.longPress + 100)
      const renameItem = unselected.getByRole('menuitem', { name: 'Rename', exact: true })
      await expect(renameItem).toBeVisible()
      // Dismiss the touch-opened manual popover by tapping empty drawer space.
      const drawerBox = await stableBox(page.getByTestId('mobile-drawer-left'))
      await touchTap(page, { x: drawerBox.x + 12, y: drawerBox.y + drawerBox.height - 12 })
      await expect(renameItem).toBeHidden()

      // Tapping the unselected row's trailing edge where the desktop kebab sits
      // must select the workspace rather than opening its context menu.
      await touchTap(page, {
        x: unselectedBox.x + unselectedBox.width - 12,
        y: unselectedBox.y + unselectedBox.height / 2,
      })
      await expect(unselected.locator('menu:popover-open')).toHaveCount(0)
      await expect(unselected).toHaveAttribute('data-active', 'true')
      await expect(unselected.getByTestId('workspace-row-menu-trigger')).toBeHidden()
    })

    test('dismisses the mobile sidebar when tapping + on a workspace list place row', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
      const repoDir = createGitRepo(dataDir, 'mobile-plus-dismiss-repo')
      const { workspaceId: branchWsId } = await createWorkspaceWithWorktreeViaAPI(
        hubUrl,
        adminToken,
        workerId,
        'Mobile Branch WS',
        repoDir,
        'feature/mobile-plus-dismiss',
      )

      const workspacesToggle = page.getByRole('button', { name: 'Toggle Workspaces' })
      const drawer = page.getByTestId('mobile-drawer-left')

      // Active workspace with a directory place row (`~`).
      await workspacesToggle.click()
      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
      await expect(drawer).toBeInViewport()

      const activeDirRow = directoryGroupRow(drawer, authenticatedWorkspace.workspaceId)
      const dirPlus = activeDirRow.getByRole('button', { name: 'New Tab Here' })
      await expect(dirPlus).toBeInViewport()
      const dirPlusBox = await stableBox(dirPlus)
      await touchTap(page, { x: dirPlusBox.x + dirPlusBox.width / 2, y: dirPlusBox.y + dirPlusBox.height / 2 })

      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(drawer).not.toBeInViewport()
      await expect(visibleLauncher(page)).toBeVisible()

      // Active workspace with a git branch place row.
      await workspacesToggle.click()
      await expect(drawer).toBeInViewport()
      const branchWsRow = drawer.getByTestId(`workspace-item-${branchWsId}`)
      await expect(branchWsRow).toBeInViewport()
      const branchWsBox = await stableBox(branchWsRow)
      await touchTap(page, { x: branchWsBox.x + branchWsBox.width / 2, y: branchWsBox.y + branchWsBox.height / 2 })
      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(drawer).not.toBeInViewport()

      await workspacesToggle.click()
      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
      await expect(drawer).toBeInViewport()
      const branchRow = branchGroupRow(drawer)
      const branchPlus = branchRow.getByRole('button', { name: 'New Tab Here' })
      await expect(branchPlus).toBeInViewport()
      const branchPlusBox = await stableBox(branchPlus)
      await touchTap(page, { x: branchPlusBox.x + branchPlusBox.width / 2, y: branchPlusBox.y + branchPlusBox.height / 2 })

      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(drawer).not.toBeInViewport()
      await expect(visibleLauncher(page)).toBeVisible()

      // Inactive workspace place row (`~`) switches workspaces, dismisses the drawer, and opens the launcher.
      await workspacesToggle.click()
      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
      await expect(drawer).toBeInViewport()
      const inactiveDirRow = directoryGroupRow(drawer, authenticatedWorkspace.workspaceId)
      const inactiveDirPlus = inactiveDirRow.getByRole('button', { name: 'New Tab Here' })
      await expect(inactiveDirPlus).toBeInViewport()
      const inactiveDirPlusBox = await stableBox(inactiveDirPlus)
      await touchTap(page, { x: inactiveDirPlusBox.x + inactiveDirPlusBox.width / 2, y: inactiveDirPlusBox.y + inactiveDirPlusBox.height / 2 })

      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(drawer).not.toBeInViewport()
      await expect(visibleLauncher(page)).toBeVisible()
      await expect(drawer.getByTestId(`workspace-item-${authenticatedWorkspace.workspaceId}`)).toHaveAttribute('data-active', 'true')

      // Mobile top tab bar `+` while the drawer is open also dismisses the drawer via launcher focusTile.
      await workspacesToggle.click()
      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'true')
      await expect(drawer).toBeInViewport()
      const topBarPlus = page.getByTestId('new-tab-button')
      const topBarPlusBox = await stableBox(topBarPlus)
      await touchTap(page, { x: topBarPlusBox.x + topBarPlusBox.width / 2, y: topBarPlusBox.y + topBarPlusBox.height / 2 })

      await expect(workspacesToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(drawer).not.toBeInViewport()
      await expect(visibleLauncher(page)).toBeVisible()
    })
  })
})
