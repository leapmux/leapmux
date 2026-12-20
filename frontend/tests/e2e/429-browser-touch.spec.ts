/**
 * A Browser tab on a phone: real touch input on the pane's canvas.
 *
 * The context is a phone (`isMobile` with touch), so it is isolated from the
 * shared tab. A tap reaches the page as a click, and a one-finger swipe
 * scrolls the page, as on the phone's own browser. The toolbar must fit the
 * narrow screen, and the picker works with a finger.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserElementText, browserEval, browserPane, openBrowserPageViaUI, pageElementBoxOnScreen, pageFrameOnScreen, screenBoxCenter } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { PHONE_METRICS, touchSwipe, touchTap } from './helpers/touch'
import { stableBox } from './helpers/ui'

/** A phone screen 390 CSS px wide, the width that the toolbar must fit. */
const PHONE_WIDTH = 390

test.describe('a Browser tab on a touch screen', () => {
  test.use({
    ...PHONE_METRICS,
    viewport: { width: PHONE_WIDTH, height: 844 },
  })

  test('opens the keyboard only for a text field and dismisses it on a button tap', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)
    const viewport = pane.getByTestId('browser-viewport')
    const keyboard = pane.getByTestId('browser-keyboard')
    const showKeyboard = pane.getByRole('button', { name: 'Show Keyboard' })
    const tap = async (selector: string) => touchTap(page, screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, selector)))

    // Even a brief focus before the Worker replies can open the keyboard.
    const focusCount = await keyboard.evaluateHandle((el) => {
      let count = 0
      el.addEventListener('focus', () => count++)
      return () => count
    })
    await tap('css=h1')
    await expect(viewport).toBeFocused()
    await expect(showKeyboard).toHaveCount(0)
    expect(await focusCount.evaluate(read => read())).toBe(0)

    await tap('css=#email')
    // A fast tap can finish before the Worker answers. On Apple devices
    // the keyboard then needs another user gesture.
    await expect(keyboard.and(page.locator(':focus')).or(showKeyboard)).toHaveCount(1)
    if (await showKeyboard.isVisible())
      await showKeyboard.tap()
    await expect(keyboard).toBeFocused()
    await page.keyboard.insertText('test@example.com')
    await expect.poll(() => browserEval<string>(cli, tabId, 'document.getElementById("email").value')).toBe('test@example.com')

    await tap('css=button[type="submit"]')
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Status')).toBe('Saved')
    await expect(viewport).toBeFocused()
    await expect(showKeyboard).toHaveCount(0)
    expect(await focusCount.evaluate(read => read())).toBe(1)
    await focusCount.dispose()
  })

  test('clicks on a tap, scrolls on a swipe, fits its toolbar, and picks with a finger', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const pane = browserPane(page, tabId)

    const toolbar = pane.getByTestId('browser-toolbar')
    const fits = await toolbar.evaluate(element => ({
      scrolls: element.scrollWidth > element.clientWidth,
      right: element.getBoundingClientRect().right,
    }))
    expect(fits.scrolls, 'the toolbar holds its controls without a scroll').toBe(false)
    expect(fits.right, 'the toolbar ends inside the screen').toBeLessThanOrEqual(PHONE_WIDTH)

    await touchTap(page, screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, 'css=button[type="submit"]')))
    await expect.poll(() => browserElementText(cli, tabId, 'region', 'Status'), { message: 'a tap on Save clicks it' }).toBe('Saved')

    // The page keeps its own viewport size on a phone, so the pane letterboxes the frame. A swipe that starts in the
    // letterbox reaches no page, so the swipe runs inside the drawn frame.
    const frame = await pageFrameOnScreen(page, cli, tabId)
    const x = frame.x + frame.width / 2
    await touchSwipe(page, {
      from: { x, y: frame.y + frame.height * 0.8 },
      to: { x, y: frame.y + frame.height * 0.2 },
      steps: 10,
    })
    await expect.poll(() => browserEval<number>(cli, tabId, 'window.scrollY'), {
      message: 'a swipe up scrolls the page down',
    }).toBeGreaterThan(0)

    // The touch picker: a first tap marks the element under it and offers Use this element, and a tap on that
    // makes the pick. A finger has no hover, so one tap cannot both aim and choose.
    await browserEval(cli, tabId, 'window.scrollTo(0, 0)')
    await pane.getByTestId('browser-more-menu-trigger').tap()
    await pane.getByRole('menuitem', { name: 'Select element', exact: true }).tap()
    await expect(pane.getByText('Click an element to select it. Esc cancels.'), 'the picker is on').toBeVisible()
    await touchTap(page, screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, 'css=button[type="submit"]')))
    const useElement = pane.getByTestId('browser-use-element')
    await expect(useElement).toBeVisible()
    // A successful tap removes its own target. Use the same one-shot
    // touch as the canvas tap and verify the resulting selection.
    await touchTap(page, screenBoxCenter(await stableBox(useElement)))
    await expect(pane.getByTestId('browser-pick-popover').getByTestId('browser-pick-element')).toContainText('button "Save"')
  })
})
