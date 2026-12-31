import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { attentionEntry } from './helpers/backgroundPrompt'
import { browserPane, openNewBrowserTabMenu, waitForBrowserFrame, waitForNewBrowserPaneId } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { bashToolCall } from './helpers/providerToolCalls'
import { uniqueMarker } from './helpers/shellArguments'
import {
  activeWorkspaceRow,
  assistantBubbles,
  composerEditor,
  openWorkspace,
  PLATFORM_MOD,
  sendMessage,
  tabById,
  tiles,
  visibleLauncher,
  visibleOnly,
  waitForAgentIdle,
  waitForControlBanner,
} from './helpers/ui'
import { openProviderAgent, withTestWorkspace } from './helpers/workspace'

const BACK_KEY = process.platform === 'darwin' ? 'Meta+BracketLeft' : 'Alt+ArrowLeft'
const FORWARD_KEY = process.platform === 'darwin' ? 'Meta+BracketRight' : 'Alt+ArrowRight'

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
  test('round-trips across workspaces and an approval jump without clearing skipped attention badges prematurely', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId: wsA, agentId: agentA } = authenticatedWorkspace

    // Open a second tab in Workspace A so we have a multi-step trail inside Workspace A.
    const termA = await openTerminalCLI(cli, wsA, leapmuxServer.workerId, 'Logs A')
    await expect(tabById(page, termA)).toBeVisible()
    await tabById(page, agentA).click()
    await expect(tabById(page, agentA)).toHaveAttribute('aria-selected', 'true')
    await tabById(page, termA).click()
    await expect(tabById(page, termA)).toHaveAttribute('aria-selected', 'true')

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
      }, { text: 'Done after approval.' })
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

      // Step back twice: Workspace B approval -> Logs A -> Agent A, then forward back to Workspace B approval.
      await page.keyboard.press(BACK_KEY)
      await expect(activeWorkspaceRow(page)).toHaveAttribute('data-testid', `workspace-item-${wsA}`)
      await expect(tabById(page, termA)).toHaveAttribute('aria-selected', 'true')
      await expect(attentionEntry(page, agentB)).toBeVisible()

      // On Linux, Alt+ArrowLeft is yielded to focused xterm terminals; use the titlebar Back arrow when departing a Terminal tab.
      await page.getByTestId('nav-back-button').click()
      await expect(tabById(page, agentA)).toHaveAttribute('aria-selected', 'true')

      await page.keyboard.press(FORWARD_KEY)
      await expect(tabById(page, termA)).toHaveAttribute('aria-selected', 'true')

      await page.getByTestId('nav-forward-button').click()
      await expect(activeWorkspaceRow(page)).toHaveAttribute('data-testid', `workspace-item-${wsB}`)
      await waitForControlBanner(page)
    })
  })

  test('focuses an already-visible split tile without remounting content and follows a moved tab by tabId', async ({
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
    const secondTileId = tileIds[1]!
    await runCLI(cli, ['tab', 'move', termId, '--tile', secondTileId])

    // Stamp a DOM marker on the agent tab's tile content to prove Back does not remount it.
    await tabById(page, agentId).click()
    await expect(composerEditor(page)).toBeVisible()
    const firstTileContentSelector = `[data-tile-id="${cssAttributeValue(tileIds[0]!)}"] [data-tile-content]`
    await page.evaluate((selector) => {
      const el = document.querySelector(selector) as (HTMLElement & { __navMarker?: string }) | null
      if (el)
        el.__navMarker = 'intact'
    }, firstTileContentSelector)

    // Switch focus to Split Shell in tile 2, then press Back -> focuses tile 1 without remounting.
    await tabById(page, termId).click()
    await expect(tabById(page, termId)).toHaveAttribute('aria-selected', 'true')

    await page.keyboard.press(BACK_KEY)
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
    const markerIntact = await page.evaluate((selector) => {
      const el = document.querySelector(selector) as (HTMLElement & { __navMarker?: string }) | null
      return el?.__navMarker
    }, firstTileContentSelector)
    expect(markerIntact).toBe('intact')

    // Move Third Shell from tile 1 to tile 2 after visiting it, navigate back to agent, and Forward follows it by tabId.
    await tabById(page, thirdId).click()
    await tabById(page, agentId).click()
    await runCLI(cli, ['tab', 'move', thirdId, '--tile', secondTileId])
    await page.keyboard.press(BACK_KEY)
    await expect(tabById(page, thirdId)).toHaveAttribute('aria-selected', 'true')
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
    await runCLI(cli, ['tab', 'move', tabC, '--tile', tileIds[1]!])

    // Visit A -> B -> C.
    await tabById(page, agentId).click()
    await tabById(page, tabB).click()
    await tabById(page, tabC).click()

    // Close B -> Back from C lands directly on A (skipping closed B).
    // Use the titlebar Back button because Tab C is a focused Terminal (where Alt+Left yields to xterm on Linux).
    await runCLI(cli, ['tab', 'close', tabB])
    await expect(tabById(page, tabB)).toHaveCount(0)
    await page.getByTestId('nav-back-button').click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')

    // Forward button is still enabled (pointing at C). Close active tab A -> repairs to sibling while preserving Forward to C.
    await expect(page.getByTestId('nav-forward-button')).not.toHaveAttribute('aria-disabled', 'true')
    await runCLI(cli, ['tab', 'close', agentId])
    await expect(tabById(page, agentId)).toHaveCount(0)
    await expect(tabById(page, sibling)).toHaveAttribute('aria-selected', 'true')

    await page.getByTestId('nav-forward-button').click()
    await expect(tabById(page, tabC)).toHaveAttribute('aria-selected', 'true')
  })

  test('handles rapid chat landmark Back/Forward cancellation and preserves trail across reload', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId, agentId } = authenticatedWorkspace

    const marker1 = uniqueMarker('HISTTURN1')
    const marker2 = uniqueMarker('HISTTURN2')
    const start1 = await modelScript.queue({ text: marker1 })
    await sendMessage(page, modelScript.prompt('First prompt for history.'))
    await modelScript.waitForSteps(start1 + 1)
    await waitForAgentIdle(page)
    await expect(assistantBubbles(page).filter({ hasText: marker1 }).first()).toBeVisible()

    const start2 = await modelScript.queue({ text: marker2 })
    await sendMessage(page, modelScript.prompt('Second prompt for history.'))
    await modelScript.waitForSteps(start2 + 1)
    await waitForAgentIdle(page)
    await expect(assistantBubbles(page).filter({ hasText: marker2 }).first()).toBeVisible()

    // Jump to previous prompt via chat landmark shortcut, then open a second tab and reload.
    await page.keyboard.press(`${PLATFORM_MOD}+Alt+ArrowUp`)
    const shellId = await openTerminalCLI(cli, workspaceId, leapmuxServer.workerId, 'Reload Shell')
    await tabById(page, shellId).click()
    await expect(tabById(page, shellId)).toHaveAttribute('aria-selected', 'true')

    // Rapid Back + Forward settles cleanly without stale jump-back.
    await page.getByTestId('nav-back-button').click()
    await page.getByTestId('nav-forward-button').click()
    await expect(tabById(page, shellId)).toHaveAttribute('aria-selected', 'true')

    // Reload the page and navigate Back -> restores Agent tab from session-persisted trail.
    await page.reload()
    await expect(tabById(page, shellId)).toHaveAttribute('aria-selected', 'true')
    await page.getByTestId('nav-back-button').click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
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
    await pane.focus()
    await page.keyboard.press(BACK_KEY)
    await expect(urlInput).toHaveValue(testPages.url('form.html'))
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')

    await pane.focus()
    await page.keyboard.press(BACK_KEY)
    await expect(urlInput).toHaveValue('')
    await expect(pane.getByTestId('browser-back')).toBeDisabled()
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')

    // Press Back again at page boundary (canGoBack === false) -> chains out to the Agent tab.
    await pane.focus()
    await page.keyboard.press(BACK_KEY)
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')

    // Extra Back at stack boundary must never navigate the SPA away from '/'.
    await page.keyboard.press(BACK_KEY)
    expect(new URL(page.url()).pathname).toBe('/')

    // Press Forward -> returns to Browser tab at about:blank, focusing [data-browser-pane].
    await page.keyboard.press(FORWARD_KEY)
    await expect(tabById(page, browserTabId)).toHaveAttribute('aria-selected', 'true')
    await expect(urlInput).toHaveValue('')

    // Press Forward twice -> chains into remote Chromium through form.html and back to color-latency.html.
    await page.keyboard.press(FORWARD_KEY)
    await expect(urlInput).toHaveValue(testPages.url('form.html'))
    await page.keyboard.press(FORWARD_KEY)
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
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+p`)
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

      // Close both tabs in this workspace -> tab chip hides, open empty workspace in a second workspace and verify app menu Go Back still works.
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
