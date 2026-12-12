import { expect } from '@playwright/test'
import { test } from './fixtures'
import { dangerToasts } from './helpers/toast'
import { deleteWorkspaceViaUI, openAppAs, openNewWorkspaceDialog, workspaceRow } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

test.describe('workspace navigation', () => {
  test('activates the first workspace on a fresh app load', async ({ page, emptyWorkspace, leapmuxServer }) => {
    // Do not preselect the workspace. A stored selection would hide a broken initial selection.
    await openAppAs(page, leapmuxServer.adminToken)
    await expect(workspaceRow(page, emptyWorkspace.workspaceId)).toHaveAttribute('data-active', 'true')
  })

  test('opens the workspace dialog from the section header', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await openNewWorkspaceDialog(page)
    await page.keyboard.press('Escape')
    await expect(page.getByRole('heading', { name: 'New workspace' })).toBeHidden()
  })

  for (const { trigger, title } of [
    { trigger: 'new-tab-button', title: 'Agent' },
    { trigger: 'new-terminal-button', title: 'Terminal' },
  ]) {
    test(`opens ${title} from an empty workspace without an error toast`, async ({ page, authenticatedEmptyWorkspace }) => {
      void authenticatedEmptyWorkspace
      await expect(page.getByTestId('tab')).toHaveCount(0)
      await expect(page.getByTestId('tab-launcher')).toBeVisible()
      await expect(page.getByTestId('draft-tab')).toHaveCount(0)
      await page.locator(`[data-testid="${trigger}"]:visible`).click()
      await expect(page.getByTestId('draft-tab')).toBeVisible()
      await expect(page.getByTestId(title === 'Agent'
        ? 'launcher-prompt'
        : 'launch-terminal')).toBeVisible()
      await page.getByRole('button', { name: 'Close local draft' }).click()
      await expect(page.getByTestId('draft-tab')).toHaveCount(0)
      expect(await dangerToasts(page)).toEqual([])
    })
  }

  test('activates the surviving workspace after deleting the active workspace', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    await withTestWorkspace(leapmuxServer, 'survivor', async (second) => {
      const first = workspaceRow(page, authenticatedEmptyWorkspace.workspaceId)
      const survivor = workspaceRow(page, second.workspaceId)
      await expect(first).toHaveAttribute('data-active', 'true')
      await expect(survivor).toBeVisible()
      await deleteWorkspaceViaUI(page, authenticatedEmptyWorkspace.workspaceId)
      await expect(survivor).toHaveAttribute('data-active', 'true')
    })
  })
})
