import { expect } from '@playwright/test'
import { test } from './fixtures'
import { boxCenter, mouseDragOnto } from './helpers/drag'
import { activeXterm, typeInTerminal, waitForTerminalText } from './helpers/terminal'
import {
  agentTabs,
  composerEditor,
  expectAgentTabCount,
  fillComposer,
  loginViaToken,
  openAgentViaUI,
  openTerminalViaUI,
  openWorkspace,
  renameTabViaUI,
  terminalTabs,
  waitForWorkspaceReady,
  workspaceRowTitle,
} from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

test.describe('desktop tab-switch and warm workspace LRU', () => {
  test('activates warm terminal with surviving focus, preserves agent draft across switches, renames on double-click, and isolates drag-reorder and DOM across warm workspaces', async ({ page, leapmuxServer }) => {
    const { adminToken } = leapmuxServer
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Warm Switch Alpha')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Warm Switch Beta')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, ws1)
    await waitForWorkspaceReady(page)

    // Create a second agent tab and a terminal tab in ws1 so ws1 has 3 tabs.
    await openAgentViaUI(page)
    await expectAgentTabCount(page, 2)
    await openTerminalViaUI(page)
    await expect(terminalTabs(page)).toHaveCount(1)

    await typeInTerminal(page, 'echo WARM_WS1_TERM')
    await waitForTerminalText(page, 'WARM_WS1_TERM')

    // Active workspace layer scoping attribute matches ws1.
    const ws1Layer = page.locator(`[data-workspace-id="${ws1}"]`)
    const ws2Layer = page.locator(`[data-workspace-id="${ws2}"]`)
    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'true')

    // Stamp a DOM marker on ws1's terminal pane to verify zero remount on warm bounce.
    await ws1Layer.evaluate((el) => {
      ;(el as HTMLElement & { __warmMarker?: string }).__warmMarker = 'ws1-alive'
    })

    // Type an unsent draft into Agent 1, switch to Terminal, verify terminal focus survives
    // desktop pointerdown click, then return to Agent 1 and verify the draft and composer survive.
    const ws1Agents = ws1Layer.locator('[data-testid="tab"][data-tab-type="agent"]')
    const ws1Term = ws1Layer.locator('[data-testid="tab"][data-tab-type="terminal"]').first()

    await ws1Agents.first().click()
    await fillComposer(page, 'unsent warm draft text')
    await expect(composerEditor(page)).toContainText('unsent warm draft text')

    // Click warm Terminal tab via real mouse: xterm's helper textarea must hold focus after click completes.
    await ws1Term.click()
    await expect(activeXterm(page)).toBeVisible()
    await expect.poll(() =>
      page.evaluate(() => document.activeElement?.classList.contains('xterm-helper-textarea') ?? false),
    ).toBe(true)

    // Return to Agent 1: unsent draft stays intact and composer accepts immediate typing.
    await ws1Agents.first().click()
    await expect(composerEditor(page)).toContainText('unsent warm draft text')
    await composerEditor(page).press('End')
    await page.keyboard.type(' + typed')
    await expect(composerEditor(page)).toContainText('unsent warm draft text + typed')

    // Double-click desktop strip tab enters inline rename and saves the title.
    await renameTabViaUI(page, ws1Term, 'Build Shell')

    // Switch to ws2 (making ws1 a hidden warm background layer).
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)

    await expect(ws2Layer).toHaveAttribute('data-workspace-active', 'true')
    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'false')
    await expect(ws1Layer).toHaveAttribute('inert', '')

    // Open a second agent tab in ws2 so ws2 has 2 tabs in its strip while ws1 stays mounted behind it.
    await openAgentViaUI(page)
    const ws2Tabs = ws2Layer.locator('[data-testid="tab"]')
    await expect(ws2Tabs).toHaveCount(2)
    const beforeOrder = await ws2Tabs.evaluateAll(nodes => nodes.map(n => n.getAttribute('data-tab-id')))

    // Drag-reorder the first tab onto the second tab inside ws2 while ws1's overlapping
    // tab bar stays mounted in the hidden warm layer.
    const firstTab = ws2Tabs.nth(0)
    const secondTab = ws2Tabs.nth(1)
    await mouseDragOnto(page, {
      from: await boxCenter(firstTab),
      to: await boxCenter(secondTab),
      dragged: { row: firstTab, draggingClass: /tabDragging/ },
    })

    await expect.poll(() =>
      ws2Tabs.evaluateAll(nodes => nodes.map(n => n.getAttribute('data-tab-id'))),
    ).toEqual([beforeOrder[1], beforeOrder[0]])

    // ws1's tab count must remain completely untouched by ws2's drag.
    await expect(ws1Layer.locator('[data-testid="tab"]')).toHaveCount(3)

    // Bounce back to ws1: layer flips back to active without remounting DOM,
    // keeping its renamed tab, draft, and terminal output intact.
    await workspaceRowTitle(page, ws1).click()
    await waitForWorkspaceReady(page)

    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'true')
    await expect(ws2Layer).toHaveAttribute('data-workspace-active', 'false')
    await expect(ws2Layer).toHaveAttribute('inert', '')
    expect(await ws1Layer.evaluate(el => (el as HTMLElement & { __warmMarker?: string }).__warmMarker)).toBe('ws1-alive')
    await expect(agentTabs(page)).toHaveCount(2)
    // ws1Term remained active after its rename, keeping its renamed title and output intact.
    await expect(ws1Term).toContainText('Build Shell')
    await waitForTerminalText(page, 'WARM_WS1_TERM')

    // Switching back to Agent 1 restores the unsent composer draft.
    await ws1Agents.first().click()
    await expect(composerEditor(page)).toContainText('unsent warm draft text + typed')
  })
})
