import type { Locator, Page } from '@playwright/test'
import type { AgentServer } from './helpers/api'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { agentTabs, loginViaToken, openWorkspace, sidebarLeaves, sidebarSectionHeader, waitForWorkspaceReady } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

/**
 * A page load scrolls the Workspaces section to the current tab. Only a real
 * layout shows it: jsdom gives each row the same empty rectangle.
 */

/** More rows than the section shows at the height of these tests. */
const otherWorkspaceCount = 24

const section = (page: Page) => sidebarSectionHeader(page, 'workspaces_in_progress')
const scrollTop = (page: Page) => section(page).getByTestId('sidebar-section-scroll').evaluate(el => el.scrollTop)

/** Create a list whose last row is the current tab, because a new workspace goes to the end. Return that row. */
async function openLongList(page: Page, server: AgentServer): Promise<Locator> {
  for (let i = 0; i < otherWorkspaceCount; i++)
    await createWorkspaceViaAPI(server.hubUrl, server.adminToken, `Other workspace ${i}`)
  const { workspaceId } = await createWorkspaceWithAgentsViaAPI(server, 'Current tab')
  await loginViaToken(page, server.adminToken)
  await openWorkspace(page, workspaceId)
  await agentTabs(page).first().waitFor()
  const leaf = sidebarLeaves(page, workspaceId)
  await expect(leaf).toHaveAttribute('aria-current', 'true')
  return leaf
}

test.describe('Current tab in the sidebar after a page load', () => {
  test.beforeEach(async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 480 })
  })

  test('scrolls to the current tab once, and then leaves the list to the user', async ({ page, leapmuxServer }) => {
    const leaf = await openLongList(page, leapmuxServer)

    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(leaf).toBeInViewport({ ratio: 0.99 })
    await expect.poll(() => scrollTop(page)).toBeGreaterThan(0)
    // The reveal answers no command, so it takes no focus and highlights no row.
    await expect(leaf).not.toBeFocused()
    await expect(page.locator('[data-located]')).toHaveCount(0)

    await section(page).getByTestId('sidebar-section-scroll').hover()
    await page.mouse.wheel(0, -10_000)
    await expect.poll(() => scrollTop(page)).toBe(0)
    await expect(leaf).not.toBeInViewport()

    // A new row changes the height of the list, and the list keeps its position.
    const added = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Added later')
    await expect(page.getByTestId(`workspace-item-${added}`).first()).toBeAttached()
    expect(await scrollTop(page)).toBe(0)
  })

  test('scrolls when a section that was closed at the load first opens', async ({ page, leapmuxServer }) => {
    const leaf = await openLongList(page, leapmuxServer)
    const header = section(page).getByTestId('section-header-workspaces_in_progress-summary').locator(':scope > span', { hasText: /^Workspaces$/ })
    await header.click()
    await expect(section(page)).toHaveAttribute('data-closed', '')

    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(section(page)).toHaveAttribute('data-closed', '')
    await header.click()
    await expect(leaf).toBeInViewport({ ratio: 0.99 })
  })

  test('shows the current tab when the drawer of a phone opens', async ({ page, leapmuxServer }) => {
    const leaf = await openLongList(page, leapmuxServer)
    await page.setViewportSize({ width: 390, height: 480 })
    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(leaf).not.toBeInViewport()
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await expect(leaf).toBeInViewport({ ratio: 0.99 })
  })
})
