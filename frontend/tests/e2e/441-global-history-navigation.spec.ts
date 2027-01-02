import type { Page } from '@playwright/test'
import { realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test as base } from './fixtures'
import { attentionEntry } from './helpers/backgroundPrompt'
import { browserPane, openNewBrowserTabMenu, waitForBrowserFrame, waitForNewBrowserPaneId } from './helpers/browserTabs'
import { EPISODE_HEADER, jumpToOutlineEpisode, OUTLINE, OUTLINE_CLOSE } from './helpers/chatOutline'
import { RAIL, RAIL_FILLER_MESSAGE, seedOverflowingConversation } from './helpers/chatScrollRail'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import {
  activeWorkspaceRow,
  assistantBubbles,
  chatDistanceFromBottom,
  composerEditor,
  openPaletteWithKeys,
  openWorkspace,
  PLATFORM_MOD,
  tabById,
  tiles,
  userBubbles,
  visibleLauncher,
  visibleOnly,
  waitForAgentStarted,
  waitForControlBanner,
} from './helpers/ui'
import { openProviderAgent, withTestWorkspace } from './helpers/workspace'

async function navigationChordsForPage(page: Page): Promise<{ backKey: string, forwardKey: string }> {
  // Playwright's Desktop Chrome device uses a Windows user agent even on macOS hosts,
  // so shortcut `when` clauses evaluate `platform` from `navigator.userAgent` rather than `process.platform`.
  const browserIsMac = await page.evaluate(() => /Mac|iPod|iPhone|iPad/.test(navigator.userAgent))
  return browserIsMac
    ? { backKey: `${PLATFORM_MOD}+BracketLeft`, forwardKey: `${PLATFORM_MOD}+BracketRight` }
    : { backKey: 'Alt+ArrowLeft', forwardKey: 'Alt+ArrowRight' }
}

const test = base.extend({
  agentWorkingDir: async ({}, use) => {
    const dir = realpathSync(createTestDirectory('hist-nav-repo-'))
    writeFileSync(
      join(dir, 'sample.ts'),
      `${Array.from({ length: 60 }, (_, i) => `export const value_${i + 1} = ${i + 1}`).join('\n')}\n`,
    )
    try {
      await use(dir)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  },
})

async function openTerminalCLI(
  cli: Awaited<ReturnType<typeof mintCLITokenForAdmin>>,
  workspaceId: string,
  workerId: string,
  title: string,
): Promise<string> {
  const result = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--title',
    title,
  ]) as { id: string }
  return result.id
}

test.describe('global history navigation', () => {
  test('round-trips across workspaces, file lines, and an approval jump without clearing skipped unread attention badges prematurely', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId: wsA, agentId: agentA } = authenticatedWorkspace

    // Open a second agent in Workspace A so provisional Back traversal can skip across a non-blocking unread badge.
    const { agentId: unreadAgentA } = await openProviderAgent(leapmuxServer, wsA, {
      provider: AgentProvider.CLAUDE_CODE,
      prefix: 'hist-unread-a',
    })
    await expect(tabById(page, unreadAgentA)).toBeVisible()
    await tabById(page, agentA).click()
    await expect(tabById(page, agentA)).toHaveAttribute('aria-selected', 'true')
    await waitForAgentStarted(page)

    // From Agent A, click a file link to open sample.ts at lines 32..35.
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Link sample.ts lines 32-35.',
      answer: 'Inspect [Sample lines](./sample.ts#L32-L35).',
    })
    await assistantBubbles(page).locator('[data-local-link="./sample.ts#L32-L35"]').first().click()
    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"][aria-selected="true"]').first()
    await expect(fileTab).toBeVisible()
    const fileTabId = (await fileTab.getAttribute('data-tab-id'))!
    expect(fileTabId).toBeTruthy()
    const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
    const selectedLines = fileContent.locator('[data-line][data-selected-line]')
    await expect(selectedLines).toHaveCount(4)
    await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '32')
    await expect(selectedLines.nth(3)).toHaveAttribute('data-line-num', '35')

    // Visit unreadAgentA so the Workspace A trail is Agent A -> sample.ts#L32-L35 -> unreadAgentA.
    await tabById(page, unreadAgentA).click()
    await expect(tabById(page, unreadAgentA)).toHaveAttribute('aria-selected', 'true')

    await withTestWorkspace(leapmuxServer, 'hist-approval-ws-b', async ({ workspaceId: wsB }) => {
      const { agentId: agentB } = await openProviderAgent(leapmuxServer, wsB, {
        provider: AgentProvider.CLAUDE_CODE,
        prefix: 'hist-b',
      }, {
        optionValues: { permissionMode: 'default' },
      })
      const stepStart = await modelScript.queue({
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'hist_perm', 'printf approved > approved.txt'),
        ],
      })
      await runCLI(cli, [
        'agent',
        'send',
        agentB,
        modelScript.prompt('Run bash command requiring approval.'),
      ])
      await modelScript.waitForSteps(stepStart + 1)
      await expect(attentionEntry(page, agentB)).toBeVisible()

      // Jump from Workspace A to Workspace B approval via $mod+Shift+A.
      await page.keyboard.press(`${PLATFORM_MOD}+Shift+a`)
      await expect(activeWorkspaceRow(page)).toHaveAttribute('data-testid', `workspace-item-${wsB}`)
      await waitForControlBanner(page)

      // Finish a background turn on unreadAgentA while viewing Workspace B so unreadAgentA gains a non-blocking unread badge.
      const unreadStart = await modelScript.queue({ text: 'Background summary ready.' })
      await runCLI(cli, [
        'agent',
        'send',
        unreadAgentA,
        modelScript.prompt('Summarize in the background.'),
      ])
      await modelScript.waitForSteps(unreadStart + 1)
      await expect(attentionEntry(page, unreadAgentA)).toBeVisible()
      await expect(attentionEntry(page, unreadAgentA)).toHaveAttribute('data-tier', 'ready')

      // Step back rapidly through unreadAgentA to sample.ts#L32-L35: both unread and approval badges survive provisional traversal.
      const { backKey, forwardKey } = await navigationChordsForPage(page)
      await page.keyboard.press(backKey)
      await expect(activeWorkspaceRow(page)).toHaveAttribute('data-testid', `workspace-item-${wsA}`)
      await expect(tabById(page, unreadAgentA)).toHaveAttribute('aria-selected', 'true')
      await page.keyboard.press(backKey)
      await expect(tabById(page, fileTabId)).toHaveAttribute('aria-selected', 'true')
      await expect(selectedLines).toHaveCount(4)
      await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '32')
      await expect(selectedLines.nth(3)).toHaveAttribute('data-line-num', '35')
      await expect(attentionEntry(page, unreadAgentA)).toBeVisible()
      await expect(tabById(page, unreadAgentA).getByTestId('tab-notification')).toBeVisible()
      await expect(attentionEntry(page, agentB)).toBeVisible()

      // Step back once more to Agent A; skipped unread badge remains intact.
      await page.keyboard.press(backKey)
      await expect(tabById(page, agentA)).toHaveAttribute('aria-selected', 'true')
      await expect(attentionEntry(page, unreadAgentA)).toBeVisible()

      // Step forward cleanly: Agent A -> sample.ts#L32-L35 -> unreadAgentA -> Workspace B approval.
      await page.keyboard.press(forwardKey)
      await expect(tabById(page, fileTabId)).toHaveAttribute('aria-selected', 'true')
      await expect(selectedLines).toHaveCount(4)
      await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '32')

      await page.keyboard.press(forwardKey)
      await expect(tabById(page, unreadAgentA)).toHaveAttribute('aria-selected', 'true')

      await page.keyboard.press(forwardKey)
      await expect(activeWorkspaceRow(page)).toHaveAttribute('data-testid', `workspace-item-${wsB}`)
      await waitForControlBanner(page)

      // Allow Claude Code teardown turns when closing agentB with its tool approval still pending.
      await modelScript.fallback({ text: 'ok' })
    })
  })

  test('focuses an already-visible split tile with a brief focus cue without remounting content and follows a moved tab by tabId', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const termId = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Split Shell')
    const thirdId = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Third Shell')

    await expect(tabById(page, termId)).toBeVisible()
    await expect(tabById(page, thirdId)).toBeVisible()

    // Split horizontally into two tiles and move Split Shell into the second tile.
    await visibleOnly(page.getByTestId('split-vertical')).first().click()
    await expect(tiles(page)).toHaveCount(2)
    const tileIds = await tiles(page).evaluateAll(els => els.map(el => el.getAttribute('data-tile-id') ?? ''))
    const firstTileSelector = `[data-tile-id="${cssAttributeValue(tileIds[0]!)}"]`
    const secondTileId = tileIds[1]!
    const secondTileSelector = `[data-tile-id="${cssAttributeValue(secondTileId)}"]`
    await runCLI(cli, ['tab', 'move', termId, '--tile', secondTileId])

    // Stamp a DOM marker on the agent tab's tile content to prove Back does not remount it.
    await tabById(page, agentId).click()
    await expect(composerEditor(page)).toBeVisible()
    const firstTileContentSelector = `${firstTileSelector} [data-tile-content]`
    await page.evaluate((selector) => {
      const el = document.querySelector(selector) as (HTMLElement & { __navMarker?: string }) | null
      if (el)
        el.__navMarker = 'intact'
    }, firstTileContentSelector)

    // Switch focus to Split Shell in tile 2, observe the 250ms --ring focus cue on tile 1, then click Back.
    const firstTile = page.locator(firstTileSelector)
    const secondTile = page.locator(secondTileSelector)
    await tabById(page, termId).click()
    await expect(tabById(page, termId)).toHaveAttribute('aria-selected', 'true')
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)

    await page.evaluate((selector) => {
      type CueTile = HTMLElement & {
        __navCueObserved?: boolean
        __navCueShadow?: string
        __navCueObserver?: MutationObserver
      }
      const tile = document.querySelector(selector) as CueTile | null
      if (!tile)
        return
      const record = () => {
        if (tile.getAttribute('data-nav-focus-cue') !== 'true')
          return false
        tile.__navCueObserved = true
        tile.__navCueShadow = getComputedStyle(tile, '::after').boxShadow
        return true
      }
      tile.__navCueObserved = false
      tile.__navCueShadow = ''
      if (record())
        return
      const observer = new MutationObserver(() => {
        if (record())
          observer.disconnect()
      })
      observer.observe(tile, { attributes: true, attributeFilter: ['data-nav-focus-cue'] })
      tile.__navCueObserver = observer
    }, firstTileSelector)

    // Use the titlebar Back button because Split Shell is a focused Terminal (where Alt+Left yields to xterm on Linux).
    await page.getByTestId('nav-back-button').click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)
    const { markerIntact, cueObserved, cueShadow } = await page.evaluate(({ contentSelector, tileSelector }) => {
      type CueTile = HTMLElement & {
        __navCueObserved?: boolean
        __navCueShadow?: string
        __navCueObserver?: MutationObserver
      }
      const content = document.querySelector(contentSelector) as (HTMLElement & { __navMarker?: string }) | null
      const tile = document.querySelector(tileSelector) as CueTile | null
      tile?.__navCueObserver?.disconnect()
      return {
        markerIntact: content?.__navMarker,
        cueObserved: Boolean(tile?.__navCueObserved),
        cueShadow: tile?.__navCueShadow ?? '',
      }
    }, { contentSelector: firstTileContentSelector, tileSelector: firstTileSelector })
    expect(markerIntact).toBe('intact')
    expect(cueObserved).toBe(true)
    expect(cueShadow).toContain('inset')
    expect(cueShadow).toContain('2px')
    await expect(firstTile).not.toHaveAttribute('data-nav-focus-cue', 'true')

    // Move Third Shell from tile 1 to tile 2 after visiting it, visit Agent, and Back follows Third Shell by tabId.
    await tabById(page, thirdId).click()
    await tabById(page, agentId).click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await runCLI(cli, ['tab', 'move', thirdId, '--tile', secondTileId])
    const movedThirdTab = secondTile.locator(`[data-testid="tab"][data-tab-id="${cssAttributeValue(thirdId)}"]`)
    await expect(movedThirdTab).toBeVisible()
    const { backKey } = await navigationChordsForPage(page)
    await page.keyboard.press(backKey)
    await expect(movedThirdTab).toHaveAttribute('aria-selected', 'true')
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)
  })

  test('skips closed tabs silently and repairs active-tab close in place preserving Forward', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    // Place [agentId, sibling, tabB] in tile 1 and tabC in tile 2 so that closing active agentId
    // heals tile 1 to sibling (the only remaining tab in tile 1) rather than MRU-promoting Forward target tabC.
    const sibling = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Sibling S')
    const tabB = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Tab B')
    const tabC = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Tab C')
    await expect(tabById(page, sibling)).toBeVisible()
    await expect(tabById(page, tabB)).toBeVisible()
    await expect(tabById(page, tabC)).toBeVisible()

    await visibleOnly(page.getByTestId('split-vertical')).first().click()
    await expect(tiles(page)).toHaveCount(2)
    const tileIds = await tiles(page).evaluateAll(els => els.map(el => el.getAttribute('data-tile-id') ?? ''))
    const firstTile = page.locator(`[data-tile-id="${cssAttributeValue(tileIds[0]!)}"]`)
    const secondTile = page.locator(`[data-tile-id="${cssAttributeValue(tileIds[1]!)}"]`)
    await runCLI(cli, ['tab', 'move', tabC, '--tile', tileIds[1]!])

    // Visit A -> B -> C.
    await tabById(page, agentId).click()
    await tabById(page, tabB).click()
    await tabById(page, tabC).click()
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)

    // Close B -> Back from C lands directly on A (skipping closed B) and transfers focus back to tile 1.
    // Use the titlebar Back button because Tab C is a focused Terminal (where Alt+Left yields to xterm on Linux).
    await runCLI(cli, ['tab', 'close', tabB])
    await expect(tabById(page, tabB)).toHaveCount(0)
    await page.getByTestId('nav-back-button').click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)

    // Forward button is still enabled (pointing at C). Close active tab A -> repairs to sibling while preserving Forward to C.
    await expect(page.getByTestId('nav-forward-button')).not.toHaveAttribute('aria-disabled', 'true')
    await runCLI(cli, ['tab', 'close', agentId])
    await expect(tabById(page, agentId)).toHaveCount(0)
    await expect(tabById(page, sibling)).toHaveAttribute('aria-selected', 'true')
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)

    await page.getByTestId('nav-forward-button').click()
    await expect(tabById(page, tabC)).toHaveAttribute('aria-selected', 'true')
    await expect(secondTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(firstTile.and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)
    await expect(page.getByTestId('nav-forward-button')).toHaveAttribute('aria-disabled', 'true')
  })

  test('handles multi-landmark chat jumps and rapid Back/Forward cancellation without stale jump-back', async ({
    page,
    authenticatedWorkspace,
    modelScript,
  }) => {
    void authenticatedWorkspace
    const originalViewport = page.viewportSize()
    if (!originalViewport)
      throw new Error('Missing viewport size.')

    try {
      await page.setViewportSize({ width: 960, height: 380 })
      await seedOverflowingConversation(page, modelScript, 4, ['Alpha', 'Bravo', 'Charlie', 'Delta'])

      const header = visibleOnly(page.locator(EPISODE_HEADER))
      await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)

      // Jump across distant chat landmarks: bottom (Delta) -> Alpha -> Bravo.
      await jumpToOutlineEpisode(page, 'Alpha')
      await expect(header).toContainText('Alpha')
      await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
      await expect.poll(() => chatDistanceFromBottom(page)).toBeGreaterThan(40)

      await jumpToOutlineEpisode(page, 'Bravo')
      await expect(header).toContainText('Bravo')
      await expect(userBubbles(page).filter({ hasText: 'Bravo' }).first()).toBeInViewport()
      await visibleOnly(page.locator(OUTLINE_CLOSE)).click()
      await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)

      // Rapid Back -> Back -> Forward cancels intermediate seeks and settles cleanly on Alpha.
      const backBtn = page.getByTestId('nav-back-button')
      const fwdBtn = page.getByTestId('nav-forward-button')
      await backBtn.click()
      await backBtn.click()
      await fwdBtn.click()

      await expect(header).toContainText('Alpha')
      await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
      await expect.poll(() => chatDistanceFromBottom(page)).toBeGreaterThan(40)

      // Stepping Back once more returns to the bottom (Delta); Forward twice returns to Bravo.
      await backBtn.click()
      await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)

      await fwdBtn.click()
      await expect(header).toContainText('Alpha')
      await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
      await fwdBtn.click()
      await expect(userBubbles(page).filter({ hasText: 'Bravo' }).first()).toBeInViewport()
      await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).not.toBeInViewport()
    }
    finally {
      await page.setViewportSize(originalViewport)
    }
  })

  test('preserves chat landmark and file line semantic anchors across page reload', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const originalViewport = page.viewportSize()
    if (!originalViewport)
      throw new Error('Missing viewport size.')

    try {
      await page.setViewportSize({ width: 960, height: 380 })
      await waitForAgentStarted(page)

      // Build an overflowing conversation where the earliest turn links to sample.ts#L32-L35.
      await sendScriptedMarkdownTurn(page, modelScript, {
        prompt: `Alpha. ${RAIL_FILLER_MESSAGE}`,
        answer: 'Inspect [Sample lines](./sample.ts#L32-L35).',
      })
      await sendScriptedTurn(page, modelScript, { prompt: `Bravo. ${RAIL_FILLER_MESSAGE}`, answer: 'ok' })
      await sendScriptedTurn(page, modelScript, { prompt: `Charlie. ${RAIL_FILLER_MESSAGE}`, answer: 'ok' })
      await expect(visibleOnly(page.locator(RAIL))).toBeVisible()

      // Jump to Alpha, then open sample.ts#L32-L35 from Alpha's reply, then move to a terminal tab.
      const header = visibleOnly(page.locator(EPISODE_HEADER))
      await jumpToOutlineEpisode(page, 'Alpha')
      await expect(header).toContainText('Alpha')
      await visibleOnly(page.locator(OUTLINE_CLOSE)).click()
      await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)
      await expect.poll(() => chatDistanceFromBottom(page)).toBeGreaterThan(40)

      await assistantBubbles(page).locator('[data-local-link="./sample.ts#L32-L35"]').first().click()
      const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"][aria-selected="true"]').first()
      await expect(fileTab).toBeVisible()
      const fileTabId = (await fileTab.getAttribute('data-tab-id'))!
      const fileContent = page.locator('[data-testid="file-viewer-content"]:visible').first()
      const selectedLines = fileContent.locator('[data-line][data-selected-line]')
      await expect(selectedLines).toHaveCount(4)
      await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '32')
      await expect(selectedLines.nth(3)).toHaveAttribute('data-line-num', '35')

      const shellId = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Reload Shell')
      await tabById(page, shellId).click()
      await expect(tabById(page, shellId)).toHaveAttribute('aria-selected', 'true')

      // Reload the page -> Back restores sample.ts at lines 32..35, then Back restores Agent at Alpha landmark.
      await page.reload()
      await expect(tabById(page, shellId)).toHaveAttribute('aria-selected', 'true')

      await page.getByTestId('nav-back-button').click()
      await expect(tabById(page, fileTabId)).toHaveAttribute('aria-selected', 'true')
      await expect(selectedLines).toHaveCount(4)
      await expect(selectedLines.nth(0)).toHaveAttribute('data-line-num', '32')
      await expect(selectedLines.nth(3)).toHaveAttribute('data-line-num', '35')

      await page.getByTestId('nav-back-button').click()
      await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
      await expect(header).toContainText('Alpha')
      await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
      await expect.poll(() => chatDistanceFromBottom(page)).toBeGreaterThan(40)
    }
    finally {
      await page.setViewportSize(originalViewport)
    }
  })

  test('chains page-first Back/Forward inside embedded Browser tabs and stays on / at stack boundary', async ({
    page,
    authenticatedWorkspace,
    testPages,
  }) => {
    const { agentId } = authenticatedWorkspace
    await tabById(page, agentId).click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')

    // Open the Browser tab at form.html (Chromium starts at about:blank then navigates to form.html).
    await openNewBrowserTabMenu(page)
    const launcher = visibleLauncher(page)
    await launcher.getByRole('textbox', { name: 'URL', exact: true }).fill(testPages.url('form.html'))
    await launcher.getByRole('button', { name: 'Open', exact: true }).click()
    const browserTabId = await waitForNewBrowserPaneId(page, new Set())
    const pane = browserPane(page, browserTabId)
    await waitForBrowserFrame(page, browserTabId, 0)
    const urlInput = pane.getByTestId('browser-url')
    await expect(urlInput).toHaveValue(testPages.url('form.html'))

    // Navigate the embedded Browser tab to a second page: page history is [about:blank, form.html, color-latency.html].
    await urlInput.fill(testPages.url('color-latency.html'))
    await urlInput.press('Enter')
    await expect(urlInput).toHaveValue(testPages.url('color-latency.html'))
    await expect(pane.getByTestId('browser-back')).toBeEnabled()

    // Focus the Browser pane root (without focusing the URL input) and step Back through page history to its boundary.
    const { backKey, forwardKey } = await navigationChordsForPage(page)
    await pane.focus()
    await page.keyboard.press(backKey)
    await expect(urlInput).toHaveValue(testPages.url('form.html'))
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')

    await pane.focus()
    await page.keyboard.press(backKey)
    await expect(urlInput).toHaveValue('')
    await expect(pane.getByTestId('browser-back')).toBeDisabled()
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')

    // Press Back again at page boundary (canGoBack === false) -> chains out to the Agent tab.
    await pane.focus()
    await page.keyboard.press(backKey)
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')

    // Extra Back at stack boundary must never navigate the SPA away from '/'.
    await page.keyboard.press(backKey)
    expect(new URL(page.url()).pathname).toBe('/')

    // Press Forward -> returns to Browser tab at about:blank, focusing [data-browser-pane].
    await page.keyboard.press(forwardKey)
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')
    await expect(urlInput).toHaveValue('')

    // Press Forward twice -> chains into remote Chromium through form.html and back to color-latency.html.
    await page.keyboard.press(forwardKey)
    await expect(urlInput).toHaveValue(testPages.url('form.html'))
    await page.keyboard.press(forwardKey)
    await expect(urlInput).toHaveValue(testPages.url('color-latency.html'))
  })

  test('drives titlebar arrows, right-click and primary-hold frosted history popover, and Command Palette Navigation History group', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const term1 = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Term One')
    const term2 = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Term Two')

    await tabById(page, agentId).click()
    await tabById(page, term1).click()
    await tabById(page, term2).click()

    const backBtn = page.getByTestId('nav-back-button')
    const fwdBtn = page.getByTestId('nav-forward-button')

    // Boundary Forward arrow uses aria-disabled="true" while Back history exists; right-clicking it opens popover.
    await expect(fwdBtn).toHaveAttribute('aria-disabled', 'true')
    const fwdBox = await fwdBtn.boundingBox()
    if (!fwdBox)
      throw new Error('Forward button has no bounding box.')
    await page.mouse.click(fwdBox.x + fwdBox.width / 2, fwdBox.y + fwdBox.height / 2, { button: 'right' })
    const popover = page.getByTestId('nav-history-popover')
    await expect(popover).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(popover).toBeHidden()

    // Primary press-and-hold on Back arrow opens manual popover and stays open after mouseup; clicking older entry jumps.
    const box = await backBtn.boundingBox()
    if (!box)
      throw new Error('Back button has no bounding box.')
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
    await page.mouse.down({ button: 'left' })
    await expect(popover).toBeVisible()
    await page.mouse.up({ button: 'left' })
    await expect(popover).toBeVisible()

    await popover.getByTestId('nav-history-item').last().click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')

    // Click titlebar Forward arrow to move forward to Term One.
    await fwdBtn.click()
    await expect(tabById(page, term1)).toHaveAttribute('aria-selected', 'true')

    // Focus terminal and open Command Palette: Navigation History sits before Workspaces and tabs, and Go Back is runnable.
    await openPaletteWithKeys(page)
    const palette = page.getByTestId('command-palette')
    await expect(palette).toBeVisible()
    const paletteText = await palette.textContent()
    expect(paletteText).toContain('Navigation History')
    expect(paletteText!.indexOf('Navigation History')).toBeLessThan(paletteText!.indexOf('Workspaces and tabs'))

    const search = palette.getByTestId('command-palette-search')
    await search.fill('Go Back')
    await palette.getByRole('menuitemradio', { name: /^Go Back/u }).first().click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
  })

  test('supports mobile (375 px) empty-tile Go Back, mobile history popover, and TabSheet header arrows', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace
    const termId = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Mobile Shell')
    await tabById(page, agentId).click()
    await tabById(page, termId).click()

    const originalViewport = page.viewportSize()
    if (!originalViewport)
      throw new Error('Missing viewport size.')

    try {
      await page.setViewportSize({ width: 375, height: 812 })
      await expect(page.getByTestId('tab-chip')).toBeVisible()

      // Open TabSheet and use compact header Back arrow to return to agentId.
      await page.getByTestId('tab-chip').click()
      const sheet = page.getByTestId('tab-sheet')
      await expect(sheet).toBeVisible()
      await sheet.getByTestId('tab-sheet-back').click()
      await expect(page.getByTestId('tab-chip')).toContainText('Agent')

      // Open mobile app menu -> tap Navigation History… -> jump to Mobile Shell via mobile popover.
      await visibleOnly(page.getByTestId('app-menu-trigger')).first().click()
      await page.getByTestId('mobile-nav-history').click()
      const popover = page.getByTestId('nav-history-popover')
      await expect(popover).toBeVisible()
      await popover.getByTestId('nav-history-item').first().click()
      await expect(page.getByTestId('tab-chip')).toContainText('Mobile Shell')

      // Open mobile app menu -> tap Go Back -> returns cleanly.
      await visibleOnly(page.getByTestId('app-menu-trigger')).first().click()
      await page.getByTestId('mobile-nav-back').click()
      await expect(page.getByTestId('tab-chip')).toContainText('Agent')

      // Switch to a new empty workspace -> tab chip hides, and app menu Go Back returns cleanly.
      await withTestWorkspace(leapmuxServer, 'mobile-empty-ws', async ({ workspaceId: emptyWs }) => {
        await openWorkspace(page, emptyWs)
        await expect(page.getByTestId('tab-chip')).toHaveCount(0)
        await visibleOnly(page.getByTestId('app-menu-trigger')).first().click()
        await expect(page.getByTestId('mobile-nav-back')).toBeEnabled()
        await page.getByTestId('mobile-nav-back').click()
        await expect(page.getByTestId('tab-chip')).toBeVisible()
      })
    }
    finally {
      await page.setViewportSize(originalViewport)
    }
  })
})
