import type { Locator, Page } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { treeIndentPx } from '../../src/styles/tokens'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { boxCenter } from './helpers/drag'
import { settleFrames, settleTransitions } from './helpers/frames'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { terminalXterm } from './helpers/terminal'
import { assistantBubbles, attentionToggle, branchGroupRow, collapseWorkspaceRow, directoryGroupRow, expandWorkspaceRow, expectSidebarBadgeOverlay, loginViaToken, needsAttentionRows, openWorkspace, selectedTabRow, setInitialBrowserPref, sidebarSectionHeader, viewersGroupRow, waitForWorkspaceReady, workspaceChildren, workspaceRow } from './helpers/ui'
import { createGitRepo, git } from './helpers/worktree'

test.describe('unified flat places and needs attention section', () => {
  test('renders flat checkout, folder, and viewers places, a cross-repo child button, and rejects viewer parents', async ({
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
    await summaryBubble.getByRole('button', { name: 'Turn into Artifact' }).click()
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

    // A child in another checkout keeps its own menu beside the tab icon.
    const childRow = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(childShell.id)}:visible`)
    const location = childRow.getByTestId('tab-tree-child-context')
    await expect(location).toHaveText('')
    await expect(location).toHaveAccessibleName(/flat-places-secondary/u)
    await page.mouse.move(0, 0)
    await test.info().attach('child-checkout', { body: await childRow.screenshot(), contentType: 'image/png' })
    await location.hover()
    await expect(page.getByRole('tooltip')).toContainText('flat-places-secondary')
    await location.click()
    await expect(childRow.getByRole('menuitem', { name: 'Switch to Branch…' })).toBeVisible()
    await expect(artifactTab).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press('Escape')
    await page.mouse.move(0, 0)

    const parentRow = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(parentShell.id)}:visible`)
    const workspace = workspaceRow(page, workspaceId)
    const groupToggle = primaryCheckout.getByRole('button', { name: 'Toggle Group' })
    const workspaceToggle = workspace.getByTestId(`workspace-chevron-${workspaceId}`)
    const x = (element: Locator) => element.evaluate(el => el.getBoundingClientRect().x)
    // The checkout stands directly below its workspace, and each level below it is one step further right.
    expect(await x(groupToggle.locator('svg'))).toBe(await x(workspaceToggle.locator('svg')))
    expect(await x(primaryCheckout.locator('svg').nth(1))).toBe(await x(workspace.getByTestId('workspace-title')))
    expect(await x(parentRow.locator('[data-disclosure] svg')) - await x(groupToggle.locator('svg'))).toBe(treeIndentPx)
    const checkoutLeft = await x(primaryCheckout.getByTestId('checkout-label'))
    expect(await x(parentRow.getByTestId('sidebar-tab-label')) - checkoutLeft).toBe(treeIndentPx)
    expect(await x(location) - checkoutLeft).toBe(2 * treeIndentPx)
    const locationBox = (await location.boundingBox())!
    expect(locationBox.width).toBeLessThanOrEqual(24)
    // A terminal opened with --parent delegates notifications to that parent.
    const attention = childRow.getByTestId('tab-attention-mode')
    await expect(attention).toHaveAttribute('data-attention-mode', 'delegated')
    const attentionBox = (await attention.boundingBox())!
    expect(attentionBox.x - checkoutLeft).toBe(2 * treeIndentPx + locationBox.width + 4)
    expect(await x(childRow.getByTestId('sidebar-tab-label'))).toBe(attentionBox.x + attentionBox.width + 4)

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

    // Viewer tabs cannot be parents: UI context menu hides "New Child Tab…", keeps "Jump to source agent", and CLI refuses set-parent.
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

    await viewersRow.getByRole('button', { name: 'Toggle Group' }).click()
    await expectSidebarBadgeOverlay(viewersRow, viewersRow.locator('.badge'), viewersRow.getByTestId('viewers-row-menu-trigger'))
    await page.mouse.move(0, 0)
    await expect(viewersRow.getByTestId('viewers-row-menu-trigger')).toHaveCSS('opacity', '0')
    await test.info().attach('viewers-count', { body: await viewersRow.screenshot(), contentType: 'image/png' })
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

      // The two clients share the updates but have different sound settings.
      await setInitialBrowserPref(peer, leapmuxServer.adminUserId, 'turnEndSound', 'none')
      await peer.reload()
      await waitForWorkspaceReady(peer)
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

      for (const client of [page, peer]) {
        const bell = attentionToggle(client)
        const muted = client === peer
        const icon = muted ? 'lucide-bell-off' : 'lucide-bell'
        const suffix = muted ? ' · Sound muted' : ''
        for (const expanded of [true, false]) {
          const action = expanded ? 'Hide Updates' : 'Show Updates'
          await client.mouse.move(600, 400)
          await expect(bell).toHaveAccessibleName(`${action} (1)${suffix}`)
          await expect(bell).toHaveAttribute('aria-expanded', String(expanded))
          await expect(bell.locator('svg')).toContainClass(icon)
          await expect(bell).toHaveText('1')
          await expect(needsAttentionRows(client)).toHaveCount(expanded ? 1 : 0)
          const transparent = 'rgba(0, 0, 0, 0)'
          if (expanded)
            await expect(bell).not.toHaveCSS('background-color', transparent)
          else
            await expect(bell).toHaveCSS('background-color', transparent)
          await bell.hover()
          await expect(client.getByRole('tooltip')).toHaveText(action + suffix)
          await bell.click()
        }
      }

      const row = needsAttentionRows(page).filter({ hasText: 'Deploy shell' })
      await expect(row).toHaveCount(1)
      await expect(row).toContainText('Background WS')
      const peerRow = needsAttentionRows(peer).filter({ hasText: 'Deploy shell' })
      await expect(peerRow).toHaveCount(1)
      await expect(peerRow).toContainText('Background WS')

      await page.bringToFront()
      const details = row.locator('[data-attention-open]')
      const timestamp = await details.getAttribute('aria-description')
      expect(timestamp).toBeTruthy()
      const descriptions = await details.evaluateHandle((el) => {
        const seen: string[] = []
        const observer = new MutationObserver((records) => {
          for (const record of records) {
            if (record.oldValue)
              seen.push(record.oldValue)
          }
        })
        observer.observe(el, { attributes: true, attributeFilter: ['aria-describedby'], attributeOldValue: true })
        return { seen, observer }
      })
      await details.locator('svg[class*="lucide-clock"]').hover()
      await expect(page.getByRole('tooltip')).toHaveText(timestamp!)
      expect(await descriptions.evaluate(({ seen, observer }) => {
        observer.disconnect()
        return seen
      })).toEqual([])
      await descriptions.dispose()
      await row.getByTestId('needs-attention-reason').hover()
      await expect(page.getByRole('tooltip')).toContainText('Deploy shell')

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
    await bubble.getByRole('button', { name: 'Turn into Artifact' }).click()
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

    // 1. Workers section (Worker row actionSlot button and resting StatusDot).
    const workersHeaderX = await headerChevronCenterX('section-header-workers')
    const workerRow = page.locator('[data-testid="section-header-workers"] [data-testid="worker-row"]:visible').first()
    const workerDotX = await centerXOf(workerRow.locator('[data-status]').first())
    expect(Math.abs(workerDotX - workersHeaderX), `Workers dot (${workerDotX}) vs header (${workersHeaderX})`).toBeLessThanOrEqual(1)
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
    await expect(wsRow.locator('.badge[data-variant="secondary"][data-tab-count="3"]')).toHaveCSS('opacity', '1')
    await expectCountAligned(workspaceRow(page, bgWs).locator('.badge[data-variant="secondary"][data-tab-count="1"]'))
    await expectCountAligned(wsRow.locator('.badge[data-variant="secondary"][data-tab-count="3"]'))

    // Align tab-row and collapsed place-row notification dots with Workers' StatusDot and header chevron.
    await expandWorkspaceRow(page, bgWs)
    const bgSubtree = workspaceChildren(page, bgWs)
    const bgLeaf = bgSubtree.locator('[data-testid="tab-tree-leaf"]:visible').filter({ hasText: 'Finished shell' }).first()
    const bgLeafDot = bgLeaf.getByTestId('sidebar-tab-notification')
    await expect(bgLeafDot).toBeVisible()
    await expect(bgLeafDot).toHaveCSS('opacity', '1')
    const bgLeafDotX = await centerXOf(bgLeafDot)
    expect(Math.abs(bgLeafDotX - workerDotX), `Sidebar notification dot (${bgLeafDotX}) vs worker dot (${workerDotX})`).toBeLessThanOrEqual(1)
    expect(Math.abs(bgLeafDotX - wsHeaderX), `Sidebar notification dot (${bgLeafDotX}) vs header (${wsHeaderX})`).toBeLessThanOrEqual(1)
    await bgLeaf.hover()
    await expect(bgLeafDot).toHaveCSS('opacity', '0')
    await expect(bgLeaf.getByTestId('workspace-tab-menu-trigger')).toHaveCSS('opacity', '1')

    // With a second folder, each place of the workspace has a row of its own.
    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      bgWs,
      '--worker',
      workerId,
      '--dir',
      dataDir,
      '--title',
      'Second place',
    ])
    const bgPlaceRow = branchGroupRow(page, bgWs)
    await expect(bgPlaceRow).toContainText('align-repo')
    await bgPlaceRow.click()
    const bgPlaceDot = bgPlaceRow.getByTestId('sidebar-tab-notification')
    await expect(bgPlaceDot).toBeVisible()
    await mainShellLeaf.hover()
    await expect(bgPlaceDot).toHaveCSS('opacity', '1')
    const bgPlaceDotX = await centerXOf(bgPlaceDot)
    expect(Math.abs(bgPlaceDotX - workerDotX), `Collapsed place dot (${bgPlaceDotX}) vs worker dot (${workerDotX})`).toBeLessThanOrEqual(1)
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

    const artifactGeometry = await artifactTitle.evaluate((firstLine) => {
      const row = firstLine.closest('[data-artifact-sidebar-row]')!
      const btn = row.querySelector<HTMLElement>('[data-dropdown-trigger]')!
      const tray = btn.closest('div')!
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
    // Scrolling the tree to its last row must leave the updates in view.
    const bell = attentionToggle(page)
    await expect(attentionRow).toBeInViewport({ ratio: 0.99 })
    await expect(last).toBeInViewport({ ratio: 0.99 })
    await testInfo.attach('pinned-updates', { body: await workspaces.screenshot(), contentType: 'image/png' })
    const panel = workspaces.getByTestId('needs-attention-panel')
    const wsScroller = workspaces.getByTestId('sidebar-section-scroll')
    const initialScroll = await wsScroller.evaluate((el) => {
      el.scrollTop = Math.floor((el.scrollHeight - el.clientHeight) / 2)
      return el.scrollTop
    })
    expect(initialScroll).toBeGreaterThan(0)
    await bell.click()
    await expect(panel).toHaveCSS('height', '0px')
    await expect(last).not.toBeInViewport()
    await bell.click()
    await expect(attentionRow).toBeInViewport({ ratio: 0.99 })
    expect(await wsScroller.evaluate(el => el.scrollTop)).toBe(initialScroll)
    await locate.click()
    await expect(last).toBeFocused()
    await expect(last).toBeInViewport({ ratio: 0.99 })
    await expect(attentionRow).toBeInViewport({ ratio: 0.99 })
    await testInfo.attach('located-tab', { body: await workspaces.screenshot(), contentType: 'image/png' })
    const count = wsRow.locator('.badge[data-variant="secondary"][data-tab-count="21"]')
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

  async function setupUpdateSlides(page: Page, leapmuxServer: ServerInfo, workspaceId: string) {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const background = await createWorkspaceViaAPI(hubUrl, adminToken, 'Build checks')
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    const panel = section.getByTestId('needs-attention-panel')
    const first = workspaceRow(page, workspaceId)
    await expect(first).toBeVisible()
    await expect(panel).toHaveCSS('height', '0px')

    // Read a real intermediate frame of each transition. Seeking the animation
    // avoids depending on how often the host paints while running other tests.
    const samples = await panel.evaluateHandle((el) => {
      const result: {
        height: number
        gap: number
        rowDelayMs: number
        footerOpacity: number | undefined
        rows: { top: number, bottom: number, opacity: number, inert: boolean }[]
      }[] = []
      el.addEventListener('transitionrun', (event) => {
        if (!(event instanceof TransitionEvent) || event.target !== el || event.propertyName !== 'height')
          return
        const animation = el.getAnimations().find(a => a instanceof CSSTransition && a.transitionProperty === 'height')
        if (!animation?.effect)
          return
        const duration = animation.effect.getComputedTiming().duration
        if (typeof duration !== 'number')
          return
        const rowAnimations = el.getAnimations({ subtree: true }).filter(a => !(a instanceof CSSTransition) && a.playState === 'running')
        const rowDelayMs = Math.max(0, ...rowAnimations.map(a => Math.abs(Number(a.currentTime) - Number(animation.currentTime))))
        for (const motion of [animation, ...rowAnimations])
          motion.currentTime = duration / 3
        const box = el.getBoundingClientRect()
        const footer = el.querySelector('[data-testid="needs-attention-footer"]')
        result.push({
          height: box.height,
          rowDelayMs,
          footerOpacity: footer
            ? Number(getComputedStyle(footer).opacity)
            : undefined,
          gap: el.nextElementSibling!.getBoundingClientRect().top - box.bottom,
          rows: Array.from(el.querySelectorAll<HTMLElement>('[data-testid="needs-attention-row"], [data-testid="needs-attention-exit"]'), (row) => {
            const rect = row.getBoundingClientRect()
            return {
              top: rect.top - box.top,
              bottom: rect.bottom - box.top,
              opacity: Number(getComputedStyle(row).opacity),
              inert: row.inert,
            }
          }).sort((a, b) => a.top - b.top),
        })
      })
      return result
    })
    const panelHeight = () => panel.evaluate(el => el.getBoundingClientRect().height)
    const finishSlide = async (before: number, after: number, checkFooter = false) => {
      await expect.poll(panelHeight).toBeCloseTo(after, 0)
      // Easing can bring the panel within half a pixel of its target while
      // the rows are still moving. Read their resting positions only after
      // the last animation has completed or been canceled.
      await panel.evaluate(async (el) => {
        const animations = el.getAnimations({ subtree: true }).filter(a => !(a instanceof CSSTransition) || ['height', 'transform'].includes(a.transitionProperty))
        await Promise.allSettled(animations.map(a => a.finished))
      })
      const sample = await samples.evaluate(values => values.at(-1))
      expect(sample?.height).toBeGreaterThan(Math.min(before, after))
      expect(sample?.height).toBeLessThan(Math.max(before, after))
      expect(sample?.gap).toBe(0)
      expect(sample?.rowDelayMs).toBeLessThan(1)
      if (checkFooter) {
        expect(sample?.footerOpacity).toBeGreaterThan(0)
        expect(sample?.footerOpacity).toBeLessThan(1)
      }
      await samples.evaluate((values) => {
        values.length = 0
      })
      return sample!.rows
    }
    const openShell = (index: number) => runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      background,
      '--worker',
      workerId,
      '--dir',
      dataDir,
      '--title',
      `Build ${index}`,
    ]) as Promise<{ id: string }>
    const send = async (shell: { id: string }, input: string, count: number) => {
      await runCLI(cli, [
        'terminal',
        'send',
        shell.id,
        input,
        '--key',
        'enter',
      ])
      await expect(attentionToggle(page)).toHaveText(String(count))
    }
    const exitShell = async (index: number, count = index) => send(await openShell(index), 'exit', count)
    const list = panel.getByTestId('needs-attention-list')
    const naturalHeight = () => list.evaluate(el => el.getBoundingClientRect().height)
    const rowTop = (index: number) => list.getByTestId('needs-attention-row').nth(index).evaluate(row => row.getBoundingClientRect().top - row.parentElement!.getBoundingClientRect().top)
    return {
      section,
      first,
      panel,
      list,
      panelHeight,
      samples,
      naturalHeight,
      rowTop,
      finishSlide,
      openShell,
      send,
      exitShell,
    }
  }

  test('slides updates above the workspace list and scrolls an expanded queue independently', async ({ page, authenticatedWorkspace, leapmuxServer }, testInfo) => {
    // The list takes at most half of the section: the four preview rows must fit while seven expanded rows must overflow.
    await page.setViewportSize({ width: 1280, height: 800 })
    const { section, first, panel, list, panelHeight, samples, naturalHeight, rowTop, finishSlide, exitShell } = await setupUpdateSlides(page, leapmuxServer, authenticatedWorkspace.workspaceId)
    const tree = section.getByTestId('sidebar-section-scroll')
    await exitShell(1)
    const one = await naturalHeight()
    await finishSlide(0, one)
    const firstTop = await rowTop(0)
    await exitShell(2)
    const two = await naturalHeight()
    expect(two).toBeGreaterThan(one)
    const entering = await finishSlide(one, two)
    const secondTop = await rowTop(1)
    const checkMovingRows = (rows: Awaited<ReturnType<typeof finishSlide>>, leaving: boolean) => {
      expect(rows).toHaveLength(2)
      const [changing, survivor] = rows
      expect(changing!.opacity).toBeGreaterThan(0)
      expect(changing!.opacity).toBeLessThan(1)
      expect(changing!.inert).toBe(leaving)
      expect(changing!.bottom).toBeLessThanOrEqual(survivor!.top)
      expect(survivor!.opacity).toBe(1)
      expect(survivor!.top).toBeGreaterThan(firstTop)
      expect(survivor!.top).toBeLessThan(secondTop)
    }
    checkMovingRows(entering, false)
    await attentionToggle(page).click()
    await finishSlide(two, 0)
    await expect(list).toHaveCount(0)
    await expect(attentionToggle(page)).toHaveText('2')
    await attentionToggle(page).click()
    await finishSlide(0, two)

    const dismiss = panel.getByTestId('needs-attention-dismiss').first()
    // The buttons wait after the entries moved, and `press` does not wait for a button that is off.
    await expect(dismiss).toBeEnabled()
    await dismiss.press('Enter')
    checkMovingRows(await finishSlide(two, one), true)
    await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)
    await expect(panel.locator('[data-attention-open]')).toBeFocused()
    await expect(attentionToggle(page)).toHaveText('1')
    await dismiss.click()
    expect(await finishSlide(one, 0)).toHaveLength(1)
    await expect(list).toHaveCount(0)
    await expect(attentionToggle(page)).toHaveCount(0)

    await page.emulateMedia({ reducedMotion: 'reduce' })
    await exitShell(3, 1)
    await exitShell(4, 2)
    await expect.poll(panelHeight).toBeCloseTo(two, 0)
    const hasMotion = () => panel.evaluate(el => el.getAnimations({ subtree: true })
      .some(a => !(a instanceof CSSTransition) || ['height', 'transform'].includes(a.transitionProperty)))
    expect(await hasMotion()).toBe(false)
    await dismiss.click()
    await expect.poll(panelHeight).toBeCloseTo(one, 0)
    await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)
    expect(await hasMotion()).toBe(false)
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await exitShell(5, 2)
    await finishSlide(one, two)
    await panel.getByTestId('needs-attention-dismiss').last().click()
    const bottomExit = await finishSlide(two, one)
    expect(bottomExit).toHaveLength(2)
    expect(bottomExit[0]!.top).toBeCloseTo(firstTop, 2)
    expect(bottomExit[0]!.opacity).toBe(1)
    expect(bottomExit[1]!.opacity).toBeGreaterThan(0)
    expect(bottomExit[1]!.opacity).toBeLessThan(1)
    await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)

    for (let i = 2; i <= 7; i++)
      await exitShell(i + 4, i)
    const more = panel.getByTestId('needs-attention-show-more')
    const collapsed = await naturalHeight()
    await expect.poll(panelHeight).toBeCloseTo(collapsed, 0)
    await more.click()
    await expect(needsAttentionRows(page)).toHaveCount(7)
    const half = await panel.evaluate(el => el.parentElement!.getBoundingClientRect().height / 2)
    expect(await naturalHeight()).toBeGreaterThan(half)
    await finishSlide(collapsed, half)
    await expect(first).toBeInViewport({ ratio: 0.99 })
    await testInfo.attach('expanded-updates', { body: await section.screenshot(), contentType: 'image/png' })
    await more.scrollIntoViewIfNeeded()
    await expect(more).toBeInViewport({ ratio: 0.99 })
    expect(await tree.evaluate(el => el.scrollTop)).toBe(0)
    await more.click()
    await finishSlide(half, collapsed)
    await attentionToggle(page).click()
    await finishSlide(collapsed, 0)
    await expect(list).toHaveCount(0)

    await page.emulateMedia({ reducedMotion: 'reduce' })
    await attentionToggle(page).click()
    await expect.poll(panelHeight).toBeCloseTo(collapsed, 0)
    expect(await hasMotion()).toBe(false)
    await attentionToggle(page).click()
    await expect(panel).toHaveCSS('height', '0px')
    expect(await samples.jsonValue()).toEqual([])
  })

  test('animates middle updates, overflow and reordering in the preview and expanded list', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    // The list takes at most half of the section, and the five expanded rows must fit in it.
    await page.setViewportSize({ width: 1280, height: 960 })
    const { panel, list, naturalHeight, rowTop, finishSlide, openShell, send, exitShell } = await setupUpdateSlides(page, leapmuxServer, authenticatedWorkspace.workspaceId)
    // An exit outranks activity, so three exited terminals keep the first rows of the preview.
    let one = 0
    for (const [count, index] of [1, 4, 5].entries()) {
      await exitShell(index, count + 1)
      const height = await naturalHeight()
      await finishSlide(one, height)
      one = height
    }
    const above = 2
    const slot = 3
    const firstTop = await rowTop(above)

    // Ring two terminal bells to replace the last preview row without moving the rows above it.
    const older = await openShell(2)
    const newer = await openShell(3)
    const ring = 'printf \'\\a\''
    const more = panel.getByTestId('needs-attention-show-more')
    await send(older, ring, 4)
    const two = await naturalHeight()
    await finishSlide(one, two)
    const secondTop = await rowTop(slot)
    await send(newer, ring, 5)
    await expect(more).toHaveText('Show 1 More')
    const preview = await naturalHeight()
    const checkReplacement = (rows: Awaited<ReturnType<typeof finishSlide>>, inserting: boolean) => {
      expect(rows).toHaveLength(5)
      const [first, upper, lower] = rows.slice(above)
      expect(first!.top).toBeCloseTo(firstTop, 2)
      expect(first!.opacity).toBe(1)
      expect(upper!.inert).toBe(!inserting)
      expect(lower!.inert).toBe(inserting)
      expect(upper!.top).toBeLessThan(secondTop)
      expect(lower!.top).toBeGreaterThan(secondTop)
      expect(upper!.bottom).toBeLessThanOrEqual(lower!.top)
      for (const row of [upper!, lower!]) {
        expect(row.opacity).toBeGreaterThan(0)
        expect(row.opacity).toBeLessThan(1)
      }
    }
    checkReplacement(await finishSlide(two, preview, true), true)
    const middle = needsAttentionRows(page).nth(slot)
    await expect(middle).toContainText('Build 3')
    // The buttons wait after the entries moved, and `press` does not wait for a button that is off.
    await expect(middle.getByTestId('needs-attention-dismiss')).toBeEnabled()
    await middle.getByTestId('needs-attention-dismiss').press('Enter')
    checkReplacement(await finishSlide(preview, two, true), false)
    await expect(middle).toContainText('Build 2')
    await expect(middle.locator('[data-attention-open]')).toBeFocused()

    await send(newer, ring, 5)
    await finishSlide(two, preview, true)

    // A bell can reorder existing updates without changing the panel
    // height. Sample the crossing before the two positions settle.
    const reorder = async (shell: { id: string }) => {
      const swap = await list.evaluateHandle((el, slot) => {
        const sample = { tops: [] as number[], surface: '', front: '' }
        const observer = new MutationObserver(() => {
          observer.disconnect()
          queueMicrotask(() => {
            const rows = Array.from(el.querySelectorAll<HTMLElement>('[data-tab-id]'))
            for (const row of rows) {
              for (const animation of row.getAnimations()) {
                const duration = animation.effect?.getTiming().duration
                if (typeof duration === 'number')
                  animation.currentTime = duration / 6
              }
            }
            const box = el.getBoundingClientRect()
            sample.tops = rows.map(row => row.getBoundingClientRect().top - box.top)
            const crossing = rows[slot]!.getBoundingClientRect()
            const front = document.elementFromPoint(crossing.x + crossing.width / 2, crossing.y + crossing.height / 2)?.closest<HTMLElement>('[data-tab-id]')
            if (front) {
              sample.surface = getComputedStyle(front).backgroundColor
              sample.front = front.dataset.tabId!
            }
          })
        })
        observer.observe(el, { childList: true })
        return sample
      }, slot)
      await send(shell, ring, 5)
      await expect(middle).toHaveAttribute('data-tab-id', shell.id)
      const frame = await swap.jsonValue()
      expect(frame.tops).toHaveLength(5)
      frame.tops = frame.tops.slice(above)
      await expect.poll(() => rowTop(slot)).toBeCloseTo(secondTop, 2)
      await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)
      return frame
    }
    // Promoting a hidden update displaces the last row of the preview downwards.
    for (const shell of [older, newer]) {
      const frame = await reorder(shell)
      expect(frame.tops[0]).toBeCloseTo(firstTop, 2)
      expect(frame.tops[1]).toBeLessThan(secondTop)
      expect(frame.tops[2]).toBeGreaterThan(secondTop)
    }

    await more.click()
    await expect(needsAttentionRows(page)).toHaveCount(5)
    const full = await naturalHeight()
    await finishSlide(preview, full)
    const thirdTop = await rowTop(slot + 1)
    const crossing = await reorder(older)
    expect(crossing.tops[0]).toBeCloseTo(firstTop, 2)
    for (const top of crossing.tops.slice(1)) {
      expect(top).toBeGreaterThan(secondTop)
      expect(top).toBeLessThan(thirdTop)
    }
    expect(crossing.front).toBe(older.id)
    expect(crossing.surface).not.toBe('rgba(0, 0, 0, 0)')
    await middle.getByTestId('needs-attention-dismiss').click()
    const shrunk = await finishSlide(full, two, true)
    expect(shrunk).toHaveLength(5)
    const shrinking = shrunk.slice(above)
    expect(shrinking[1]!.inert).toBe(true)
    expect(shrinking[1]!.opacity).toBeGreaterThan(0)
    expect(shrinking[1]!.opacity).toBeLessThan(1)
    expect(shrinking[2]!.top).toBeGreaterThan(secondTop)
    expect(shrinking[2]!.top).toBeLessThan(thirdTop)
    await expect(middle).toContainText('Build 3')
    await expect(more).toHaveCount(0)

    await page.emulateMedia({ reducedMotion: 'reduce' })
    await send(older, ring, 5)
    await expect(middle).toContainText('Build 2')
    await expect(panel).toHaveCSS('height', `${preview}px`)
    await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)
    await middle.getByTestId('needs-attention-dismiss').click()
    await expect(middle).toContainText('Build 3')
    await expect(panel.getByTestId('needs-attention-footer')).toHaveCount(0)
    await expect(panel.getByTestId('needs-attention-exit')).toHaveCount(0)
  })

  test('scrolls a windowed multi-place Workspaces list smoothly to the bottom without bouncing upward', async ({ page, leapmuxServer }) => {
    const { adminToken, dataDir, hubUrl, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    const repo = createGitRepo(dataDir, 'windowed-scroll-repo')
    const wt = join(dataDir, 'windowed-scroll-wt')
    git(repo, ['worktree', 'add', '-b', 'feat-scroll', wt])

    // Exceed ROW_WINDOW_THRESHOLD (48) across multiple multi-place workspaces so
    // each WorkspaceTabTree runs windowed with multiple Place groups.
    const wsIds: string[] = []
    for (let w = 0; w < 5; w++) {
      const wsId = await createWorkspaceViaAPI(hubUrl, adminToken, `Scroll WS ${w + 1}`)
      wsIds.push(wsId)
      for (let t = 0; t < 14; t++) {
        await runCLI(cli, [
          'terminal',
          'open',
          '--workspace',
          wsId,
          '--worker',
          workerId,
          '--dir',
          t % 3 === 0 ? wt : repo,
          '--title',
          `Tab ${w + 1}-${t + 1}`,
        ])
      }
    }

    await loginViaToken(page, adminToken)
    await openWorkspace(page, wsIds[0]!)
    for (const wsId of wsIds)
      await expandWorkspaceRow(page, wsId)

    const scroller = sidebarSectionHeader(page, 'workspaces_in_progress')
      .locator('[data-testid="sidebar-section-scroll"]:visible')
      .first()
    await expect(scroller).toBeVisible()

    const last = await scroller.locator('[data-testid^="workspace-item-"]:visible').last().getAttribute('data-testid')
    const lastId = last!.slice('workspace-item-'.length)
    await collapseWorkspaceRow(page, lastId)
    await settleTransitions(scroller)
    await scroller.evaluate((el) => {
      el.scrollTop = el.scrollHeight
    })
    await expandWorkspaceRow(page, lastId)
    await settleTransitions(scroller)
    await expect(workspaceRow(page, lastId)).toBeInViewport({ ratio: 0.99 })
    await expect(workspaceChildren(page, lastId).getByTestId('tab-tree-leaf').first()).toBeInViewport({ ratio: 0.99 })

    // Reset to top and record every scroll event so any mid-frame bounce is caught.
    await scroller.evaluate((el) => {
      el.scrollTop = 0
    })
    await settleFrames(page)

    await scroller.evaluate((el) => {
      const tops: number[] = [el.scrollTop]
      ;(window as unknown as { __scrollTops?: number[] }).__scrollTops = tops
      el.addEventListener('scroll', () => {
        tops.push(el.scrollTop)
      }, { passive: true })
    })

    const box = (await scroller.boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)

    // Wheel downward until reaching the bottom (cap iterations to guard against infinite bounce).
    let reachedBottom = false
    for (let i = 0; i < 40; i++) {
      await page.mouse.wheel(0, 120)
      await settleFrames(page)
      const atBottom = await scroller.evaluate(el => el.scrollTop >= el.scrollHeight - el.clientHeight - 1)
      if (atBottom) {
        reachedBottom = true
        break
      }
    }
    const downwardTops = await scroller.evaluate(() => (window as unknown as { __scrollTops?: number[] }).__scrollTops ?? [])
    expect(reachedBottom, 'wheel-down reaches the bottom of the Workspaces scroller').toBe(true)
    const downwardReversals = downwardTops.slice(1).filter((top, i) => top < downwardTops[i]! - 1)
    expect(downwardReversals, `scrollTop must never bounce upward while scrolling down (trace: ${JSON.stringify(downwardTops)})`).toEqual([])

    // Wheel back up to the top and verify upward scrolling stays monotonic as well.
    await scroller.evaluate((el) => {
      ;(window as unknown as { __scrollTops?: number[] }).__scrollTops = [el.scrollTop]
    })
    let reachedTop = false
    for (let i = 0; i < 40; i++) {
      await page.mouse.wheel(0, -120)
      await settleFrames(page)
      const atTop = await scroller.evaluate(el => el.scrollTop <= 1)
      if (atTop) {
        reachedTop = true
        break
      }
    }
    const upwardTops = await scroller.evaluate(() => (window as unknown as { __scrollTops?: number[] }).__scrollTops ?? [])
    expect(reachedTop, 'wheel-up returns to the top of the Workspaces scroller').toBe(true)
    const upwardReversals = upwardTops.slice(1).filter((top, i) => top > upwardTops[i]! + 1)
    expect(upwardReversals, `scrollTop must never bounce downward while scrolling up (trace: ${JSON.stringify(upwardTops)})`).toEqual([])
  })
})
