import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createEmptyWorkspace, openAppAs } from './helpers/ui'

/** Open the folder picker. Its button exists only after the launcher found the folder of the Worker. */
async function openFolderPicker(page: Page): Promise<void> {
  await page.getByRole('button', { name: /^Folder: / }).click()
}

/**
 * The directory picker is rooted at the FILESYSTEM ROOT, not the home
 * directory.
 *
 * The picker used to root at the literal `~`, which the Worker expanded, so
 * nothing outside the home directory could be reached by clicking. These tests
 * cover the two halves of the change: the root is now reachable, and the home
 * directory is still one glance away rather than several clicks down.
 *
 * The CI Worker runs Linux, so the Windows drive selector gets no coverage
 * here. `DriveSelector.test.tsx` and `DirectorySelector.test.tsx` carry it.
 */
test.describe('Directory picker root', () => {
  test('roots the tree at the filesystem root', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await createEmptyWorkspace(page)

    await openFolderPicker(page)
    const rootNode = page.locator('[data-testid="tree-root-node"]:visible')
    await expect(rootNode).toBeVisible()
    await expect(rootNode.locator('[data-testid="tree-row-name"]')).toHaveText('/')
  })

  test('can browse to a directory outside the home directory', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await createEmptyWorkspace(page)

    await openFolderPicker(page)
    await expect(page.locator('[data-testid="tree-root-node"]:visible')).toBeVisible()

    // `/tmp` exists on every POSIX host the suite runs on and is never under
    // `$HOME`, so reaching it by clicking is exactly what the old root made
    // impossible.
    //
    // The label may carry more than one segment. The tree asks for
    // `max_depth: 5`, and the worker merges a directory holding exactly one
    // child into its parent's row, so `/tmp` with a single subdirectory
    // renders as `tmp/<child>`. Match the leading segment, not the whole
    // label.
    const tmpRow = page.locator('[data-testid="tree-row"]:visible')
      .filter({
        has: page.locator('[data-testid="tree-row-name"]', { hasText: /^(private|tmp)(\/|$)/ }),
      })
      .first()
    await expect(tmpRow).toBeVisible()
    await tmpRow.click()

    // Selecting it writes the working directory, which the path box shows as
    // an absolute path -- it is not under home, so it cannot tildify.
    const pathBox = page.getByPlaceholder('Enter path…')
    await expect(pathBox).toHaveValue(/^\/(private|tmp)/)
  })

  test('reveals the home directory without a click when no folder is selected', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await createEmptyWorkspace(page)

    // Clear the auto-suggested homeDir chip so the inline picker opens with no selection.
    await openFolderPicker(page)
    await page.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(page.locator('[data-testid="tree-root-node"]:visible')).toBeVisible()

    // With no selection, the tree walks itself open toward the Worker's home
    // directory. Its own row is visible with zero clicks, and nothing is
    // selected: `revealPath` expands, it never selects.
    //
    // The leading segment only, for the merge reason the test above states: a
    // single-user host renders `/home` as `home/<user>` in one row.
    const homeRow = page.locator('[data-testid="tree-row"]:visible')
      .filter({
        has: page.locator('[data-testid="tree-row-name"]', { hasText: /^(home|Users|root)(\/|$)/ }),
      })
      .first()
    await expect(homeRow).toBeVisible()
    await expect(page.locator('[data-testid="tree-row"][data-active="true"]:visible')).toHaveCount(0)
  })

  test('the home button selects the home directory', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await createEmptyWorkspace(page)

    // Clear the auto-suggested homeDir chip so the picker opens unarmed.
    await openFolderPicker(page)
    await page.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(page.locator('[data-testid="tree-root-node"]:visible')).toBeVisible()
    await expect(page.locator('[data-testid="tree-row"][data-active="true"]:visible')).toHaveCount(0)

    await page.locator('[data-testid="directory-selector-home"]:visible').click()

    // The button SELECTS, unlike the reveal that opened the dialog. The path
    // box tildifies a path under the home directory, and the home directory
    // itself is the shortest such path.
    await expect(page.getByPlaceholder('Enter path…')).toHaveValue(/^(~|\/(home|Users|root)\/)/)
    const homeRow = page.locator('[data-testid="tree-row"][data-active="true"]:visible')
    await expect(homeRow).toHaveCount(1)

    // The button OPENS the directory as well as selecting it. The row states
    // that itself, so this needs no child under the Worker's home directory --
    // which no CI host guarantees.
    await expect(homeRow).toHaveAttribute('aria-expanded', 'true')
  })
})
