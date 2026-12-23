import { expect } from '@playwright/test'
import { deferred } from '~/test-support/async'
import { TerminalStatus, WorkerTerminalService } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { withExtraClients } from './helpers/multiClient'
import { openPreferencesAs, setPreferenceScope } from './helpers/preferences'
import { retryUntilPass } from './helpers/retryUntilPass'
import { tabIdSelector } from './helpers/tabSelectors'
import { activeXterm, focusActiveTerminal, getTerminalRows, getTerminalText, terminalXterm, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { agentTabs, createAndReopenEmptyWorkspace, getBrowserPrefValue, openAppAs, openPreferencesDialog, openTerminalLauncher, openTerminalViaUI, openWorkspace, setInitialBrowserPref, setWorkingDir, sidebarLeaves, terminalTabs, visibleOnly } from './helpers/ui'
import { listTerminalsViaAPI, waitForTerminalExitViaAPI, waitForWorkerTabTitle } from './helpers/workerTabs'

/** The notice that the Worker writes after a shell exits with code 0, through its closing bracket. */
const EXITED_NOTICE = '[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]'

test.describe('Terminal', () => {
  test('applies the device font size to open and new terminals and clears the override', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await createAndReopenEmptyWorkspace(page, 'Terminal font size')
    const dialog = page.getByRole('dialog', { name: 'Preferences' })
    await openPreferencesDialog(page, 'terminal')
    await expect(dialog.getByTestId('scope-chip-terminal.fontSize')).toHaveText('Account default')
    await expect(dialog.locator('[data-setting-id^="terminal."]').getByRole('heading')).toHaveText([
      'Terminal font size',
      'Terminal background opacity',
      'Quake terminal position',
      'Quake terminal size',
      'Quake terminal animation',
      'Terminal renderer',
    ])
    await dialog.getByRole('radio', { name: 'DOM', exact: true }).click()
    await dialog.getByLabel('Close').click()

    const launcher = await openTerminalLauncher(page)
    await setWorkingDir(page, leapmuxServer.dataDir)
    await launcher.getByTestId('launch-terminal').click()
    await waitForTerminalReady(page)
    const terminalId = await terminalTabs(page).first().getAttribute('data-tab-id')
    if (!terminalId)
      throw new Error('The open terminal has no ID.')
    await typeInTerminal(page, 'echo FONT_SIZE_""MARKER')
    await waitForTerminalText(page, 'FONT_SIZE_MARKER')
    const rows = activeXterm(page).locator('.xterm-rows')
    await expect(rows).toHaveCSS('font-size', '14px')
    const initialRows = await getTerminalRows(page)
    await openPreferencesDialog(page, 'terminal')
    const size = dialog.getByRole('spinbutton', { name: 'Terminal font size' })
    await expect(size).toHaveValue('14')
    await expect(size).toHaveAccessibleDescription('px')
    await setPreferenceScope(page, 'terminal.fontSize', 'device')
    await size.fill('19.25')
    await expect(rows).toHaveCSS('font-size', '14px')
    await size.press('Enter')
    await expect(rows).toHaveCSS('font-size', '19.25px')
    await expect.poll(() => getTerminalRows(page)).toBeLessThan(initialRows)

    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    await retryUntilPass(async () => {
      const { terminals } = await channel.callWorker(
        leapmuxServer.workerId,
        WorkerTerminalService.method.listTerminals,
        {
          tabIds: [terminalId],
        },
      )
      expect(terminals[0]?.rows).toBe(await getTerminalRows(page))
    })
    await waitForTerminalText(page, 'FONT_SIZE_MARKER')

    await size.press('ArrowUp')
    await size.blur()
    await expect(size).toHaveValue('19.26')
    await expect(rows).toHaveCSS('font-size', '19.26px')
    const rowsWithOverride = await getTerminalRows(page)
    await expect.poll(() => getBrowserPrefValue(page, leapmuxServer.adminUserId, 'terminalFontSize')).toBe(19.26)

    await size.fill('13.005')
    await size.blur()
    await expect(size).toHaveAccessibleDescription('px Use at most 2 decimal places.')
    await expect(size).toHaveAttribute('aria-invalid', 'true')
    await expect(rows).toHaveCSS('font-size', '19.26px')
    await size.fill('0')
    await size.blur()
    await expect(dialog.getByText('Enter a size from 6 to 100 px.')).toBeVisible()
    await size.clear()
    await size.blur()
    await expect(size).toHaveValue('19.26')
    await expect(size).toHaveAccessibleDescription('px')
    await expect(dialog.getByText('Enter a size from 6 to 100 px.')).toBeHidden()
    await dialog.getByLabel('Close').click()

    await openTerminalViaUI(page)
    await expect(rows).toHaveCSS('font-size', '19.26px')
    await openPreferencesDialog(page, 'terminal')
    await setPreferenceScope(page, 'terminal.fontSize', 'account')
    await expect(size).toHaveValue('14')
    await expect(rows).toHaveCSS('font-size', '14px')
    await expect.poll(() => getBrowserPrefValue(page, leapmuxServer.adminUserId, 'terminalFontSize')).toBeNull()

    const hiddenTerminal = terminalXterm(page, terminalId)
    await expect(hiddenTerminal).toBeHidden()
    await expect(hiddenTerminal.locator('.xterm-rows')).toHaveCSS('font-size', '14px')
    await dialog.getByLabel('Close').click()
    await expect(dialog).toBeHidden()
    await visibleOnly(terminalTabs(page).and(page.locator(tabIdSelector(terminalId)))).first().click()
    await waitForTerminalText(page, 'FONT_SIZE_MARKER')
    await expect.poll(() => getTerminalRows(page)).toBeGreaterThan(rowsWithOverride)
    await retryUntilPass(async () => {
      const { terminals } = await channel.callWorker(
        leapmuxServer.workerId,
        WorkerTerminalService.method.listTerminals,
        {
          tabIds: [terminalId],
        },
      )
      expect(terminals[0]?.rows).toBe(await getTerminalRows(page))
    })
  })

  test('shares the account font size and keeps the device override local', async ({ page, browser, leapmuxServer }) => {
    const dialog = await openPreferencesAs(page, leapmuxServer.adminToken, 'terminal')
    const size = dialog.getByRole('spinbutton', { name: 'Terminal font size' })
    const reset = dialog.getByTestId('setting-reset-terminal.fontSize')
    await expect(dialog.getByTestId('scope-chip-terminal.fontSize')).toHaveText('Account default')
    await expect(size).toHaveValue('14')
    await size.fill('15.25')
    await size.press('Enter')
    await expect(reset).toBeVisible()

    await withExtraClients(browser, leapmuxServer, 1, async ([otherDevice]) => {
      const otherDialog = await openPreferencesAs(otherDevice, leapmuxServer.adminToken, 'terminal')
      const otherSize = otherDialog.getByRole('spinbutton', { name: 'Terminal font size' })
      await expect(otherSize).toHaveValue('15.25')

      await setPreferenceScope(page, 'terminal.fontSize', 'device')
      await expect(size).toHaveValue('15.25')
      await size.fill('14')
      await size.press('Enter')
      await expect.poll(() => getBrowserPrefValue(page, leapmuxServer.adminUserId, 'terminalFontSize')).toBe(14)
      await expect(reset).toBeHidden()

      await otherDevice.reload()
      await expect(otherDialog.getByTestId('scope-chip-terminal.fontSize')).toHaveText('Account default')
      await expect(otherSize).toHaveValue('15.25')

      await page.reload()
      await expect(dialog.getByTestId('scope-chip-terminal.fontSize')).toHaveText('This device')
      await expect(size).toHaveValue('14')
      await setPreferenceScope(page, 'terminal.fontSize', 'account')
      await expect(size).toHaveValue('15.25')
      await reset.click()
      await expect(reset).toBeHidden()
      await expect(size).toHaveValue('14')

      await otherDevice.reload()
      await expect(otherSize).toHaveValue('14')
    })
  })

  test('fits the terminal and PTY after a late font changes cell width', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'stty requires a POSIX terminal')
    void authenticatedWorkspace
    const family = 'Terminal Metrics Test'
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalRenderer', 'canvas')
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'monoFontOverride', {
      enabled: true,
      fonts: [family],
    })
    await page.reload()

    const fontUrl = '/fonts/HackNerdFont-3.003-Regular.woff2?late-terminal-metrics'
    const releaseFont = deferred<void>()
    try {
      const fontRequested = deferred<void>()
      await page.route(url => url.pathname + url.search === fontUrl, async (route) => {
        fontRequested.resolve()
        await releaseFont.promise
        await route.continue()
      })
      await page.addStyleTag({
        content: `@font-face {
          font-family: "${family}";
          src: url("${fontUrl}");
          font-display: swap;
          size-adjust: 150%;
          unicode-range: U+0057;
        }`,
      })

      const terminalId = await openTerminalViaUI(page)
      await waitForTerminalReady(page)
      const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
      const readTerminal = async () => {
        const { terminals } = await channel.callWorker(leapmuxServer.workerId, WorkerTerminalService.method.listTerminals, {
          tabIds: [terminalId],
        })
        const terminal = terminals.find(entry => entry.terminalId === terminalId)
        if (terminal === undefined)
          throw new Error('The worker did not return the open terminal.')
        return terminal
      }
      const readPtySize = async (marker: string) => {
        await typeInTerminal(page, `printf 'LMX_%s=' '${marker}'; stty size`)
        return getTerminalText(page)
      }
      await fontRequested.promise
      const fallbackCols = await retryUntilPass(async () => {
        const terminal = await readTerminal()
        expect(terminal.rows).toBe(await getTerminalRows(page))
        expect(await readPtySize('FALLBACK')).toContain(`LMX_FALLBACK=${terminal.rows} ${terminal.cols}`)
        return terminal.cols
      })
      releaseFont.resolve()
      await expect.poll(() => page.evaluate(family => document.fonts.check(`14px "${family}"`, 'W'), family)).toBe(true)
      await retryUntilPass(async () => {
        const terminal = await readTerminal()
        expect(terminal.cols).toBeLessThan(fallbackCols)
        expect(terminal.rows).toBe(await getTerminalRows(page))
        expect(await readPtySize('LOADED')).toContain(`LMX_LOADED=${terminal.rows} ${terminal.cols}`)
      })
    }
    finally {
      releaseFont.resolve()
    }
  })

  // Closing a terminal that is running something is the case the close guard
  // exists for: the tab strip's X is one click, and the work it kills leaves no
  // trace. The dialog has to name the process, because "something is running"
  // tells a user nothing they can act on.
  test('warns before closing a terminal that is still running a process', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)

    // Backgrounded on purpose: a foreground-process-group probe cannot see this,
    // and it is exactly the work a user loses without a warning.
    await typeInTerminal(page, 'sleep 120 &')
    const tab = visibleOnly(terminalTabs(page)).first()
    const terminalId = await tab.getAttribute('data-tab-id')
    expect(terminalId).toBeTruthy()
    if (!terminalId)
      throw new Error('The terminal tab has no ID.')
    expect(terminalId).toMatch(/^[A-Z0-9]{48}$/i)
    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    // Input echo precedes execution. The child can still be zsh before exec starts sleep.
    const sleepProcess = await retryUntilPass(async () => {
      const response = await channel.callWorker(
        leapmuxServer.workerId,
        WorkerTerminalService.method.inspectTerminalProcesses,
        {
          terminalIds: [terminalId],
        },
      )
      const process = response.terminals
        .find(entry => entry.terminalId === terminalId)
        ?.processes
        .find(process => process.name === 'sleep')
      expect(process, 'the Worker reports the running sleep process').toBeDefined()
      return process!
    })
    await tab.locator('[data-testid="tab-close"]').click()

    const dialog = page.locator('dialog[data-testid="busy-tab-close-dialog"]')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByTestId('busy-processes')).toContainText('sleep')
    await expect(dialog.getByTestId('busy-processes')).toContainText(`pid ${sleepProcess.pid}`)

    // Cancel keeps the tab: a guard that closed anyway would be worse than none.
    await dialog.getByTestId('busy-tab-close-cancel').click()
    await expect(dialog).toBeHidden()
    await expect(visibleOnly(terminalTabs(page))).toHaveCount(1)

    // Then the override. `danger` makes it a two-click ConfirmButton.
    await tab.locator('[data-testid="tab-close"]').click()
    await expect(page.locator('dialog[data-testid="busy-tab-close-dialog"]')).toBeVisible()
    await page.getByTestId('busy-tab-close-confirm').click()
    await page.getByRole('button', { name: 'Confirm?' }).click()
    await expect(visibleOnly(terminalTabs(page))).toHaveCount(0)
  })

  // The mirror. A guard that prompted for every close would pass the test above
  // and make the app unusable.
  test('closes an idle terminal with no prompt', async ({ page, authenticatedWorkspace }) => {
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)

    await visibleOnly(terminalTabs(page)).first().locator('[data-testid="tab-close"]').click()

    await expect(visibleOnly(terminalTabs(page))).toHaveCount(0)
    await expect(page.locator('dialog[data-testid="busy-tab-close-dialog"]')).toBeHidden()
  })

  test('should open a terminal and render xterm', async ({ page, authenticatedWorkspace }) => {
    // Open a new terminal via the tab bar + button
    await openTerminalViaUI(page)

    // Verify terminal tab appears in the unified tab bar
    await expect(terminalTabs(page)).toBeVisible()

    // Verify xterm element is rendered
    await expect(activeXterm(page)).toBeVisible()
  })

  test('follows the terminal theme background instead of xterm.css black', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)

    // Every xterm instance uses allowTransparency so TerminalView's container
    // owns the terminal background and opacity uniformly across tiled,
    // floating, and Quake terminals.
    const viewport = activeXterm(page).locator('.xterm-viewport')
    const viewportBackground = await viewport.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(viewportBackground).toBe('rgba(0, 0, 0, 0)')
    // xterm paints its theme here: the RGB of the palette at zero alpha.
    expect(await activeXterm(page).evaluate(el => getComputedStyle(el).backgroundColor)).toMatch(/^rgba\(\d+, \d+, \d+, 0\)$/)

    const view = page.locator('[data-testid="tile"] [data-testid="terminal-view"]').first()
    expect(await view.evaluate(el => getComputedStyle(el).getPropertyValue('--terminal-opacity').trim())).toBe('90%')
    const painted = await view.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(painted).not.toBe('rgba(0, 0, 0, 0)')
    expect(painted).not.toBe('rgb(0, 0, 0)')

    // The gutter beside the scrollbar shows no line of its own.
    const paintedRulerPixels = await activeXterm(page).locator('.xterm-decoration-overview-ruler').evaluate((el) => {
      const canvas = el as HTMLCanvasElement
      const { data } = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height)
      return data.filter((_, i) => i % 4 === 3).filter(alpha => alpha > 0).length
    })
    expect(paintedRulerPixels).toBe(0)
  })

  test('applies terminal background opacity to tiled and see-through floating terminals', async ({ page, leapmuxServer }) => {
    const readPixel = async (locator: ReturnType<typeof page.locator>) =>
      locator.evaluate((el) => {
        const canvas = document.createElement('canvas')
        canvas.width = 1
        canvas.height = 1
        const ctx = canvas.getContext('2d')
        if (!ctx)
          throw new Error('2D canvas context unavailable')
        ctx.fillStyle = getComputedStyle(el).backgroundColor
        ctx.fillRect(0, 0, 1, 1)
        return [
          ...ctx.getImageData(0, 0, 1, 1).data,
        ]
      })

    await openAppAs(page, leapmuxServer.adminToken)
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'theme', { name: 'catppuccin', mode: 'light' })
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalTheme', { name: 'nord', mode: 'dark' })
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalBackgroundOpacity', 0.5)
    await page.reload()
    await createAndReopenEmptyWorkspace(page, 'Terminal opacity')

    const launcher = await openTerminalLauncher(page)
    await setWorkingDir(page, leapmuxServer.dataDir)
    await launcher.getByTestId('launch-terminal').click()
    await waitForTerminalReady(page)

    // Non-floating tile: TerminalView paints at 50% alpha over the tile's opaque app --background.
    const mainTileContent = page.locator('[data-testid="tile"] [data-tile-content]').first()
    expect(await mainTileContent.getAttribute('data-transparent-content')).toBeNull()
    expect((await readPixel(mainTileContent))[3]).toBe(255)

    const mainView = page.locator('[data-testid="tile"] [data-testid="terminal-view"]').first()
    expect(await mainView.evaluate(el => getComputedStyle(el).getPropertyValue('--terminal-opacity').trim())).toBe('50%')
    const mainViewPixel = await readPixel(mainView)
    expect(mainViewPixel[3]).toBeGreaterThanOrEqual(126)
    expect(mainViewPixel[3]).toBeLessThanOrEqual(129)

    // Pop out into a floating window: both the window shell and its terminal tile content turn transparent.
    await page.getByTestId('pop-out-button').click()
    const floatingWindow = page.getByTestId('floating-window').first()
    await expect(floatingWindow).toBeVisible()
    expect((await readPixel(floatingWindow))[3]).toBe(0)
    expect((await readPixel(floatingWindow.getByTestId('floating-window-titlebar')))[3]).toBe(255)

    const floatingContent = floatingWindow.locator('[data-tile-content]').first()
    await expect(floatingContent).toHaveAttribute('data-transparent-content', 'true')
    expect((await readPixel(floatingContent))[3]).toBe(0)

    const floatingView = floatingWindow.getByTestId('terminal-view').first()
    expect(await floatingView.evaluate(el => getComputedStyle(el).getPropertyValue('--terminal-opacity').trim())).toBe('50%')
    const floatingViewPixel = await readPixel(floatingView)
    expect(floatingViewPixel).toEqual(mainViewPixel)

    // Opening a non-terminal draft tab in the floating window restores an opaque content surface.
    const floatingMenu = floatingWindow
      .locator('[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible')
      .first()
    await floatingMenu.click()
    await page.getByRole('menuitem', { name: 'New Terminal…' }).click()
    await expect(floatingContent).not.toHaveAttribute('data-transparent-content', 'true')
    expect((await readPixel(floatingContent))[3]).toBe(255)
  })

  test('resizes visible terminals back when a desktop client regains user presence from a narrow client', async ({ page, browser, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const workspaceId = await createAndReopenEmptyWorkspace(page, 'Terminal presence resize')

    const launcher = await openTerminalLauncher(page)
    await setWorkingDir(page, leapmuxServer.dataDir)
    await launcher.getByTestId('launch-terminal').click()
    await waitForTerminalReady(page)
    const terminalId = await terminalTabs(page).first().getAttribute('data-tab-id')
    if (!terminalId)
      throw new Error('The open terminal has no ID.')

    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    const readWorkerDims = async () => {
      const { terminals } = await channel.callWorker(
        leapmuxServer.workerId,
        WorkerTerminalService.method.listTerminals,
        {
          tabIds: [terminalId],
        },
      )
      return {
        cols: terminals[0]?.cols ?? 0,
        rows: terminals[0]?.rows ?? 0,
      }
    }

    let desktopDims = { cols: 0, rows: 0 }
    await retryUntilPass(async () => {
      desktopDims = await readWorkerDims()
      expect(desktopDims.cols).toBeGreaterThan(60)
    })

    await withExtraClients(browser, leapmuxServer, 1, async ([mobilePage]) => {
      await mobilePage.setViewportSize({ width: 390, height: 844 })
      await openAppAs(mobilePage, leapmuxServer.adminToken)
      await openWorkspace(mobilePage, workspaceId)
      await waitForTerminalReady(mobilePage)
      await mobilePage.bringToFront()
      await activeXterm(mobilePage).click()

      // Viewing the terminal on the narrow client resizes the Worker PTY down.
      await retryUntilPass(async () => {
        const mobileDims = await readWorkerDims()
        expect(mobileDims.cols).toBeGreaterThan(0)
        expect(mobileDims.cols).toBeLessThan(desktopDims.cols)
      })

      // Returning to the desktop client reclaims user presence and restores desktop dimensions
      // without the desktop viewport itself changing size.
      await page.bringToFront()
      await activeXterm(page).click()
      await retryUntilPass(async () => {
        expect(await readWorkerDims()).toEqual(desktopDims)
      })
    })
  })

  test('should preserve terminal content when switching between tabs', async ({ page, authenticatedWorkspace }) => {
    // Open terminal 1 and type a marker
    await openTerminalViaUI(page)
    await expect(terminalTabs(page)).toBeVisible()
    await typeInTerminal(page, 'echo TERM1MARKER')
    await waitForTerminalText(page, 'TERM1MARKER')

    // Open terminal 2 and type a marker. The helper waits for the xterm of the
    // new terminal, so the typing reaches it.
    await openTerminalViaUI(page)
    await expect(terminalTabs(page)).toHaveCount(2)
    await typeInTerminal(page, 'echo TERM2MARKER')
    await waitForTerminalText(page, 'TERM2MARKER')

    // Switch back to terminal 1 tab (first terminal tab). The text wait reads
    // the active container and retries until the switch lands.
    await terminalTabs(page).first().click()
    await waitForTerminalText(page, 'TERM1MARKER')

    // Switch back to terminal 2 tab (second terminal tab)
    await terminalTabs(page).nth(1).click()
    await waitForTerminalText(page, 'TERM2MARKER')
  })

  test('should keep xterm in alt-screen after page refresh once the ring has wrapped', async ({ page, authenticatedWorkspace }) => {
    // Reproduces the rendering bug the modeTracker fix exists for:
    // toggling alt-screen, then emitting >100 KB of output so the
    // toggle falls out of the worker's retained ring, then refreshing
    // the page. The frontend hydrates xterm via terminal.reset() +
    // write(snapshot). Without the tracker prefix, xterm comes up in
    // main screen and renders the alt-screen body bytes as garbage.

    await openTerminalViaUI(page)

    // Enter alt-screen and push enough printable output to wrap the retained
    // ring. The printed marker must differ from the echoed command text.
    const completionMarker = 'DONE_FILLING'
    const command = 'printf \'\\033[?1049h\'; yes leapmux-altscreen-filler | head -c 150000; printf \'DONE_%s\\n\' FILLING'
    expect(command).not.toContain(completionMarker)
    await typeInTerminal(page, command)
    await waitForTerminalText(page, completionMarker)

    const getBufferType = () =>
      page.evaluate(() => (window as any).__getActiveTerminalBufferType?.() ?? 'normal')

    // Sanity: the terminal is currently in alt screen. If this fails,
    // the test setup is wrong and the post-refresh assertion below
    // would be meaningless.
    expect(await getBufferType()).toBe('alternate')

    await page.reload()
    await expect(terminalTabs(page)).toBeVisible()
    await terminalTabs(page).click()
    await expect(activeXterm(page)).toBeVisible()
    await waitForTerminalText(page, completionMarker)

    // The filler evicted the alt-screen toggle. The tracker's snapshot prefix
    // must restore that mode before xterm consumes the retained output.
    await expect(async () => {
      expect(await getBufferType()).toBe('alternate')
    }).toPass()
  })

  test('should restore terminal screen content after page refresh', async ({ page, authenticatedWorkspace }) => {
    // The helper waits for canonical publication and completed startup.
    await openTerminalViaUI(page)

    // Type a marker and wait for it to appear
    await typeInTerminal(page, 'echo SCREENRESTORE')
    await waitForTerminalText(page, 'SCREENRESTORE')

    // Refresh the page
    await page.reload()

    // Terminal tab should be restored automatically (no mode switch needed)
    // Click on the terminal tab to activate it
    await expect(terminalTabs(page)).toBeVisible()
    await terminalTabs(page).click()

    // Verify xterm is visible (terminal restored from worker)
    await expect(activeXterm(page)).toBeVisible()

    // Verify screen content was restored
    await waitForTerminalText(page, 'SCREENRESTORE')
  })

  test('should terminate shell in worker when terminal tab is closed', async ({ page, authenticatedWorkspace }) => {
    // The helper waits for canonical publication and completed startup.
    await openTerminalViaUI(page)

    // Close the terminal tab (click the x button on the terminal tab)
    await terminalTabs(page).locator('[data-testid="tab-close"]').first().click()

    // Verify no terminal tabs remain
    await expect(terminalTabs(page)).not.toBeVisible()

    // Refresh the page
    await page.reload()

    // Verify no terminal tabs appear (worker killed the shell)
    await expect(terminalTabs(page)).not.toBeVisible()
  })

  test('should keep terminal tab but stop input after shell exits via "exit"', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    // The helper waits for canonical publication and completed startup.
    const terminalId = await openTerminalViaUI(page)
    await expect(terminalTabs(page)).toBeVisible()

    // Type "exit" to terminate the shell
    await typeInTerminal(page, 'exit')

    // Wait until the Worker reports the shell as exited.
    await waitForTerminalExitViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, terminalId)

    // The terminal tab should still be visible (not removed)
    await expect(terminalTabs(page)).toBeVisible()

    // The xterm should still be visible (shows final output)
    await expect(activeXterm(page)).toBeVisible()

    // Verify the terminal no longer accepts input: type something and
    // confirm it does NOT appear in the terminal output.
    //
    // The exited terminal swallows every key but Enter, and Enter restarts
    // the shell. So the proof waits for the restarted shell to echo a marker:
    // terminal output keeps its order, so a typed line that reached any shell
    // shows before that marker. A fixed wait could end before a late echo.
    await expect(terminalTabs(page), 'the tab knows that its shell exited').toHaveAttribute('data-terminal-status', String(TerminalStatus.EXITED))
    await waitForTerminalText(page, EXITED_NOTICE)
    await focusActiveTerminal(page)
    await page.keyboard.type('echo SHOULD_NOT_APPEAR', { delay: 100 })
    await page.keyboard.press('Enter')
    await expect(async () => {
      const text = await getTerminalText(page)
      const afterNotice = text.slice(text.indexOf(EXITED_NOTICE) + EXITED_NOTICE.length)
      expect(afterNotice.trim().length, 'the restarted shell prints its prompt after the exit notice').toBeGreaterThan(0)
    }).toPass()
    await waitForTerminalReady(page)
    expect(await getTerminalText(page)).not.toContain('SHOULD_NOT_APPEAR')

    // Closing the tab manually should work.
    // Use dispatchEvent to avoid Playwright actionability timeout issues
    // when xterm's helper textarea holds focus after the shell exited.
    await terminalTabs(page).locator('[data-testid="tab-close"]').dispatchEvent('click')
    await expect(terminalTabs(page)).not.toBeVisible()
  })

  test('should resize terminal to fit panel dimensions', async ({ page, authenticatedWorkspace }) => {
    // Start with a smaller viewport to get a small initial terminal
    await page.setViewportSize({ width: 900, height: 600 })

    // The helper waits for canonical publication and completed startup.
    await openTerminalViaUI(page)

    // Wait for xterm to initialize with rows
    await expect.poll(() => getTerminalRows(page)).toBeGreaterThan(0)
    const initialRows = await getTerminalRows(page)

    // Resize viewport much larger
    await page.setViewportSize({ width: 1600, height: 1000 })

    // Poll until row count increases (ResizeObserver + fit needs time)
    await expect.poll(() => getTerminalRows(page)).toBeGreaterThan(initialRows)
  })

  test('keeps native dimensions consistent while resizing the viewport', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'stty requires a POSIX terminal')
    void authenticatedWorkspace
    await page.setViewportSize({ width: 900, height: 600 })
    const terminalId = await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    await expect.poll(() => getTerminalRows(page)).toBeGreaterThan(0)
    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    const viewports = [
      { width: 1600, height: 1000 },
      { width: 1000, height: 700 },
      { width: 1400, height: 900 },
    ]
    for (const [index, viewport] of viewports.entries()) {
      const previousRows = await getTerminalRows(page)
      await page.setViewportSize(viewport)
      await expect.poll(() => getTerminalRows(page)).not.toBe(previousRows)
      // The worker record, the browser and the PTY must agree on the new size.
      // All three reads run again until they agree, because `stty size` reads
      // the PTY at command time and the resize ioctl can land after the worker
      // record already reports the new size. A probe that runs once freezes
      // that instant in the buffer, and a wait on its output then burns the
      // whole deadline on text that can never change. Re-reading the record
      // per attempt also keeps the expected size current when the fit is
      // still settling.
      //
      // Input echo holds %s, so only executed output can contain the complete marker.
      await retryUntilPass(async () => {
        const response = await channel.callWorker(
          leapmuxServer.workerId,
          WorkerTerminalService.method.listTerminals,
          {
            tabIds: [terminalId],
          },
        )
        const current = response.terminals.find(entry => entry.terminalId === terminalId)
        if (!current)
          throw new Error('The worker did not return the open terminal.')
        expect(current.rows).toBe(await getTerminalRows(page))
        expect(current.cols).toBeGreaterThan(0)
        await typeInTerminal(page, `printf 'LMX_SIZE_%s=' '${index}'; stty size`)
        expect(await getTerminalText(page)).toContain(`LMX_SIZE_${index}=${current.rows} ${current.cols}`)
      })
    }
  })

  // A shell redraws a command that wraps for each new size, and it erases output when the terminal already has another
  // size by then. Several panels that change at once do that.
  test('keeps the output above a half-typed command when the window changes its size fast', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    const kept = Array.from({ length: 8 }, (_, i) => `KEPT_${i + 1}_LINE`)
    await typeInTerminal(page, 'clear; for i in 1 2 3 4 5 6 7 8; do echo KEPT_"$i"_LINE; done')
    await waitForTerminalText(page, kept.at(-1)!)
    const half = `echo ${'half-typed-'.repeat(8)}`
    await page.keyboard.type(half, { delay: 0 })
    await waitForTerminalText(page, half)

    const original = page.viewportSize()!
    for (const width of [
      820,
      1240,
      860,
      1180,
      900,
      original.width,
    ])
      await page.setViewportSize({ width, height: original.height })

    // The shell echoes this only after it answered every size.
    await page.keyboard.type('ANSWERED', { delay: 0 })
    await waitForTerminalText(page, `${half}ANSWERED`)
    const text = await getTerminalText(page)
    for (const line of kept)
      expect(text).toContain(line)
  })

  // The first line of the prompt takes two rows in the narrow window. The shell moves up by these rows when it redraws
  // the prompt, so it erases output when the terminal joined them before that, and leaves a part of the prompt when the
  // terminal split them before that.
  test('keeps the output and one prompt when a two-line prompt starts or stops to wrap', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const narrow = { width: 900, height: 700 }
    await page.setViewportSize(narrow)
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    // The shell knows its width, so the line is 13 characters too long for this window.
    await typeInTerminal(page, `PS1="PROMPT_START$(printf 'x%.0s' $(seq $((COLUMNS - 9))))PROMPT_END"$'\\n> '`)
    const output = Array.from({ length: 8 }, (_, i) => `KEPT_${i + 1}_LINE`)
    await typeInTerminal(page, 'clear; for i in 1 2 3 4 5 6 7 8; do echo KEPT_"$i"_LINE; done')
    /** The text from the first line of the output on. The helper joins the rows, so a wrapped line reads as one. */
    const textFromOutput = async () => {
      const text = await getTerminalText(page)
      return text.slice(text.indexOf(output[0]!))
    }
    const outputAndPrompt = (typed: string) => new RegExp(`^${output.join('')}PROMPT_STARTx+PROMPT_END> ?${typed}$`)
    await expect.poll(textFromOutput).toMatch(outputAndPrompt(''))

    const screenWidth = async () => (await activeXterm(page).locator('.xterm-screen').boundingBox())!.width
    const narrowWidth = await screenWidth()
    await page.setViewportSize({ width: 1600, height: 700 })
    await expect.poll(screenWidth, 'the terminal takes the wide size').toBeGreaterThan(narrowWidth * 1.2)
    // The shell echoes this after it redrew the prompt.
    await page.keyboard.type('WIDE')
    await waitForTerminalText(page, '> WIDE')
    expect(await textFromOutput()).toMatch(outputAndPrompt('WIDE'))

    await page.setViewportSize(narrow)
    await expect.poll(screenWidth, 'the terminal takes the narrow size again').toBeLessThanOrEqual(narrowWidth)
    await page.keyboard.type('NARROW')
    await waitForTerminalText(page, '> WIDENARROW')
    expect(await textFromOutput()).toMatch(outputAndPrompt('WIDENARROW'))
  })

  test('switching back into a hidden terminal keeps prior content without a blank frame', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await openTerminalViaUI(page)
    await typeInTerminal(page, 'echo KEEP_ON_SWITCH')
    await waitForTerminalText(page, 'KEEP_ON_SWITCH')

    // Cover with the workspace's existing agent tab — demotion must clear nothing.
    const agentTab = agentTabs(page).first()
    await agentTab.click()
    await expect(agentTab).toHaveAttribute('aria-selected', 'true')

    // Queue output while hidden, then switch back and assert both markers without
    // an intervening empty read (retained buffer + ring catch-up).
    const termTab = terminalTabs(page).first()
    await termTab.click()
    await typeInTerminal(page, 'sleep 0.5; echo HIDDEN_OUTPUT')
    await agentTab.click()

    await termTab.click()
    // Immediate: retained buffer still has the pre-hide marker (no blank frame).
    expect(await getTerminalText(page)).toContain('KEEP_ON_SWITCH')
    // Shortly: catch-up / live bytes for what ran while hidden.
    await waitForTerminalText(page, 'HIDDEN_OUTPUT')
  })

  // The query pair is the one that termenv sends, which `gh` uses: the
  // background color, then the cursor position. The shell sends it here and
  // reads no reply, like a program that gave up. A late reply then reaches the
  // prompt as typed text: `11;rgb:0000/0000/00001;1R`.
  test('sends no reply to a query that a hidden terminal printed', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    const terminalId = await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    const agentTab = agentTabs(page).first()
    const terminalTab = terminalTabs(page).first()

    await typeInTerminal(page, String.raw`sleep 2; printf '\033]11;?\033\\\033[6n'; echo QUERY_""SENT`)
    await agentTab.click()
    await expect(agentTab).toHaveAttribute('aria-selected', 'true')
    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    await retryUntilPass(async () => {
      const { terminals } = await channel.callWorker(
        leapmuxServer.workerId,
        WorkerTerminalService.method.listTerminals,
        {
          tabIds: [terminalId],
        },
      )
      expect(new TextDecoder().decode(terminals[0]?.screen)).toContain('QUERY_SENT')
    })
    // The hidden xterm has not received the query, so the catch-up carries it.
    expect(await page.evaluate(id => (window as any).__getTerminalTextById(id) as string, terminalId)).not.toContain('QUERY_SENT')

    await terminalTab.click()
    await waitForTerminalText(page, 'QUERY_SENT')
    // The shell runs this command only when no reply precedes it on the line.
    await typeInTerminal(page, 'echo AFTER_""SWITCH')
    await waitForTerminalText(page, 'AFTER_SWITCH')
    const sent = await page.evaluate(() => (window as any).__getActiveTerminalInputLog() as string)
    expect(sent).not.toContain('rgb:')
    expect(sent).not.toMatch(/\d+;\d+R/)
    expect(await getTerminalText(page)).not.toContain('rgb:')
  })

  test('tells a program the light background and paints inverse text in it', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalTheme', { name: 'catppuccin', mode: 'light' })
    // The DOM renderer paints each run of cells as an element with its own color.
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalRenderer', 'canvas')
    await page.reload()
    await createAndReopenEmptyWorkspace(page, 'Terminal light background')
    const launcher = await openTerminalLauncher(page)
    await setWorkingDir(page, leapmuxServer.dataDir)
    await launcher.getByTestId('launch-terminal').click()
    await waitForTerminalReady(page)

    const background = await page.locator('[data-testid="tile"] [data-testid="terminal-view"]').first().evaluate(el => getComputedStyle(el).getPropertyValue('--terminal-background').trim())
    expect(background).toMatch(/^#[0-9a-f]{6}$/i)
    const channels = background.slice(1).match(/../g)!

    await typeInTerminal(page, String.raw`printf '\033[7mINVERSE_%s\033[0m\n' TEXT`)
    const inverse = activeXterm(page).locator('.xterm-rows span', { hasText: /^INVERSE_TEXT$/ })
    await expect(inverse).toHaveCSS('color', `rgb(${channels.map(channel => Number.parseInt(channel, 16)).join(', ')})`)

    await typeInTerminal(page, String.raw`printf '\033]11;?\033\\'`)
    await expect.poll(() => page.evaluate(() => (window as any).__getActiveTerminalInputLog() as string))
      .toContain(`\x1B]11;rgb:${channels.map(channel => channel.repeat(2)).join('/')}\x1B\\`)
  })

  /**
   * The sidebar tree's rename used to patch the local metadata and stop there:
   * it called `renameAgent` for an agent and NOTHING for a terminal, so a
   * terminal renamed from the sidebar reached no other client and lost the name
   * on the next reload. Both rename affordances now go through one client-side
   * write point.
   *
   * The title carries whitespace the rule folds AND punctuation the rule keeps,
   * so this proves both halves of the agreement: the tab strip shows the
   * cleaned title straight away, and the worker stores that same title rather
   * than the raw one. The worker RPC is what the poll asks -- the tab label
   * alone is optimistic local state.
   *
   * The browser half asserts on `textContent` rather than with `toContainText`.
   * Playwright normalizes whitespace for a string expectation, so
   * `toContainText` trims and collapses BOTH sides: the raw typed title and the
   * folded one compare equal under it, and the assertion passed whether the
   * browser cleaned the title or showed the text the user typed.
   */
  test('a sidebar rename stores the cleaned title on the worker', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const terminalId = await openTerminalViaUI(page)
    const terminalTab = terminalTabs(page)

    const leaf = visibleOnly(sidebarLeaves(page, authenticatedWorkspace.workspaceId).and(page.locator(tabIdSelector(terminalId))))
    await leaf.dblclick()
    const renameInput = leaf.locator('input')
    // Settle the editor BEFORE typing into it, and commit from the keyboard.
    // `locator.press` re-resolves its target, so a re-render between the fill
    // and the press left it waiting on an input that no longer existed -- a
    // timeout in one run out of two. Focus proves the editor is the live one,
    // and `keyboard.press` goes to whatever holds focus without looking the
    // element up again.
    await expect(renameInput).toBeVisible()
    await expect(renameInput).toBeFocused()
    await renameInput.fill('  Build \t $watcher   "1"  ')
    await page.keyboard.press('Enter')

    await expect.poll(
      async () => (await terminalTab.textContent())?.includes('Build $watcher "1"'),
      'the tab strip must show the CLEANED title, with the whitespace run folded',
    ).toBe(true)
    // …and it must not still show the raw text, which the fold rewrote. This is
    // the half a whitespace-normalizing matcher cannot see.
    expect(await terminalTab.textContent()).not.toContain('Build \t $watcher')

    const { hubUrl, adminToken, workerId } = leapmuxServer
    await waitForWorkerTabTitle(
      () => listTerminalsViaAPI(hubUrl, adminToken, workerId, authenticatedWorkspace.workspaceId),
      'Build $watcher "1"',
      'the sidebar rename must reach the worker, holding the cleaned title',
    )
  })
})
