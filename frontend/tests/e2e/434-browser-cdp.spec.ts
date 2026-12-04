/**
 * The raw CDP endpoint of a Browser tab: a CDP client, such as Playwright, drives the page that the user watches,
 * once the user allows raw CDP for the tab. The endpoint serves no client while the user controls the tab, and taking
 * control disconnects the client.
 */

import { chromium, expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserElementText, browserPane, handBack, openBrowserTabViaUI, takeControl, waitForBrowserFrame } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLIText } from './helpers/cli'

/** The `data` of `leapmux browser cdp`. */
interface CDPEndpoint {
  ws_url: string
}

test.describe('the raw CDP endpoint of a Browser tab', () => {
  test('serves a CDP client only after the user allows it, and disconnects it when the user takes control', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, testPages.url('form.html'))
    await waitForBrowserFrame(page, tabId, 0)
    const pane = browserPane(page, tabId)
    // The endpoint serves no client while the user controls the tab.
    await handBack(page, tabId)

    const refusal = await runCLIText(cli, [
      '--json',
      'browser',
      'cdp',
      '--tab',
      tabId,
    ], { allowNonZero: true })
    expect(refusal.code, 'the user has not allowed raw CDP').toBe(5)
    expect(JSON.parse(refusal.stdout)).toMatchObject({
      error: { code: 'browser_refused' },
    })

    await pane.getByTestId('browser-more-menu-trigger').click()
    const allow = page.getByTestId('browser-allow-raw-cdp')
    await expect(allow).toHaveAttribute('aria-checked', 'false')
    await allow.click()
    await pane.getByTestId('browser-more-menu-trigger').click()
    await expect(allow, 'the item states the allowance').toHaveAttribute('aria-checked', 'true')
    await page.keyboard.press('Escape')

    const { ws_url: url } = await browserCLI(cli, ['cdp', '--tab', tabId]) as CDPEndpoint
    const remote = await chromium.connectOverCDP(url)
    try {
      const pages = remote.contexts().flatMap(context => context.pages())
      expect(pages, 'the client sees the tab\'s page alone').toHaveLength(1)
      await pages[0]!.click('button[type=submit]')
      await expect.poll(() => browserElementText(cli, tabId, 'region', 'Status'), 'the client clicked the page that the user watches').toBe('Saved')

      await pane.getByTestId('browser-activity-toggle').click()
      await expect(pane.getByTestId('browser-activity-panel').getByTestId('browser-activity-entry').filter({ hasText: 'raw CDP client connected' }))
        .toHaveCount(1)

      const disconnected = new Promise<void>(resolve => remote.once('disconnected', () => resolve()))
      await takeControl(page, tabId)
      await disconnected
    }
    finally {
      await remote.close().catch(() => {})
    }
  })
})
