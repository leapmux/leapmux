/**
 * A Browser tab that the user opens and drives.
 *
 * The user opens the tab from the new-tab menu or from an empty tile, so the
 * user controls it from the start. Each click and key goes through the pane's
 * canvas to the Worker's Chromium, and the page shows the result in the next
 * screencast frame. The frame is a canvas, so each spec reads the page through
 * `leapmux browser`, which acts as the user.
 */

import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserElementText, browserEval, browserFrameSeq, browserPane, browserRef, browserTabs, clickPageElement, openBrowserPageViaUI, openNewBrowserTabMenu, pageElementBoxOnScreen, pageFrameOnScreen, screenBoxCenter, waitForBrowserFrame, waitForNewBrowserPaneId } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { createTestDirectory } from './helpers/runDirectory'
import { launcherForTile, tabById, visibleLauncher } from './helpers/ui'

/** The `data` of a `get value` of the browser CLI. */
interface BrowserRead {
  value: string
}

/** The `data` of `leapmux browser list`. */
interface BrowserTabList {
  tabs: Array<{ tab_id: string }>
}

test.describe('a Browser tab that the user drives', () => {
  test('opens from the new-tab menu and from an empty tile', async ({ page, authenticatedWorkspace, testPages }) => {
    void authenticatedWorkspace
    await openNewBrowserTabMenu(page)
    const launcher = visibleLauncher(page)
    const url = launcher.getByRole('textbox', { name: 'URL', exact: true })
    const open = launcher.getByRole('button', { name: 'Open', exact: true })
    await url.fill('65536')
    await expect(url).toHaveAttribute('aria-invalid', 'true')
    await expect(launcher.getByText('Enter a URL, a host name, or a port, such as 5173.')).toBeVisible()
    await expect(open).toBeDisabled()
    await url.press('Enter')
    await expect(browserTabs(page)).toHaveCount(0)

    await url.fill(testPages.url('form.html'))
    await expect(url).toHaveAttribute('aria-invalid', 'false')
    await expect(open).toBeEnabled()
    await expect(browserTabs(page)).toHaveCount(0)
    await open.click()
    const first = await waitForNewBrowserPaneId(page, new Set())
    await expect(browserTabs(page)).toHaveCount(1)
    await waitForBrowserFrame(page, first, 0)
    await expect(tabById(page, first), 'the tab strip shows the page title').toContainText('Test form')

    await page.locator('[data-testid="split-horizontal"]').first().click()
    const emptyTiles = page.getByTestId('tile').filter({
      hasNot: page.getByTestId('tab'),
    })
    await expect(emptyTiles).toHaveCount(1)
    // The tile keeps its id after it gains a tab, unlike the filter above.
    const tileId = await emptyTiles.getAttribute('data-tile-id')
    if (!tileId)
      throw new Error('The new tile has no id.')
    const tile = page.locator(`[data-testid="tile"][data-tile-id="${cssAttributeValue(tileId)}"]`)
    // Only the focused tile shows its actions, so focus the new tile first.
    await tile.click({ position: { x: 12, y: 12 } })
    // A tile of this size shows the compact launcher. Its Browser button opens the form in the full view.
    await (await launcherForTile(tile)).getByTestId('launcher-quick-browser').click()
    await expect(browserTabs(page)).toHaveCount(1)
    await page.getByTestId('launcher-full-view').getByRole('button', { name: 'Open', exact: true }).click()
    await expect(browserTabs(page)).toHaveCount(2)
    const second = tile.getByTestId('browser-pane')
    await expect(second, 'the empty tile shows the new Browser tab').toBeVisible()
    await expect(second.getByTestId('browser-reload'), 'the new Browser tab shows its page under the user\'s control').toBeEnabled()
    await expect(second.getByTestId('browser-url'), 'the new Browser tab opens at about:blank').toHaveValue('')
  })

  test('passes the user\'s clicks and keys to the page', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const controlBanner = browserPane(page, tabId).getByTestId('browser-control-banner')
    await expect(controlBanner).toHaveAttribute('data-controller', 'user')
    await expect(controlBanner).toHaveCSS('border-width', '1px')

    await clickPageElement(page, cli, tabId, 'css=#email')
    await page.keyboard.type('ada@example.com')
    await clickPageElement(page, cli, tabId, 'css=button[type="submit"]')
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Status'), { message: 'the click on Save reaches the page' }).toBe('Saved')

    const email = await browserRef(cli, tabId, 'textbox', 'Email')
    const read = await browserCLI(cli, ['get', 'value', email, '--tab', tabId]) as BrowserRead
    expect(read.value).toBe('ada@example.com')
  })

  test('delivers the full queued scroll and accepts the next keystroke', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('color-latency.html'))
    await clickPageElement(page, cli, tabId, 'css=#field')
    const center = screenBoxCenter(await pageFrameOnScreen(page, cli, tabId))
    await browserEval(cli, tabId, `
      window.wheelDeltas = [];
      window.addEventListener('wheel', event => {
        event.preventDefault();
        window.wheelDeltas.push(event.deltaY);
      }, { passive: false });
      true
    `)

    const wheelCount = 525
    const viewport = browserPane(page, tabId).getByTestId('browser-viewport')
    await viewport.evaluate(async (element, { point, count }) => {
      const wheel = () => element.dispatchEvent(new WheelEvent('wheel', {
        clientX: point.x,
        clientY: point.y,
        deltaY: 16,
        bubbles: true,
        cancelable: true,
      }))
      wheel()
      // The first wheel schedules a send on this frame. Queue the rest after
      // that send starts and before the viewer can receive its response.
      await new Promise<void>((resolve) => {
        requestAnimationFrame(() => {
          for (let index = 1; index < count; index++)
            wheel()
          resolve()
        })
      })
    }, { point: center, count: wheelCount })
    await page.keyboard.press('x')

    await expect.poll(() => browserEval(cli, tabId, `
      (() => {
        const deltas = window.wheelDeltas;
        const total = deltas.reduce((sum, delta) => sum + delta, 0);
        return {
          batches: deltas.length,
          steps: Math.round(total / deltas[0]),
          text: document.querySelector('#field').value,
        };
      })()
    `)).toEqual({ batches: 2, steps: wheelCount, text: 'x' })
  })

  test('draws the menu of a <select> at the control, and sets the chosen value', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('select.html'))
    const control = await pageElementBoxOnScreen(page, cli, tabId, 'css=#theme')
    const center = screenBoxCenter(control)
    await page.mouse.click(center.x, center.y)

    const popup = browserPane(page, tabId).getByTestId('browser-select-popup')
    await expect(popup).toBeVisible()
    const menu = await popup.boundingBox()
    expect(menu, 'the menu has a box').not.toBeNull()
    expect(Math.abs(menu!.x - control.x), 'the menu starts at the left edge of the control').toBeLessThan(4)
    const gap = Math.min(Math.abs(menu!.y - (control.y + control.height)), Math.abs(menu!.y + menu!.height - control.y))
    expect(gap, 'the menu opens right below or right above the control').toBeLessThan(8)

    await popup.getByTestId('browser-select-option').filter({ hasText: 'Light' }).click()
    await expect(popup).toBeHidden()
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Chosen theme'), { message: 'the page receives the chosen value' }).toBe('light')
  })

  test('shows a confirm dialog of the page, and answers it', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('dialogs.html'))
    await clickPageElement(page, cli, tabId, 'css=#confirm')

    const dialog = page.getByTestId('browser-dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByTestId('browser-dialog-message')).toHaveText('Discard the unsaved changes?')
    await dialog.getByTestId('browser-dialog-ok').click()
    await expect(dialog).toBeHidden()
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Dialog result'), { message: 'OK confirms the dialog' }).toBe('confirmed')
  })

  test('lists a popup of the page in the page menu, and shows it when selected', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('popup.html'))
    await clickPageElement(page, cli, tabId, 'css=#open')
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Popup result')).toBe('Opened a popup')

    const pane = browserPane(page, tabId)
    await pane.getByTestId('browser-page-menu-trigger').click()
    const popupItem = pane.getByTestId('browser-page-p2')
    await expect(popupItem, 'the page menu lists the popup').toBeVisible()
    await browserCLI(cli, ['goto', testPages.url('dialogs.html'), '--tab', tabId])
    await expect(tabById(page, tabId)).toContainText('Test dialogs')
    await expect(popupItem, 'updating the active page title keeps the page menu open').toBeVisible()
    const shownSeq = browserFrameSeq(await pane.getByTestId('browser-viewport').getAttribute('data-frame-seq'))
    await popupItem.click()
    await expect(pane.getByTestId('browser-page-menu-trigger')).toContainText('p2')
    await expect(pane.getByTestId('browser-url'), 'the toolbar shows the popup\'s page').toHaveValue(testPages.url('form.html'))
    await waitForBrowserFrame(page, tabId, shownSeq)
  })

  test('answers the selected popup without closing it', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('popup.html?confirm'))
    await clickPageElement(page, cli, tabId, 'css=#open')

    const pane = browserPane(page, tabId)
    const openerFrame = browserFrameSeq(await pane.getByTestId('browser-viewport').getAttribute('data-frame-seq'))
    await pane.getByTestId('browser-page-menu-trigger').click()
    await pane.getByTestId('browser-page-p2').click()
    await expect(pane.getByTestId('browser-url')).toHaveValue(testPages.url('dialogs.html'))
    await waitForBrowserFrame(page, tabId, openerFrame)
    await clickPageElement(page, cli, tabId, 'css=#confirm')
    const dialog = pane.getByTestId('browser-dialog')
    await expect(dialog.getByTestId('browser-dialog-message')).toHaveText('Discard the unsaved changes?')
    await dialog.getByTestId('browser-dialog-ok').click()
    await expect(dialog).toBeHidden()
    await expect(pane.getByTestId('browser-page-menu-trigger')).toContainText('p2')
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Dialog result')).toBe('confirmed')
  })

  test('goes back, forward, and reloads, and emulates a phone viewport', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)
    const address = pane.getByTestId('browser-url')
    await address.fill(testPages.url('select.html'))
    await address.press('Enter')
    await expect(address).toHaveValue(testPages.url('select.html'))

    await pane.getByTestId('browser-back').click()
    await expect(address, 'Back returns to the form').toHaveValue(testPages.url('form.html'))
    await pane.getByTestId('browser-forward').click()
    await expect(address, 'Forward returns to the select page').toHaveValue(testPages.url('select.html'))

    // A reload starts a new document, which drops what the page's script set.
    expect(await browserEval(cli, tabId, 'window.reloadMarker = 1')).toBe(1)
    await pane.getByTestId('browser-reload').click()
    await expect.poll(() => browserEval(cli, tabId, 'typeof window.reloadMarker'), { message: 'Reload loads the page again' }).toBe('undefined')

    const viewport = pane.getByTestId('browser-viewport')
    const shownSeq = browserFrameSeq(await viewport.getAttribute('data-frame-seq'))
    await pane.getByTestId('browser-viewport-menu-trigger').click()
    await pane.getByTestId('browser-viewport-390x844').click()
    await expect.poll(() => browserEval(cli, tabId, '[window.innerWidth, window.innerHeight]'), { message: 'the page takes the phone viewport' }).toEqual([390, 844])
    await waitForBrowserFrame(page, tabId, shownSeq)
    await expect.poll(async () => Number(await viewport.getAttribute('data-frame-aspect')), {
      message: 'the live canvas paints a frame with the phone viewport’s aspect',
    }).toBeCloseTo(390 / 844, 2)
    const shot = await browserCLI(cli, [
      'screenshot',
      '--out',
      join(createTestDirectory('browser-viewport-'), 'phone.png'),
      '--tab',
      tabId,
    ]) as { width: number, height: number }
    expect(shot.width / shot.height, 'the page has the aspect of the phone viewport').toBeCloseTo(390 / 844, 2)
  })

  test('resumes painting after another tab was in front', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const viewport = browserPane(page, tabId).getByTestId('browser-viewport')
    const canvas = viewport.locator('canvas')
    const initialSeq = Number(await viewport.getAttribute('data-frame-seq'))
    expect(initialSeq).toBeGreaterThan(0)

    // Switch back as soon as the hidden pane retains its preview.
    await tabById(page, authenticatedWorkspace.agentId).click()
    await expect(viewport).toBeHidden()
    await expect(viewport, 'a hidden Browser tab retains its read-only preview frame').toHaveAttribute('data-frame-seq', /^\d+$/)
    const hiddenSeq = Number(await viewport.getAttribute('data-frame-seq'))
    expect(hiddenSeq).toBeGreaterThanOrEqual(initialSeq)
    const hiddenSize = await canvas.evaluate(el => ({ width: (el as HTMLCanvasElement).width, height: (el as HTMLCanvasElement).height }))
    expect(hiddenSize.width).toBeGreaterThan(0)
    expect(hiddenSize.height).toBeGreaterThan(0)

    await tabById(page, tabId).click()
    const quickResumeSeq = await waitForBrowserFrame(page, tabId, hiddenSeq)
    expect(quickResumeSeq).toBeGreaterThan(hiddenSeq)

    // While frames pause, the stream still delivers page state. Wait for
    // the hidden toolbar to reflect a navigation within the same document.
    await tabById(page, authenticatedWorkspace.agentId).click()
    await expect(viewport).toBeHidden()
    await browserEval(cli, tabId, 'location.hash = "background"')
    await expect(browserPane(page, tabId).getByTestId('browser-url')).toHaveValue(testPages.url('form.html#background'))
    await expect(viewport).toHaveAttribute('data-frame-seq', /^\d+$/)
    const hiddenSeqAfterPause = Number(await viewport.getAttribute('data-frame-seq'))
    expect(hiddenSeqAfterPause).toBeGreaterThanOrEqual(quickResumeSeq)
    await tabById(page, tabId).click()
    const resumedSeq = await waitForBrowserFrame(page, tabId, hiddenSeqAfterPause)
    expect(resumedSeq).toBeGreaterThan(hiddenSeqAfterPause)

    // After the live frame arrives, input unlocks cleanly on the static page.
    await clickPageElement(page, cli, tabId, 'css=#email')
    await page.keyboard.type('resumed@example.com')
    await clickPageElement(page, cli, tabId, 'css=button[type="submit"]')
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Status'), { message: 'click reaches the page after live resume' }).toBe('Saved')
  })

  test('keeps drawing a page that never stops changing, in a web browser without a decoder worker', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    // Without this method, the pane draws and acknowledges each frame itself. The change ends with this document.
    await page.evaluate(() => Reflect.deleteProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen'))
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const canvas = browserPane(page, tabId).getByTestId('browser-viewport').locator('canvas')
    // A canvas of the decoder worker throws here.
    expect(await canvas.evaluate((element: HTMLCanvasElement) => element.getContext('2d') !== null)).toBe(true)

    const first = await waitForBrowserFrame(page, tabId, 0)
    await browserEval(cli, tabId, `(() => {
      const cover = document.createElement('div')
      cover.style.cssText = 'position: fixed; inset: 0; background: rgb(200, 0, 0)'
      document.body.append(cover)
      let step = 0
      const timer = setInterval(() => { cover.style.background = step++ % 2 ? 'rgb(200, 0, 0)' : 'rgb(0, 0, 200)' }, 50)
      window.stopChanging = () => { clearInterval(timer); cover.style.background = 'rgb(0, 160, 0)' }
      return true
    })()`)
    // The Worker permits at most 8 frames without an acknowledgement, so a pane that acknowledges nothing stops far
    // below this number.
    await waitForBrowserFrame(page, tabId, first + 30)

    // The pane is not behind: it also shows the last state of the page.
    await browserEval(cli, tabId, '(window.stopChanging(), true)')
    await expect.poll(() => canvas.evaluate((element: HTMLCanvasElement) => {
      const [red, green, blue] = element.getContext('2d')!.getImageData(element.width / 2, element.height / 2, 1, 1).data
      return green! > 120 && red! < 60 && blue! < 60
    }), { message: 'the pane shows the last color of the page' }).toBe(true)
  })

  test('closes a recording Browser tab and removes it from the Worker', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const listed = async () => (await browserCLI(cli, ['list']) as BrowserTabList).tabs.map(tab => tab.tab_id)
    expect(await listed()).toContain(tabId)
    const record = browserPane(page, tabId).getByTestId('browser-record')
    await record.click()
    await expect(record).toHaveAttribute('aria-pressed', 'true')

    await tabById(page, tabId).getByTestId('tab-close').click()
    await expect(browserPane(page, tabId)).toHaveCount(0)
    // The tab leaves the page before the Worker ends its session, so wait for the Worker.
    await expect.poll(listed, { message: 'the Worker ends the session of the closed tab' }).not.toContain(tabId)
  })
})
