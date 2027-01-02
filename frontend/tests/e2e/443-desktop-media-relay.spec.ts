/**
 * The media relay of the real Desktop sidecar (`desktop/go`). The page has the Tauri bridge of the sidecar fixture, so
 * each frame of a stream goes from the Hub to the sidecar, and from there to the page.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserPane, openBrowserPageViaUI, waitForBrowserFrame } from './helpers/browserTabs'
import { startDesktopSidecarFixture } from './helpers/desktopSidecarFixture'
import { openWorkspace } from './helpers/ui'

test('streams a Browser tab through the media relay of the Desktop sidecar', async ({ page, workspace, leapmuxServer, testPages }) => {
  const sockets: string[] = []
  page.on('websocket', socket => sockets.push(new URL(socket.url()).pathname))
  const fixture = await startDesktopSidecarFixture({ distributedHubUrl: leapmuxServer.hubUrl })
  try {
    await fixture.attachPage(page)
    await openWorkspace(page, workspace.workspaceId)
    const tabId = await openBrowserPageViaUI(page, testPages.url('form.html'))
    const first = await waitForBrowserFrame(page, tabId, 0)

    // The same stream continues after a navigation.
    const target = testPages.url('select.html')
    const address = browserPane(page, tabId).getByTestId('browser-url')
    await address.fill(target)
    await address.press('Enter')
    await expect(address).toHaveValue(target)
    await waitForBrowserFrame(page, tabId, first)

    // The page opens no WebSocket to the Hub, so no frame can come from another path.
    expect(sockets.filter(path => path.startsWith('/ws/'))).toEqual([])
  }
  finally {
    await fixture.stop()
  }
})
