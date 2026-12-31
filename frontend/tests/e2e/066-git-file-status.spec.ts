import type { Locator, Page } from '@playwright/test'
import type { RpcMark } from './helpers/timingFixture'
import { execFileSync } from 'node:child_process'
import { mkdirSync, rmSync, unlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { frontendRoot } from '~/test-support/sourceTree'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { procedureOf } from '../../src/lib/rpcProcedure'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { domSamplesDuring } from './helpers/domSamples'
import { settleFrames } from './helpers/frames'
import { createTestDirectory } from './helpers/runDirectory'
import { installRpcListeners } from './helpers/timingFixture'
import { clearRecordedToasts, dangerToasts } from './helpers/toast'
import { composerEditor, expectSidebarBadgeAtRight, expectSidebarBadgeOverlay, openFileInDiffMode, sidebarSectionHeader, tabById, treeRow, visibleOnly, visibleText } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { commitFile, createGitRepo, git, initGitRepo } from './helpers/worktree'

/**
 * Creates a temporary git repo with controlled file states for testing.
 * `initGitRepo` pins the settings that keep a second writer out of `.git`.
 * Returns the repo directory path. The caller must clean up via `rmSync`.
 */
function createTempGitRepo(): string {
  const dir = createTestDirectory('leapmux-e2e-git-')
  initGitRepo(dir)

  // Create initial committed files.
  writeFileSync(join(dir, 'clean.txt'), 'clean content')
  writeFileSync(join(dir, 'file_a.txt'), 'original content a')
  writeFileSync(join(dir, 'file_b.txt'), 'original content b')
  execFileSync('git', ['add', '.'], { cwd: dir })
  execFileSync('git', ['commit', '-m', 'initial'], { cwd: dir })

  // file_a: staged modification
  writeFileSync(join(dir, 'file_a.txt'), 'modified content a\nnew line\n')
  execFileSync('git', ['add', 'file_a.txt'], { cwd: dir })

  // file_b: unstaged modification
  writeFileSync(join(dir, 'file_b.txt'), 'modified content b\nline2\nline3\n')

  // untracked.txt: new untracked file with 4 lines
  writeFileSync(join(dir, 'untracked.txt'), 'line1\nline2\nline3\nline4\n')

  return dir
}

async function refreshFilesGitStatus(page: Page): Promise<void> {
  const refresh = visibleOnly(page.getByTestId('files-refresh')).first()
  await expect(refresh).toBeEnabled()
  await installRpcListeners(page)
  await refresh.click()
  await expect.poll(() => page.evaluate((procedure) => {
    const browser = window as Window & { __rpcMarks?: RpcMark[] }
    return browser.__rpcMarks?.some(mark => mark.type === 'rpc-recv' && mark.method === procedure && mark.ok === true)
  }, procedureOf(WorkerGitService.method.getGitFileStatus))).toBe(true)
  await expect(refresh).toBeEnabled()
}

test.describe('Git File Status', () => {
  // Each case that uses the workspace fixture gets a fresh repository with the
  // controlled file states, and the repository goes after the test. A case that
  // reads another directory creates its workspace with `showWorkspaceWithAgents`.
  test.use({
    agentWorkingDir: async ({}, use) => {
      const dir = createTempGitRepo()
      try {
        await use(dir)
      }
      finally {
        rmSync(dir, { recursive: true, force: true })
      }
    },
  })

  test('git filter tab bar is visible for git repo workspace', async ({ page, leapmuxServer }) => {
    await showWorkspaceWithAgents(page, leapmuxServer, 'Git TabBar Test', { workingDir: frontendRoot })

    // Wait for the file tree to load.
    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Tab bar should be visible in a git repo.
    const tabBar = page.locator('[data-testid="files-filter-tab-bar"]')
    await expect(tabBar).toBeVisible()

    // All 3 streamlined filter tabs should be present.
    await expect(page.locator('[data-testid="files-filter-all"]')).toBeVisible()
    await expect(page.locator('[data-testid="files-filter-branch"]')).toBeVisible()
    await expect(page.locator('[data-testid="files-filter-changes"]')).toBeVisible()
  })

  test('browses and closes a file in a plain directory without git warnings', async ({ page, leapmuxServer }) => {
    // Use a private directory with no Git repository.
    const tempDir = createTestDirectory('leapmux-e2e-nongit-')
    writeFileSync(join(tempDir, 'hello.txt'), 'test')
    writeFileSync(join(tempDir, 'HEAD'), 'project notes')
    try {
      await showWorkspaceWithAgents(page, leapmuxServer, 'Non-Git Test', { workingDir: tempDir })

      const file = treeRow(page, 'hello.txt')
      const filters = visibleOnly(page.getByTestId('files-filter-tab-bar')).first()
      await expect(file).toBeVisible()
      await refreshFilesGitStatus(page)
      await expect(filters).toHaveCount(0)
      await expect(visibleOnly(page.getByTestId('files-git-error-hint'))).toHaveCount(0)

      await file.click()
      const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]')
      await expect(fileTab).toHaveCount(1)
      await clearRecordedToasts(page)
      await fileTab.getByTestId('tab-close').click()
      // Close inspection displays its warning before removing the tab.
      await expect(fileTab).toHaveCount(0)
      expect(await dangerToasts(page)).toEqual([])

      unlinkSync(join(tempDir, 'HEAD'))
      initGitRepo(tempDir)
      await refreshFilesGitStatus(page)
      await expect(filters).toBeVisible()

      unlinkSync(join(tempDir, '.git', 'HEAD'))
      // The store retains the last successful status through one failed discovery.
      await refreshFilesGitStatus(page)
      await refreshFilesGitStatus(page)
      await expect(visibleOnly(page.getByTestId('files-git-error-hint')).first()).toContainText('not a git repository')
    }
    finally {
      rmSync(tempDir, { recursive: true, force: true })
    }
  })

  test('filter tabs show correct files', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    // Wait for tree to load.
    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()
    await expect(page.locator('[data-testid="files-filter-tab-bar"]')).toBeVisible()

    // Find each file as a visible tree row, not as raw text. The label is
    // duplicated in the Tooltip portal, and the tooltip's text matches
    // getByText even when visually hidden, so a bare `getByText(...)`
    // assertion never goes to `not visible` after filtering.

    // "All" tab (default) should show all files including clean.txt.
    await expect(treeRow(page, 'clean.txt')).toBeVisible()
    await expect(treeRow(page, 'file_a.txt')).toBeVisible()
    await expect(treeRow(page, 'file_b.txt')).toBeVisible()

    // Select the filter and verify that it becomes active before checking the tree.
    // The unfiltered tree also satisfies the visible-file assertions.
    // A lost click must not make those assertions pass for the wrong reason.
    const selectFilter = async (key: string) => {
      const tab = page.locator(`[data-testid="files-filter-${key}"]`)
      await tab.click()
      // role=tab + aria-selected, not aria-pressed: picking a filter swaps the
      // region below it, which is a tab set rather than a row of toggles.
      await expect(tab).toHaveAttribute('aria-selected', 'true')
    }

    // Switch to "Changes" tab — should show only changed files.
    await selectFilter('changes')
    await expect(treeRow(page, 'file_a.txt')).toBeVisible()
    await expect(treeRow(page, 'file_b.txt')).toBeVisible()
    await expect(treeRow(page, 'clean.txt')).not.toBeVisible()

    // Switch to "Staged" sub-filter — should show only file_a.
    const subFilter = page.locator('[data-testid="files-changes-subfilter"]')
    await subFilter.getByRole('radio', { name: /^Staged\b/ }).click()
    await expect(treeRow(page, 'file_a.txt')).toBeVisible()
    await expect(treeRow(page, 'file_b.txt')).not.toBeVisible()

    // Switch to "Unstaged" sub-filter — should show only file_b.
    await subFilter.getByRole('radio', { name: /^Unstaged\b/ }).click()
    await expect(treeRow(page, 'file_b.txt')).toBeVisible()
    await expect(treeRow(page, 'file_a.txt')).not.toBeVisible()
  })

  test('git status indicators on files', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Switch to Changes tab to see status indicators.
    await page.locator('[data-testid="files-filter-changes"]').click()

    // Status indicators should be visible.
    await expect(page.locator('[data-testid="git-status-staged"]')).toBeVisible()
    await expect(page.locator('[data-testid="git-status-unstaged"]')).toBeVisible()

    // Diff stats badges should be visible.
    await expect(page.locator('[data-testid="git-diff-stats"]').first()).toBeVisible()
  })

  test('untracked files show diff stats badge', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Switch to Changes tab and enable flat list for easier targeting.
    await page.locator('[data-testid="files-filter-changes"]').click()
    const treeFile = treeRow(page, 'untracked.txt')
    await expectSidebarBadgeOverlay(treeFile, treeFile.getByTestId('git-diff-stats'), treeFile.getByTestId('tree-context-button'))
    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    await expect(page.locator('[data-testid="files-flat-list"]:visible')).toBeVisible()

    // The untracked file row should have a diff stats badge showing *1.
    const flatList = page.locator('[data-testid="files-flat-list"]:visible')
    const untrackedRow = flatList.locator('div', { hasText: 'untracked.txt' }).first()
    const badge = untrackedRow.locator('[data-testid="git-diff-stats"]')
    await expect(badge).toBeVisible()
    await expect(badge).toContainText('*1')
    await expectSidebarBadgeAtRight(untrackedRow, badge)

    // It should also have the untracked status indicator.
    await expect(untrackedRow.locator('[data-testid="git-status-untracked"]')).toBeVisible()
  })

  test('aligns Branch badges with the floating menu in a scrolling file list', async ({ page, leapmuxServer }, testInfo) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'branch-badges')
    git(repo, ['checkout', '-b', 'feature'])
    mkdirSync(join(repo, 'src'))
    for (let i = 0; i < 40; i++)
      writeFileSync(join(repo, 'src', `payment-reconciliation-${i}.ts`), 'export const amount = 1\n')
    git(repo, ['add', 'src'])
    git(repo, ['commit', '-m', 'Add payment files'])
    await showWorkspaceWithAgents(page, leapmuxServer, 'Branch badges', { workingDir: repo })

    const section = sidebarSectionHeader(page, 'files')
    await section.getByTestId('files-filter-branch').click()
    await section.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    const list = section.getByTestId('files-flat-list')
    const rows = list.getByRole('treeitem')
    await expect(rows).toHaveCount(40)
    const row = rows.first()
    const menu = row.getByTestId('files-flat-list-menu')
    const stats = row.getByTestId('git-diff-stats')
    await page.mouse.move(0, 0)
    await expect(stats).toBeVisible()
    await expect.poll(() => list.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)
    await testInfo.attach('branch-files', { body: await section.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
    await expectSidebarBadgeOverlay(row, stats, menu)
    await expectSidebarBadgeAtRight(row, stats)
    const layout = await list.evaluate((el: HTMLDivElement) => ({
      right: el.getBoundingClientRect().right,
      scrollbar: el.offsetWidth - el.clientWidth,
      overflow: el.scrollWidth - el.clientWidth,
    }))
    expect(layout.overflow).toBe(0)
    const rightGap = async (badge: Locator) => layout.right - await badge.evaluate(el => el.getBoundingClientRect().right)
    expect(await rightGap(stats)).toBeCloseTo(8, 0)

    await row.click()
    await page.locator('[data-testid="review-mark-viewed"]:visible').check()
    const viewed = list.getByTestId('files-viewed')
    const viewedRow = rows.filter({ has: page.getByTestId('files-viewed') })
    await expectSidebarBadgeOverlay(viewedRow, viewed, viewedRow.getByTestId('files-flat-list-menu'))
    await expectSidebarBadgeAtRight(viewedRow, viewed)
    expect(await rightGap(viewed)).toBeCloseTo(8, 0)

    // On an overlay-scrollbar browser, reserve the space a classic scrollbar consumes.
    if (layout.scrollbar === 0) {
      await list.evaluate((el) => {
        el.style.paddingRight = '8px'
        el.style.setProperty('--sidebar-scrollbar-width', '8px')
      })
      expect(await rightGap(viewed)).toBeCloseTo(8, 0)
      expect(await rightGap(list.getByTestId('git-diff-stats').first())).toBeCloseTo(8, 0)
    }
  })

  test('flat list toggle in changed mode', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Switch to Changes tab.
    await page.locator('[data-testid="files-filter-changes"]').click()
    await expect(treeRow(page, 'file_a.txt')).toBeVisible()

    // Click Flat List in the segmented view-mode toggle.
    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()

    // Flat list should be visible. Its rows are not tree rows, so the names are
    // read inside the list.
    const flatList = page.locator('[data-testid="files-flat-list"]:visible')
    await expect(flatList).toBeVisible()
    await expect(flatList.getByText('file_a.txt')).toBeVisible()
    await expect(flatList.getByText('file_b.txt')).toBeVisible()

    // Toggle back to Tree View.
    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Tree View' }).click()

    // Tree view should return (flat list hidden).
    await expect(flatList).not.toBeVisible()
  })

  test('flat list honours the sort order', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // The fixture's three changed files are 28, 31 and 24 bytes, so every sort
    // order below differs from the name order — an assertion here cannot pass
    // with the sort key ignored.
    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    await page.locator('[data-testid="files-filter-changes"]').click()
    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    const rows = page.locator('[data-testid="files-flat-list"]:visible').locator(':scope > div')
    await expect(rows).toHaveCount(3)

    // Default: repo-relative path, ascending.
    await expect(rows.nth(0)).toContainText('file_a.txt')
    await expect(rows.nth(1)).toContainText('file_b.txt')
    await expect(rows.nth(2)).toContainText('untracked.txt')

    // Largest first — the sizes come from the worker's stat of each entry.
    await page.locator('[data-testid="files-sort-toggle"]:visible').click()
    await page.locator('[data-testid="files-sort-key-size"]:visible').click()
    await page.locator('[data-testid="files-sort-direction-desc"]:visible').click()
    await page.keyboard.press('Escape')

    await expect(rows.nth(0)).toContainText('file_b.txt')
    await expect(rows.nth(1)).toContainText('file_a.txt')
    await expect(rows.nth(2)).toContainText('untracked.txt')

    // Smallest first reverses the files.
    await page.locator('[data-testid="files-sort-toggle"]:visible').click()
    await page.locator('[data-testid="files-sort-direction-asc"]:visible').click()
    await page.keyboard.press('Escape')

    await expect(rows.nth(0)).toContainText('untracked.txt')
    await expect(rows.nth(1)).toContainText('file_a.txt')
    await expect(rows.nth(2)).toContainText('file_b.txt')
  })

  test('collapse all button resets tree expansion', async ({ page, leapmuxServer }) => {
    await showWorkspaceWithAgents(page, leapmuxServer, 'Collapse All Test', { workingDir: frontendRoot })

    const rootNode = page.locator('[data-testid="tree-root-node"]')
    await expect(rootNode).toBeVisible()

    // Verify children are visible (root is expanded by default).
    await expect(treeRow(page, 'package.json')).toBeVisible()

    // Expand a subdirectory.
    await treeRow(page, 'src', { exact: true }).click()

    // Click collapse all.
    await page.locator('[data-testid="files-collapse-all"]').click()

    // Wait for collapse to take effect. Only root should be expanded.
    // Subdirectory contents should not be visible.
    await expect(treeRow(page, 'package.json')).toBeVisible()
  })

  test('locate file button hidden when no file tab active', async ({ page, leapmuxServer }) => {
    await showWorkspaceWithAgents(page, leapmuxServer, 'Locate Hidden Test', { workingDir: frontendRoot })

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // When an agent tab is active (default), locate button should not be visible.
    const locateButton = page.locator('[data-testid="files-locate-file"]')
    await expect(locateButton).not.toBeVisible()
  })

  test('diff mode toolbar appears for changed files', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Switch to Changes tab and click a file.
    await page.locator('[data-testid="files-filter-changes"]').click()
    const changedFile = treeRow(page, 'file_b.txt')
    await expect(changedFile).toBeVisible()
    await changedFile.click()

    // Diff mode toolbar should appear with unified opaque styling and primary active fill.
    const toolbar = page.locator('[data-testid="diff-mode-toolbar"]')
    await expect(toolbar).toBeVisible()
    await expect(toolbar).toHaveCSS('opacity', '1')
    await expect(toolbar).toHaveCSS('border-radius', '4px')

    // Toolbar should have HEAD, Working, Unified, Split buttons.
    await expect(page.locator('[data-testid="diff-mode-head"]')).toBeVisible()
    await expect(page.locator('[data-testid="diff-mode-working"]')).toBeVisible()
    const unifiedButton = page.locator('[data-testid="diff-mode-unified"]')
    await expect(unifiedButton).toBeVisible()
    await expect(page.locator('[data-testid="diff-mode-split"]')).toBeVisible()

    const primaryColor = await page.evaluate(() => {
      const probe = document.createElement('div')
      probe.style.backgroundColor = 'var(--primary)'
      document.body.append(probe)
      const color = getComputedStyle(probe).backgroundColor
      probe.remove()
      return color
    })
    await expect(unifiedButton).toHaveCSS('background-color', primaryColor)
  })

  test('opening from staged tab starts in diff view', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()

    // Switch to Changes tab, select Staged sub-filter, and click file_a.
    await page.locator('[data-testid="files-filter-changes"]').click()
    await page.locator('[data-testid="files-changes-subfilter"]').getByRole('radio', { name: /^Staged\b/ }).click()
    const stagedFile = treeRow(page, 'file_a.txt')
    await expect(stagedFile).toBeVisible()
    await stagedFile.click()

    // File should open with diff toolbar showing unified as active.
    await expect(page.locator('[data-testid="diff-mode-toolbar"]')).toBeVisible()
  })

  test('shows every Git comparison and file action in a split tile', async ({ page, authenticatedWorkspace }) => {
    const dir = authenticatedWorkspace.workingDir!
    writeFileSync(join(dir, 'file_a.txt'), 'another working change\n')
    await refreshFilesGitStatus(page)
    await page.locator('[data-testid="files-filter-changes"]').click()
    await treeRow(page, 'file_a.txt').click()

    const tile = page.locator('[data-testid="tile"]').first()
    const toolbar = tile.locator('[data-testid="diff-mode-toolbar"]:visible').first()
    await expect(toolbar).toBeVisible()

    await tile.locator('[data-testid="split-vertical"]').click()
    await expect(page.locator('[data-testid="tile"]')).toHaveCount(2)

    const saveArtifact = tile.locator('[data-testid="file-save-artifact-trigger"]:visible').first()
    const actionsTrigger = tile.locator('[data-testid="file-actions-trigger"]:visible').first()
    await expect(toolbar).toBeVisible()
    await expect(saveArtifact).toBeVisible()
    await expect(actionsTrigger).toBeVisible()
    await expect(toolbar.getByRole('button', { name: 'vs Staged' })).toBeVisible()
    await expect(toolbar.getByRole('button')).toHaveCount(7)
    expect(await toolbar.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
    const header = visibleOnly(tile.getByTestId('file-viewer-top-bar'))
    await expect(header.getByRole('heading')).toHaveText('file_a.txt')
    expect(await header.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)

    const boxesOverlap = (
      a: { x: number, y: number, width: number, height: number },
      b: { x: number, y: number, width: number, height: number },
    ) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height

    const toolbarBox = await toolbar.boundingBox()
    const saveBox = await saveArtifact.boundingBox()
    const actionsBox = await actionsTrigger.boundingBox()
    expect(toolbarBox).not.toBeNull()
    expect(saveBox).not.toBeNull()
    expect(actionsBox).not.toBeNull()
    expect(boxesOverlap(toolbarBox!, saveBox!)).toBe(false)
    expect(boxesOverlap(toolbarBox!, actionsBox!)).toBe(false)

    // Clicking Split must succeed without Save as Artifact intercepting pointer events,
    // and activate the Split mode button.
    const splitButton = toolbar.locator('[data-testid="diff-mode-split"]')
    await splitButton.click()
    // Move the pointer off the button so `:hover` (`--primary-hover`) does not mask `--primary`.
    await page.mouse.move(0, 0)
    const primaryColor = await page.evaluate(() => {
      const probe = document.createElement('div')
      probe.style.backgroundColor = 'var(--primary)'
      document.body.append(probe)
      const color = getComputedStyle(probe).backgroundColor
      probe.remove()
      return color
    })
    await expect(splitButton).toHaveCSS('background-color', primaryColor)
  })
})

test.describe('git file versions past the read limit', () => {
  /** 31,000 lines of 35 bytes each, with the newline: 1,085,000 bytes, past the read limit of 1,048,576 bytes. */
  const longLines = Array.from({ length: 31_000 }, (_, index) => `line ${String(index).padStart(6, '0')} of a long tracked file`)
  const linesText = (lines: string[]) => `${lines.join('\n')}\n`
  const stopNotice = /^The diff stops where the viewer stops reading one of the versions\. It reads only the first 1\.0 MiB of each version\.$/

  /**
   * The viewer reads at most 1 MiB of the working copy, and of the HEAD and staged versions too: the worker cuts a
   * git read at the limit and reports the whole size. The status bar says so for the version that the mode shows.
   */
  test('says that a long HEAD version is truncated, in diff and HEAD modes', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-long-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'long.txt', linesText(longLines), 'initial')
      // 29,900 lines of the working copy hold 1,046,484 bytes. The viewer reads the working copy whole, so only the
      // HEAD read can raise the truncation in diff mode.
      writeFileSync(join(dir, 'long.txt'), linesText([
        'changed first line',
        ...longLines.slice(1, 29_900),
      ]))

      await showWorkspaceWithAgents(page, leapmuxServer, 'Long Git File', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'long.txt')

      const truncated = page.getByText(/Truncated at 1\.0 MiB/i).filter({ visible: true })
      await expect(visibleText(page, 'changed first line')).toBeVisible()
      await expect(truncated).toBeVisible()
      await expect(page.getByTestId('diff-stop-notice').filter({ visible: true })).toHaveText(stopNotice)

      await page.locator('[data-testid="diff-mode-head"]').click()
      await expect(page.getByText('line 000000 of a long tracked file').filter({ visible: true })).toBeVisible()
      await expect(truncated).toBeVisible()
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  /**
   * Lines inserted near the top move the end of the working read up, so the HEAD read holds lines that the working
   * read leaves out. The diff stops where the working read stops, and draws none of those lines as removed.
   */
  test('draws the lines inserted before the cut, and no removal at the end of the reads', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-insert-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'long.txt', linesText(longLines), 'initial')
      const inserted = Array.from({ length: 100 }, (_, index) => `inserted line ${String(index).padStart(3, '0')}`)
      writeFileSync(join(dir, 'long.txt'), linesText([
        ...longLines.slice(0, 10),
        ...inserted,
        ...longLines.slice(10),
      ]))

      await showWorkspaceWithAgents(page, leapmuxServer, 'Inserted Lines', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'long.txt')

      await expect(visibleText(page, 'inserted line 000')).toBeVisible()
      await expect(visibleText(page, 'inserted line 099')).toBeVisible()
      await expect(page.getByTestId('diff-stop-notice').filter({ visible: true })).toHaveText(stopNotice)
      // The last complete line of the HEAD read (Math.floor(1_048_576 / 35) - 1 = 29_958), which the working read leaves out.
      await expect(visibleText(page, 'line 029958 of a long tracked file')).toHaveCount(0)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

test.describe('git diff of equal versions', () => {
  /** A change of the file mode alone leaves the text as it is, and the diff pane says so instead of drawing nothing. */
  test('states that a staged change of the file mode leaves the same text', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-mode-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'script.sh', 'echo hello\n', 'initial')
      // The index records the mode, so the staged change does not depend on the file system's support for it.
      execFileSync('git', ['update-index', '--chmod=+x', 'script.sh'], { cwd: dir })

      await showWorkspaceWithAgents(page, leapmuxServer, 'Mode Change', { workingDir: dir })
      await openFileInDiffMode(page, 'staged', 'script.sh')

      await expect(page.getByTestId('equal-versions-notice').filter({ visible: true })).toHaveText('The two versions have the same text.')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

test.describe('git diff context', () => {
  /**
   * The diff worker computes the diff with three unchanged lines around each change, and the gap separators hold
   * the rest of the file until a click reveals them.
   */
  test('draws a change in a long file with three lines of context, and reveals the rest on a click', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-context-')
    try {
      initGitRepo(dir)
      const rows = Array.from({ length: 250 }, (_, index) => `row ${String(index + 1).padStart(3, '0')}`)
      commitFile(dir, 'context.txt', `${rows.join('\n')}\n`, 'initial')
      // Insert one line after row 100.
      writeFileSync(join(dir, 'context.txt'), `${[
        ...rows.slice(0, 100),
        'inserted line',
        ...rows.slice(100),
      ].join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Diff Context', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'context.txt')

      await expect(visibleText(page, 'inserted line')).toBeVisible()
      for (const row of [
        'row 098',
        'row 099',
        'row 100',
        'row 101',
        'row 102',
        'row 103',
      ])
        await expect(visibleText(page, row)).toBeVisible()
      await expect(visibleText(page, 'row 050')).toHaveCount(0)
      await expect(visibleText(page, 'row 200')).toHaveCount(0)

      // Rows 1 to 97 before the change, and rows 104 to 250 after it.
      await expect(visibleText(page, '147 unmodified lines')).toBeVisible()
      const leadingGap = page.locator('[data-separator-wrapper]:visible', { hasText: '97 unmodified lines' })
      await expect(leadingGap).toBeVisible()
      // Incremental step expands 10 lines first (`expansionLineCount: 10`).
      await leadingGap.locator('[data-expand-down]').click()
      await expect(visibleText(page, 'row 088')).toBeVisible()
      await expect(visibleText(page, 'row 050')).toHaveCount(0)

      // Expand-all sits inline to the right of the unmodified-line count and reveals the rest of the gap in one click.
      const remainingLeadingGap = page.locator('[data-separator-wrapper]:visible', { hasText: '87 unmodified lines' })
      const expandAllButton = remainingLeadingGap.locator('[data-expand-all-button]')
      await expect(expandAllButton).toBeVisible()
      const [contentBox, expandAllBox] = await Promise.all([
        remainingLeadingGap.locator('[data-separator-content]').boundingBox(),
        expandAllButton.boundingBox(),
      ])
      expect(contentBox).not.toBeNull()
      expect(expandAllBox).not.toBeNull()
      expect(expandAllBox!.x).toBeGreaterThanOrEqual(contentBox!.x + contentBox!.width - 1)
      expect(Math.abs(expandAllBox!.y - contentBox!.y)).toBeLessThanOrEqual(2)
      await expandAllButton.click()

      await expect(visibleText(page, 'row 050')).toBeVisible()
      await expect(visibleText(page, 'row 001')).toBeVisible()
      await expect(visibleText(page, 'row 200')).toHaveCount(0)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('draws Pierre bars, word-alt highlights, split view, and syntax token colors for a code diff', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-pierre-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'example.ts', 'export const answer = 41\nexport const label = "before"\n', 'initial')
      writeFileSync(join(dir, 'example.ts'), 'export const answer = 42\nexport const label = "after"\n')

      await showWorkspaceWithAgents(page, leapmuxServer, 'Pierre Diff Features', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'example.ts')

      const host = page.locator('[data-testid="file-viewer-content"]:visible diffs-container[data-pierre-highlighted="true"]')
      await expect(host).toHaveCount(1)
      const pre = host.locator('pre[data-diff]')
      await expect(pre).toHaveAttribute('data-indicators', 'bars')
      await expect(pre).toHaveAttribute('data-diff-type', 'single')
      await expect(host.locator('[data-diff-span]').first()).toBeVisible()

      // Highlighted TypeScript tokens resolve to multiple distinct computed colors.
      const tokenColors = await host.locator('[data-line] span[style*="--diffs-token-"]').evaluateAll(spans =>
        [
          ...new Set(spans.map(span => getComputedStyle(span).color)),
        ],
      )
      expect(tokenColors.length).toBeGreaterThanOrEqual(2)

      await page.getByTestId('diff-mode-split').click()
      await expect(pre).toHaveAttribute('data-diff-type', 'split')

      const additions = host.locator('[data-additions] [data-content]')
      await expect(additions.locator('[data-line-type="change-addition"]')).toHaveCount(2)
      await additions.evaluate((column) => {
        const lines = column.querySelectorAll('[data-line-type="change-addition"]')
        const range = document.createRange()
        range.setStart(lines[0]!, 0)
        range.setEnd(lines[1]!, lines[1]!.childNodes.length)
        const selection = window.getSelection()!
        selection.removeAllRanges()
        selection.addRange(range)
        column.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, composed: true }))
      })
      await page.getByTestId('paste-selection-button').click()
      const editor = composerEditor(page)
      await expect(editor).toBeFocused()
      await expect(editor).toContainText('From @example.ts (Line 1-2)')
      const pastedCode = editor.locator(':scope > pre code')
      const pastedText = await pastedCode.evaluate((element) => {
        const code = element.cloneNode(true) as Element
        code.querySelector('.code-lang-label')?.remove()
        return code.textContent
      })
      expect(pastedText).toBe('export const answer = 42\nexport const label = "after"')
      await page.keyboard.type('Use the new version')
      await expect(editor.locator(':scope > p').last()).toHaveText('Use the new version')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

test.describe('git diff layout switch', () => {
  /** 1,500 numbered lines that start with `side`, each ending in a newline. */
  const numberedLines = (side: string): string =>
    Array.from({ length: 1500 }, (_, index) => `${side} line ${String(index + 1).padStart(4, '0')}\n`).join('')

  /** The content area of the file viewer, which scrolls the diff. */
  const viewerContent = (page: Page) => visibleOnly(page.getByTestId('file-viewer-content'))

  /** Whether old line `line` and new line `line` share one row, as only the split layout draws them. */
  async function linesShareARow(page: Page, line: number): Promise<boolean> {
    const number = String(line).padStart(4, '0')
    const [oldBox, newBox] = await Promise.all([
      visibleText(page, `old line ${number}`).boundingBox(),
      visibleText(page, `new line ${number}`).boundingBox(),
    ])
    return oldBox !== null && newBox !== null && Math.abs(oldBox.y - newBox.y) <= 1
  }

  /** What the file viewer shows at one moment of a switch. */
  interface ViewerSample {
    /** Whether the viewer shows its loading state. */
    loading: boolean
    /** How many diff layouts the viewer holds: Pierre switches unified/split in place, so this stays one. */
    layouts: number
    scrollTop: number
  }

  /** Read one sample of the file viewer. It runs in the page as source text, so it uses nothing from this module. */
  const sampleViewer = (): ViewerSample => {
    const content = [
      ...document.querySelectorAll('[data-testid="file-viewer-content"]'),
    ].find(element => element.checkVisibility())
    return {
      loading: [
        ...document.querySelectorAll('[data-testid="file-viewer-loading"]'),
      ].some(element => element.checkVisibility({ visibilityProperty: true })),
      layouts: content?.querySelectorAll('[data-file-diff]').length ?? 0,
      scrollTop: content?.scrollTop ?? -1,
    }
  }

  /**
   * Check the samples of one switch: the viewer never shows its loading state
   * and keeps one `[data-file-diff]` mounted while Pierre switches layout in place.
   */
  function expectSwitchKeptSingleLayout(samples: ViewerSample[]): void {
    expect(samples.length).toBeGreaterThan(0)
    expect(samples.filter(sample => sample.loading)).toEqual([])
    expect(samples.every(sample => sample.layouts === 1)).toBe(true)
  }

  /** Scroll the content of the file viewer to `scrollTop`, as a reader does, and wait until it is there. */
  async function scrollViewer(page: Page, scrollTop: number): Promise<void> {
    const content = viewerContent(page)
    await content.evaluate((element, top) => {
      element.scrollTop = top
    }, scrollTop)
    await expect.poll(() => content.evaluate(element => element.scrollTop)).toBe(scrollTop)
  }

  /**
   * Pierre switches unified and split layouts in place on one `[data-file-diff]`
   * host with no loading flash, drawing every line and preserving each layout's
   * scroll position.
   */
  test('switches a large diff to split and back with no loading state, draws every line, and keeps the scroll of each layout', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-git-layouts-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'layouts.txt', numberedLines('old'), 'initial')
      writeFileSync(join(dir, 'layouts.txt'), numberedLines('new'))

      await showWorkspaceWithAgents(page, leapmuxServer, 'Diff Layout Switch', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'layouts.txt')
      await expect(visibleText(page, 'new line 1500')).toBeVisible()
      expect(await linesShareARow(page, 1)).toBe(false)
      const unifiedScroll = 4000
      await scrollViewer(page, unifiedScroll)

      const toSplit = await domSamplesDuring(page, sampleViewer, async () => {
        await page.getByTestId('diff-mode-split').click()
        await expect.poll(() => linesShareARow(page, 1)).toBe(true)
      })

      expectSwitchKeptSingleLayout(toSplit)
      // Every line, each old line in one row with its new line.
      const content = viewerContent(page)
      await expect(visibleOnly(content.getByText(/^old line \d{4}$/))).toHaveCount(1500)
      await expect(visibleOnly(content.getByText(/^new line \d{4}$/))).toHaveCount(1500)
      expect(await linesShareARow(page, 1500)).toBe(true)

      const splitScroll = 2000
      await scrollViewer(page, splitScroll)
      const toUnified = await domSamplesDuring(page, sampleViewer, async () => {
        await page.getByTestId('diff-mode-unified').click()
        await expect.poll(() => linesShareARow(page, 1)).toBe(false)
      })

      expectSwitchKeptSingleLayout(toUnified)
      await expect.poll(() => content.evaluate(element => element.scrollTop)).toBe(unifiedScroll)

      await page.getByTestId('diff-mode-split').click()
      await expect.poll(() => linesShareARow(page, 1)).toBe(true)
      await expect.poll(() => content.evaluate(element => element.scrollTop)).toBe(splitScroll)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
  test('preserves viewer position across Git edits, restaging and a missing parent', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('viewer-git-')
    initGitRepo(dir)
    const path = join(dir, 'nested', 'test.txt')
    commitFile(dir, 'nested/test.txt', numberedLines('original'), 'initial')
    function stage(side: string) {
      writeFileSync(path, numberedLines(side))
      git(dir, ['add', '--', 'nested/test.txt'])
      writeFileSync(path, numberedLines('disk'))
    }
    stage('index')
    const { workspaceId } = await showWorkspaceWithAgents(page, leapmuxServer, 'Live diff', { workingDir: dir })
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { id } = await runCLI(cli, [
      'file',
      'open',
      path,
      '--worker',
      leapmuxServer.workerId,
      '--workspace',
      workspaceId,
      '--dir',
      dir,
      '--view-mode',
      'unified_diff',
      '--diff-base',
      'head_vs_working',
    ]) as { id: string }
    const tab = tabById(page, id)
    await tab.click()
    const folder = treeRow(page, 'nested', { exact: true })
    await expect(folder).toBeVisible()
    if (await folder.getAttribute('aria-expanded') === 'false')
      await folder.click()
    const row = treeRow(page, 'test.txt', { exact: true })
    const badge = row.getByTestId('git-diff-stats')
    await expect(row.getByTestId('git-status-unstaged')).toBeVisible()
    await expect(badge).toBeVisible()
    const originalBadge = (await badge.textContent())!
    const shown = (side: string) => visibleText(page, `${side} line 0190`)
    const content = viewerContent(page)
    const diff = content.locator('pre[data-diff]')
    const toolbar = visibleOnly(page.getByTestId('diff-mode-toolbar'))
    const activeButtons = () => toolbar.getByRole('button').evaluateAll(buttons =>
      buttons.filter(button => button.classList.length > 1).map(button => button.textContent?.trim()))
    async function checkComparison(layout: 'Unified' | 'Split', base: 'Working' | 'Staged', left: string, right: string) {
      await expect(diff).toHaveAttribute('data-diff-type', layout === 'Unified'
        ? 'single'
        : 'split')
      await expect.poll(activeButtons).toEqual([layout, `vs ${base}`])
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await expect(row.getByTestId('git-status-unstaged')).toBeVisible()
      await expect(badge).toHaveText(originalBadge)
      await expect(diff.locator('[data-line-type="change-deletion"]').getByText(`${left} line 0190`, { exact: true })).toBeVisible()
      await expect(diff.locator('[data-line-type="change-addition"]').getByText(`${right} line 0190`, { exact: true })).toBeVisible()
    }
    async function check(top: number) {
      await settleFrames(page)
      const actual = await content.evaluate(el => el.scrollTop)
      await test.info().attach('Diff offsets', {
        body: JSON.stringify({ top, actual }),
        contentType: 'application/json',
      })
      expect(Math.abs(top - actual)).toBeLessThanOrEqual(1)
    }
    await expect(shown('original')).toBeVisible()
    await expect(shown('disk')).toBeVisible()
    await checkComparison('Unified', 'Working', 'original', 'disk')
    await scrollViewer(page, 4000)
    const samples = await domSamplesDuring(page, sampleViewer, async () => {
      writeFileSync(path, numberedLines('next'))
      await expect(shown('next')).toBeVisible()
    })
    expectSwitchKeptSingleLayout(samples)
    await checkComparison('Unified', 'Working', 'original', 'next')
    await expect(shown('disk')).toHaveCount(0)
    await check(4000)
    await page.getByTestId('diff-mode-split').click()
    await expect(page.locator('[data-file-diff]')).toBeVisible()
    await checkComparison('Split', 'Working', 'original', 'next')
    await settleFrames(page)
    await scrollViewer(page, 2000)
    writeFileSync(path, numberedLines('final'))
    await expect(shown('final')).toBeVisible()
    await checkComparison('Split', 'Working', 'original', 'final')
    await expect(shown('next')).toHaveCount(0)
    await check(2000)
    await page.getByTestId('diff-mode-unified').click()
    await checkComparison('Unified', 'Working', 'original', 'final')
    await check(4000)
    const mode = (view: string, base?: string) => runCLI(cli, [
      'file',
      'set',
      id,
      '--view-mode',
      view,
      ...(base
        ? ['--diff-base', base]
        : []),
    ])
    await mode('unified_diff', 'head_vs_staged')
    await expect(shown('index')).toBeVisible()
    await checkComparison('Unified', 'Staged', 'original', 'index')
    await settleFrames(page)
    await scrollViewer(page, 0)
    stage('second')
    await expect(shown('second')).toBeVisible()
    await expect(shown('disk')).toHaveCount(0)
    await expect(shown('index')).toHaveCount(0)
    await checkComparison('Unified', 'Staged', 'original', 'second')
    await check(0)
    await mode('split_diff', 'head_vs_staged')
    await checkComparison('Split', 'Staged', 'original', 'second')
    await settleFrames(page)
    await scrollViewer(page, 1200)
    stage('third')
    await expect(shown('third')).toBeVisible()
    await checkComparison('Split', 'Staged', 'original', 'third')
    await expect(shown('second')).toHaveCount(0)
    await check(1200)
    await mode('head')
    const modeButtons = toolbar.getByRole('button')
    await expect(modeButtons).toHaveText([
      'Base',
      'HEAD',
      'Working',
      'Unified',
      'Split',
      'vs Working',
      'vs Staged',
    ])
    await expect.poll(activeButtons).toEqual(['HEAD', 'vs Staged'])
    await expect(shown('original')).toBeVisible()
    await expect(shown('third')).toHaveCount(0)
    git(dir, ['commit', '-m', 'advance HEAD'])
    await expect(shown('third')).toBeVisible()
    // The ref refreshes independently of the Files sidebar's status.
    await refreshFilesGitStatus(page)
    await expect(row.getByTestId('git-status-unstaged')).toBeVisible()
    await expect(modeButtons).toHaveText(['Base', 'HEAD', 'Working', 'Unified', 'Split'])
    await expect.poll(activeButtons).toEqual(['HEAD'])
    await mode('staged')
    stage('fourth')
    await expect(shown('fourth')).toBeVisible()
    await mode('unified_diff', 'head_vs_working')
    await expect(shown('disk')).toBeVisible()
    writeFileSync(path, numberedLines('third'))
    await expect(content.getByTestId('equal-versions-notice')).toBeVisible()
    await expect.poll(activeButtons).toContain('Unified')
    rmSync(join(dir, 'nested'), { recursive: true })
    await expect(diff.locator('[data-line-type="change-deletion"]').getByText('third line 0190', { exact: true })).toBeVisible()
    await expect(diff.locator('[data-line-type="change-addition"]')).toHaveCount(0)
    await expect(shown('third')).toBeVisible()
    await expect(shown('disk')).toHaveCount(0)
    await mode('staged')
    await expect(shown('fourth')).toBeVisible()
    await mode('head')
    await expect(shown('third')).toBeVisible()
    await mode('unified_diff', 'head_vs_working')
    await expect(content.locator('[data-file-diff]')).toBeVisible()
    mkdirSync(join(dir, 'nested'))
    writeFileSync(path, numberedLines('recreated'))
    await expect(shown('recreated')).toBeVisible()
    await check(4000)
  })
})
