/**
 * The element picker and the start page of a Browser tab that the user drives.
 *
 * The picker runs on the Worker through Chromium's inspect mode. A pick holds the element's role and name, a crop,
 * and the source location that the page's framework states. The pages are the pick fixtures of the Worker's Go tests,
 * which the test page server serves below `/pick/`. `claude-code/browser-pick.spec.ts` sends a pick to an agent.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserEval, browserPane, openBlankBrowserTabViaUI, openBrowserPageViaUI, pageElementBoxOnScreen, pickPageElement, screenBoxCenter, startElementPicker } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { pickPageUrl } from './helpers/testPages'

/** The `data` of `leapmux browser picks --json`. */
interface PickListing {
  picks: Array<{ ref: string }>
}

test.describe('the element picker', () => {
  test('cancels the picker with Esc, and picks a page with no source metadata', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, pickPageUrl(testPages, 'plain.html'))
    const pane = browserPane(page, tabId)

    await startElementPicker(page, tabId)
    await page.keyboard.press('Escape')
    await expect(pane.getByTestId('browser-pick'), 'Esc ends the picker').toHaveAttribute('aria-pressed', 'false')
    await expect(pane.getByTestId('browser-pick-popover')).toHaveCount(0)
    expect((await browserCLI(cli, ['picks', '--all', '--tab', tabId]) as PickListing).picks, 'Esc makes no pick').toEqual([])

    const popover = await pickPageElement(page, cli, tabId, 'css=#plain')
    await expect(popover.getByTestId('browser-pick-element')).toContainText('button "Plain button"')
    await expect(popover.getByTestId('browser-pick-source'), 'a page with no framework states no source').toHaveCount(0)
    // No agent is chosen, and no agent works, so Send is the one button, and it waits for To.
    await expect(popover.getByTestId('browser-pick-to-trigger')).toHaveText('To: Choose Agent')
    await expect(popover.getByTestId('browser-pick-send')).toBeDisabled()
    await expect(popover.getByTestId('browser-pick-queue')).toHaveCount(0)
    await expect(popover.getByTestId('browser-pick-steer')).toHaveCount(0)
  })

  test('clears the highlight when the pointer leaves the page and highlights again on return', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, pickPageUrl(testPages, 'plain.html'))
    const pane = browserPane(page, tabId)
    await pane.getByTestId('browser-viewport-menu-trigger').click()
    await pane.getByTestId('browser-viewport-390x844').click()
    const viewport = pane.getByTestId('browser-viewport')
    await expect.poll(async () => Number(await viewport.getAttribute('data-frame-aspect'))).toBeCloseTo(390 / 844, 2)
    await browserEval(cli, tabId, 'Object.assign(document.querySelector("#plain").style, { width: "240px", height: "120px", background: "white" }); true')
    const frameUrl = testPages.otherOriginUrl('/picker-hover-inner.html')
    await browserEval(cli, tabId, `new Promise(resolve => {
        const frame = document.createElement("iframe");
        frame.id = "picker-hover-frame";
        Object.assign(frame.style, { display: "block", marginTop: "48px", width: "240px", height: "120px", border: "0" });
        frame.addEventListener("load", () => resolve(true), { once: true });
        frame.src = ${JSON.stringify(frameUrl)};
        document.body.appendChild(frame);
      })`)
    const button = await pageElementBoxOnScreen(page, cli, tabId, 'css=#plain')
    const center = screenBoxCenter(button)
    const sample = { x: button.x + button.width * 0.8, y: button.y + button.height * 0.8 }
    const canvas = viewport.locator('canvas')
    const sampleRedAt = (position: typeof sample) => canvas.evaluate((element, point) => {
      const image = element as HTMLCanvasElement
      const rect = image.getBoundingClientRect()
      const x = Math.floor((point.x - rect.left) * image.width / rect.width)
      const y = Math.floor((point.y - rect.top) * image.height / rect.height)
      // The decoder worker owns the canvas, so the page can only copy its picture.
      const copy = new OffscreenCanvas(1, 1).getContext('2d')!
      copy.drawImage(image, x, y, 1, 1, 0, 0, 1, 1)
      return copy.getImageData(0, 0, 1, 1).data[0]
    }, position)
    const sampleRed = () => sampleRedAt(sample)
    await expect.poll(sampleRed).toBeGreaterThan(240)

    await startElementPicker(page, tabId)
    await page.mouse.move(center.x, center.y)
    await expect.poll(sampleRed, { message: 'the picker paints teal over the white button' }).toBeLessThan(220)

    // The canvas covers only the page, so the letterbox is the part of the viewport beside it.
    const viewportBox = (await viewport.boundingBox())!
    expect((await canvas.boundingBox())!.x).toBeGreaterThan(viewportBox.x + 2)
    await page.mouse.move(viewportBox.x + 1, center.y)
    await expect.poll(sampleRed, { message: 'moving into the letterbox clears the highlight' }).toBeGreaterThan(240)

    await page.mouse.move(center.x, center.y)
    await expect.poll(sampleRed, { message: 'entering the page again highlights the button' }).toBeLessThan(220)

    await pane.getByTestId('browser-viewport-menu-trigger').hover()
    await expect.poll(sampleRed, { message: 'moving to the toolbar clears the highlight' }).toBeGreaterThan(240)
    await expect(pane.getByTestId('browser-pick')).toHaveAttribute('aria-pressed', 'true')

    const frame = await pageElementBoxOnScreen(page, cli, tabId, 'css=#picker-hover-frame')
    const frameCenter = screenBoxCenter(frame)
    const frameSample = { x: frame.x + frame.width * 0.8, y: frame.y + frame.height * 0.8 }
    const sampleFrameRed = () => sampleRedAt(frameSample)
    await expect.poll(sampleFrameRed).toBeGreaterThan(240)
    await page.mouse.move(frameCenter.x, frameCenter.y)
    await expect.poll(sampleFrameRed, { message: 'the child frame paints its highlight' }).toBeLessThan(220)
    await page.mouse.move(center.x, center.y)
    await expect.poll(sampleRed, { message: 'the main frame paints its highlight after crossing back' }).toBeLessThan(220)
    await expect.poll(sampleFrameRed, { message: 'crossing to the main frame clears the child highlight' }).toBeGreaterThan(240)
    await page.mouse.move(frameCenter.x, frameCenter.y)
    await expect.poll(sampleFrameRed, { message: 'returning to the child frame highlights it again' }).toBeLessThan(220)
    await expect.poll(sampleRed, { message: 'crossing to the child frame clears the main highlight' }).toBeGreaterThan(240)
    await page.mouse.click(frameCenter.x, frameCenter.y)
    await expect(pane.getByTestId('browser-pick-element')).toContainText('button "Frame hover target"')
    await expect(pane.getByTestId('browser-pick')).toHaveAttribute('aria-pressed', 'false')
    await expect.poll(sampleFrameRed, { message: 'the frame highlight clears after the picker turns off' }).toBeGreaterThan(240)
    await page.mouse.move(center.x, center.y)
    await expect.poll(sampleRed, { message: 'the inactive picker leaves the main frame clear' }).toBeGreaterThan(240)
  })

  test('lists the dev servers of the Worker on the start page, and opens one', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const port = Number(new URL(testPages.url('')).port)
    const listed = await browserCLI(cli, ['devservers']) as { servers: Array<{ port: number }> }
    expect(listed.servers.map(server => server.port), 'the Worker lists the test page server').toContain(port)

    const tabId = await openBlankBrowserTabViaUI(page)
    const pane = browserPane(page, tabId)
    await expect(pane.getByTestId('browser-start-page')).toBeVisible()
    await pane.getByTestId(`browser-dev-server-${port}`).click()
    await expect(pane.getByTestId('browser-start-page'), 'the page replaces the start page').toBeHidden()
    await expect(pane.getByTestId('browser-url')).toHaveValue(new RegExp(`^http://(localhost|127\\.0\\.0\\.1):${port}/`))
  })
})
