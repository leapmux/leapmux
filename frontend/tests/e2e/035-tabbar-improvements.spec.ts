import { expect } from '@playwright/test'
import { PROVIDER_DISPLAY_NAME } from '../../src/generated/contracts/providers'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { openLocalDraft } from './helpers/localDraft'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { composerEditor, expectAgentTabCount, openAgentInfoCard, openAgentViaUI, tabById } from './helpers/ui'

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
    // "Agent info" item, and a popover keeps its children mounted while closed,
    // so both copies of every row are in the DOM at all times -- an unscoped row
    // locator matches two elements and fails strict mode.
    const sessionIdValue = popover.locator('[data-testid="session-id-value"]')
    await expect(sessionIdValue).toBeVisible()
    const text = await sessionIdValue.textContent()
    expect(text?.length ?? 0).toBeGreaterThan(0)
    await expect(local).toHaveCount(1)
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
    await expect(menu.locator('[data-testid="tab-menu-pop"]')).toHaveText('Pop out to floating window')
    // Tile-scoped actions stay on the tile's own surfaces, not on a tab's menu.
    await expect(menu.locator('[data-testid="split-vertical"]')).toHaveCount(0)
    await expect(menu.locator('[data-testid="make-grid-menu-item"]')).toHaveCount(0)

    await menu.locator('[data-testid="tab-menu-rename"]').click()
    await expect(page.locator('[data-testid="tab-rename-input"]:visible')).toBeFocused()
  })

  /**
   * The bar draws one new-agent button per available provider it tracks. Each
   * button must open an agent OF THAT provider: a click grows the tab count and
   * the new tab's info card names the button's own provider. The assertions
   * moved from the Codex startup spec, which proved them for its button alone.
   */
  test('the new-agent button of each available provider opens an agent of that provider', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // The bar draws one button per available provider it tracks, after the
    // worker's provider scan settles. The disabled fallback button carries no
    // provider suffix, so keep only the ids that name a provider.
    const readProviders = () => page.locator('[data-testid^="new-agent-button-"]').evaluateAll(
      buttons => buttons
        .map(button => button.getAttribute('data-testid') ?? '')
        .filter(id => /^new-agent-button-\d+$/.test(id))
        .map(id => Number(id.replace(/^new-agent-button-/, ''))),
    )
    await expect.poll(readProviders, 'the tab bar offers at least one new-agent button').not.toHaveLength(0)
    const providers = await readProviders()

    for (const provider of providers) {
      expect(provider in AgentProvider, `the button's test id states a known provider: ${provider}`).toBe(true)
      const button = page.getByTestId(`new-agent-button-${provider}`).filter({ visible: true }).first()

      const tabsBefore = await page.locator('[data-testid="tab"]:visible').count()
      await button.click()
      await expectAgentTabCount(page, tabsBefore + 1)

      // The new tab is active, so its info card states the agent the button opened.
      // The row's last span is its value; the first is the row label. The display
      // name comes from the same generated contract the picker renders.
      const popover = await openAgentInfoCard(page)
      await expect(popover.locator('[data-testid="info-row-agent-type"] span').last())
        .toContainText(PROVIDER_DISPLAY_NAME[provider as AgentProvider] ?? 'Unknown')
      await page.keyboard.press('Escape')
      await expect(popover).not.toBeVisible()
    }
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
