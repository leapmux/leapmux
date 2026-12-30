import type { Page } from '@playwright/test'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { createTestDirectory } from './helpers/runDirectory'
import { agentTabs, branchGroupRow, expectSidebarBadgeAtRight, expectSidebarBadgeOverlay, loginViaToken, openWorkspace, waitForWorkspaceReady, workspaceChildren, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { createGitRepo, git } from './helpers/worktree'

/**
 * Wait until the sidebar shows the git state of the repository of workspace `workspaceId`: its row shows `branch`.
 * That row reads the git state that the diff badge of the row reads, so a check after this wait reads the state of that
 * repository. Each repository has a branch of its own, so a state that leaked shows the other branch.
 */
async function expectCheckoutOf(page: Page, workspaceId: string, branch: string): Promise<void> {
  await expect(branchGroupRow(page, workspaceId), 'the sidebar shows the git state of the workspace').toContainText(branch)
}

test.describe('Diff Stat Isolation', () => {
  test('diff stats do not leak from one workspace to another', async ({ page, leapmuxServer }) => {
    const { adminToken, dataDir } = leapmuxServer

    // Create two separate git repos with different content. The shared helper
    // pins the settings that keep a second writer out of `.git`.
    const repoA = createGitRepo(dataDir, 'repo-a')
    const repoB = createGitRepo(dataDir, 'repo-b')
    git(repoA, ['switch', '-c', 'branch-a'])
    git(repoB, ['switch', '-c', 'branch-b'])

    // Make file changes only in repo-b so it has diff stats.
    // Modify the tracked README.md so git detects unstaged changes
    // (not just untracked files which may not have line counts).
    writeFileSync(join(repoB, 'README.md'), '# Test\n\nModified line 1\nModified line 2\nModified line 3\n')
    writeFileSync(join(repoB, 'new-file.txt'), 'hello\nworld\n')

    // Create two workspaces, each pointing to a different repo. Add a second plain folder
    // in Dirty WS so its checkout keeps a row of its own in the tab tree.
    const { workspaceId: wsA } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Clean WS', { workingDir: repoA })
    const { workspaceId: wsB } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Dirty WS', { workingDir: repoB })
    await openAgentViaAPI(leapmuxServer, wsB, createTestDirectory('diff-stat-other-'))

    await loginViaToken(page, adminToken)

    // Navigate to workspace B first to load its diff stats.
    await openWorkspace(page, wsB)

    // The DiffStatsBadge is rendered inside the workspace-item div.
    const wsAItem = workspaceRow(page, wsA)

    // Wait for workspace B's diff stats badge to appear on the workspace item.
    // The git status refresh is triggered when the active tab context is set.
    // First wait for the agent tab to be visible (confirms restore is done).
    await agentTabs(page).first().waitFor()

    const dirty = workspaceRow(page, wsB)
    const checkout = branchGroupRow(workspaceChildren(page, wsB))
    await expectSidebarBadgeAtRight(dirty, dirty.getByTestId('git-diff-stats'), dirty.locator('[data-tab-count]'))
    const stats = checkout.getByTestId('git-diff-stats')
    await expectSidebarBadgeAtRight(checkout, stats)
    await expectSidebarBadgeOverlay(checkout, stats, checkout.locator('[data-dropdown-trigger]'))
    await expect(checkout.getByRole('button', { name: 'New Tab Here' })).toHaveCSS('opacity', '1')

    // Now switch to workspace A.
    await workspaceRowTitle(page, wsA).click()
    await waitForWorkspaceReady(page)

    // After switching, workspace A should still have no diff stats.
    // Before the fix, workspace B's diff stats would leak into workspace A
    // because the reactive effect applied stale git data during the switch.
    // The stale effect runs during the switch, so it ran once the sidebar
    // shows the git state of repo A itself.
    await expectCheckoutOf(page, wsA, 'branch-a')
    await expect(wsAItem.locator('[data-testid="git-diff-stats"]')).not.toBeVisible()

    // Switch back to workspace B — diff stats should reappear.
    await workspaceRowTitle(page, wsB).click()
    await waitForWorkspaceReady(page)
    await expect(page.locator('[data-testid="git-diff-stats"]').first()).toBeVisible()

    // Switch to workspace A one more time — still no diff stats.
    await workspaceRowTitle(page, wsA).click()
    await waitForWorkspaceReady(page)
    await expectCheckoutOf(page, wsA, 'branch-a')
    await expect(wsAItem.locator('[data-testid="git-diff-stats"]')).not.toBeVisible()
  })
})
