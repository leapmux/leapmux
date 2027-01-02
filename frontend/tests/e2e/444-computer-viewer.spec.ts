/**
 * What a viewer of a Computer tab does and sees: the pointer, the wheel and a paste reach the desktop at the correct
 * place, also in its real size. Private Entry hides the desktop from another viewer, and an interruption of the system
 * ends by itself. The desktop is the synthetic one of `leapmux-computer-use --fake`, whose log lists each action that
 * reached it.
 */

import type { Page } from '@playwright/test'
import type { CLIConfigDir } from './helpers/cli'
import type { FakeComputerAction, FakeComputerCompanion } from './helpers/computerTabs'
import type { SuiteServerState } from './helpers/suiteServer'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintInteractiveOAuthCLI } from './helpers/cli'
import {
  computerPane,
  expectComputerCanvasCleared,
  expectComputerCanvasPainted,
  openComputerTabViaUI,
  setWorkerComputerPolicy,
  startFakeComputerCompanion,
  waitForComputerFrame,
} from './helpers/computerTabs'
import { withExtraClients } from './helpers/multiClient'
import { getRecordedToasts } from './helpers/toast'
import { loginViaToken, openWorkspace, setInitialBrowserPref, tabById, waitForWorkspaceReady } from './helpers/ui'

/** The displays of the fake desktop, in desktop coordinates. */
const FIRST_DISPLAY = { x: 0, y: 0, width: 1280, height: 800 }
const SECOND_DISPLAY = { x: 1280, y: 0, width: 1920, height: 1080 }

/** The canvas shows a display with less pixels than it has, so one CSS pixel covers a few desktop units. */
const TOLERANCE = 4

interface Fraction { x: number, y: number }

/** The point of the canvas at `at`, in the coordinates of the host page. */
async function canvasPoint(page: Page, tabId: string, at: Fraction): Promise<{ x: number, y: number }> {
  const box = (await computerPane(page, tabId).getByTestId('computer-canvas').boundingBox())!
  return { x: box.x + box.width * at.x, y: box.y + box.height * at.y }
}

/** Expect that `action` acted at `at` of `display`. */
function expectAt(action: FakeComputerAction, display: typeof FIRST_DISPLAY, at: Fraction): void {
  expect(Math.abs(action.x - (display.x + display.width * at.x)), `x of ${JSON.stringify(action)}`).toBeLessThanOrEqual(TOLERANCE)
  expect(Math.abs(action.y - (display.y + display.height * at.y)), `y of ${JSON.stringify(action)}`).toBeLessThanOrEqual(TOLERANCE)
}

test.describe('the viewer of a Computer tab', () => {
  test.beforeEach(async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    // The banner of the developer tools comes at any time, and moves the pane between two steps of the pointer.
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'showDevtoolsReminders', false)
    await page.reload()
    await waitForWorkspaceReady(page)
  })

  test.afterEach(async ({ leapmuxServer }) => {
    // The Worker is shared, so restore its default policy.
    await setWorkerComputerPolicy(leapmuxServer, 'off')
  })

  /** Permit control on the shared Worker, and run `body` with a connected fake companion. */
  async function withCompanion(server: SuiteServerState, body: (cli: CLIConfigDir, companion: FakeComputerCompanion) => Promise<void>): Promise<void> {
    const cli = await mintInteractiveOAuthCLI(server)
    await setWorkerComputerPolicy(server, 'control')
    const companion = await startFakeComputerCompanion(server, cli)
    try {
      await body(cli, companion)
    }
    finally {
      await companion.stop()
    }
  }

  async function openWithControl(page: Page): Promise<string> {
    const tabId = await openComputerTabViaUI(page)
    await waitForComputerFrame(page, tabId)
    const pane = computerPane(page, tabId)
    await pane.getByTestId('computer-take-control').click()
    await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'viewer')
    return tabId
  }

  test('clicks, drags, scrolls and pastes at the place that the viewer sees, on each display', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await withCompanion(leapmuxServer, async (_cli, companion) => {
      const tabId = await openWithControl(page)
      const actions = (...kinds: string[]) => companion.receivedActions(tabId).filter(action => kinds.includes(action.kind))
      const from = { x: 0.25, y: 0.25 }
      const to = { x: 0.75, y: 0.75 }

      // A drag: the button stays down on the desktop between the press and the release.
      const start = await canvasPoint(page, tabId, from)
      const end = await canvasPoint(page, tabId, to)
      await page.mouse.move(start.x, start.y)
      await page.mouse.down()
      await page.mouse.move(end.x, end.y, { steps: 4 })
      await page.mouse.up()
      await expect.poll(() => actions('mouse_down', 'mouse_up').map(action => action.kind)).toEqual(['mouse_down', 'mouse_up'])
      const [down, up] = actions('mouse_down', 'mouse_up')
      expect([down!.button, up!.button]).toEqual(['left', 'left'])
      expectAt(down!, FIRST_DISPLAY, from)
      expectAt(up!, FIRST_DISPLAY, to)
      const order = companion.receivedActions(tabId).map(action => action.kind)
      expect(order.slice(order.indexOf('mouse_down'), order.indexOf('mouse_up')), 'the pointer moves during the press').toContain('move')

      await page.mouse.wheel(0, 120)
      await expect.poll(() => actions('scroll').length).toBeGreaterThan(0)
      expectAt(actions('scroll')[0]!, FIRST_DISPLAY, to)
      expect(actions('scroll')[0]!.delta_y).toBeGreaterThan(0)

      await computerPane(page, tabId).getByTestId('computer-viewport').evaluate((viewport) => {
        const data = new DataTransfer()
        data.setData('text/plain', 'pasted text')
        viewport.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
      })
      await expect.poll(() => actions('type').length, { message: 'a paste types its text' }).toBe(1)

      // The second display starts at x = 1280 of the desktop.
      const seq = await waitForComputerFrame(page, tabId)
      await computerPane(page, tabId).getByTestId('computer-toolbar').getByRole('radio', { name: 'Display 2', exact: true }).click()
      await waitForComputerFrame(page, tabId, seq)
      await expect.poll(async () => {
        const box = (await computerPane(page, tabId).getByTestId('computer-canvas').boundingBox())!
        return box.width / box.height
      }, { message: 'the pane shows the shape of the second display' }).toBeCloseTo(SECOND_DISPLAY.width / SECOND_DISPLAY.height, 1)
      const point = await canvasPoint(page, tabId, to)
      await page.mouse.click(point.x, point.y)
      await expect.poll(() => actions('mouse_up').length).toBe(2)
      expectAt(actions('mouse_down').at(-1)!, SECOND_DISPLAY, to)
    })
  })

  test('keeps the picture at its place while the numbers of the toolbar change', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await withCompanion(leapmuxServer, async (_cli, companion) => {
      const tabId = await openWithControl(page)
      const pane = computerPane(page, tabId)
      const numbers = pane.getByTestId('computer-telemetry')
      const canvas = pane.getByTestId('computer-canvas')
      const toolbar = pane.getByTestId('computer-toolbar')
      const place = async () => [await toolbar.boundingBox(), await canvas.boundingBox()]
      // At this width, the longer text would need the space of the second group.
      await expect(numbers).toHaveText('JPEG · 64×48')
      const before = await place()
      let seq = await waitForComputerFrame(page, tabId)
      await expect.poll(async () => {
        companion.emitFrame(tabId)
        seq = await waitForComputerFrame(page, tabId, seq)
        return numbers.textContent()
      }, { message: 'the badge gets the number of pictures in each second' }).toMatch(/ fps$/)
      expect(await place(), 'the toolbar and the picture stay').toEqual(before)
    })
  })

  test('shows the desktop in its real size, and a click after a scroll lands on what the viewer sees', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await withCompanion(leapmuxServer, async (_cli, companion) => {
      const tabId = await openWithControl(page)
      const pane = computerPane(page, tabId)
      const toolbar = pane.getByTestId('computer-toolbar')
      await waitForComputerFrame(page, tabId)
      await toolbar.getByRole('radio', { name: 'Display 2', exact: true }).click()
      await toolbar.getByRole('radio', { name: '1:1', exact: true }).click()

      /** The rectangle of the desktop, from the top left corner of the visible part. */
      const desktop = async () => {
        const visible = (await pane.getByTestId('computer-viewport').boundingBox())!
        const picture = (await pane.getByTestId('computer-canvas').boundingBox())!
        return [picture.x - visible.x, picture.y - visible.y, picture.width, picture.height].map(Math.round)
      }
      const { width, height } = SECOND_DISPLAY
      await expect.poll(desktop, { message: 'one unit of the second display covers one pixel' }).toEqual([0, 0, width, height])
      await pane.getByTestId('computer-viewport-scroller').evaluate(element => element.scrollTo(600, 300))
      await expect.poll(desktop, { message: 'the picture follows the scroll position' }).toEqual([-600, -300, width, height])

      const visible = (await pane.getByTestId('computer-viewport').boundingBox())!
      await page.mouse.click(visible.x + 250, visible.y + 150)
      const actions = (kind: string) => companion.receivedActions(tabId).filter(action => action.kind === kind)
      await expect.poll(() => actions('mouse_up').length).toBe(1)
      expectAt(actions('mouse_down')[0]!, SECOND_DISPLAY, { x: 850 / width, y: 450 / height })

      // The wheel belongs to the desktop while the viewer has the control, so the picture stays.
      await page.mouse.wheel(0, 120)
      await expect.poll(() => actions('scroll').length).toBeGreaterThan(0)
      expect(await desktop()).toEqual([-600, -300, width, height])
      await pane.getByTestId('computer-hand-back').click()
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'local')
      await page.mouse.move(visible.x + 250, visible.y + 150)
      await page.mouse.wheel(0, 60)
      await expect.poll(desktop, { message: 'the wheel scrolls the picture of a viewer without the control' }).toEqual([-600, -360, width, height])
    })
  })

  test('shows an interruption of the system over the last picture, and continues without a handback', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await withCompanion(leapmuxServer, async (_cli, companion) => {
      const tabId = await openWithControl(page)
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const message = pane.getByTestId('computer-interruption')
      const seq = await waitForComputerFrame(page, tabId)
      const generation = await banner.getAttribute('data-session-generation')

      companion.interrupt(tabId)
      await expect(message).toContainText('The system shows its separate screen.')
      await expect(pane.getByTestId('computer-viewport')).toHaveAttribute('data-frame-cleared', 'false')
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      // A press and a key can only wake the display. The checks after the interruption prove that neither arrived.
      const covered = (await pane.getByTestId('computer-viewport').boundingBox())!
      await page.mouse.click(covered.x + covered.width / 4, covered.y + covered.height / 4)
      await page.keyboard.press('a')

      companion.endInterruption(tabId)
      await expect(message).toHaveCount(0)
      await waitForComputerFrame(page, tabId, seq)
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      await expect(banner).toHaveAttribute('data-session-generation', generation!)
      const at = { x: 0.5, y: 0.5 }
      const point = await canvasPoint(page, tabId, at)
      await page.mouse.click(point.x, point.y)
      const presses = () => companion.receivedActions(tabId).filter(action => action.kind === 'mouse_down')
      await expect.poll(() => presses().length).toBe(1)
      expectAt(presses()[0]!, FIRST_DISPLAY, at)
      expect(companion.receivedActions(tabId).filter(action => action.kind === 'type')).toEqual([])
      // The Worker refused the movement, and the user reads nothing about it.
      expect((await getRecordedToasts(page)).map(toast => toast.message)).not.toContainEqual(expect.stringContaining('did not accept your input'))
    })
  })

  test('keeps the control of the user when the window changes to the phone layout and back', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await withCompanion(leapmuxServer, async (_cli, companion) => {
      const tabId = await openWithControl(page)
      const banner = computerPane(page, tabId).getByTestId('computer-control-banner')
      const desktop = page.viewportSize()!
      const presses = () => companion.receivedActions(tabId).filter(action => action.kind === 'mouse_down').length
      for (const size of [{ width: 390, height: 844 }, desktop]) {
        const before = presses()
        await page.setViewportSize(size)
        await expect(page.locator('[data-testid="mobile-swipe-band"]:visible')).toHaveCount(size === desktop ? 0 : 1)
        await waitForComputerFrame(page, tabId)
        await expect(banner).toContainText('You control this computer.')
        const point = await canvasPoint(page, tabId, { x: 0.5, y: 0.5 })
        await page.mouse.click(point.x, point.y)
        await expect.poll(presses, { message: 'the desktop takes the click of the user' }).toBe(before + 1)
      }
    })
  })

  test('shows the complete setup card in a pane that is lower than the card', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const desktop = page.viewportSize()!
    const tabId = await openComputerTabViaUI(page)
    const card = computerPane(page, tabId).getByTestId('computer-status-preflight')
    await page.setViewportSize({ width: 390, height: 600 })
    try {
      await expect(card.getByRole('heading')).toBeVisible()
      await expect.poll(() => card.evaluate(element => element.scrollHeight - element.clientHeight), { message: 'the card needs the scrollbar' }).toBeGreaterThan(0)
      await card.evaluate(element => element.scrollTo({ top: 0 }))
      await expect(card.getByRole('heading')).toBeInViewport({ ratio: 1 })
      await card.evaluate(element => element.scrollTo({ top: element.scrollHeight }))
      await expect(card.getByTestId('computer-check-again')).toBeInViewport({ ratio: 1 })
    }
    finally {
      await page.setViewportSize(desktop)
    }
  })

  test('hides the desktop from another viewer during Private Entry, and shows it again to both', async ({ page, browser, authenticatedWorkspace, leapmuxServer }) => {
    await withCompanion(leapmuxServer, async () => {
      const tabId = await openWithControl(page)
      await withExtraClients(browser, leapmuxServer, 1, async ([other]) => {
        await loginViaToken(other, leapmuxServer.adminToken)
        await openWorkspace(other, authenticatedWorkspace.workspaceId)
        await tabById(other, tabId).click()
        await waitForComputerFrame(other, tabId)
        await expectComputerCanvasPainted(other, tabId)
        // Both views show the same display, so the view with the control selects it.
        const secondDisplay = (viewer: Page) => computerPane(viewer, tabId).getByRole('radio', { name: 'Display 2', exact: true })
        await expect(secondDisplay(other)).toHaveAttribute('aria-disabled', 'true')
        await expect(secondDisplay(page)).not.toHaveAttribute('aria-disabled')

        const toggle = computerPane(page, tabId).getByTestId('computer-private-entry-toggle')
        await toggle.click()
        await expect(toggle).toHaveAttribute('aria-pressed', 'true')
        await expectComputerCanvasCleared(other, tabId)
        await expect(computerPane(other, tabId).getByTestId('computer-cleared-curtain')).toContainText('Another viewer is in Private Entry.')
        await expectComputerCanvasPainted(page, tabId)
        // The dialog for a password can be on the other display.
        await secondDisplay(page).click()
        await expect.poll(async () => {
          const box = (await computerPane(page, tabId).getByTestId('computer-canvas').boundingBox())!
          return box.width / box.height
        }, { message: 'the view in Private Entry shows the second display' }).toBeCloseTo(SECOND_DISPLAY.width / SECOND_DISPLAY.height, 1)
        await expectComputerCanvasCleared(other, tabId)

        await toggle.click()
        await expect(toggle).toHaveAttribute('aria-pressed', 'false')
        for (const viewer of [page, other]) {
          await waitForComputerFrame(viewer, tabId)
          await expectComputerCanvasPainted(viewer, tabId)
        }
        await computerPane(page, tabId).getByTestId('computer-hand-back').click()
        await expect(secondDisplay(other)).not.toHaveAttribute('aria-disabled')
      })
    })
  })
})
