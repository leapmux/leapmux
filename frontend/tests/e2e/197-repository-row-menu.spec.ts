import { execSync } from 'node:child_process'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { createTestDirectory } from './helpers/runDirectory'
import {
  branchGroupRow,
  branchMenuItem,
  clickWorkspaceMenuItem,
  loginViaToken,
  openBranchMenu,
  openWorkspace,
  openWorkspaceRowMenu,
  sidebarLeaves,
  visibleOnly,
  workspaceChildren,
  workspaceMenuItem,
} from './helpers/ui'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI } from './helpers/worktree'

/**
 * Repository actions on flattened checkout rows (`tab-tree-branch-group`) and
 * group-collapse actions on the workspace context menu.
 *
 * In the unified flat-place sidebar tree, every git checkout is a Depth-1
 * `CheckoutPlaceRow` carrying both branch mutations and the shared Repository
 * block (`Copy repository URL`, `Copy repository path`, and local-only items
 * hidden in browser sessions). Workspace-wide `Collapse All groups` /
 * `Expand all groups` live on `WorkspaceContextMenu`.
 */

/** A repository with an `origin`, so the menu's URL row has something to copy. */
const ORIGIN_URL = 'https://example.com/acme/repo-row-menu.git'

function createRepoWithOrigin(dataDir: string, name: string): string {
  const repoDir = createGitRepo(dataDir, name)
  execSync(`git remote add origin ${ORIGIN_URL}`, { cwd: repoDir })
  return repoDir
}

test.describe('checkout row repository menu and workspace group collapse', () => {
  test('opens the flattened checkout menu with the repository block from both the kebab and a right-click', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createRepoWithOrigin(dataDir, 'repo-menu-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Repo Menu WS',
      repoDir,
      'repo-menu-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const checkoutRow = branchGroupRow(page, workspaceId)
    await expect(checkoutRow).toBeVisible()
    // Flattened checkout header displays `<shortRepo> / <branch>` with no separate repo header row.
    await expect(checkoutRow).toContainText('repo-menu-branch')
    await expect(workspaceChildren(page, workspaceId).locator('[data-testid="tab-tree-repo-group"]')).toHaveCount(0)

    // ── The kebab ───────────────────────────────────────────────────────────
    await openBranchMenu(checkoutRow, 'Copy Repository Path')

    const menu = checkoutRow.getByTestId('branch-context-menu')
    await expect(menu.getByText('Agents', { exact: true })).toBeVisible()
    await expect(menu.getByText('Terminals', { exact: true })).toBeVisible()
    await expect(menu.getByText('Repository', { exact: true })).toBeVisible()

    await expect(branchMenuItem(checkoutRow, 'Copy Repository URL')).toBeVisible()
    await expect(branchMenuItem(checkoutRow, 'Copy Repository Path')).toBeVisible()

    // Local-only, and no Worker is local in a browser session.
    await expect(branchMenuItem(checkoutRow, 'Reveal in File Manager')).toHaveCount(0)
    await expect(branchMenuItem(checkoutRow, 'Open In…')).toHaveCount(0)

    // Close both levels, so the right-click below opens rather than dismisses.
    const openMenus = page.locator('menu[popover]:visible')
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
    await expect(openMenus).toHaveCount(0)

    // ── The right-click ─────────────────────────────────────────────────────
    const box = (await checkoutRow.boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
    await page.mouse.down({ button: 'right' })
    await page.mouse.up({ button: 'right' })
    await checkoutRow.getByTestId('workspace-checkout-menu').click()

    await expect(branchMenuItem(checkoutRow, 'Copy Repository URL')).toBeVisible()
    await expect(branchMenuItem(checkoutRow, 'Copy Repository Path')).toBeVisible()
  })

  test('folds every place row via Collapse All groups and then disables itself', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createRepoWithOrigin(dataDir, 'repo-collapse-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Repo Collapse WS',
      repoDir,
      'repo-collapse-branch',
    )
    // A workspace with one place has no group to collapse.
    await openAgentViaAPI(leapmuxServer, workspaceId, createTestDirectory('repo-collapse-notes-'))

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const subtree = workspaceChildren(page, workspaceId)
    const leaves = visibleOnly(sidebarLeaves(page, workspaceId))
    // Pending rows have different collapse keys from the resolved places.
    await expect(subtree.getByTestId('tab-tree-branch-group')).toHaveCount(1)
    await expect(subtree.getByTestId('tab-tree-directory-group')).toHaveCount(1)
    await expect(leaves).toHaveCount(2)

    await clickWorkspaceMenuItem(page, workspaceId, 'Collapse All Groups')

    // The checkout place header stays visible while its tabs fold away.
    await expect(subtree.locator('[data-testid="tab-tree-branch-group"]:visible')).toHaveCount(1)
    await expect(subtree.locator('[data-testid="tab-tree-directory-group"]:visible')).toHaveCount(1)
    await expect(leaves).toHaveCount(0)

    await openWorkspaceRowMenu(page, workspaceId, 'Collapse All Groups')
    await expect(workspaceMenuItem(page, workspaceId, 'Collapse All Groups')).toBeDisabled()
    await expect(workspaceMenuItem(page, workspaceId, 'Expand All Groups')).toBeEnabled()
  })
})
