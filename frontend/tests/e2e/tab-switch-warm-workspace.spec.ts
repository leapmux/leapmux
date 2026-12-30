import { readFileSync } from 'node:fs'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { attachmentPills, writeAttachmentFixture } from './helpers/attachments'
import { waitForScrollRest, wheelChatUp } from './helpers/chatScrollStability'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { boxCenter, mouseDragOnto, rowPoint } from './helpers/drag'
import { settleFrames } from './helpers/frames'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { activeXterm, typeInTerminal, waitForTerminalText } from './helpers/terminal'
import {
  agentTabs,
  assistantBubbles,
  attentionToggle,
  chatDistanceFromBottom,
  chatScrollContainer,
  chatScrollTop,
  composerEditor,
  expandWorkspaceRow,
  expectAgentTabCount,
  fillComposer,
  loginViaToken,
  needsAttentionRows,
  openAgentViaUI,
  openTerminalViaUI,
  openWorkspace,
  renameTabViaUI,
  sidebarLeaves,
  terminalTabs,
  waitForAgentStarted,
  waitForWorkspaceReady,
  workspaceChildren,
  workspaceRowTitle,
} from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'

test.describe('desktop tab-switch and warm workspace LRU', () => {
  test('preserves terminal focus, composer draft and file drops, transcript scroll, drag-reorder isolation, and hidden-workspace attention across warm bounces', async ({ page, leapmuxServer, modelScript }) => {
    const { adminToken } = leapmuxServer
    const { workspaceId: ws1 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Warm Switch Alpha')
    const { workspaceId: ws2 } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Warm Switch Beta')

    await loginViaToken(page, adminToken)
    await openWorkspace(page, ws1)
    await waitForWorkspaceReady(page)

    // Seed an overflowing transcript on Agent 1 so we can assert scroll preservation across warm workspace bounces.
    await waitForAgentStarted(page)
    const tallAnswer = Array.from(
      { length: 45 },
      (_, index) => `Paragraph ${index + 1}: warm workspace scroll preservation check.`,
    ).join('\n\n')
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Generate a tall transcript for warm scroll preservation.',
      answer: tallAnswer,
    })
    await expect(assistantBubbles(page).filter({ hasText: 'Paragraph 45:' })).toHaveCount(1)

    // Create a second agent tab and a terminal tab in ws1 so ws1 has 3 tabs.
    await openAgentViaUI(page)
    await expectAgentTabCount(page, 2)
    await openTerminalViaUI(page)
    await expect(terminalTabs(page)).toHaveCount(1)

    await typeInTerminal(page, 'echo WARM_WS1_TERM')
    await waitForTerminalText(page, 'WARM_WS1_TERM')

    // Active workspace layer scoping attribute matches ws1.
    const ws1Layer = page.locator(`[data-workspace-active][data-workspace-id="${cssAttributeValue(ws1)}"]`)
    const ws2Layer = page.locator(`[data-workspace-active][data-workspace-id="${cssAttributeValue(ws2)}"]`)
    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'true')

    // Stamp a DOM marker on ws1's layer to verify zero remount on warm bounce.
    await ws1Layer.evaluate((el) => {
      ;(el as HTMLElement & { __warmMarker?: string }).__warmMarker = 'ws1-alive'
    })

    // Type an unsent draft into Agent 1, switch to Terminal, verify terminal focus survives
    // desktop pointerdown click, then return to Agent 1 and verify draft, typing, and ChatDropZone file drop survive.
    const ws1Agents = ws1Layer.locator('[data-testid="tab"][data-tab-type="agent"]')
    const ws1Term = ws1Layer.locator('[data-testid="tab"][data-tab-type="terminal"]').first()
    const ws1TermId = (await ws1Term.getAttribute('data-tab-id'))!
    expect(ws1TermId).toBeTruthy()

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

    // Drop a file onto the chat transcript area (inside ChatDropZone and outside MarkdownEditor)
    // to verify ChatDropZone -> TileRenderer.handleFileDrop -> dropFilesRef stays wired after Agent -> Terminal -> Agent.
    const dropBytes = Array.from(readFileSync(writeAttachmentFixture('image', 'warm-drop.png')))
    await chatScrollContainer(page).evaluate((element, bytes) => {
      const transfer = new DataTransfer()
      transfer.items.add(new File([new Uint8Array(bytes)], 'warm-drop.png', { type: 'image/png' }))
      for (const type of ['dragenter', 'dragover', 'drop'])
        element.dispatchEvent(new DragEvent(type, { dataTransfer: transfer, bubbles: true, cancelable: true }))
    }, dropBytes)
    await expect(attachmentPills(page)).toHaveCount(1)
    await expect(attachmentPills(page)).toContainText('warm-drop.png')

    // Scroll Agent 1 up to a mid-transcript offset after the attachment strip settles its final height.
    await waitForScrollRest(page)
    await wheelChatUp(page, 250)
    const scrollBeforeBounce = await chatScrollTop(page)
    expect(scrollBeforeBounce).toBeGreaterThan(0)
    expect(await chatDistanceFromBottom(page)).toBeGreaterThan(100)

    // Switch to ws2 (making ws1 a hidden warm background layer with Agent 1 active).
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

    await expandWorkspaceRow(page, ws2)
    const leaves = sidebarLeaves(page, ws2)
    const firstTab = leaves.and(page.locator(tabIdSelector(beforeOrder[0]!)))
    const secondTab = leaves.and(page.locator(tabIdSelector(beforeOrder[1]!)))
    await mouseDragOnto(page, {
      from: await boxCenter(firstTab.getByTestId('sidebar-tab-label')),
      to: await rowPoint(secondTab, 0.875),
      beforeRelease: () => expect(secondTab).toHaveAttribute('data-insert', 'after'),
    })

    await expect.poll(() =>
      ws2Tabs.evaluateAll(nodes => nodes.map(n => n.getAttribute('data-tab-id'))),
    ).toEqual([beforeOrder[1], beforeOrder[0]])

    // ws1's tab count must remain completely untouched by ws2's drag.
    await expect(ws1Layer.locator('[data-testid="tab"]')).toHaveCount(3)

    // Bounce back to ws1: layer flips back to active without remounting DOM,
    // preserving Agent 1's scroll position, unsent draft, attachment, and ws1's own TabBar tabs.
    await workspaceRowTitle(page, ws1).click()
    await waitForWorkspaceReady(page)

    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'true')
    await expect(ws2Layer).toHaveAttribute('data-workspace-active', 'false')
    await expect(ws2Layer).toHaveAttribute('inert', '')
    expect(await ws1Layer.evaluate(el => (el as HTMLElement & { __warmMarker?: string }).__warmMarker)).toBe('ws1-alive')
    await expect(agentTabs(page)).toHaveCount(2)
    await waitForScrollRest(page)
    expect(Math.abs((await chatScrollTop(page)) - scrollBeforeBounce)).toBeLessThanOrEqual(1)
    await expect(composerEditor(page)).toContainText('unsent warm draft text + typed')
    await expect(attachmentPills(page)).toHaveCount(1)
    await expect(attachmentPills(page)).toContainText('warm-drop.png')

    // Double-click desktop strip tab enters inline rename, saves the title, and makes Build Shell ws1's active tab.
    await renameTabViaUI(page, ws1Term, 'Build Shell')
    await expect(ws1Term).toHaveAttribute('aria-selected', 'true')
    await expect(attentionToggle(page)).toHaveCount(0)

    // Switch back to ws2 while Build Shell remains ws1's active tile tab in the hidden warm layer.
    await workspaceRowTitle(page, ws2).click()
    await waitForWorkspaceReady(page)
    await expect(ws2Layer).toHaveAttribute('data-workspace-active', 'true')
    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'false')
    await expect(ws1Layer).toHaveAttribute('inert', '')

    // Exit Build Shell while ws1 is hidden: the unread attention badge must appear and stay un-acked while ws2 is active.
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await runCLI(cli, [
      'terminal',
      'send',
      ws1TermId,
      'exit',
      '--key',
      'enter',
    ])

    await expandWorkspaceRow(page, ws1)
    const ws1TermLeaf = workspaceChildren(page, ws1).locator(`[data-testid="tab-tree-leaf"]${tabIdSelector(ws1TermId)}:visible`)
    const ws1TermAttentionRow = needsAttentionRows(page).and(page.locator(tabIdSelector(ws1TermId)))
    await expect(attentionToggle(page)).toHaveText('1')
    await expect(ws1TermAttentionRow).toHaveCount(1)
    await expect(ws1TermAttentionRow).toContainText('Build Shell')
    await expect(ws1TermLeaf.getByTestId('sidebar-tab-notification')).toBeVisible()
    await expect(ws1Term.getByTestId('tab-notification')).toHaveCount(1)

    // Interact with ws2 while the window stays focused and let frames pass:
    // the hidden warm workspace's active tab must not auto-ack its attention.
    await ws2Tabs.first().click()
    await settleFrames(page)
    await expect(attentionToggle(page)).toHaveText('1')
    await expect(ws1TermAttentionRow).toHaveCount(1)
    await expect(ws1TermLeaf.getByTestId('sidebar-tab-notification')).toBeVisible()
    await expect(ws1Term.getByTestId('tab-notification')).toHaveCount(1)

    // Reveal ws1: DOM still stayed warm, Build Shell keeps its title and output, and attention now auto-acks.
    await workspaceRowTitle(page, ws1).click()
    await waitForWorkspaceReady(page)
    await expect(ws1Layer).toHaveAttribute('data-workspace-active', 'true')
    await expect(ws2Layer).toHaveAttribute('data-workspace-active', 'false')
    expect(await ws1Layer.evaluate(el => (el as HTMLElement & { __warmMarker?: string }).__warmMarker)).toBe('ws1-alive')
    await expect(ws1Term).toContainText('Build Shell')
    await waitForTerminalText(page, 'WARM_WS1_TERM')
    await expect(attentionToggle(page)).toHaveCount(0)
    await expect(ws1TermLeaf.getByTestId('sidebar-tab-notification')).toHaveCount(0)
    await expect(ws1Term.getByTestId('tab-notification')).toHaveCount(0)
  })
})
