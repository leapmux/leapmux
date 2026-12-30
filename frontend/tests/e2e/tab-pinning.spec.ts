import type { Locator, Page } from '@playwright/test'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { boxCenter, mouseDragOnto, rowPoint } from './helpers/drag'
import { tabIdSelector } from './helpers/tabSelectors'
import { expectToastRecorded } from './helpers/toast'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import {
  branchGroupRow,
  clickBranchMenuItem,
  clickContextMenuItem,
  clickRowMenuItem,
  loginViaToken,
  openWorkspace,
  PLATFORM_MOD,
  reopenWorkspace,
  sidebarLeafIds,
  sidebarLeaves,
  stableBox,
  tabById,
  workspaceChildren,
} from './helpers/ui'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI } from './helpers/worktree'

interface OpenedTab {
  id: string
  parent_tab_id?: string
}

/** An item of the open tab-bar menu. */
function tabMenuItem(page: Page, testId: string): Locator {
  return page.locator('[data-testid="tab-bar-tab-menu"]:popover-open').getByTestId(testId)
}

/** The sidebar row of one tab, below the visible row of its workspace. */
function sidebarLeaf(page: Page, workspaceId: string, tabId: string): Locator {
  return workspaceChildren(page, workspaceId).locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(tabId)}`)
}

async function visibleTabIds(page: Page): Promise<string[]> {
  return page.locator('[data-testid="tab"]:visible').evaluateAll(tabs =>
    tabs.map(tab => tab.getAttribute('data-tab-id') ?? ''),
  )
}

test.describe('Tab Pinning', () => {
  test('pins, protects from close, orders in tab bar and sidebar, persists across reload, and unpins to close', async ({ page, leapmuxServer }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = join(dataDir, 'tab-pinning-dir')
    mkdirSync(dir, { recursive: true })

    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tab Pinning')

    const openTerm = async (title: string, parentId?: string) =>
      await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        workspaceId,
        '--worker',
        workerId,
        '--dir',
        dir,
        '--title',
        title,
        ...(parentId
          ? ['--parent', parentId]
          : []),
      ]) as OpenedTab

    const t1 = await openTerm('T1')
    const t2 = await openTerm('T2')
    const t3 = await openTerm('T3')
    const c1 = await openTerm('C1', t1.id)
    const c2 = await openTerm('C2', t1.id)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await expect(page.locator('[data-testid="tab"]:visible')).toHaveCount(5)
    await expect(sidebarLeaves(page, workspaceId)).toHaveCount(5)

    // Pin T3 via its tab-bar context menu.
    await expect.poll(() => visibleTabIds(page)).toEqual([t1.id, c1.id, c2.id, t2.id, t3.id])
    await clickContextMenuItem(tabById(page, t3.id), tabMenuItem(page, 'tab-menu-pin'))

    // T3 moves to position 1 in both the tab bar and the sidebar Place, shows the
    // pin indicator and divider, and hides the close button.
    await expect.poll(() => visibleTabIds(page)).toEqual([t3.id, t1.id, c1.id, c2.id, t2.id])

    const t3Tab = tabById(page, t3.id)
    await expect(t3Tab).toHaveAttribute('data-pinned', 'true')
    await expect(t3Tab.getByTestId('tab-pin')).toBeVisible()
    await expect(t3Tab.getByTestId('tab-close')).toHaveCount(0)

    const divider = page.locator('[data-testid="tab-pinned-divider"]:visible')
    await expect(divider).toBeVisible()
    expect(await t3Tab.evaluate(el => el.nextElementSibling?.getAttribute('data-testid'))).toBe('tab-pinned-divider')

    await expect.poll(async () => (await sidebarLeafIds(page, workspaceId))[0]).toBe(t3.id)
    const t3Leaf = sidebarLeaf(page, workspaceId, t3.id)
    await expect(t3Leaf).toHaveAttribute('data-pinned', 'true')
    await expect(t3Leaf.getByTestId('sidebar-tab-pin')).toBeVisible()
    await expect(t3Leaf.getByTestId('workspace-tab-close')).toHaveCount(0)

    // Verify disabled Close with tooltip reason in T3's context menu, then dismiss
    // the menu and verify $mod+w shows the warning toast without closing T3.
    await t3Tab.click({ button: 'right' })
    const disabledClose = tabMenuItem(page, 'tab-menu-close')
    await expect(disabledClose).toBeDisabled()
    await disabledClose.locator('..').hover()
    const reason = page.getByRole('tooltip')
    await expect(reason).toContainText('Unpin this tab before closing it')
    // The reason opens beside the menu, so it hides no other item.
    const reasonBox = await stableBox(reason)
    const menuBox = await stableBox(page.locator('[data-testid="tab-bar-tab-menu"]:popover-open'))
    expect(reasonBox.x).toBeGreaterThanOrEqual(menuBox.x + menuBox.width)
    await page.keyboard.press('Escape')
    await expect(disabledClose).toBeHidden()

    await t3Tab.getByRole('tab').click()
    await expect(t3Tab).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press(`${PLATFORM_MOD}+w`)
    await expectToastRecorded(page, 'Unpin this tab before closing it.')
    await expect(t3Tab).toBeVisible()

    // Pin child tab C2 under T1 and verify C2 moves ahead of C1 in the sidebar;
    // attempting to close T1 is blocked while its child C2 is pinned.
    await clickContextMenuItem(tabById(page, c2.id), tabMenuItem(page, 'tab-menu-pin'))

    await expect.poll(async () => {
      const ids = await sidebarLeafIds(page, workspaceId)
      return {
        c2Index: ids.indexOf(c2.id),
        c1Index: ids.indexOf(c1.id),
        t1Index: ids.indexOf(t1.id),
      }
    }).toEqual({
      t1Index: 1,
      c2Index: 2,
      c1Index: 3,
    })

    const t1Tab = tabById(page, t1.id)
    await t1Tab.getByTestId('tab-close').click()
    await expectToastRecorded(page, 'Unpin pinned child tabs before closing this tab.')
    await expect(t1Tab).toBeVisible()
    await expect(tabById(page, c2.id)).toBeVisible()

    // The CLI pins and unpins a tab, and the open page follows. The unpin keeps the
    // place of T2, so only the marker shows it.
    await runCLI(cli, ['tab', 'pin', t2.id])
    await expect(tabById(page, t2.id)).toHaveAttribute('data-pinned', 'true')
    await expect.poll(() => visibleTabIds(page)).toEqual([t3.id, t2.id, c2.id, t1.id, c1.id])
    await runCLI(cli, ['tab', 'unpin', t2.id])
    await expect(tabById(page, t2.id)).not.toHaveAttribute('data-pinned', 'true')
    await expect.poll(() => visibleTabIds(page)).toEqual([t3.id, c2.id, t2.id, t1.id, c1.id])

    // Reload and verify pinned state and ordering persist from the Hub.
    await reopenWorkspace(page, workspaceId)
    await expect(page.locator('[data-testid="tab"]:visible')).toHaveCount(5)
    await expect(tabById(page, t3.id)).toHaveAttribute('data-pinned', 'true')
    await expect(tabById(page, c2.id)).toHaveAttribute('data-pinned', 'true')
    await expect.poll(() => visibleTabIds(page)).toEqual([t3.id, c2.id, t2.id, t1.id, c1.id])
    await expect.poll(() => sidebarLeafIds(page, workspaceId)).toEqual([t3.id, t2.id, t1.id, c2.id, c1.id])

    // Unpin T3, verify x returns and T3 lands at the start of the unpinned section,
    // then close T3 cleanly.
    await clickContextMenuItem(tabById(page, t3.id), tabMenuItem(page, 'tab-menu-unpin'))

    const t3AfterUnpin = tabById(page, t3.id)
    await expect(t3AfterUnpin).not.toHaveAttribute('data-pinned', 'true')
    await expect(t3AfterUnpin.getByTestId('tab-pin')).toHaveCount(0)
    await expect(t3AfterUnpin.getByTestId('tab-close')).toBeVisible()
    await expect.poll(async () => (await visibleTabIds(page)).slice(0, 2)).toEqual([c2.id, t3.id])
    expect(await tabById(page, c2.id).evaluate(el => el.nextElementSibling?.getAttribute('data-testid'))).toBe('tab-pinned-divider')

    await t3AfterUnpin.getByTestId('tab-close').click()
    await expect(tabById(page, t3.id)).toHaveCount(0)
    await expect(page.locator('[data-testid="tab"]:visible')).toHaveCount(4)
  })

  test('keeps the focus and the scroll position when a pin moves the tab', async ({ page, leapmuxServer }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = join(dataDir, 'tab-pinning-focus-dir')
    mkdirSync(dir, { recursive: true })
    const longFile = join(dir, 'long.txt')
    writeFileSync(longFile, Array.from({ length: 1000 }, (_, index) => `line ${index + 1}`).join('\n'))

    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tab Pinning Focus')
    const place = ['--workspace', workspaceId, '--worker', workerId]
    const openTerm = async (title: string) =>
      await runCLI(cli, ['terminal', 'open', ...place, '--dir', dir, '--title', title]) as OpenedTab
    const first = await openTerm('First')
    const second = await openTerm('Second')
    // The pin moves the long file ahead of this one, because the page lists the
    // panes of each tab type separately.
    const otherFile = join(dir, 'other.txt')
    writeFileSync(otherFile, 'other')
    const other = await runCLI(cli, ['file', 'open', otherFile, ...place]) as OpenedTab
    const file = await runCLI(cli, ['file', 'open', longFile, ...place]) as OpenedTab

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await expect.poll(() => visibleTabIds(page)).toEqual([first.id, second.id, other.id, file.id])

    // The keyboard opens the menu on the tab button and gets the focus back there.
    // The pin moves the row that holds both, and the browser drops the focus of a
    // moved element.
    const fileButton = tabById(page, file.id).getByRole('tab')
    await fileButton.click()
    const readLine = page.locator(`#panel-${file.id}`).getByText('line 900', { exact: true })
    await expect(readLine).not.toBeInViewport()
    // One attempt, because the viewer replaces its lines when their colors arrive.
    await expect(async () => {
      await readLine.scrollIntoViewIfNeeded()
      await expect(readLine).toBeInViewport()
    }).toPass()
    await fileButton.focus()
    await fileButton.press('Shift+F10')
    const pinItem = tabMenuItem(page, 'tab-menu-pin')
    await pinItem.focus()
    await pinItem.press('Enter')
    await expect.poll(() => visibleTabIds(page)).toEqual([file.id, first.id, second.id, other.id])
    await expect(fileButton).toBeFocused()
    await expect(readLine).toBeInViewport()

    // The menu of a sidebar row closes completely, although the pin moves the row
    // that holds it.
    const leaf = sidebarLeaf(page, workspaceId, second.id)
    const trigger = leaf.getByTestId('workspace-tab-menu-trigger')
    await clickRowMenuItem(leaf, trigger, leaf.getByTestId('tab-menu-pin'))
    await expect(leaf).toHaveAttribute('data-pinned', 'true')
    await expect.poll(async () => (await sidebarLeafIds(page, workspaceId)).filter(id => id === first.id || id === second.id)).toEqual([second.id, first.id])
    await expect(trigger).toHaveAttribute('aria-expanded', 'false')
  })

  test('refuses a drop across the pin boundary and previews a sibling insertion', async ({ page, leapmuxServer }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = join(dataDir, 'tab-pinning-drag-dir')
    mkdirSync(dir, { recursive: true })

    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tab Pinning Drag')
    const openTerm = async (title: string) =>
      await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', dir, '--title', title]) as OpenedTab
    const pinned = await openTerm('Keep')
    const first = await openTerm('First')
    const last = await openTerm('Last')
    await runCLI(cli, ['tab', 'pin', pinned.id])

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await expect.poll(() => visibleTabIds(page)).toEqual([pinned.id, first.id, last.id])

    const source = sidebarLeaf(page, workspaceId, last.id)
    await expect(source).toHaveAccessibleName('Last')
    const drag = async (id: string, check: () => Promise<void>) => mouseDragOnto(page, {
      from: await boxCenter(source.getByTestId('sidebar-tab-label')),
      to: await rowPoint(sidebarLeaf(page, workspaceId, id), 0.125),
      beforeRelease: check,
    })
    await drag(pinned.id, () => expect(page.getByTestId('sidebar-drag-preview')).toContainText('pin state'))
    expect(await visibleTabIds(page)).toEqual([pinned.id, first.id, last.id])
    await drag(first.id, () => expect(sidebarLeaf(page, workspaceId, first.id)).toHaveAttribute('data-insert', 'before'))
    await expect.poll(() => visibleTabIds(page)).toEqual([pinned.id, last.id, first.id])
  })

  test('keeps the pin marker on a tile that has room for icons only', async ({ page, leapmuxServer }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = join(dataDir, 'tab-pinning-compact-dir')
    mkdirSync(dir, { recursive: true })

    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tab Pinning Compact')
    const openTerm = async (title: string) =>
      await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', dir, '--title', title]) as OpenedTab
    const plain = await openTerm('Plain')
    const pinned = await openTerm('Keep')
    await runCLI(cli, ['tab', 'pin', pinned.id])
    const { root_node_id: rootId } = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
    await runCLI(cli, ['tile', 'make-grid', rootId, '--rows', '1', '--cols', '3'])

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const strip = page.locator(':is([data-tile-size="compact"], [data-tile-size="minimal"], [data-tile-size="micro"])')
    const pinnedTab = strip.locator(tabById(page, pinned.id))
    const plainTab = strip.locator(tabById(page, plain.id))
    await expect(pinnedTab.getByText('Keep')).toBeHidden()
    await page.mouse.move(0, 0)
    await expect(pinnedTab.getByTestId('tab-pin')).toBeVisible()
    await expect(plainTab).toBeVisible()
    await expect(plainTab.getByTestId('tab-close')).toBeHidden()

    // In a strip that is full, the icon, the dot, and the pin still lie side by side,
    // with the same space around the dot as in an unpinned tab.
    await plainTab.getByRole('tab').click()
    await runCLI(cli, ['terminal', 'send', pinned.id, 'printf "\\a"', '--key', 'enter'])
    const dot = pinnedTab.getByTestId('tab-notification')
    await expect(dot).toBeVisible()
    await page.setViewportSize({ width: 1006, height: 800 })
    await expect(page.locator('[data-tile-size="micro"]').locator(tabById(page, pinned.id))).toBeVisible()
    // The 16px box of the icon. The drawing inside it can be smaller.
    const icon = await stableBox(pinnedTab.getByRole('tab').locator('> span').first())
    const dotBox = await stableBox(dot)
    const pin = await stableBox(pinnedTab.getByTestId('tab-pin'))
    expect(dotBox.x - (icon.x + icon.width)).toBeCloseTo(9, 0)
    expect(pin.x - (dotBox.x + dotBox.width)).toBeCloseTo(9, 0)
  })

  test('aligns the alert of the pinned tabs with the force alert in the Delete Worktree dialog', async ({ page, leapmuxServer }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const base = join(dataDir, 'tab-pinning-worktree')
    mkdirSync(base, { recursive: true })
    const repo = createGitRepo(base, 'repo')
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, 'Tab Pinning Worktree', repo, 'pinned-alert')
    writeFileSync(join(worktreeDir, 'notes.md'), 'Not committed yet.\n')
    const { tabs: [agent] } = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as { tabs: OpenedTab[] }
    await runCLI(cli, ['tab', 'pin', agent!.id])

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await expect(tabById(page, agent!.id)).toHaveAttribute('data-pinned', 'true')
    await clickBranchMenuItem(branchGroupRow(page), 'Delete Worktree…')
    const pinnedAlert = page.getByTestId('branch-delete-pinned-alert')
    const forceWarning = page.getByTestId('force-delete-warning')
    await expect(pinnedAlert).toBeVisible()
    await expect(forceWarning).toBeVisible()

    const inset = async (alert: Locator, content: Locator) => {
      const outer = await stableBox(alert)
      const inner = await stableBox(content)
      return { left: inner.x - outer.x, top: inner.y - outer.y }
    }
    expect(await inset(pinnedAlert, pinnedAlert.locator('> div')))
      .toEqual(await inset(forceWarning, forceWarning.getByRole('alert')))
  })

  test.describe('on a phone', () => {
    test.use({ ...COARSE_POINTER_METRICS, viewport: { width: 390, height: 844 } })

    test('keeps the pins and the close buttons of the tab sheet in one column', async ({ page, leapmuxServer }) => {
      const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      const dir = join(dataDir, 'tab-pinning-phone-dir')
      mkdirSync(dir, { recursive: true })
      const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Tab Pinning Phone')
      const openTerm = async (title: string) =>
        await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', dir, '--title', title]) as OpenedTab
      const plain = await openTerm('Plain')
      const pinned = await openTerm('Keep')
      await runCLI(cli, ['tab', 'pin', pinned.id])

      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      await page.getByTestId('tab-chip').tap()
      const row = (id: string) => page.getByTestId('tab-sheet-row').and(page.locator(tabIdSelector(id)))
      const pin = await stableBox(row(pinned.id).getByTestId('tab-pin').locator('svg'))
      const close = await stableBox(row(plain.id).getByTestId('tab-close').locator('svg'))

      expect(pin.x + pin.width / 2).toBeCloseTo(close.x + close.width / 2, 0)
    })
  })
})
