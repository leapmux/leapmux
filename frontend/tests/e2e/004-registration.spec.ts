import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createEmptyWorkspaceViaUI, openAppAs } from './helpers/ui'

test.describe('Worker Registration', () => {
  // In dev mode, the worker is auto-registered with name "Local".
  // These tests verify the worker appears online in the UI.

  test('should show worker online in new workspace launcher after approval', async ({ page, leapmuxServer }) => {
    // Verifies that the auto-registered worker appears online
    // in the new workspace launcher. The initial onMount fetch should find it.
    await openAppAs(page, leapmuxServer.adminToken)

    // Through the shared helper: the section header's `+` is a MENU now, so
    // "New workspace..." is an item inside it and the accessible name this
    // used to click no longer exists on any button.
    await createEmptyWorkspaceViaUI(page)

    // The initial fetch on mount should find the worker (already online).
    // Verify the worker name appears in the dropdown (dev mode uses "Local")
    await expect(page.getByTestId('worker-select-menu-trigger')).toContainText('Local')
  })

  test('should refresh worker list when clicking refresh button', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // Through the shared helper: the section header's `+` is a MENU now, so
    // "New workspace..." is an item inside it and the accessible name this
    // used to click no longer exists on any button.
    await createEmptyWorkspaceViaUI(page)

    // Wait for initial load to find the worker, then open the worker menu to click Refresh workers.
    const workerTrigger = page.getByTestId('worker-select-menu-trigger')
    await expect(workerTrigger).toContainText('Local')
    await workerTrigger.click()
    await page.getByLabel('Refresh workers').click()

    // Worker should still be shown after refresh
    await expect(workerTrigger).toContainText('Local')
  })

  test('should not spin refresh button when selecting a directory', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // Through the shared helper: the section header's `+` is a MENU now, so
    // "New workspace..." is an item inside it and the accessible name this
    // used to click no longer exists on any button.
    await createEmptyWorkspaceViaUI(page)

    // Wait for initial load to find the worker, then open the folder picker to mount the directory tree.
    await expect(page.getByTestId('worker-select-menu-trigger')).toContainText('Local')
    await page.getByTestId('choose-primary').click()
    await expect(page.getByTestId('tree-root-node')).toBeVisible()

    // Locate the "Refresh directory tree" button's icon
    const refreshBtn = page.getByLabel('Refresh directory tree')
    const refreshIcon = refreshBtn.locator('svg')

    // Click a directory node in the tree (the root node, which is the
    // filesystem root -- the picker no longer roots at the home directory).
    await page.getByTestId('tree-root-node').click()

    // The refresh button's icon should NOT have a spinning animation
    const animation = await refreshIcon.evaluate(
      el => window.getComputedStyle(el).animationName,
    )
    expect(animation).toBe('none')
  })

  test('should show updated worker list when dialog is re-opened', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)

    // Through the shared helper: the section header's `+` is a MENU now, so
    // "New workspace..." is an item inside it and the accessible name this
    // used to click no longer exists on any button.
    await createEmptyWorkspaceViaUI(page)

    // Wait for initial load
    await expect(page.getByTestId('worker-select-menu-trigger')).toContainText('Local')

    // Reopen workspace creation while the first workspace is still empty.
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)

    // Re-open the dialog
    await createEmptyWorkspaceViaUI(page)

    // The re-mount fetch should find the worker
    await expect(page.getByTestId('worker-select-menu-trigger')).toContainText('Local')
  })
})
