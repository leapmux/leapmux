import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { assistantBubbles, directoryGroupRow, expandWorkspaceRow, loginViaToken, needsAttentionRows, needsAttentionSectionHeader, openWorkspace, selectedTabRow, sidebarSectionHeader, viewersGroupRow, workspaceChildren, workspaceRow } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test.describe('unified flat places and needs attention section', () => {
  test('renders flat checkout, folder, and viewers places, cross-repo child pill, and rejects viewer parents', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const { workspaceId } = authenticatedWorkspace
    const { dataDir, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    const primaryRepo = createGitRepo(dataDir, 'flat-places-primary')
    const secondaryRepo = createGitRepo(dataDir, 'flat-places-secondary')
    const plainDir = join(dataDir, 'flat-places-notes')
    mkdirSync(plainDir, { recursive: true })

    // 1. Git checkout root + cross-repo child terminal (anchored under parent's Place).
    const parentShell = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      primaryRepo,
      '--title',
      'Primary shell',
    ]) as { id: string }

    const childShell = await runCLI(cli, [
      'terminal',
      'open',
      '--parent',
      parentShell.id,
      '--worker',
      workerId,
      '--dir',
      secondaryRepo,
      '--title',
      'Secondary child',
    ]) as { id: string }

    // 2. Non-git folder terminal -> DirectoryPlaceRow with FolderContextMenu.
    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      plainDir,
      '--title',
      'Notes shell',
    ])

    // 3. Publish an artifact tab from the workspace's initial agent -> ViewersPlaceRow.
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show a summary table.',
      answer: 'Here is the summary\n\n```csv\nMetric,Value\nChecks,42\n```',
    })
    const summaryBubble = assistantBubbles(page).filter({ hasText: 'Here is the summary' })
    await summaryBubble.getByRole('button', { name: 'Turn into artifact' }).click()
    const artifactTab = selectedTabRow(page, 'CSV table')
    await expect(artifactTab).toBeVisible()
    const artifactTabId = (await artifactTab.getAttribute('data-tab-id'))!
    expect(artifactTabId).toBeTruthy()

    await expandWorkspaceRow(page, workspaceId)
    const subtree = workspaceChildren(page, workspaceId)

    // No separate RepoGroupRow exists in the unified flat-place tree.
    await expect(subtree.locator('[data-testid="tab-tree-repo-group"]')).toHaveCount(0)

    // Primary checkout renders as a flat CheckoutPlaceRow; secondary repo does NOT spawn a ghost checkout header.
    const primaryCheckout = subtree
      .locator('[data-testid="tab-tree-branch-group"]:visible')
      .filter({ hasText: 'flat-places-primary' })
    await expect(primaryCheckout).toHaveCount(1)
    await expect(
      subtree
        .locator('[data-testid="tab-tree-branch-group"]:visible')
        .filter({ hasText: 'flat-places-secondary' }),
    ).toHaveCount(0)

    // Cross-repo child carries an interactive ChildContextPill showing its own checkout.
    const childRow = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(childShell.id)}:visible`)
    await expect(childRow.getByTestId('tab-tree-child-context-pill')).toContainText('flat-places-secondary')

    // Non-git folder Place renders and opens FolderContextMenu with Copy path.
    const dirRow = directoryGroupRow(subtree)
    await expect(dirRow).toContainText('flat-places-notes')
    await dirRow.hover()
    await dirRow.getByTestId('folder-row-menu-trigger').click()
    await expect(dirRow.getByTestId('folder-context-menu')).toBeVisible()
    await expect(dirRow.getByTestId('folder-copy-path')).toBeVisible()
    await page.keyboard.press('Escape')

    // Artifact viewer lands in the Viewers Place (`Viewers`) without inline source-agent provenance text.
    const viewersRow = viewersGroupRow(subtree)
    await expect(viewersRow).toContainText('Viewers')
    const artifactLeaf = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(artifactTabId)}:visible`)
    await expect(artifactLeaf).toBeVisible()
    await expect(artifactLeaf.getByTestId('tab-tree-provenance')).toHaveCount(0)

    // Viewer tabs cannot be parents: UI context menu hides "New child tab…", keeps "Jump to source agent", and CLI refuses set-parent.
    await artifactLeaf.click({ button: 'right' })
    await expect(artifactLeaf.getByRole('menuitem', { name: 'Close', exact: true })).toBeVisible()
    await expect(artifactLeaf.getByTestId('tab-menu-jump-source-agent')).toBeVisible()
    await expect(artifactLeaf.getByRole('menuitem', { name: 'New Child Tab…' })).toHaveCount(0)
    await page.keyboard.press('Escape')

    const parentRefusal = await runCLIText(
      cli,
      [
        'tab',
        'set-parent',
        parentShell.id,
        artifactTabId,
      ],
      { allowNonZero: true },
    )
    expect(parentRefusal.code).not.toBe(0)
    expect(`${parentRefusal.stdout}\n${parentRefusal.stderr}`).toMatch(/parent/i)
  })

  test('shows Needs attention above In progress when a background terminal exits, jumps cross-workspace, and auto-hides across devices', async ({
    browser,
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    const wsA = await createWorkspaceViaAPI(hubUrl, adminToken, 'Background WS')
    const wsB = await createWorkspaceViaAPI(hubUrl, adminToken, 'Foreground WS')
    const workDir = join(dataDir, 'attention-dir')
    mkdirSync(workDir, { recursive: true })

    const bgShell = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsA,
      '--worker',
      workerId,
      '--dir',
      workDir,
      '--title',
      'Deploy shell',
    ]) as { id: string }

    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsB,
      '--worker',
      workerId,
      '--dir',
      workDir,
      '--title',
      'Active shell',
    ])

    await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
      await Promise.all([
        loginViaToken(page, adminToken).then(() => openWorkspace(page, wsB)),
        loginViaToken(peer, adminToken).then(() => openWorkspace(peer, wsB)),
      ])

      // Auto-hidden while empty (matching Goals & To-dos).
      await expect(needsAttentionSectionHeader(page)).toHaveCount(0)
      await expect(needsAttentionSectionHeader(peer)).toHaveCount(0)

      // Exit the shell in background workspace A while workspace B is on screen.
      await runCLI(cli, [
        'terminal',
        'send',
        bgShell.id,
        'exit',
        '--key',
        'enter',
      ])

      // Built-in Needs attention section appears ABOVE In progress on both devices.
      const attentionHeader = needsAttentionSectionHeader(page)
      await expect(attentionHeader).toBeVisible()
      await expect(needsAttentionSectionHeader(peer)).toBeVisible()
      const inProgressHeader = sidebarSectionHeader(page, 'workspaces_in_progress')
      const [attBox, ipBox] = await Promise.all([
        attentionHeader.boundingBox(),
        inProgressHeader.boundingBox(),
      ])
      expect(attBox).not.toBeNull()
      expect(ipBox).not.toBeNull()
      expect(attBox!.y).toBeLessThan(ipBox!.y)

      const row = needsAttentionRows(page).filter({ hasText: 'Deploy shell' })
      await expect(row).toHaveCount(1)
      await expect(row).toContainText('Background WS')
      const peerRow = needsAttentionRows(peer).filter({ hasText: 'Deploy shell' })
      await expect(peerRow).toHaveCount(1)
      await expect(peerRow).toContainText('Background WS')

      // CLI `--attention` reports the exited tab too.
      const attentionList = await runCLI(cli, ['tab', 'list', '--attention']) as {
        tabs: { id: string, attention_reason?: string }[]
      }
      expect(attentionList.tabs.some(t => t.id === bgShell.id && t.attention_reason === 'exited')).toBe(true)

      // Clicking the row switches to workspace A with focus, auto-acking cross-device
      // and auto-hiding the section on both clients without reloading peer.
      await page.bringToFront()
      await row.click()
      await expect(workspaceRow(page, wsA)).toHaveAttribute('data-active', 'true')
      await expect(needsAttentionSectionHeader(page)).toHaveCount(0)
      await expect(needsAttentionSectionHeader(peer)).toHaveCount(0)

      // CLI `--attention` reflects the cross-device ack as well.
      await expect.poll(async () => {
        const afterAck = await runCLI(cli, ['tab', 'list', '--attention']) as {
          tabs: { id: string }[]
        }
        return afterAck.tabs.some(t => t.id === bgShell.id)
      }).toBe(false)
    })
  })

  test('horizontally aligns floating row actions with each sidebar section header collapse button', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }, testInfo) => {
    const { workspaceId } = authenticatedWorkspace
    const { dataDir, workerId, hubUrl, adminToken } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    const repoDir = createGitRepo(dataDir, 'align-repo')
    // Populate enough files so the Files tree overflows vertically and displays a scrollbar.
    for (let i = 0; i < 30; i++)
      mkdirSync(join(repoDir, `dir-${String(i).padStart(2, '0')}`), { recursive: true })

    // Create a background workspace whose terminal exits to populate Needs attention.
    const bgWs = await createWorkspaceViaAPI(hubUrl, adminToken, 'Align Attention WS')
    const bgShell = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      bgWs,
      '--worker',
      workerId,
      '--dir',
      repoDir,
      '--title',
      'Finished shell',
    ]) as { id: string }
    await runCLI(cli, [
      'terminal',
      'send',
      bgShell.id,
      'exit',
      '--key',
      'enter',
    ])

    // Open a terminal in the repo so Files shows repoDir and Workspaces has checkout + leaf rows.
    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      repoDir,
      '--title',
      'Main shell',
    ])

    // Publish an artifact so both Artifacts section and Viewers row exist.
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Give me a table.',
      answer: 'Table ready\n\n```csv\nA,B\n1,2\n```',
    })
    const bubble = assistantBubbles(page).filter({ hasText: 'Table ready' })
    await bubble.getByRole('button', { name: 'Turn into artifact' }).click()
    await expect(selectedTabRow(page, 'CSV table')).toBeVisible()

    // Select the repo terminal so the Files tree roots at repoDir and overflows vertically.
    await expandWorkspaceRow(page, workspaceId)
    const subtree = workspaceChildren(page, workspaceId)
    const mainShellLeaf = subtree.locator('[data-testid="tab-tree-leaf"]:visible').filter({ hasText: 'Main shell' }).first()
    await mainShellLeaf.click()
    await expect(page.locator('[data-testid="section-header-files"] [data-testid="tree-row-name"]:visible').filter({ hasText: 'dir-29' })).toBeAttached()
    await expect(needsAttentionRows(page).first()).toBeVisible()

    async function headerChevronCenterX(sectionTestId: string): Promise<number> {
      const summary = page.locator(`[data-testid="${sectionTestId}-summary"]:visible`).first()
      await expect(summary).toBeVisible()
      return summary.evaluate((el) => {
        const rect = el.getBoundingClientRect()
        const cs = getComputedStyle(el)
        const after = getComputedStyle(el, '::after')
        const paddingRight = Number.parseFloat(cs.paddingRight) || 0
        const afterWidth = Number.parseFloat(after.width) || 0
        return rect.right - paddingRight - afterWidth / 2
      })
    }

    async function centerXOf(locator: ReturnType<typeof page.locator>): Promise<number> {
      const box = await locator.boundingBox()
      expect(box).not.toBeNull()
      return box!.x + box!.width / 2
    }

    // 1. Workers section (Worker row actionSlot button).
    const workersHeaderX = await headerChevronCenterX('section-header-workers')
    const workerRow = page.locator('[data-testid="section-header-workers"] [data-testid="worker-row"]:visible').first()
    await workerRow.hover()
    const workerMenuBtn = workerRow.locator('[data-dropdown-trigger]').first()
    const workerMenuX = await centerXOf(workerMenuBtn)
    expect(Math.abs(workerMenuX - workersHeaderX), `Workers row (${workerMenuX}) vs header (${workersHeaderX})`).toBeLessThanOrEqual(1)

    // 2. Needs attention section (dismiss button).
    const attentionHeaderX = await headerChevronCenterX('section-header-needs_attention')
    const attentionRow = needsAttentionRows(page).first()
    await attentionRow.hover()
    const dismissBtn = attentionRow.getByTestId('needs-attention-dismiss')
    const dismissX = await centerXOf(dismissBtn)
    expect(Math.abs(dismissX - attentionHeaderX), `Needs attention dismiss (${dismissX}) vs header (${attentionHeaderX})`).toBeLessThanOrEqual(1)

    // 3. Workspaces section (non-scrolling): workspace row, branch row (+ and ...), viewers row, tab actions.
    const wsHeaderX = await headerChevronCenterX('section-header-workspaces_in_progress')
    const wsRow = workspaceRow(page, workspaceId)
    await wsRow.hover()
    const wsMenuX = await centerXOf(wsRow.getByTestId('workspace-row-menu-trigger'))
    expect(Math.abs(wsMenuX - wsHeaderX), `Workspace row (${wsMenuX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    const branchRow = subtree.locator('[data-testid="tab-tree-branch-group"]:visible').first()
    await branchRow.hover()
    // Branch row has both `+` and three-dot menu; the rightmost icon (three-dot menu) must align with header chevron.
    const branchMenuX = await centerXOf(branchRow.locator('[data-dropdown-trigger]').first())
    expect(Math.abs(branchMenuX - wsHeaderX), `Branch row (${branchMenuX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    const viewersRow = viewersGroupRow(subtree)
    await viewersRow.hover()
    const viewersMenuX = await centerXOf(viewersRow.getByTestId('viewers-row-menu-trigger'))
    expect(Math.abs(viewersMenuX - wsHeaderX), `Viewers row (${viewersMenuX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    await mainShellLeaf.hover()
    const leafMenu = mainShellLeaf.getByTestId('workspace-tab-menu-trigger')
    const leafMenuX = await centerXOf(leafMenu)
    expect(Math.abs(leafMenuX - wsHeaderX), `Tab menu (${leafMenuX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)
    const leafCloseX = await centerXOf(mainShellLeaf.getByTestId('workspace-tab-close'))
    const branchPlusX = await centerXOf(branchRow.getByRole('button', { name: 'New Tab Here' }))
    expect(Math.abs(leafCloseX - branchPlusX)).toBeLessThanOrEqual(1)
    await expect(wsRow.getByText('(3)', { exact: true })).toHaveCSS('opacity', '1')
    await testInfo.attach('workspace-tabs', { body: await sidebarSectionHeader(page, 'workspaces_in_progress').screenshot(), contentType: 'image/png' })

    // 4. Files section (vertically scrolling DirectoryTree): verify scrollbar is active and check alignment.
    const filesHeaderX = await headerChevronCenterX('section-header-files')
    const fileRow = page.locator('[data-testid="section-header-files"] [data-testid="tree-row"]:visible').first()
    const filesOverflow = await fileRow.evaluate((el) => {
      let cur: HTMLElement | null = el.parentElement
      while (cur) {
        if (cur.scrollHeight > cur.clientHeight + 1)
          return { overflow: true, sb: cur.offsetWidth - cur.clientWidth }
        cur = cur.parentElement
      }
      return { overflow: false, sb: 0 }
    })
    expect(filesOverflow.overflow, 'Files tree should overflow vertically').toBe(true)
    await fileRow.hover()
    const fileMenuX = await centerXOf(fileRow.getByTestId('tree-context-button'))
    expect(Math.abs(fileMenuX - filesHeaderX), `Files scrolling row (${fileMenuX}, sb=${filesOverflow.sb}) vs header (${filesHeaderX})`).toBeLessThanOrEqual(1)

    // 5. Artifacts section: horizontal alignment, first-line vertical alignment, and 24px (non-stretched) action height.
    const artifactsHeaderX = await headerChevronCenterX('section-header-artifacts')
    const artifactRow = page.locator('[data-testid="artifacts-sidebar-section"] [data-artifact-sidebar-row]:visible').first()
    await expect(artifactRow).toBeVisible()
    const artifactTitle = artifactRow.getByText('CSV table', { exact: true })
    await expect(artifactTitle).toBeVisible()
    const titleWeight = await wsRow.getByTestId('workspace-title').evaluate(el => getComputedStyle(el).fontWeight)
    expect(await artifactTitle.evaluate(el => getComputedStyle(el).fontWeight)).toBe(titleWeight)
    await testInfo.attach('artifact-row', { body: await artifactRow.screenshot(), contentType: 'image/png' })
    await artifactRow.hover()
    const artifactMenuBtn = artifactRow.locator('[data-dropdown-trigger]').first()
    const artifactMenuX = await centerXOf(artifactMenuBtn)
    expect(Math.abs(artifactMenuX - artifactsHeaderX), `Artifacts row (${artifactMenuX}) vs header (${artifactsHeaderX})`).toBeLessThanOrEqual(1)

    const artifactGeometry = await artifactRow.evaluate((row) => {
      const btn = row.querySelector<HTMLElement>('[data-dropdown-trigger]')!
      const tray = btn.closest('div')!
      const firstLine = row.querySelector<HTMLElement>('button > span')!
      const rowRect = row.getBoundingClientRect()
      const btnRect = btn.getBoundingClientRect()
      const trayRect = tray.getBoundingClientRect()
      const lineRect = firstLine.getBoundingClientRect()
      return {
        rowHeight: rowRect.height,
        btnHeight: btnRect.height,
        trayHeight: trayRect.height,
        btnCenterY: (btnRect.top + btnRect.bottom) / 2,
        lineCenterY: (lineRect.top + lineRect.bottom) / 2,
      }
    })
    expect(artifactGeometry.btnHeight, `Artifact button height (${artifactGeometry.btnHeight}) vs row (${artifactGeometry.rowHeight})`).toBeLessThanOrEqual(25)
    expect(artifactGeometry.trayHeight, `Artifact action tray height (${artifactGeometry.trayHeight}) vs row (${artifactGeometry.rowHeight})`).toBeLessThanOrEqual(25)
    expect(Math.abs(artifactGeometry.btnCenterY - artifactGeometry.lineCenterY), `Artifact button centerY (${artifactGeometry.btnCenterY}) vs first line centerY (${artifactGeometry.lineCenterY})`).toBeLessThanOrEqual(1)

    // 6. Workspaces section WHEN SCROLLING VERTICALLY: add enough terminals to force vertical scrollbar.
    for (let i = 0; i < 18; i++) {
      await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        workspaceId,
        '--worker',
        workerId,
        '--dir',
        repoDir,
        '--title',
        `Scroll shell ${i}`,
      ])
    }
    await expect(subtree.locator('[data-testid="tab-tree-leaf"]')).toHaveCount(21)
    await expect(wsRow.getByText('(21)', { exact: true })).toBeVisible()
    const wsOverflow = await wsRow.evaluate((el) => {
      let cur: HTMLElement | null = el.parentElement
      while (cur) {
        if (cur.scrollHeight > cur.clientHeight + 1)
          return { overflow: true, sb: cur.offsetWidth - cur.clientWidth }
        cur = cur.parentElement
      }
      return { overflow: false, sb: 0 }
    })
    expect(wsOverflow.overflow, 'Workspaces section should overflow vertically').toBe(true)

    await wsRow.hover()
    const wsMenuScrollingX = await centerXOf(wsRow.getByTestId('workspace-row-menu-trigger'))
    expect(Math.abs(wsMenuScrollingX - wsHeaderX), `Workspace scrolling row (${wsMenuScrollingX}, sb=${wsOverflow.sb}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    await branchRow.hover()
    const branchMenuScrollingX = await centerXOf(branchRow.locator('[data-dropdown-trigger]').first())
    expect(Math.abs(branchMenuScrollingX - wsHeaderX), `Branch scrolling row (${branchMenuScrollingX}, sb=${wsOverflow.sb}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    await mainShellLeaf.hover()
    const leafMenuScrollingX = await centerXOf(leafMenu)
    expect(Math.abs(leafMenuScrollingX - wsHeaderX), `Tab menu while scrolling (${leafMenuScrollingX}, sb=${wsOverflow.sb}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

    // 7. Verify classic 8px vertical scrollbar compensation on overlay-scrollbar hosts (e.g. macOS Chromium):
    // narrowing the scrollport by 8px while publishing `--sidebar-scrollbar-width: 8px` must keep the button
    // centered on the header chevron without overlapping the 8px scrollbar track.
    if (wsOverflow.sb === 0) {
      const wsScroller = page.locator('[data-testid="section-header-workspaces_in_progress"] [style*="--sidebar-scrollbar-width"]').first()
      await expect(wsScroller).toBeAttached()
      await wsScroller.evaluate((el) => {
        const htmlEl = el as HTMLElement
        htmlEl.style.paddingRight = '8px'
        htmlEl.style.setProperty('--sidebar-scrollbar-width', '8px')
      })
      try {
        await wsRow.hover()
        const compensatedX = await centerXOf(wsRow.getByTestId('workspace-row-menu-trigger'))
        expect(Math.abs(compensatedX - wsHeaderX), `Workspace classic-scrollbar compensated (${compensatedX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

        await branchRow.hover()
        const compensatedBranchX = await centerXOf(branchRow.locator('[data-dropdown-trigger]').first())
        expect(Math.abs(compensatedBranchX - wsHeaderX), `Branch classic-scrollbar compensated (${compensatedBranchX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)

        await mainShellLeaf.hover()
        const compensatedLeafX = await centerXOf(leafMenu)
        expect(Math.abs(compensatedLeafX - wsHeaderX), `Tab leaf classic-scrollbar compensated (${compensatedLeafX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)
      }
      finally {
        await wsScroller.evaluate((el) => {
          const htmlEl = el as HTMLElement
          htmlEl.style.paddingRight = ''
          htmlEl.style.setProperty('--sidebar-scrollbar-width', '0px')
        })
      }
    }
  })
})
