/**
 * A Browser tab whose browser runs on one Worker and whose network is another Worker's.
 *
 * Both Workers share this machine's loopback, so what the page can reach cannot show the route. The dependence on the
 * second Worker shows it: while that Worker runs, the tab loads the page through it; once it stops, the tab cannot
 * load, and says which Worker is offline, while a tab without a route still loads.
 */

import type { Page } from '@playwright/test'
import type { ChildProcess } from 'node:child_process'
import type { CLIConfigDir } from './helpers/cli'
import { rmSync } from 'node:fs'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { deregisterWorkerViaAPI } from './helpers/api'
import { browserCLI, browserEval, browserPane, browserPaneIds, openNewBrowserTabMenu, waitForBrowserFrame, waitForNewBrowserPaneId } from './helpers/browserTabs'
import { withCleanup } from './helpers/cleanup'
import { CLIError, mintCLITokenForAdmin } from './helpers/cli'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { createTestDirectory } from './helpers/runDirectory'
import { createServerOutput } from './helpers/serverOutput'

/** The name of the second Worker, which the pane states when it goes offline. */
const NETWORK_WORKER_NAME = 'route-net'
/** The `data` of `leapmux browser network`. */
interface NetworkList {
  requests: Array<{ url: string, request_id: string, status?: number, failure?: string }>
}

/**
 * Open a Browser tab through the New browser tab dialog, which the Browser item opens while two Workers are online:
 * the suite Worker runs it, the second Worker is its network.
 */
async function openRoutedTabViaDialog(page: Page, networkWorkerId: string, url: string): Promise<string> {
  const before = new Set(await browserPaneIds(page))
  await openNewBrowserTabMenu(page)
  const dialog = page.getByTestId('new-browser-tab-dialog')
  await expect(dialog).toBeVisible()
  await dialog.getByTestId('new-browser-tab-network-trigger').click()
  await page.getByTestId(`loading-menu-option-${networkWorkerId}`).click()
  await expect(dialog.getByTestId('new-browser-tab-network-note')).toContainText(`The URL resolves on ${NETWORK_WORKER_NAME}`)
  await dialog.getByTestId('new-browser-tab-url').fill(url)
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  return waitForNewBrowserPaneId(page, before, 'the dialog opens a Browser tab')
}

/** The title of the active page of the Browser tab `tabId`, as the user reads it. */
function pageTitle(cli: CLIConfigDir, tabId: string): Promise<unknown> {
  return browserEval(cli, tabId, 'document.title')
}

test.describe('a Browser tab that reaches another Worker\'s network', () => {
  test('loads through the network Worker, reports it offline, and refuses a link-local address', async ({ page, authenticatedWorkspace, leapmuxServer, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const output = createServerOutput()
    const dataDir = createTestDirectory('leapmux-route-w-')
    let networkProc: ChildProcess | undefined
    let networkWorkerId: string | undefined
    let routedTab = ''
    await withCleanup(async () => {
      const network = await spawnRegisteredWorker({ hubUrl, adminToken }, {
        name: NETWORK_WORKER_NAME,
        dataDir,
        output,
        onSpawn: (proc) => {
          networkProc = proc
        },
      })
      networkWorkerId = network.workerId

      // The dialog opens the tab on the suite Worker, with the second Worker as its network.
      routedTab = await openRoutedTabViaDialog(page, network.workerId, testPages.url('form.html'))
      await waitForBrowserFrame(page, routedTab, 0)
      await expect.poll(() => pageTitle(cli, routedTab), 'the routed tab loads the form').toBe('Test form')
      const { requests } = await browserCLI(cli, ['network', '--tab', routedTab]) as NetworkList
      expect(requests.map(request => request.url)).toContain(testPages.url('form.html'))
      // The network Worker refuses a link-local address, as the browser's own Worker would.
      await expect(browserCLI(cli, [
        'goto',
        'http://169.254.169.254/',
        '--tab',
        routedTab,
      ]))
        .rejects
        .toThrow(/ERR_(PROXY|TUNNEL|SOCKS)_CONNECTION_FAILED/)
      await browserCLI(cli, [
        'goto',
        testPages.url('form.html'),
        '--tab',
        routedTab,
      ])
      await expect.poll(() => pageTitle(cli, routedTab), 'the same route loads the form again').toBe('Test form')

      // Without the network Worker, the routed tab cannot load, and its pane identifies that Worker.
      const beforeReload = await browserCLI(cli, ['network', '--all', '--tab', routedTab]) as NetworkList
      const previousRequestIds = new Set(beforeReload.requests.map(request => request.request_id))
      await stopProcess(networkProc!)
      networkProc = undefined
      await browserCLI(cli, ['reload', '--tab', routedTab]).catch((error: unknown) => {
        if (!(error instanceof CLIError) || error.code !== 'browser_refused')
          throw error
      })
      await expect(browserPane(page, routedTab).getByTestId('browser-status-notice'))
        .toHaveText(`The network Worker ${NETWORK_WORKER_NAME} is offline or unreachable.`)
      await expect.poll(async () => {
        // A poll can read the request before Chromium marks it failed. Include requests the CLI already read.
        const afterReload = await browserCLI(cli, [
          'network',
          '--all',
          '--failed',
          '--tab',
          routedTab,
        ]) as NetworkList
        return afterReload.requests
          .filter(request => request.url === testPages.url('form.html') && !previousRequestIds.has(request.request_id))
          .map(request => ({ status: request.status ?? 0, failure: request.failure }))
      }, { message: 'the offline reload fails to fetch the form document' })
        .toEqual([
          expect.objectContaining({
            status: 0,
            failure: expect.stringMatching(/ERR_(PROXY|TUNNEL|SOCKS)_CONNECTION_FAILED/),
          }),
        ])

      // A tab without a route, on the same Worker, still loads the page.
      const plain = await browserCLI(cli, [
        'open',
        testPages.url('form.html'),
        '--new',
        '--after',
        routedTab,
        '--worker',
        workerId,
      ]) as { target: { tab_id: string } }
      await expect.poll(() => pageTitle(cli, plain.target.tab_id), 'a tab without a route loads the form').toBe('Test form')
    }, async () => {
      if (networkProc)
        await stopProcess(networkProc)
      if (routedTab)
        await browserCLI(cli, ['close', '--tab', routedTab]).catch(() => {})
      if (networkWorkerId)
        await deregisterWorkerViaAPI(hubUrl, adminToken, networkWorkerId).catch(() => {})
      rmSync(dataDir, { recursive: true, force: true })
    })
  })
})
