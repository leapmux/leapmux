import { expect } from '@playwright/test'
import { PROVIDER_DISPLAY_NAME, PROVIDER_DISPLAY_ORDER } from '../../src/generated/contracts/providers'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { openLocalDraft } from './helpers/localDraft'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { composerEditor, expectAgentTabCount, launcherForTile, openAgentInfoCard, openAgentViaUI, openPaletteWithKeys, tabById } from './helpers/ui'

/**
 * Smoke test for the tab bar's new-agent flow. The TabBar component's
 * dropdown structure, double-click rename behavior, and click handlers are
 * exercised by direct component tests in `Tile.test.tsx` and the various
 * `tab.store.test.ts` cases. This e2e exercises the part that only a real
 * browser + real worker can verify: a new agent reaching ACTIVE status,
 * the editor becoming focused, and the session-ID footer populating after
 * the first turn completes.
 */

test.describe('TabBar Improvements', () => {
  test('floats a tab from the palette and returns it through its menu without a shortcut', async ({ page, authenticatedWorkspace }) => {
    const tab = tabById(page, authenticatedWorkspace.agentId)
    await tab.click()
    await openPaletteWithKeys(page)
    const palette = page.getByTestId('command-palette')
    await palette.getByTestId('command-palette-search').fill('>Toggle Floating Tab')
    await palette.getByRole('menuitemradio', { name: 'Toggle Floating Tab' }).click()
    const floating = page.getByTestId('floating-window')
    await expect(floating.getByTestId('tab')).toHaveAttribute('data-tab-id', authenticatedWorkspace.agentId)
    await tab.click({ button: 'right' })
    const dock = page.locator('[data-testid="tab-bar-tab-menu"]:popover-open').getByTestId('tab-menu-pop')
    await expect(dock).toHaveText('Pop In to Main Window')
    await dock.click()
    await expect(floating).toHaveCount(0)
    await expect(tab).toBeVisible()
  })

  test('separates the new tab buttons from the tab strip and tile actions', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const buttons = page.getByTestId('new-tab-button').filter({ visible: true }).locator('../..')
    const actions = page.getByTestId('make-grid').filter({ visible: true }).locator('../..')
    await expect(actions).toHaveCSS('border-left-width', '1px')
    const divider = await actions.evaluate(el => getComputedStyle(el).borderLeft)
    await expect(buttons).toBeVisible()
    expect(await buttons.evaluate(el => getComputedStyle(el).borderLeft)).toBe(divider)
  })

  // The fill is the only mark of the active tab, so the hover style must not remove it.
  test('keeps the active tab filled while the pointer is on it', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await openAgentViaUI(page)
    await expectAgentTabCount(page, 2)
    const active = page.locator('[data-testid="tab"][aria-selected="true"]:visible')
    const other = page.locator('[data-testid="tab"][aria-selected="false"]:visible')
    /** The color that a variable of the theme gives on this page. */
    const themeColor = (name: string) => page.evaluate((variable) => {
      const sample = document.createElement('div')
      sample.style.backgroundColor = `var(${variable})`
      document.body.append(sample)
      const color = getComputedStyle(sample).backgroundColor
      sample.remove()
      return color
    }, name)

    await composerEditor(page).hover()
    await expect(active).toHaveCSS('background-color', await themeColor('--sidebar-selected'))
    await active.hover()
    await expect(active).toHaveCSS('background-color', await themeColor('--sidebar-selected-hover'))
    await other.hover()
    await expect(active).toHaveCSS('background-color', await themeColor('--sidebar-selected'))
    await expect(other).toHaveCSS('background-color', await themeColor('--lm-bg-translucent'))
  })

  test('new agent tab focuses editor and surfaces session ID after first turn', async ({ page, authenticatedWorkspace, modelScript }) => {
    const local = await openLocalDraft(page, 'Leave this draft open while starting an agent')
    await tabById(page, authenticatedWorkspace.agentId).click()
    await openAgentViaUI(page)
    await expect(local).toHaveCount(1)
    await expectAgentTabCount(page, 2)
    const newAgent = page.locator('[data-testid="tab"][data-tab-type="agent"][aria-selected="true"]:visible')
    await expect(newAgent).not.toHaveAttribute('data-tab-id', authenticatedWorkspace.agentId)

    const editor = composerEditor(page)
    await expect(editor).toBeVisible()
    await expect(editor).toBeFocused()

    // A scripted turn: the init message that carries the session ID arrives
    // alongside the first response, and the helper waits for that response in
    // an ASSISTANT bubble. The prompt also says "hello", so a wait on any
    // message text would pass on the user's own bubble.
    await sendScriptedTurn(page, modelScript, sayExactly('hello'))

    const popover = await openAgentInfoCard(page)
    // Scoped to THIS popover. The same card also hangs off the `[+]` menu's
    // "Agent Info" item, and a popover keeps its children mounted while closed,
    // so both copies of every row are in the DOM at all times -- an unscoped row
    // locator matches two elements and fails strict mode.
    const sessionIdValue = popover.locator('[data-testid="session-id-value"]')
    await expect(sessionIdValue).toBeVisible()
    const text = await sessionIdValue.textContent()
    expect(text?.length ?? 0).toBeGreaterThan(0)
    await expect(local).toHaveCount(1)
    await page.keyboard.press('Escape')
    const other = tabById(page, authenticatedWorkspace.agentId)
    const id = (await newAgent.getAttribute('data-tab-id'))!
    await other.click()
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    await expect(composerEditor(page)).toBeFocused()
    const background = tabById(page, id)
    await background.getByRole('tab').hover()
    const hover = page.getByTestId('agent-tab-info')
    await expect(hover.getByTestId('session-id-value')).toHaveText(text!)
    await expect(other).toHaveAttribute('aria-selected', 'true')
    await hover.getByTestId('session-id-copy').click()
    await expect(hover).toBeVisible()
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain(text!)
    await background.getByTestId('tab-close').hover()
    await expect(hover).toBeHidden()
    await expect(background).toHaveAttribute('aria-selected', 'false')
  })

  /**
   * The tab used to swallow `contextmenu` and offer nothing in its place, which is
   * strictly worse than leaving the browser's own menu alone. It now carries the
   * actions the tab already had by other means.
   */
  test('right-click on a tab opens its menu, and Rename starts the inline edit', async ({ page, authenticatedWorkspace }) => {
    await openAgentViaUI(page)

    const tab = page.locator('[data-testid="tab"]:visible').first()
    await expect(tab).toBeVisible()

    await tab.click({ button: 'right' })

    // Scoped to the OPEN popover: every tab mounts its own menu, and a popover
    // keeps its children in the DOM while closed.
    const menu = page.locator('[data-testid="tab-bar-tab-menu"]:popover-open')
    await expect(menu).toBeVisible()
    await expect(menu.locator('[data-testid="tab-menu-rename"]')).toBeVisible()
    await expect(menu.locator('[data-testid="tab-menu-close"]')).toBeVisible()
    // Proves the whole `tabPop` chain -- TileRenderer builds it per tab from the
    // same function the tile-level affordance uses, TabBar forwards it, the menu
    // renders it. The tile is in the main window here, so it reads "Pop out".
    await expect(menu.locator('[data-testid="tab-menu-pop"]')).toHaveText('Pop Out to Floating Window')
    // Tile-scoped actions stay on the tile's own surfaces, not on a tab's menu.
    await expect(menu.locator('[data-testid="split-vertical"]')).toHaveCount(0)
    await expect(menu.locator('[data-testid="make-grid-menu-item"]')).toHaveCount(0)

    await menu.locator('[data-testid="tab-menu-rename"]').click()
    await expect(page.locator('[data-testid="tab-rename-input"]:visible')).toBeFocused()
  })

  /**
   * The tab bar renders draft-tab buttons for Agent, Terminal, and Browser plus
   * the dropdown menu. Each draft button opens a local draft tab in that mode,
   * and each provider glyph inside the dropdown menu opens an agent of that
   * provider.
   */
  test('tab bar buttons open agent, terminal, and browser drafts and menu provider glyphs open each provider', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    // Draft-tab buttons on the wide tab bar: Agent, Terminal, Browser.
    const launcher = page.locator('[data-testid="tab-launcher"]:visible')
    await page.locator('[data-testid="new-tab-button"]:visible').first().click()
    await expect(page.getByTestId('draft-tab')).toBeVisible()
    await expect(launcher.getByRole('radio', { name: 'Agent' })).toHaveAttribute('aria-checked', 'true')
    await page.getByRole('button', { name: 'Close Local Draft' }).click()
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)

    await page.locator('[data-testid="new-terminal-button"]:visible').first().click()
    await expect(page.getByTestId('draft-tab')).toBeVisible()
    await expect(launcher.getByRole('radio', { name: 'Terminal' })).toHaveAttribute('aria-checked', 'true')
    await page.getByRole('button', { name: 'Close Local Draft' }).click()
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)

    const browserBtn = page.locator('[data-testid="new-browser-button"]:visible').first()
    await expect(browserBtn).toBeVisible()
    if (!await browserBtn.isDisabled()) {
      await browserBtn.click()
      await expect(page.getByTestId('draft-tab')).toBeVisible()
      await expect(launcher.getByRole('radio', { name: 'Browser' })).toHaveAttribute('aria-checked', 'true')
      await page.getByRole('button', { name: 'Close Local Draft' }).click()
      await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    }

    // Quick-launch provider glyphs live in the dropdown menu.
    await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
    const readProviders = () => page.locator('menu[popover]:visible [data-testid^="menu-new-agent-"]').evaluateAll(
      buttons => buttons
        .map(button => button.getAttribute('data-testid') ?? '')
        .filter(id => /^menu-new-agent-\d+$/.test(id))
        .map(id => Number(id.replace(/^menu-new-agent-/, ''))),
    )
    await expect.poll(readProviders, 'the dropdown menu offers at least one provider button').not.toHaveLength(0)
    const providers = await readProviders()
    expect(providers).toEqual(PROVIDER_DISPLAY_ORDER.filter(provider => providers.includes(provider)))
    await page.keyboard.press('Escape')

    // The dropdown lists every provider CLI installed on the host, while the
    // mock-chromium project only wires mock model servers for Claude Code and
    // Codex (the two providers previously exposed on the bar). Exercise those
    // when available, falling back to the first two menu providers.
    const mockBacked = [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX].filter(p => providers.includes(p))
    const providersToExercise = mockBacked.length > 0
      ? mockBacked
      : providers.slice(0, 2)

    for (const provider of providersToExercise) {
      expect(provider in AgentProvider, `the menu button's test id states a known provider: ${provider}`).toBe(true)
      const tabsBefore = await page.locator('[data-testid="tab"]:visible').count()
      await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
      await page.locator(`menu[popover]:visible [data-testid="menu-new-agent-${provider}"]`).click()
      await expectAgentTabCount(page, tabsBefore + 1)

      const popover = await openAgentInfoCard(page)
      await expect(popover.locator('[data-testid="info-row-agent-type"] span').last())
        .toContainText(PROVIDER_DISPLAY_NAME[provider as AgentProvider] ?? 'Unknown')
      await page.keyboard.press('Escape')
      await expect(popover).not.toBeVisible()
    }
  })

  test('narrow tile collapses the three draft buttons into a compact + and dropdown pair', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace

    // Keep desktop layout (>=768px) while making a 2-way vertical split land
    // each tile below the 480px `full` threshold.
    await page.setViewportSize({ width: 1000, height: 720 })
    await page.locator('[data-testid="split-vertical"]:visible').first().click()

    const narrowTile = page.locator('[data-tile-size="narrow"], [data-tile-size="compact"], [data-tile-size="minimal"]').first()
    await expect(narrowTile).toBeVisible()
    await expect(narrowTile.getByTestId('new-terminal-button')).toBeHidden()
    await expect(narrowTile.getByTestId('new-browser-button')).toBeHidden()
    await expect(narrowTile.getByTestId('tab-more-menu')).toBeHidden()

    const compactAdd = narrowTile.locator('[data-testid="new-tab-button"]:visible')
    const compactMore = narrowTile.locator('[data-testid="collapsed-new-tab-button"]:visible')
    await expect(compactAdd).toBeVisible()
    await expect(compactAdd.locator('../..')).toHaveCSS('border-left-width', '1px')
    await expect(compactMore).toBeVisible()

    // The compact dropdown exposes quick-launch providers and shells.
    await compactMore.click()
    await expect(page.locator('menu[popover]:visible [data-testid^="menu-new-agent-"]').first()).toBeVisible()
    await expect(page.locator('menu[popover]:visible [data-testid="menu-new-terminal-shell"]').first()).toBeVisible()
    await page.keyboard.press('Escape')

    // Clicking the compact `+` button still opens an Agent draft tab.
    await compactAdd.click()
    await expect(narrowTile.getByTestId('draft-tab')).toBeVisible()
    await expect(
      (await launcherForTile(narrowTile)).getByRole('radio', { name: 'Agent' }),
    ).toHaveAttribute('aria-checked', 'true')
  })

  // AgentInfo carries no worker name. The card reads it from the worker store, which the Worker itself fills through
  // GetWorkerSystemInfo, so the row shows the name the Worker reports.
  test('shows the name of the agent\'s worker in the info card', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    const info = await channel.callWorker(leapmuxServer.workerId, WorkerSystemService.method.getWorkerSystemInfo, {})
    expect(info.name, 'the Worker reports its name').not.toBe('')

    await openAgentViaUI(page)
    const popover = await openAgentInfoCard(page)
    await expect(popover.locator('[data-testid="info-row-worker"]')).toContainText(info.name)
  })
})
