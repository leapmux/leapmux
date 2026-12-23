import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { installDesktopTunnelMock } from './helpers/desktopTunnelMock'
import { measurePageAlpha } from './helpers/pageAlpha'
import { setPreferenceScope } from './helpers/preferences'
import { typeInTerminal, waitForTerminalReady } from './helpers/terminal'
import { agentTabs, loginViaToken, openPreferencesDialog, openTerminalViaUI, openWorkspace, setInitialBrowserPref, terminalTabs } from './helpers/ui'

// The suite runs no desktop shell, so the mock shell reports a window that can show what is behind it. The alpha of the
// page is then what decides which pixels of the real window show the desktop.

const OPACITY = 0.5

/** The content of the first tile. A terminal fills it. */
const tileContent = (page: Page) => page.locator('[data-testid="tile"] [data-tile-content]').first()

const OPAQUE = { inside: 0, typicalInside: 1, outside: 0 }

async function expectSeeThroughTerminal(page: Page): Promise<void> {
  await expect(async () => {
    const alpha = await measurePageAlpha(page, tileContent(page))
    expect(alpha.outside, 'only the terminal is see-through').toBe(0)
    expect(alpha.typicalInside).toBeCloseTo(OPACITY, 2)
    expect(alpha.inside).toBeGreaterThan(0.9)
  }).toPass()
}

async function expectOpaquePage(page: Page): Promise<void> {
  await expect(async () => {
    expect(await measurePageAlpha(page, tileContent(page))).toEqual(OPAQUE)
  }).toPass()
}

test.describe('See-through terminals in the desktop app', () => {
  // The rule must win over the boot stylesheet in both polarities.
  for (const mode of ['light', 'dark'] as const) {
    test(`shows the desktop through a terminal tab, and through nothing else, in ${mode} mode`, async ({ page, workspace, leapmuxServer }) => {
      await loginViaToken(page, leapmuxServer.adminToken)
      await installDesktopTunnelMock(page, { expectedUserId: leapmuxServer.adminUserId, seeThroughWindow: true })
      await openWorkspace(page, workspace.workspaceId)
      await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalBackgroundOpacity', OPACITY)
      await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'theme', { name: 'default', mode })
      await page.reload()
      await openTerminalViaUI(page)
      await waitForTerminalReady(page)
      await expect(page.locator('html')).toHaveAttribute('data-theme', mode)
      await expectSeeThroughTerminal(page)

      // An agent tab in the same tile closes the page again.
      await agentTabs(page).first().click()
      await expect(agentTabs(page).first()).toHaveAttribute('aria-selected', 'true')
      await expectOpaquePage(page)
      await terminalTabs(page).first().click()
      await expectSeeThroughTerminal(page)

      // A tile beside the terminal, and the line between the two, stay opaque.
      await page.getByTestId('split-vertical').first().click()
      await expect(page.getByTestId('tile')).toHaveCount(2)
      await expectSeeThroughTerminal(page)
    })
  }

  // A full-screen program repaints the whole screen in one color, as this erase does.
  for (const [renderer, name] of [
    ['webgl', 'WebGL'],
    ['canvas', 'DOM'],
  ] as const) {
    test(`shows the desktop through a program that paints the terminal's own color, in the ${name} renderer`, async ({ page, workspace, leapmuxServer }) => {
      await loginViaToken(page, leapmuxServer.adminToken)
      await installDesktopTunnelMock(page, { expectedUserId: leapmuxServer.adminUserId, seeThroughWindow: true })
      await openWorkspace(page, workspace.workspaceId)
      await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalBackgroundOpacity', OPACITY)
      await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalRenderer', renderer)
      await page.reload()
      const terminalId = await openTerminalViaUI(page)
      await waitForTerminalReady(page)
      await expect.poll(() => page.evaluate(id => (window as any).__terminalRendererFor(id) as string, terminalId))
        .toBe(renderer === 'webgl'
          ? 'webgl'
          : 'dom')
      const background = await page.locator('[data-testid="tile"] [data-testid="terminal-view"]').first().evaluate(el => getComputedStyle(el).getPropertyValue('--terminal-background').trim())
      const [red, green, blue] = background.slice(1).match(/../g)!.map(channel => Number.parseInt(channel, 16)) as [number, number, number]
      // `read` holds the painted screen, because the next prompt of the shell can erase it.
      const paintScreen = (color: string) => typeInTerminal(page, String.raw`printf '\033[48;2;${color}m\033[2J\033[H'; read -r _; printf '\033[0m'`)

      // One step away from the background is a color of its own. It comes first, so the see-through screen below is
      // not the one from before the paint.
      await paintScreen(`${red};${green};${blue + 1}`)
      await expect(async () => {
        const alpha = await measurePageAlpha(page, tileContent(page))
        expect(alpha.typicalInside).toBe(1)
        expect(alpha.outside).toBe(0)
      }).toPass()
      await page.keyboard.press('Enter')

      await paintScreen(`${red};${green};${blue}`)
      await expectSeeThroughTerminal(page)
      await page.keyboard.press('Enter')
    })
  }

  test('turns off and on in Preferences without a restart', async ({ page, workspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await installDesktopTunnelMock(page, { expectedUserId: leapmuxServer.adminUserId, seeThroughWindow: true })
    await openWorkspace(page, workspace.workspaceId)
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'terminalBackgroundOpacity', OPACITY)
    await page.reload()
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    await expectSeeThroughTerminal(page)

    const setSeeThrough = async (on: boolean) => {
      await openPreferencesDialog(page, 'terminal')
      const dialog = page.getByRole('dialog', { name: 'Preferences' })
      // The device tier keeps the change out of the account that the other specs share.
      await setPreferenceScope(page, 'terminal.seeThrough', 'device')
      await dialog.getByRole('switch', { name: 'See-through terminals' }).setChecked(on)
      await dialog.getByLabel('Close').click()
      await expect(dialog).toHaveCount(0)
    }
    await setSeeThrough(false)
    await expectOpaquePage(page)
    await setSeeThrough(true)
    await expectSeeThroughTerminal(page)
  })
})
