import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { withCleanup } from './helpers/cleanup'
import { computerPane, devWorkerDataDir, openComputerTabViaUI, openNewComputerTabMenu, setWorkerComputerPolicy } from './helpers/computerTabs'
import { waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { ensureWorkerOnline, stopWorker, processTest as test, waitForWorkerOffline } from './process-control-fixtures'

/** The floating window that Run in Terminal opens, with its terminal. */
function floatingTerminal(page: Page) {
  return page.getByTestId('floating-window').filter({ has: page.locator('[data-testid="terminal-view"], .xterm') })
}

interface Box {
  x: number
  y: number
  width: number
  height: number
}

/** The page with the command and the terminal are on screen together, and they do not overlap. */
function expectDisjoint(windowBox: Box | null, commandBox: Box | null) {
  expect(windowBox && commandBox).toBeTruthy()
  const overlaps = windowBox!.x < commandBox!.x + commandBox!.width && commandBox!.x < windowBox!.x + windowBox!.width
    && windowBox!.y < commandBox!.y + commandBox!.height && commandBox!.y < windowBox!.y + windowBox!.height
  expect(overlaps, 'the floating terminal leaves the command visible').toBe(false)
}

/**
 * Verify that the floating terminal opens without overlapping the command.
 * The caller captures `commandBox` before clicking Run in Terminal because the
 * setup command can finish and clear the setup banner before the layout check
 * runs. When `command` is still mounted, its live box is checked as well.
 */
async function expectBeside(page: Page, command: ReturnType<Page['getByTestId']>, commandBox: Box | null) {
  const window = floatingTerminal(page)
  await expect(window).toHaveCount(1)
  await expect(window).toBeVisible()
  const box = await window.boundingBox()
  expectDisjoint(box, commandBox)
  if (await command.isVisible()) {
    const liveArea = await command.boundingBox({ timeout: 250 }).catch(() => null)
    if (liveArea) {
      expectDisjoint(box, liveArea)
    }
  }
}

test('offers setup before the first Computer tab and refreshes the launcher after the command', async ({ authenticatedWorkspace, separateHubWorker, page }) => {
  void authenticatedWorkspace
  const worker = separateHubWorker
  await withCleanup(async () => {
    await setWorkerComputerPolicy(worker, 'off')
    await openNewComputerTabMenu(page)
    const launcher = page.getByTestId('computer-launch-fields')
    const command = launcher.getByTestId('computer-launch-enable')
    await expect(command).toHaveText(`leapmux daemon worker computer enable --data-dir ${devWorkerDataDir(worker)} --mode control`)
    const commandBox = await command.boundingBox()
    await launcher.getByRole('button', { name: 'Run in Terminal' }).click()
    await expectBeside(page, command, commandBox)
    await waitForTerminalText(page, 'Computer Use policy updated')
    // The launcher stays on screen beside the terminal and checks again by itself.
    await expect(launcher.getByTestId('computer-launch-action')).toBeEnabled()
    await expect(command).toHaveCount(0)
    await expect(floatingTerminal(page)).toBeVisible()
  }, () => setWorkerComputerPolicy(worker, 'off'))
})

// The separate Worker has no native Computer supervisor. Use only its private
// policy, and verify the displayed directory before running the command.
test('runs the visible setup command beside the tab, which checks again without a click, and only offers Copy offline', async ({ authenticatedWorkspace, separateHubWorker, page }) => {
  void authenticatedWorkspace
  const worker = separateHubWorker
  await withCleanup(async () => {
    await setWorkerComputerPolicy(worker, 'control')
    const id = await openComputerTabViaUI(page)
    const pane = computerPane(page, id)
    await expect(pane.getByTestId('computer-check-companion-connected')).toBeVisible()
    await setWorkerComputerPolicy(worker, 'off')
    const command = pane.getByTestId('computer-enable-command')
    const run = pane.getByRole('button', { name: 'Run in Terminal' })
    await expect(command).toHaveText(`leapmux daemon worker computer enable --data-dir ${devWorkerDataDir(worker)} --mode control`)
    const commandBox = await command.boundingBox()
    await run.click()
    await expectBeside(page, command, commandBox)
    // The terminal has the keyboard.
    await expect(floatingTerminal(page).locator('textarea')).toBeFocused()
    await waitForTerminalText(page, 'Computer Use policy updated')
    await waitForTerminalReady(page)
    // The Computer tab keeps its tile and its selection, and it shows the new state without a click.
    await expect(pane).toBeVisible()
    await expect(pane.getByRole('button', { name: 'Hand Back / Resume' })).toBeVisible()
    await expect(command).toBeHidden()

    await setWorkerComputerPolicy(worker, 'off')
    await expect(run).toBeVisible()
    // A second click brings the same terminal to the front and starts nothing again.
    await run.click()
    await expect(floatingTerminal(page)).toHaveCount(1)
    await expect(floatingTerminal(page).locator('textarea')).toBeFocused()
    await expect(command).toBeVisible()
    expectDisjoint(await floatingTerminal(page).boundingBox(), await command.boundingBox())
    await expect(run).toBeVisible()
    await stopWorker(worker)
    await waitForWorkerOffline(worker)
    await expect(run).toHaveCount(0)
    await expect(pane.getByTestId('computer-enable-command-copy')).toBeVisible()
  }, async () => {
    await ensureWorkerOnline(worker)
    await setWorkerComputerPolicy(worker, 'off')
  })
})
