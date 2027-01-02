/**
 * The stream of a Browser tab runs on the media channel, and the input of its user on the control channel. The page
 * stays live when only the control channel fails, so the input must continue also.
 */

import type { WebSocketRoute } from '@playwright/test'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { test } from './fixtures'
import { browserEval, browserPane, openBrowserPageViaUI, pageElementBoxOnScreen, screenBoxCenter, waitForBrowserFrame } from './helpers/browserTabs'
import { mintCLITokenForAdmin } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { loginViaToken, openWorkspace } from './helpers/ui'

test('types into the page after the connection of the input failed alone', async ({ browser, authenticatedWorkspace, leapmuxServer, testPages }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  // Playwright cannot remove a WebSocket route from the shared page, so this test uses its own client.
  await withExtraClients(browser, leapmuxServer, 1, async ([page]) => {
    const routes = new Set<WebSocketRoute>()
    await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (client) => {
      routes.add(client)
      client.connectToServer()
    })
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, authenticatedWorkspace.workspaceId)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const frame = await waitForBrowserFrame(page, tabId, 0)
    const email = () => browserEval<string>(cli, tabId, 'document.getElementById("email").value')

    const center = screenBoxCenter(await pageElementBoxOnScreen(page, cli, tabId, 'css=#email'))
    await page.mouse.click(center.x, center.y)
    await page.keyboard.type('a')
    await expect.poll(email).toBe('a')

    // Close the connection while a key is on its way, so that at least one batch can fail.
    const open = [...routes]
    expect(open.length).toBeGreaterThan(0)
    await page.keyboard.press('b')
    await Promise.all(open.map(client => client.close({ code: 1012, reason: 'The test closed the control channel' })))
    await page.keyboard.press('c')
    await page.keyboard.press('d')
    await expect.poll(email).toBe('abcd')
    await expect(browserPane(page, tabId).getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', /^\d+$/)
    expect(await waitForBrowserFrame(page, tabId, frame), 'the picture continues').toBeGreaterThan(frame)
  })
})
