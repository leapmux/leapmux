/**
 * A Browser tab on a display with two device pixels for each CSS pixel.
 *
 * Fit to Pane gives the page the scale of the display. The pane then asks for a still picture in device pixels after
 * each change of the page, and Chromium composes the page at another scale to make one. Neither a click nor the live
 * picture may depend on that. Every other Browser spec runs at scale 1, where Chromium changes nothing.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserEval, browserFrameSeq, browserPane, clickPageElement, openBrowserPageViaUI } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'

test.describe('a Browser tab on a display of scale 2', () => {
  test.use({ deviceScaleFactor: 2 })

  test('keeps each click on its target while the page changes, and the picture still after that', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    await expect.poll(() => browserEval<number>(cli, tabId, 'devicePixelRatio'), { message: 'Fit to Pane gives the page the scale of the display' }).toBe(2)

    // The target is far from the origin, so a click at half of its position misses it. The page changes twice per
    // second, so a still picture follows each change, and the clicks fall at each moment of it.
    await browserEval(cli, tabId, `(() => {
      document.body.replaceChildren()
      const target = document.createElement('button')
      target.id = 'target'
      target.textContent = 'Target'
      target.style.cssText = 'position: fixed; right: 40px; bottom: 40px; width: 80px; height: 40px'
      document.body.append(target)
      window.hits = 0
      window.misses = []
      document.addEventListener('pointerdown', event => event.target === target ? window.hits++ : window.misses.push([event.clientX, event.clientY]))
      let hue = 0
      window.changes = setInterval(() => { document.body.style.background = 'hsl(' + (hue += 40) + ' 60% 80%)' }, 500)
      return true
    })()`)
    const clicks = 12
    for (let i = 0; i < clicks; i++)
      await browserCLI(cli, ['click', 'css=#target', '--tab', tabId])
    await clickPageElement(page, cli, tabId, 'css=#target')
    await expect.poll(() => browserEval(cli, tabId, '({ hits: window.hits, misses: window.misses })'), { message: 'each click reaches the target' }).toEqual({ hits: clicks + 1, misses: [] })

    // A page that does not change gives its last picture, and then the pane draws no other one.
    await browserEval(cli, tabId, 'clearInterval(window.changes)')
    const viewport = browserPane(page, tabId).getByTestId('browser-viewport')
    const seq = async () => browserFrameSeq(await viewport.getAttribute('data-frame-seq'))
    let last = await seq()
    await expect.poll(async () => {
      const before = last
      last = await seq()
      return last - before
    }, { message: 'the picture of a page that does not change stays', intervals: [1_500] }).toBe(0)
  })
})
