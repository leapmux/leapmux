/**
 * The pictures of a Computer tab for the manual. `task generate-site-media` runs this spec, and a
 * normal E2E run skips it. The fake companion shows an invented desktop, so no picture contains a
 * real one.
 */

import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { selectComputerMedia, snapAgentControl, snapPickPopover, snapRecordingPlayer, snapSetupCard, snapUserControl } from '../../scripts/site-media/computer'
import { DESKTOP, EXPORT_BUTTON_CENTER, writeComputerScene } from '../../scripts/site-media/computerDesktop'
import { padClip, requireBox, waitForTheme } from '../../scripts/sitePageHelpers'
import { test } from './fixtures'
import { mintInteractiveOAuthCLI, runCLI } from './helpers/cli'
import { computerCLI, computerPane, setWorkerComputerPolicy, startFakeComputerCompanion, waitForComputerFrame } from './helpers/computerTabs'
import { createTestDirectory } from './helpers/runDirectory'
import { setInitialBrowserPref } from './helpers/ui'

test.skip(!selectComputerMedia(), 'Only `task generate-site-media` takes these pictures.')
/** In this window, the pane is as wide as the pictures of the other tabs of the manual, and the desktop fills it. */
const WINDOW = { width: 1236, height: 668 }
/** The setup card is higher than that pane. */
const SETUP_WINDOW = { ...WINDOW, height: 880 }
test.use({ deviceScaleFactor: 2, viewport: WINDOW })

/** How much of the desktop a picture of the controls shows, in CSS pixels. */
const DESKTOP_PREVIEW_HEIGHT = 270
const SHORT_DESKTOP_PREVIEW_HEIGHT = 110
/** What a picture of the element box shows above the box. */
const PICK_CONTEXT_HEIGHT = 96

/** Where a point of the invented desktop is on the page. */
async function onPage(page: Page, tabId: string, { x, y }: { x: number, y: number }) {
  const picture = await requireBox(computerPane(page, tabId).getByTestId('computer-canvas'), 'picture of the desktop')
  return { x: picture.x + x * picture.width / DESKTOP.width, y: picture.y + y * picture.height / DESKTOP.height }
}

/** The pane with its tab bar, down to `height` pixels of the desktop. */
async function paneClip(page: Page, tabId: string, height: number) {
  const tile = await requireBox(page.getByTestId('tile').filter({ has: computerPane(page, tabId) }), 'tile of the Computer tab')
  const desktop = await requireBox(computerPane(page, tabId).getByTestId('computer-viewport'), 'desktop of the Computer tab')
  return padClip({ ...tile, height: desktop.y + height - tile.y }, 0)
}

for (const theme of ['light', 'dark'] as const) {
  test(`takes the pictures of a Computer tab in the ${theme} theme`, async ({ page, browser, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    const scene = createTestDirectory('computer-scene-')
    await writeComputerScene(browser, scene, theme)
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'showDevtoolsReminders', false)
    await page.reload()
    await waitForTheme(page, theme)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    let companion = await startFakeComputerCompanion(leapmuxServer, cli, { scene })
    try {
      const { agentId } = authenticatedWorkspace
      await runCLI(cli, ['tab', 'rename', agentId, 'Billing Agent'])
      const { tab_id: tabId } = await computerCLI(cli, ['open', '--after', agentId, '--bind', agentId, '--mode', 'physical', '--focus']) as { tab_id: string }
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const press = async (testId: string, controller: string) => {
        await pane.getByTestId(testId).click()
        await expect(banner).toHaveAttribute('data-controller', controller)
        await waitForComputerFrame(page, tabId)
        // The pointer leaves the buttons, so they show their normal state.
        await banner.getByText('this computer').hover()
      }
      await waitForComputerFrame(page, tabId)

      await press('computer-resume-agent', 'agent')
      const { x, y } = EXPORT_BUTTON_CENTER
      await computerCLI(cli, ['hover', `${x},${y}`, '--tab', tabId])
      await expect(pane.getByTestId('computer-ghost-cursor')).toBeVisible()
      await snapAgentControl(page, theme, await paneClip(page, tabId, DESKTOP_PREVIEW_HEIGHT))

      await press('computer-take-control', 'viewer')
      await snapUserControl(page, theme, await paneClip(page, tabId, SHORT_DESKTOP_PREVIEW_HEIGHT))

      const pick = pane.getByTestId('computer-pick-button')
      await pick.click()
      await expect(pick).toHaveAttribute('aria-pressed', 'true')
      const button = await onPage(page, tabId, EXPORT_BUTTON_CENTER)
      await page.mouse.move(button.x, button.y, { steps: 4 })
      await page.mouse.click(button.x, button.y)
      const popover = pane.getByTestId('computer-pick-popover')
      await expect(popover).toContainText('Export CSV')
      await popover.getByTestId('computer-pick-note').fill('Export the invoices, and send the file to the accountant.')
      const box = await requireBox(popover, 'element box')
      const paneBox = await requireBox(pane, 'Computer tab')
      const top = box.y - PICK_CONTEXT_HEIGHT
      await snapPickPopover(page, theme, { ...paneBox, y: top, height: box.y + box.height + 24 - top })
      await page.keyboard.press('Escape')
      await expect(popover).toHaveCount(0)

      await press('computer-hand-back', 'agent')
      const record = pane.getByTestId('computer-record-button')
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'true')
      const addPictures = async () => {
        for (let count = 0; count < 6; count++) {
          companion.emitFrame(tabId)
          await page.waitForTimeout(250)
        }
      }
      await addPictures()
      await computerCLI(cli, ['click', `${x},${y}`, '--tab', tabId])
      await addPictures()
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'false')
      await pane.getByTestId('computer-activity-button').click()
      await pane.getByTestId('computer-recording-play').first().click()
      const player = pane.getByTestId('computer-recording-player')
      await player.getByTestId('computer-recording-timeline-item').filter({ hasText: 'click' }).click()
      await expect(player.getByTestId('computer-recording-click-mark')).toBeVisible()
      await expect(player.getByTestId('computer-recording-change-box')).toBeVisible()
      await snapRecordingPlayer(page, theme, await requireBox(player, 'player of the recording'))

      await computerCLI(cli, ['close', '--tab', tabId, '--force'])
      await companion.stop()
      await page.setViewportSize(SETUP_WINDOW)
      await writeComputerScene(browser, scene, theme, { accessibilityGranted: false })
      companion = await startFakeComputerCompanion(leapmuxServer, cli, { scene })
      const { tab_id: setupTabId } = await computerCLI(cli, ['open', '--after', agentId, '--mode', 'physical', '--focus']) as { tab_id: string }
      const card = computerPane(page, setupTabId).getByTestId('computer-status-preflight')
      await expect(card.getByTestId('computer-check-macos-accessibility')).toHaveAttribute('data-ok', 'false')
      await snapSetupCard(page, theme, padClip(await requireBox(card.locator(':scope > *').first(), 'setup card'), 16))
    }
    finally {
      await companion.stop()
      await setWorkerComputerPolicy(leapmuxServer, 'off')
    }
  })
}
