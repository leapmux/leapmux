/**
 * Open in system browser, which only the Desktop app offers. A local Worker's page opens in the system's browser as it
 * is. A remote Worker's page opens through a Desktop tunnel to that Worker: the tunnel binds the page's own port when
 * that port is free, and a port that the OS chooses when it is not.
 *
 * The desktop bridge is a mock (`helpers/desktopTunnelMock.ts`). It reports the suite Worker as local or as remote, and
 * records each tunnel that the app adds and each URL that the app opens.
 */

import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { tunnelKeyMismatchMessage } from '~/components/workers/tunnelKeyMismatch'
import { TunnelBindFailureReason } from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import { test } from './fixtures'
import { browserPane, openBrowserTabViaUI } from './helpers/browserTabs'
import { desktopOpenedUrls, desktopTunnelCreates, desktopTunnels, failNextDesktopTunnelCreate, installDesktopTunnelMock, MOCK_EPHEMERAL_PORT_BASE } from './helpers/desktopTunnelMock'
import { expectToastRecorded } from './helpers/toast'
import { loginViaToken, openWorkspace, tabById } from './helpers/ui'

/** The page that each test opens, with a query and a fragment, which the opened URL keeps. */
const PAGE_PATH = 'form.html?step=1#top'

/** What a test needs of the suite's server to sign in as a Desktop app. */
interface DesktopSignIn {
  adminToken: string
  adminUserId: string
}

/**
 * Sign in as the Desktop app in Distributed mode and open the workspace `workspaceId`. The shell reports
 * `localWorkerId` as its running local Worker. With the default empty ID, it runs none, so every Worker is remote.
 */
async function openDesktopWorkspace(page: Page, server: DesktopSignIn, workspaceId: string, localWorkerId = ''): Promise<void> {
  await loginViaToken(page, server.adminToken)
  await installDesktopTunnelMock(page, { expectedUserId: server.adminUserId, localWorkerId })
  await openWorkspace(page, workspaceId)
}

/** Open the `⋯` menu of the Browser tab `tabId`. */
async function openMoreMenu(page: Page, tabId: string): Promise<void> {
  await browserPane(page, tabId).getByTestId('browser-more-menu-trigger').click()
}

/** Choose Open in system browser in the `⋯` menu of the Browser tab `tabId`. */
async function openInSystemBrowser(page: Page, tabId: string): Promise<void> {
  await openMoreMenu(page, tabId)
  await page.getByTestId('browser-open-in-system-browser').click()
}

/** The port of `url`, which states one. */
function portOf(url: string): number {
  return Number(new URL(url).port)
}

test.describe('open in system browser', () => {
  test('opens a local Worker\'s page as it is, through no tunnel', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId, leapmuxServer.workerId)
    const url = testPages.url(PAGE_PATH)
    const tabId = await openBrowserTabViaUI(page, url)

    await openInSystemBrowser(page, tabId)

    await expect.poll(() => desktopOpenedUrls(page), 'the opener receives the page\'s own URL').toEqual([url])
    expect(await desktopTunnelCreates(page), 'a local Worker\'s page needs no tunnel').toEqual([])
  })

  test('opens a remote Worker\'s page through a tunnel at the page\'s own port, and reuses that tunnel', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const url = testPages.url(PAGE_PATH)
    const port = portOf(url)
    const tabId = await openBrowserTabViaUI(page, url)

    await openInSystemBrowser(page, tabId)

    await expect.poll(() => desktopOpenedUrls(page), 'the opener receives the page\'s URL, at the tunnel\'s port').toEqual([url])
    expect(await desktopTunnelCreates(page)).toEqual([
      expect.objectContaining({
        workerId: leapmuxServer.workerId,
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: port,
        bindAddr: '127.0.0.1',
        bindPort: port,
      }),
    ])

    await openInSystemBrowser(page, tabId)

    await expect.poll(() => desktopOpenedUrls(page), 'the page opens again').toEqual([url, url])
    expect(await desktopTunnelCreates(page), 'the running tunnel carries the page again').toHaveLength(1)
  })

  test('tunnels a fully qualified localhost page to the browser\'s peer', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const url = new URL(testPages.url(PAGE_PATH))
    url.hostname = 'localhost.'
    const port = portOf(url.href)
    const tabId = await openBrowserTabViaUI(page, url.href)
    await expect(tabById(page, tabId)).toContainText('Test form')

    await openInSystemBrowser(page, tabId)

    await expect.poll(() => desktopOpenedUrls(page)).toEqual([url.href])
    expect(await desktopTunnelCreates(page)).toEqual([
      expect.objectContaining({
        workerId: leapmuxServer.workerId,
        targetAddr: '127.0.0.1',
        targetPort: port,
        bindAddr: 'localhost',
        bindPort: port,
      }),
    ])
  })

  test('opens a remote Worker\'s page at a port that the OS chooses when the page\'s own port does not bind', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const url = testPages.url(PAGE_PATH)
    const port = portOf(url)
    const tabId = await openBrowserTabViaUI(page, url)
    await failNextDesktopTunnelCreate(page, {
      kind: 'bindFailure',
      bindFailure: { reason: TunnelBindFailureReason.ADDRESS_IN_USE, message: 'The requested port is busy.' },
    })

    await openInSystemBrowser(page, tabId)

    const moved = new URL(url)
    moved.port = String(MOCK_EPHEMERAL_PORT_BASE)
    await expect.poll(() => desktopOpenedUrls(page), 'the opener receives the page\'s URL at the bound port').toEqual([moved.href])
    expect((await desktopTunnelCreates(page)).map(create => create.bindPort), 'the second add asks the OS for a port').toEqual([port, 0])
    expect((await desktopTunnels(page)).map(tunnel => tunnel.bindPort)).toEqual([MOCK_EPHEMERAL_PORT_BASE])
    await expectToastRecorded(page, `The tunnel opens this page at port ${MOCK_EPHEMERAL_PORT_BASE} on this computer.`)
  })

  test('shows the second bind failure and opens nothing when no free port can be assigned', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const url = testPages.url(PAGE_PATH)
    const tabId = await openBrowserTabViaUI(page, url)
    const message = 'The OS could not bind a free port.'
    await failNextDesktopTunnelCreate(page, {
      kind: 'bindFailure',
      bindFailure: { reason: TunnelBindFailureReason.ADDRESS_IN_USE, message: 'The requested port is busy.' },
    })
    await failNextDesktopTunnelCreate(page, {
      kind: 'bindFailure',
      bindFailure: { reason: TunnelBindFailureReason.ADDRESS_IN_USE, message },
    })

    await openInSystemBrowser(page, tabId)

    await expectToastRecorded(page, message)
    expect((await desktopTunnelCreates(page)).map(create => create.bindPort)).toEqual([
      portOf(url),
      0,
    ])
    expect(await desktopTunnels(page)).toEqual([])
    expect(await desktopOpenedUrls(page)).toEqual([])
  })

  test('shows an ordinary create rejection after one request', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const tabId = await openBrowserTabViaUI(page, testPages.url(PAGE_PATH))
    const message = 'The Worker is offline.'
    await failNextDesktopTunnelCreate(page, message)

    await openInSystemBrowser(page, tabId)

    await expectToastRecorded(page, message)
    expect(await desktopTunnelCreates(page)).toHaveLength(1)
    expect(await desktopOpenedUrls(page)).toEqual([])
  })

  test('opens nothing and explains a Worker key mismatch', async ({ page, workspace, leapmuxServer, testPages }) => {
    await openDesktopWorkspace(page, leapmuxServer, workspace.workspaceId)
    const tabId = await openBrowserTabViaUI(page, testPages.url(PAGE_PATH))
    const keyMismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }
    await failNextDesktopTunnelCreate(page, { kind: 'workerKeyMismatch', keyMismatch })

    await openInSystemBrowser(page, tabId)

    await expectToastRecorded(page, tunnelKeyMismatchMessage(keyMismatch))
    expect(await desktopTunnelCreates(page), 'the mismatch ends the open after one add').toHaveLength(1)
    expect(await desktopOpenedUrls(page)).toEqual([])
  })

  test('is absent from the web client', async ({ page, authenticatedWorkspace, testPages }) => {
    void authenticatedWorkspace
    const tabId = await openBrowserTabViaUI(page, testPages.url(PAGE_PATH))

    await openMoreMenu(page, tabId)

    await expect(page.getByTestId('browser-reload-session'), 'the menu is open').toBeVisible()
    await expect(page.getByTestId('browser-open-in-system-browser')).toHaveCount(0)
  })
})
