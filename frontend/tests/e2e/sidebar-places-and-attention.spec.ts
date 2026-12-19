import type { Locator } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { boxCenter } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { terminalXterm } from './helpers/terminal'
import { assistantBubbles, attentionToggle, directoryGroupRow, expandWorkspaceRow, loginViaToken, needsAttentionRows, openWorkspace, selectedTabRow, sidebarSectionHeader, viewersGroupRow, workspaceChildren, workspaceRow } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

test.describe('unified flat places and needs attention section', () => {
  test('renders flat checkout, folder, and viewers places, cross-repo child pill, and rejects viewer parents', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const { workspaceId } = authenticatedWorkspace
    const { workerId } = leapmuxServer
    const dataDir = createTestDirectory('flat-places-')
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

    const parentRow = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(parentShell.id)}:visible`)
    const workspace = workspaceRow(page, workspaceId)
    const groupToggle = primaryCheckout.getByRole('button', { name: 'Toggle group' })
    const workspaceToggle = workspace.getByTestId(`workspace-chevron-${workspaceId}`)
    const x = (element: Locator) => element.evaluate(el => el.getBoundingClientRect().x)
    expect(await x(groupToggle.locator('svg'))).toBe(await x(workspaceToggle.locator('svg')))
    const titleLeft = await x(workspace.getByTestId('workspace-title'))
    expect(await x(primaryCheckout.getByTestId('checkout-label')) - titleLeft).toBe(20)
    expect(await x(parentRow.getByTestId('sidebar-tab-label')) - titleLeft).toBe(36)
    expect(await x(childRow.getByTestId('sidebar-tab-label')) - titleLeft).toBe(52)

    // Give the repository and branch exactly enough space for both strings.
    const label = primaryCheckout.getByTestId('checkout-label')
    const clipped = await label.evaluate((el) => {
      const sample = el.cloneNode(true) as HTMLElement
      Object.assign(sample.style, { position: 'fixed', width: '200px', font: '12px monospace' })
      const repo = sample.children[0] as HTMLElement
      const branch = sample.children[1] as HTMLElement
      repo.textContent = 'app'
      branch.textContent = ' · feature/sidebar-label'
      el.parentElement!.append(sample)
      try {
        return branch.scrollWidth > branch.clientWidth
      }
      finally {
        sample.remove()
      }
    })
    expect(clipped).toBe(false)

    await groupToggle.press('ArrowRight')
    await expect(parentRow).toBeFocused()
    await parentRow.press('ArrowRight')
    await expect(childRow).toBeFocused()
    await childRow.press('Enter')
    await expect(childRow).toHaveAttribute('aria-current', 'true')
    // TerminalView focuses the terminal after fitting it on the next frame.
    // Let that handoff finish before returning keyboard focus to the tree.
    await settleFrames(page)
    await expect(terminalXterm(page, childShell.id).locator('textarea.xterm-helper-textarea')).toBeFocused()
    await childRow.press('ArrowLeft')
    await expect(parentRow).toBeFocused()
    await parentRow.press('ArrowLeft')
    await expect(parentRow).toHaveAttribute('data-contains-current', 'true')
    await expect(parentRow).toHaveAttribute('data-active', 'false')
    await expect(workspace.getByTestId('workspace-current')).toBeVisible()
    await parentRow.press('ArrowLeft')
    await expect(groupToggle).toBeFocused()
    await groupToggle.press('ArrowLeft')
    await expect(primaryCheckout).toHaveAttribute('data-contains-current', 'true')
    await groupToggle.press('ArrowRight')
    await parentRow.press('ArrowRight')
    await expect(childRow).toHaveAttribute('aria-current', 'true')
    await expect(workspace.getByTestId('workspace-current')).toBeHidden()

    // Locate walks the child's displayed parents even across repositories.
    await parentRow.press('ArrowLeft')
    await groupToggle.press('ArrowLeft')
    await workspaceToggle.click()
    await page.locator('[data-testid="workspace-locate"]:visible').click()
    await expect(childRow).toBeFocused()
    await expect(childRow).toBeInViewport({ ratio: 0.99 })
    await expect(childRow).toHaveAttribute('aria-current', 'true')
    await expect(childRow).toHaveAttribute('data-located', 'true')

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

  test('shows the attention queue in Workspaces when a background terminal exits, jumps cross-workspace, and auto-hides across devices', async ({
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
      await expect(attentionToggle(page)).toHaveCount(0)
      await expect(attentionToggle(peer)).toHaveCount(0)

      // Exit the shell in background workspace A while workspace B is on screen.
      await runCLI(cli, [
        'terminal',
        'send',
        bgShell.id,
        'exit',
        '--key',
        'enter',
      ])

      const bell = attentionToggle(page)
      await expect(bell).toHaveText('1')
      await expect(attentionToggle(peer)).toBeVisible()
      await bell.click()
      await expect(needsAttentionRows(page)).toHaveCount(0)
      await bell.click()
      await expect(sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('needs-attention-list')).toBeVisible()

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
      const active = workspaceChildren(page, wsA).locator('[data-testid="tab-tree-leaf"][aria-current="true"]:visible')
      await expect(active).toHaveAttribute('data-tab-id', bgShell.id)
      await expect(active).toBeInViewport({ ratio: 0.99 })
      await expect(active).not.toBeFocused()
      await expect(attentionToggle(page)).toHaveCount(0)
      await expect(attentionToggle(peer)).toHaveCount(0)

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

    // 2. Align the dismiss button with the title and the header chevron.
    const attentionHeaderX = await headerChevronCenterX('section-header-workspaces_in_progress')
    const attentionRow = needsAttentionRows(page).first()
    await attentionRow.hover()
    const dismissBtn = attentionRow.getByTestId('needs-attention-dismiss')
    const dismiss = await boxCenter(dismissBtn)
    const title = await boxCenter(attentionRow.getByText('Finished shell', { exact: true }))
    const age = attentionRow.locator('span:has(> svg)').filter({ hasText: /^\s*\d+[sm]\s*$/u })
    const clock = age.locator('svg')
    await expect(clock).toBeVisible()
    expect(Math.abs((await boxCenter(clock)).y - title.y)).toBeLessThanOrEqual(1)
    await expect(age).toHaveCSS('font-size', '11px')
    await clock.hover()
    await expect(page.getByRole('tooltip')).toHaveText(/^(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d+\/\d+\/\d{4},? \d+:\d+:\d+ [AP]M \S+$/u)
    await testInfo.attach('attention-clock', { body: await attentionRow.screenshot(), contentType: 'image/png' })
    expect(Math.abs(dismiss.x - attentionHeaderX)).toBeLessThanOrEqual(1)
    expect(Math.abs(dismiss.y - title.y)).toBeLessThanOrEqual(1)
    await expect(dismissBtn).toHaveCSS('height', '24px')
    await expect(attentionRow).toHaveCSS('height', '42px')

    // 3. Workspaces section (non-scrolling): workspace row, branch row (+ and ...), viewers row, tab actions.
    const wsHeaderX = await headerChevronCenterX('section-header-workspaces_in_progress')
    const wsRow = workspaceRow(page, workspaceId)
    // Measure the text itself. A centered box can still contain right-aligned text.
    async function expectCountAligned(count: Locator) {
      const center = await count.evaluate((element) => {
        const range = document.createRange()
        range.selectNodeContents(element)
        const rect = range.getBoundingClientRect()
        return rect.left + rect.width / 2
      })
      expect(Math.abs(center - wsHeaderX)).toBeLessThanOrEqual(1)
    }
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
    await expectCountAligned(workspaceRow(page, bgWs).getByText('(1)', { exact: true }))
    await expectCountAligned(wsRow.getByText('(3)', { exact: true }))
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
    await expect(wsRow.getByTestId('workspace-title')).toHaveCSS('font-weight', '600')
    await expect(artifactTitle).toHaveCSS('font-weight', '400')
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
    const last = subtree.locator('[data-testid="tab-tree-leaf"]:visible').last()
    await last.click()
    await expect(last).toHaveAttribute('aria-current', 'true')
    const workspaces = sidebarSectionHeader(page, 'workspaces_in_progress')
    const locate = workspaces.getByTestId('workspace-locate')
    for (let attempt = 0; attempt < 2; attempt++) {
      await attentionToggle(page).click()
      await expect(attentionRow).toBeInViewport({ ratio: 0.99 })
      await expect(last).not.toBeInViewport()
      await locate.click()
      await expect(last).toBeFocused()
      await expect(last).toBeInViewport({ ratio: 0.99 })
    }
    await testInfo.attach('located-tab', { body: await workspaces.screenshot(), contentType: 'image/png' })
    const count = wsRow.getByText('(21)', { exact: true })
    await expect(count).toBeVisible()
    await expectCountAligned(count)
    // Force a count wider than the menu without starting hundreds of terminals.
    const wide = await count.evaluate((element) => {
      const normal = element.getBoundingClientRect()
      element.style.fontSize = '24px'
      const enlarged = element.getBoundingClientRect()
      element.style.removeProperty('font-size')
      return {
        left: enlarged.left,
        right: enlarged.right,
        originalLeft: normal.left,
        originalRight: normal.right,
      }
    })
    expect(wide.left).toBeLessThan(wide.originalLeft)
    expect(wide.right).toBeCloseTo(wide.originalRight)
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
        await expectCountAligned(count)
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
