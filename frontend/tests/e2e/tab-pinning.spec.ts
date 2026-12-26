import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { getRecordedToasts } from './helpers/toast'
import {
  loginViaToken,
  openWorkspace,
  PLATFORM_MOD,
  reopenWorkspace,
  sidebarLeafIds,
  sidebarLeaves,
  tabById,
} from './helpers/ui'

interface OpenedTab {
  id: string
  parent_tab_id?: string
}

async function openTabMenu(page: Parameters<typeof tabById>[0], tabId: string) {
  const tab = tabById(page, tabId)
  await expect(tab).toBeVisible()
  await tab.click({ button: 'right' })
  const menu = page.locator('[data-testid="tab-bar-tab-menu"]:popover-open')
  await expect(menu).toBeVisible()
  return menu
}

async function visibleTabIds(page: Parameters<typeof tabById>[0]): Promise<string[]> {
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
    const t3Menu = await openTabMenu(page, t3.id)
    await t3Menu.getByTestId('tab-menu-pin').click()

    // T3 moves to position 1 in both the tab bar and the sidebar Place, shows the
    // pin indicator and divider, and hides the close button.
    await expect.poll(() => visibleTabIds(page)).toEqual(expect.arrayContaining([t3.id, t1.id, t2.id, c1.id, c2.id]))
    await expect.poll(async () => (await visibleTabIds(page))[0]).toBe(t3.id)

    const t3Tab = tabById(page, t3.id)
    await expect(t3Tab).toHaveAttribute('data-pinned', 'true')
    await expect(t3Tab.getByTestId('tab-pin')).toBeVisible()
    await expect(t3Tab.getByTestId('tab-close')).toHaveCount(0)

    const divider = page.locator('[data-testid="tab-pinned-divider"]:visible')
    await expect(divider).toBeVisible()
    expect(await t3Tab.evaluate(el => el.nextElementSibling?.getAttribute('data-testid'))).toBe('tab-pinned-divider')

    await expect.poll(async () => (await sidebarLeafIds(page, workspaceId))[0]).toBe(t3.id)
    const t3Leaf = sidebarLeaves(page, workspaceId).locator(`[data-tab-id="${t3.id}"]`).or(
      sidebarLeaves(page, workspaceId).filter({ hasText: 'T3' }),
    ).first()
    await expect(t3Leaf).toHaveAttribute('data-pinned', 'true')
    await expect(t3Leaf.getByTestId('sidebar-tab-pin')).toBeVisible()
    await expect(t3Leaf.getByTestId('workspace-tab-close')).toHaveCount(0)

    // Verify disabled Close with tooltip reason in T3's context menu, then dismiss
    // the menu and verify $mod+w shows the warning toast without closing T3.
    const t3PinnedMenu = await openTabMenu(page, t3.id)
    const disabledClose = t3PinnedMenu.getByTestId('tab-menu-close')
    await expect(disabledClose).toBeDisabled()
    await disabledClose.locator('..').hover()
    await expect(page.getByRole('tooltip')).toContainText('Unpin this tab before closing it')
    await page.keyboard.press('Escape')
    await expect(t3PinnedMenu).toBeHidden()

    await t3Tab.getByRole('tab').click()
    await expect(t3Tab).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press(`${PLATFORM_MOD}+w`)
    await expect.poll(async () =>
      (await getRecordedToasts(page)).some(
        toast => toast.variant === 'danger' && toast.message.includes('Unpin this tab before closing it.'),
      ),
    ).toBe(true)
    await expect(t3Tab).toBeVisible()

    // Pin child tab C2 under T1 and verify C2 moves ahead of C1 in the sidebar;
    // attempting to close T1 is blocked while its child C2 is pinned.
    const c2Menu = await openTabMenu(page, c2.id)
    await c2Menu.getByTestId('tab-menu-pin').click()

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
    await expect.poll(async () =>
      (await getRecordedToasts(page)).some(
        toast => toast.variant === 'danger' && toast.message.includes('Unpin pinned child tabs before closing this tab.'),
      ),
    ).toBe(true)
    await expect(t1Tab).toBeVisible()
    await expect(tabById(page, c2.id)).toBeVisible()

    // Reload and verify pinned state and ordering persist from the Hub.
    await reopenWorkspace(page, workspaceId)
    await expect(page.locator('[data-testid="tab"]:visible')).toHaveCount(5)
    await expect(tabById(page, t3.id)).toHaveAttribute('data-pinned', 'true')
    await expect(tabById(page, c2.id)).toHaveAttribute('data-pinned', 'true')
    await expect.poll(async () => (await visibleTabIds(page)).slice(0, 2)).toEqual([t3.id, c2.id])
    await expect.poll(async () => sidebarLeafIds(page, workspaceId)).toEqual([t3.id, t1.id, c2.id, c1.id, t2.id])

    // Unpin T3, verify x returns and T3 lands at the start of the unpinned section,
    // then close T3 cleanly.
    const t3UnpinMenu = await openTabMenu(page, t3.id)
    await t3UnpinMenu.getByTestId('tab-menu-unpin').click()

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
})
