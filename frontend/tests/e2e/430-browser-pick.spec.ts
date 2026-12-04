/**
 * The element picker and the start page of a Browser tab that the user drives.
 *
 * The picker runs on the Worker through Chromium's inspect mode. A pick holds the element's role and name, a crop,
 * and the source location that the page's framework states. The pages are the pick fixtures of the Worker's Go tests,
 * which the test page server serves below `/pick/`. `claude-code/browser-pick.spec.ts` sends a pick to an agent.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { browserCLI, browserPane, openBlankBrowserTabViaUI, openBrowserTabViaUI, pickPageElement, startElementPicker, waitForBrowserFrame } from './helpers/browserTabs'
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
    const tabId = await openBrowserTabViaUI(page, pickPageUrl(testPages, 'plain.html'))
    await waitForBrowserFrame(page, tabId, 0)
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
    await expect(popover.getByTestId('browser-pick-to-trigger')).toHaveText('To: Choose agent')
    await expect(popover.getByTestId('browser-pick-send')).toBeDisabled()
    await expect(popover.getByTestId('browser-pick-queue')).toHaveCount(0)
    await expect(popover.getByTestId('browser-pick-steer')).toHaveCount(0)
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
