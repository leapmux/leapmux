import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { accountStorageKey, KEY_EXPANDED_WORKSPACES, KEY_SIDEBAR, PREFIX_TAB_TREE, storageAccountFor } from '../../src/lib/browserStorage'
import { contrast, cssColor4ToSrgb } from '../../src/styles/colorMath'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, dragSidebarLeafTo, mouseDragOnto } from './helpers/drag'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { settleTransitions } from './helpers/frames'
import { selectedAgentTab } from './helpers/nativeScenario'
import { createTestDirectory } from './helpers/runDirectory'
import { readEntry, webStorageKeys } from './helpers/storage'
import { tabIdSelector } from './helpers/tabSelectors'
import { activeWorkspaceId, agentTabs, closeDraftTab, collapseWorkspaceRow, expandWorkspaceRow, expectAgentTabCount, loginViaToken, openAgentLauncher, openWorkspace, sidebarLeaves, waitForLayoutSave, waitForWorkspaceReady, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { maxVisibleCountDuring } from './helpers/visibleCountRecorder'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

async function dragFirstAgentTabOnto(page: Page, workspaceId: string): Promise<void> {
  const sourceId = await activeWorkspaceId(page)
  await expandWorkspaceRow(page, sourceId)
  const id = await agentTabs(page).first().getAttribute('data-tab-id')
  if (!id)
    throw new Error('The source agent has no tab ID.')
  const source = sidebarLeaves(page, sourceId).and(page.locator(tabIdSelector(id)))
  await expect(source).toHaveAccessibleName(/^Agent /)
  await expect(source).toBeInViewport()
  await settleTransitions(workspaceChildren(page, sourceId))
  await dragSidebarLeafTo(source, workspaceRow(page, workspaceId))
}

test.describe('Multi-Workspace', () => {
  test('workspace switch preserves tabs in sidebar', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Multi WS Alpha')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Multi WS Beta')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)

    // WS Alpha should be active with an agent tab visible
    await agentTabs(page).first().waitFor()
    await expectAgentTabCount(page, 1)

    // Switch to WS Beta
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()
    await expectAgentTabCount(page, 1)

    // Switch back to WS Alpha — tabs should still be there
    await workspaceRowTitle(page, ws1).click()
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()
    await expectAgentTabCount(page, 1)
  })

  test('expand non-active workspace shows tab tree', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'TreeView Active')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'TreeView Inactive')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // ws2 should be visible in the sidebar. Collapse it first: the cold start
    // of `openWorkspace` can expand it, and the test then proves nothing.
    await expect(workspaceRow(page, ws2)).toBeVisible()
    await collapseWorkspaceRow(page, ws2)

    // Expand ws2 while ws1 stays active. The projection already holds the
    // tabs of every workspace, so the expansion only shows them.
    await expandWorkspaceRow(page, ws2)

    // ws2's tab tree should appear beside the active ws1's. Counted per
    // workspace, so a workspace that another test left behind cannot change it.
    await expect(sidebarLeaves(page, ws1)).toHaveCount(1)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(1)
    await expect(sidebarLeaves(page, ws2)).toBeVisible()
    await expect(sidebarLeaves(page, ws2)).toHaveAttribute('data-active', 'false')
    await expect(sidebarLeaves(page, ws1)).toHaveAttribute('aria-current', 'true')
    await sidebarLeaves(page, ws2).click()
    await expect(sidebarLeaves(page, ws2)).toHaveAttribute('aria-current', 'true')
    await expect(sidebarLeaves(page, ws1)).toHaveAttribute('data-active', 'false')
    await expect(workspaceRow(page, ws2).getByTestId('workspace-current')).toBeHidden()
    await collapseWorkspaceRow(page, ws2)
    await expect(workspaceRow(page, ws2).getByTestId('workspace-current')).toBeVisible()
    await expandWorkspaceRow(page, ws2)
    await expect(sidebarLeaves(page, ws2)).toHaveAttribute('aria-current', 'true')
  })

  test('keeps the empty workspace current while keyboard focus moves through another tree', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    const empty = workspaceRow(page, authenticatedEmptyWorkspace.workspaceId)
    await page.getByRole('button', { name: 'Locate Active Workspace', exact: true }).click()
    await expect(empty.locator('[data-drag-row-body]')).toBeFocused()
    const located = await empty.evaluate((el) => {
      const style = getComputedStyle(el)
      return {
        fill: style.backgroundColor,
        selected: style.getPropertyValue('--sidebar-selected').trim(),
      }
    })
    expect(contrast(located.selected, cssColor4ToSrgb(located.fill) ?? located.fill)).toBeGreaterThan(1)
    // The tree shows a level for the folders only when the workspace has two of them. The home folder of the
    // Worker (`~`) comes last, so the first folder of the tree holds the first agent, which becomes the current tab.
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Other workspace', {
      agentTitles: ['Review changes'],
      workingDir: createTestDirectory('first-folder-'),
    })
    await openAgentViaAPI(leapmuxServer, workspaceId)
    const other = workspaceRow(page, workspaceId)
    const title = other.getByRole('button', { name: 'Other workspace', exact: true })
    const group = workspaceChildren(page, workspaceId).getByRole('button', { name: 'Toggle Group' }).first()
    const tab = sidebarLeaves(page, workspaceId).first()
    await expect(empty.getByTestId('workspace-current')).toBeVisible()
    await expect(other).toHaveAttribute('data-expanded', 'false')
    await title.press('ArrowRight')
    await expect(tab).toHaveAccessibleName('Review changes')
    await expect(title).toBeFocused()
    await page.keyboard.press('ArrowRight')
    await expect(group).toBeFocused()
    await page.keyboard.press('ArrowRight')
    await expect(tab).toBeFocused()
    await expect(tab).not.toHaveAttribute('aria-current')
    await expect(empty.getByTestId('workspace-current')).toBeVisible()

    await page.keyboard.press('ArrowLeft')
    await expect(group).toBeFocused()
    await page.keyboard.press('ArrowLeft')
    await expect(group).toHaveAttribute('aria-expanded', 'false')
    await page.keyboard.press('ArrowLeft')
    await expect(title).toBeFocused()
    await expect(other).toHaveAttribute('data-active', 'false')
    await page.keyboard.press('Enter')
    await expect(empty.getByTestId('workspace-current')).toHaveCount(0)
    await expect(other.getByTestId('workspace-current')).toBeVisible()
    await expect(group).toHaveAccessibleDescription('Contains the current tab')
    await group.press('ArrowRight')
    await expect(tab).toHaveAttribute('aria-current', 'true')
    await expect(other.getByTestId('workspace-current')).toBeHidden()
  })

  test('reveals the selected tab in an overflowing tab bar even on repeat activation', async ({ page, leapmuxServer }) => {
    const agentTitles = Array.from({ length: 8 }, (_, i) => `Workspace navigation target ${i}`)
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Scroll tabs', { agentTitles })
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await expectAgentTabCount(page, agentTitles.length)
    // A tab gets wider when its title arrives, and that moves the last one out of view again.
    await expect(agentTabs(page)).toContainText(agentTitles)
    const strip = page.locator('[data-testid="tab-list"]:visible').first()
    async function visibleLeafFor(tab: Locator) {
      const tabId = await tab.getAttribute('data-tab-id')
      if (!tabId)
        throw new Error('The agent tab has no data-tab-id attribute.')
      return sidebarLeaves(page, workspaceId).and(page.locator(`${tabIdSelector(tabId)}:visible`))
    }
    const last = agentTabs(page).last()
    const leaf = await visibleLeafFor(last)
    for (let i = 0; i < 2; i++) {
      await strip.evaluate(el => el.scrollLeft = 0)
      await expect(last).not.toBeInViewport()
      await leaf.click()
      await expect(last).toHaveAttribute('data-selected', 'true')
      await expect(last).toBeInViewport({ ratio: 0.99 })
    }
    await collapseWorkspaceRow(page, workspaceId)
    await strip.evaluate(el => el.scrollLeft = 0)
    const locate = page.locator('[data-testid="workspace-locate"]:visible')
    await locate.click()
    await expect(leaf).toBeFocused()
    await expect(last).toBeInViewport({ ratio: 0.99 })
    await expect(leaf).toHaveAttribute('aria-current', 'true')
    await expect(leaf).toBeInViewport({ ratio: 0.99 })
    await page.keyboard.press('Alt+1')
    const first = agentTabs(page).first()
    await expect(first).toHaveAttribute('data-selected', 'true')
    await expect(first).toBeInViewport({ ratio: 0.99 })
    await collapseWorkspaceRow(page, workspaceId)
    // Right-click a visible neighbor. Scrolling a tab under an open
    // pointer menu dismisses that menu.
    const neighbor = agentTabs(page).nth(1)
    const inactive = await visibleLeafFor(neighbor)
    await expect(neighbor).toBeInViewport({ ratio: 0.99 })
    await neighbor.click({ button: 'right' })
    await page.locator('[data-testid="tab-bar-tab-menu"]:popover-open').getByTestId('tab-menu-locate').click()
    await expect(inactive).toBeFocused()
    await expect(inactive).toHaveAttribute('data-located', 'true')
    await expect(inactive).not.toHaveAttribute('aria-current')
    await expect(first).toHaveAttribute('data-selected', 'true')
  })

  test('increases row contrast on hover while preserving the current tab', async ({ page, authenticatedWorkspace }) => {
    const { workspaceId } = authenticatedWorkspace
    const current = sidebarLeaves(page, workspaceId).first()
    await expect(current).toHaveAttribute('data-active', 'true')
    const header = workspaceRow(page, workspaceId)
    // The tab stands below a pending group until the Worker states its folder. Then the group joins the
    // row of the workspace, and the tab moves away from the pointer.
    await expect(header).toHaveAttribute('data-place-kind', /./)
    const fill = (row: Locator) => row.evaluate(el => getComputedStyle(el).backgroundColor)
    const surface = await header.evaluate(el => getComputedStyle(el).getPropertyValue('--card').trim())
    await header.hover()
    const selected = contrast(surface, await fill(current))
    const hover = contrast(surface, await fill(header))
    await current.hover()
    expect(contrast(surface, await fill(current))).toBeGreaterThan(selected)
    expect(hover).toBeGreaterThan(1)
    expect(hover).toBeLessThan(selected)
    await expect(current).toHaveAttribute('aria-current', 'true')
  })

  test('marks the workspace while the focused tile displays a draft', async ({ page, authenticatedWorkspace }) => {
    const { workspaceId } = authenticatedWorkspace
    const current = sidebarLeaves(page, workspaceId).first()
    const check = workspaceRow(page, workspaceId).getByTestId('workspace-current')
    await expect(current).toHaveAttribute('aria-current', 'true')
    await openAgentLauncher(page)
    await expect(current).toHaveAttribute('data-active', 'false')
    await expect(check).toBeVisible()
    await page.getByRole('button', { name: 'Locate Active Workspace', exact: true }).click()
    await expect(workspaceRow(page, workspaceId).locator('[data-drag-row-body]')).toBeFocused()
    await expect(current).toHaveAttribute('data-active', 'false')
    await closeDraftTab(page)
    await expect(current).toHaveAttribute('aria-current', 'true')
    await expect(check).toBeHidden()
  })

  test('moves a tab to the workspace under the pointer when the setup banner appears during a drag', setupFixtureRequired, async ({ page, leapmuxServer }) => {
    // A second agent in ws1, so the source keeps a tab.
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Drag Source WS', { agentCount: 2 })
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Drag Target WS')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)

    // ws1 should have 2 agent tabs
    await expectAgentTabCount(page, 2)

    // Control when the banner takes space without relying on the speed of the Worker check.
    const banner = page.locator('aside[aria-label="Developer tools invitation"]')
    await expect(banner).toBeVisible()
    await banner.evaluate((el) => {
      el.style.display = 'none'
    })
    const target = workspaceRow(page, ws2)
    const source = sidebarLeaves(page, ws1).first()
    await expect(source).toHaveAccessibleName(/^Agent /)
    const from = await boxCenter(source.getByTestId('sidebar-tab-label'))
    await Promise.all([
      waitForLayoutSave(page),
      mouseDragOnto(page, {
        from,
        to: target,
        whileLifted: async () => {
          await banner.evaluate(el => el.style.removeProperty('display'))
          await expect(banner).toBeVisible()
        },
        beforeRelease: () => expect(target).toHaveClass(/itemDropTarget/),
      }),
    ])

    // ws1 should now have 1 agent tab
    await expectAgentTabCount(page, 1)

    // Switch to ws2 and verify the moved tab is there
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)
    await expectAgentTabCount(page, 2)
  })

  test('moves a sidebar tab only when dropped on a workspace row', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Active WS')
    // ws2 has 2 agents so it keeps one
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Sidebar WS', { agentCount: 2 })

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // Expand ws2 in the sidebar
    await expandWorkspaceRow(page, ws2)

    // Wait for ws2's tab tree leaves to appear: ws1 has 1 leaf and ws2 has 2.
    await expect(sidebarLeaves(page, ws1)).toHaveCount(1)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(2)

    // ws1 starts with 1 agent tab in the tabbar
    await expectAgentTabCount(page, 1)

    // Set up layout save listener
    const saved = waitForLayoutSave(page)

    // Only the workspace row can accept this transfer. Check the bar first.
    // Hydration moves a pending leaf to its directory and replaces its drag registration.
    const source = sidebarLeaves(page, ws2).first()
    await expect(source).toHaveAccessibleName(/^Agent /)
    await dragSidebarLeafTo(source, agentTabs(page).first())
    await expectAgentTabCount(page, 1)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(2)
    await dragSidebarLeafTo(source, workspaceRow(page, ws1))

    // ws1 should now have 2 agent tabs (the original + the moved one)
    await expectAgentTabCount(page, 2)

    // Wait for persistence
    await saved
  })

  test('expanded workspace state persists after reload', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Expand Persist A')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Expand Persist B')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // Read the expanded bit off the row rather than counting leaves:
    // collapsing only sets `visibility: hidden` on the children wrapper, so
    // the leaves stay in the DOM and a count reads the same either way.
    const ws2Row = workspaceRow(page, ws2)
    const ws2Leaf = sidebarLeaves(page, ws2)

    // Drive ws2 to collapsed instead of assuming it: the cold start of
    // `openWorkspace` can expand it. The expansion is then a real chevron click.
    await collapseWorkspaceRow(page, ws2)
    await expandWorkspaceRow(page, ws2)
    await expect(ws2Leaf).toBeVisible()

    // Reload the page
    await page.reload()
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()

    // ws2 should still be expanded after reload, and its tabs re-fetched --
    // the expanded bit alone would survive with an empty subtree.
    await expect(ws2Row).toHaveAttribute('data-expanded', 'true')
    await expect(ws2Leaf).toBeVisible()
  })

  test('non-active workspace expansion, tab-tree collapse, and sidebar sections persist in IndexedDB across reload and a fresh tab', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Persist Active')
    // The tree shows a level for the folders only when the workspace has two of them.
    await openAgentViaAPI(leapmuxServer, ws1, createTestDirectory('second-folder-'))
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Persist NonActive')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // Ensure non-active ws2 is expanded while ws1 stays active.
    await collapseWorkspaceRow(page, ws2)
    await expandWorkspaceRow(page, ws2)
    await expect(sidebarLeaves(page, ws2)).toBeVisible()

    // The temporary group before Worker hydration has a different storage key.
    const groupToggle = (target: Page) => workspaceChildren(target, ws1)
      .locator('[data-place]:not([data-testid="tab-tree-pending-group"]) button[aria-label="Toggle Group"]:visible')
      .first()
    const ws1GroupToggle = groupToggle(page)
    await expect(ws1GroupToggle).toHaveAttribute('aria-expanded', 'true')
    const place = await ws1GroupToggle.evaluate(el => el.closest<HTMLElement>('[data-place]')!.dataset.place!)
    await ws1GroupToggle.click()
    await expect(ws1GroupToggle).toHaveAttribute('aria-expanded', 'false')

    // Open the Archived section (closed by default) to prove DesktopLayout
    // persists sidebar section state under account-scoped KEY_SIDEBAR.
    const archivedSection = page.locator('[data-testid="section-header-workspaces_archived"]:visible').first()
    const archivedHandleTestId = await archivedSection.locator('[data-testid^="section-drag-handle-"]').getAttribute('data-testid')
    const archivedSectionId = archivedHandleTestId?.replace(/^section-drag-handle-/, '') ?? ''
    expect(archivedSectionId).toBeTruthy()
    await expect(archivedSection).toHaveAttribute('data-closed', '')
    await archivedSection.locator('[data-testid="section-header-workspaces_archived-summary"]').click()
    await expect(archivedSection).not.toHaveAttribute('data-closed')

    // Confirm all three keys committed under account-scoped IndexedDB keys
    // and none were written to sessionStorage or localStorage.
    const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
    const expandedKey = accountStorageKey(account, KEY_EXPANDED_WORKSPACES)
    const tabTreeKey = accountStorageKey(account, `${PREFIX_TAB_TREE}${ws1}`)
    const sidebarKey = accountStorageKey(account, KEY_SIDEBAR)
    await expect.poll(async () => {
      const [expandedRow, tabTreeRow, sidebarRow] = await Promise.all([
        readEntry(page, expandedKey),
        readEntry(page, tabTreeKey),
        readEntry(page, sidebarKey),
      ])
      const expandedIds = Array.isArray(expandedRow?.v)
        ? expandedRow.v
        : []
      const tabTreeMap = (tabTreeRow?.v && typeof tabTreeRow.v === 'object')
        ? tabTreeRow.v as Record<string, unknown>
        : {}
      const sidebarState = (sidebarRow?.v && typeof sidebarRow.v === 'object')
        ? sidebarRow.v as { leftOpenSections?: Record<string, boolean> }
        : {}
      return expandedIds.includes(ws1)
        && expandedIds.includes(ws2)
        && tabTreeMap[place] === true
        && sidebarState.leftOpenSections?.[archivedSectionId] === true
    }, 'IndexedDB keys must commit before reloading').toBe(true)

    const sessionKeys = await webStorageKeys(page, 'session')
    expect(sessionKeys).not.toContain(expandedKey)
    expect(sessionKeys).not.toContain(tabTreeKey)
    expect(sessionKeys).not.toContain(sidebarKey)

    const expectRestoredSidebarState = async (target: Page) => {
      await waitForWorkspaceReady(target)
      await agentTabs(target).first().waitFor()

      await expect(workspaceRow(target, ws1)).toHaveAttribute('data-active', 'true')
      await expect(workspaceRow(target, ws2)).toHaveAttribute('data-active', 'false')
      await expect(workspaceRow(target, ws2)).toHaveAttribute('data-expanded', 'true')
      await expect(sidebarLeaves(target, ws2)).toBeVisible()
      await expect(groupToggle(target)).toHaveAttribute('aria-expanded', 'false')
      await expect(target.locator('[data-testid="section-header-workspaces_archived"]:visible').first()).not.toHaveAttribute('data-closed')
    }

    // 1. Reload the same tab: non-active ws2 must stay expanded, ws1's group
    //    must stay collapsed, and Archived must stay open.
    await page.reload()
    await expectRestoredSidebarState(page)

    // 2. Open a fresh browser tab (empty sessionStorage, shared IndexedDB):
    //    all persisted tree/section states must restore there as well.
    const second = await page.context().newPage()
    try {
      await second.goto('/')
      await expectRestoredSidebarState(second)

      // 3. Cross-tab sync: collapsing ws2 in tab 1 updates tab 2 without a reload.
      await collapseWorkspaceRow(page, ws2)
      await expect(workspaceRow(second, ws2)).toHaveAttribute('data-expanded', 'false')
    }
    finally {
      await second.close()
    }
  })

  test('clicking non-active workspace tab switches workspace', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Click Tab Active')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Click Tab Inactive')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // Expand ws2 in the sidebar
    await expandWorkspaceRow(page, ws2)
    await expect(sidebarLeaves(page, ws1)).toHaveCount(1)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(1)

    // Click ws2's tab leaf in the sidebar — should switch to ws2. The click is
    // dispatched on the leaf, because the workspace row above it covers it.
    await sidebarLeaves(page, ws2).first().dispatchEvent('click')

    // Should switch to ws2 -- verify the sidebar row went active and its agent tab is visible
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()
    await expect(workspaceRow(page, ws2))
      .toHaveAttribute('data-active', 'true')
    await expectAgentTabCount(page, 1)
  })

  test('clicking moved tab in target workspace activates it', async ({ page, leapmuxServer }) => {
    // Two agents in ws1, so the source keeps a tab.
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Move Click Source', { agentCount: 2 })
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Move Click Target')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await expectAgentTabCount(page, 2)

    // Set up layout save listener
    const saved = waitForLayoutSave(page)

    // Drag the first agent tab from the sidebar of ws1 to ws2 in the sidebar
    await dragFirstAgentTabOnto(page, ws2)
    await expectAgentTabCount(page, 1)
    await saved

    // Expand ws2's tab tree in the sidebar
    await expandWorkspaceRow(page, ws2)

    // ws2 should now have 2 leaves (original + moved tab); ws1 has 1 leaf
    await expect(sidebarLeaves(page, ws1)).toHaveCount(1)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(2)

    // Click the moved tab in ws2's sidebar tree
    await sidebarLeaves(page, ws2).first().dispatchEvent('click')

    // Should switch to ws2 and show the moved tab as active
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()
    await expect(workspaceRow(page, ws2))
      .toHaveAttribute('data-active', 'true')
    await expectAgentTabCount(page, 2)
  })

  test('clicking moved tab in sidebar shows all target workspace tabs', async ({ page, leapmuxServer }) => {
    // ws1 has 1 tab (tab 1), ws2 has 1 tab (tab 2)
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Move Click Src')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Move Click Tgt')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // ws1 has 1 agent tab
    await expectAgentTabCount(page, 1)

    // Drag tab 1 from the sidebar of ws1 to ws2 in the sidebar.
    // Do NOT wait for layout save — test the race condition where the
    // user clicks the moved tab before persistence completes.
    await dragFirstAgentTabOnto(page, ws2)

    // ws1 should now have 0 agent tabs
    await expectAgentTabCount(page, 0)

    // Expand ws2's tab tree — should show 2 leaves (tab 1 moved + tab 2 existing)
    await expandWorkspaceRow(page, ws2)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(2)

    // Click the first leaf in ws2's sidebar tree immediately.
    await sidebarLeaves(page, ws2).first().dispatchEvent('click')

    // Should switch to ws2 and show BOTH tabs in the tabbar
    await waitForWorkspaceReady(page)
    await agentTabs(page).first().waitFor()
    await expect(workspaceRow(page, ws2))
      .toHaveAttribute('data-active', 'true')
    await expectAgentTabCount(page, 2)
  })

  test('moved tab does not flash in source workspace after reload', async ({ page, leapmuxServer }) => {
    // Two agents in ws1, so ws1 keeps a tab.
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Flash Source', { agentCount: 2 })
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Flash Target')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await expectAgentTabCount(page, 2)

    // Drag first agent tab to ws2
    const saved = waitForLayoutSave(page)
    await dragFirstAgentTabOnto(page, ws2)
    await expectAgentTabCount(page, 1)
    await saved

    // Reload and verify ws1 has exactly 1 tab tree leaf (no stale flash).
    // ws1 (active, auto-expanded) should have exactly 1 leaf — the remaining tab.
    // If the stale agent flash bug is present, we'd briefly see 2 leaves, so the
    // recorder counts the visible leaves of ws1 at every DOM change of the
    // reload, not only once it settles.
    const leaves = { container: `[data-testid="workspace-children-${cssAttributeValue(ws1)}"]`, item: '[data-testid="tab-tree-leaf"]' }
    const mostLeavesShown = await maxVisibleCountDuring(page, leaves, async () => {
      await page.reload()
      await waitForWorkspaceReady(page)
      await agentTabs(page).first().waitFor()
      // Count leaves within ws1's children wrapper specifically
      await expect(sidebarLeaves(page, ws1)).toHaveCount(1)
      // Also verify the tab bar shows exactly 1 tab
      await expectAgentTabCount(page, 1)
    })
    expect(mostLeavesShown, 'ws1 never showed the moved tab while the page loaded').toBe(1)
  })

  test('move tab back to original workspace preserves tab bar', async ({ page, leapmuxServer }) => {
    // Two agents in ws1, so ws1 keeps a tab.
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'MoveBack WS1', { agentCount: 2 })
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'MoveBack WS2')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await expectAgentTabCount(page, 2)

    // Drag ws1's first tab to ws2
    const saved1 = waitForLayoutSave(page)
    await dragFirstAgentTabOnto(page, ws2)
    await expectAgentTabCount(page, 1)
    await saved1

    // Switch to ws2 — should have 2 agent tabs (its own + the moved one)
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)
    await expectAgentTabCount(page, 2)

    // Now drag one tab back to ws1
    const saved2 = waitForLayoutSave(page)
    await dragFirstAgentTabOnto(page, ws1)
    await expectAgentTabCount(page, 1)
    await saved2

    // Switch to ws1 — should have 2 agent tabs in the tab bar (not empty)
    await workspaceRowTitle(page, ws1).click()
    await waitForWorkspaceReady(page)
    await expectAgentTabCount(page, 2)
  })

  test('clicking specific tab in non-active workspace activates that tab', async ({ page, leapmuxServer }) => {
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Specific Tab WS1')
    // Create 2 agents in ws2 so we can distinguish which tab is active.
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Specific Tab WS2', { agentCount: 2 })

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await agentTabs(page).first().waitFor()

    // Expand ws2 in the sidebar
    await expandWorkspaceRow(page, ws2)

    // Wait for ws2's tab tree leaves to appear (2 agents)
    await expect(sidebarLeaves(page, ws2)).toHaveCount(2)

    // Get the tab ID of the SECOND leaf and click it
    const secondLeaf = sidebarLeaves(page, ws2).nth(1)
    const secondLeafTabId = await secondLeaf.getAttribute('data-tab-id')
    expect(secondLeafTabId).toBeTruthy()
    await secondLeaf.dispatchEvent('click')

    // Should switch to ws2
    await waitForWorkspaceReady(page)
    await expect(workspaceRow(page, ws2))
      .toHaveAttribute('data-active', 'true')

    // The clicked tab should be the active (aria-selected) tab in the tab bar
    await expect(selectedAgentTab(page)).toHaveAttribute('data-tab-id', secondLeafTabId!)
  })

  test('cross-workspace move persists after reload', async ({ page, leapmuxServer }) => {
    // Two agents in ws1, so the source keeps a tab.
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Persist Source', { agentCount: 2 })
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Persist Target')

    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, ws1)
    await expectAgentTabCount(page, 2)

    // Set up layout save listener
    const saved = waitForLayoutSave(page)

    // Drag first agent tab to ws2
    await dragFirstAgentTabOnto(page, ws2)
    await expectAgentTabCount(page, 1)
    await saved

    // Reload and verify ws1 still has 1 tab
    await page.reload()
    await waitForWorkspaceReady(page)
    await expectAgentTabCount(page, 1)

    // Navigate to ws2 and verify it has 2 tabs
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)
    await expectAgentTabCount(page, 2)
  })
})
