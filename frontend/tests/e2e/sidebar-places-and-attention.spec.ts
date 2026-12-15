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
    await dirRow.getByTestId('folder-row-menu-trigger').click()
    await expect(dirRow.getByTestId('folder-context-menu')).toBeVisible()
    await expect(dirRow.getByTestId('folder-copy-path')).toBeVisible()
    await page.keyboard.press('Escape')

    // Artifact viewer lands in the Viewers Place (`Viewers`) with soft provenance.
    const viewersRow = viewersGroupRow(subtree)
    await expect(viewersRow).toContainText('Viewers')
    const artifactLeaf = subtree.locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(artifactTabId)}:visible`)
    await expect(artifactLeaf).toBeVisible()
    await expect(artifactLeaf.getByTestId('tab-tree-provenance')).toBeVisible()

    // Viewer tabs cannot be parents: UI context menu hides "New child tab…", and CLI refuses set-parent.
    await artifactLeaf.click({ button: 'right' })
    await expect(artifactLeaf.getByRole('menuitem', { name: 'Close', exact: true })).toBeVisible()
    await expect(artifactLeaf.getByRole('menuitem', { name: 'New child tab…' })).toHaveCount(0)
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
})
