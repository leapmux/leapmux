import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { tabById, treeRow } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

test.describe('Files sidebar redesign', () => {
  test('supports 3-tab counts, conditional Staged/Unstaged sub-filter, cross-tab search including bracketed filenames, and persisted Tree/List toggle', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace

    const repo = createGitRepo(dataDir, 'files-redesign')
    commitFile(repo, 'src/base.ts', 'export const base = 1\n', 'Initial base')
    commitFile(repo, 'routes/[id].tsx', 'export default function Route() { return null }\n', 'Add bracketed route')
    git(repo, ['checkout', '-b', 'feature/sidebar'])
    commitFile(repo, 'src/branch-only.ts', 'export const branchOnly = true\n', 'Branch commit')

    // Create both staged and unstaged changes.
    mkdirSync(join(repo, 'src'), { recursive: true })
    writeFileSync(join(repo, 'src/alpha-staged.ts'), 'export const staged = 1\n')
    git(repo, ['add', 'src/alpha-staged.ts'])
    writeFileSync(join(repo, 'src/beta-unstaged.ts'), 'export const unstaged = 2\n')

    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    await tabById(page, agentId).click()

    // 1. Verify 3 tabs (All, Branch, Changes) with live counts on Branch and Changes.
    const allTab = page.getByTestId('files-filter-all')
    const branchTab = page.getByTestId('files-filter-branch')
    const changesTab = page.getByTestId('files-filter-changes')
    await expect(allTab).toBeVisible()
    await expect(branchTab).toContainText('3')
    await expect(changesTab).toContainText('2')

    // 2. Changes tab shows conditional All / Staged / Unstaged pills when staged files exist, and defaults to Tree View.
    await changesTab.click()
    const subFilter = page.getByTestId('files-changes-subfilter')
    const viewMode = page.getByRole('radiogroup', { name: 'View Mode' })
    const treeViewRadio = viewMode.getByRole('radio', { name: 'Tree View' })
    const flatListRadio = viewMode.getByRole('radio', { name: 'Flat List' })
    await expect(subFilter).toBeVisible()
    await expect(treeViewRadio).toHaveAttribute('aria-checked', 'true')

    // Filter to Staged only, then Unstaged only, then back to All.
    await subFilter.getByRole('radio', { name: /^Staged/ }).click()
    await flatListRadio.click()
    const flatList = page.getByTestId('files-flat-list')
    await expect(flatList).toContainText('alpha-staged.ts')
    await expect(flatList).not.toContainText('beta-unstaged.ts')

    await subFilter.getByRole('radio', { name: /^Unstaged/ }).click()
    await expect(flatList).toContainText('beta-unstaged.ts')
    await expect(flatList).not.toContainText('alpha-staged.ts')

    await subFilter.getByRole('radio', { name: /^All/ }).click()
    await expect(flatList).toContainText('alpha-staged.ts')
    await expect(flatList).toContainText('beta-unstaged.ts')

    // 3. Tree/List toggle is unified across Changes and Branch and persists across reload.
    await branchTab.click()
    await expect(flatListRadio).toHaveAttribute('aria-checked', 'true')
    await expect(flatList).toContainText('branch-only.ts')

    await page.reload()
    await expect(page.getByTestId('files-filter-changes')).toBeVisible()
    await page.getByTestId('files-filter-branch').click()
    await expect(flatListRadio).toHaveAttribute('aria-checked', 'true')

    // Switch back to Tree View and verify parity on Changes.
    await treeViewRadio.click()
    await expect(treeViewRadio).toHaveAttribute('aria-checked', 'true')
    await page.getByTestId('files-filter-changes').click()
    await expect(treeViewRadio).toHaveAttribute('aria-checked', 'true')

    // 4. Inline search works across All (including nested unexpanded bracketed filename [id].tsx), Branch, and Changes.
    const searchInput = page.getByTestId('files-search-input')
    await page.getByTestId('files-filter-all').click()
    await searchInput.fill('[id]')
    await expect(page.getByTestId('files-flat-list')).toContainText('routes/[id].tsx')
    await searchInput.fill('')

    await page.getByTestId('files-filter-branch').click()
    await searchInput.fill('branch-only')
    await expect(treeRow(page, 'branch-only.ts')).toBeVisible()
    await expect(treeRow(page, 'alpha-staged.ts')).toHaveCount(0)
    await searchInput.press('Escape')
    await expect(searchInput).toHaveValue('')

    await page.getByTestId('files-filter-changes').click()
    await searchInput.fill('beta-unstaged')
    await expect(treeRow(page, 'beta-unstaged.ts')).toBeVisible()
    await expect(treeRow(page, 'alpha-staged.ts')).toHaveCount(0)
    await searchInput.press('Escape')
    await expect(searchInput).toHaveValue('')

    // 5. Unstaging all files hides the conditional All / Staged / Unstaged sub-filter.
    git(repo, ['reset', 'HEAD', 'src/alpha-staged.ts'])
    await page.getByTestId('files-refresh').click()
    await page.getByTestId('files-filter-changes').click()
    await expect(page.getByTestId('files-changes-subfilter')).toHaveCount(0)
  })
})
