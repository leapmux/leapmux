/**
 * The element picker: the user selects an element of a Browser tab's page, and sends it to the agent that owns the
 * tab.
 *
 * The picker runs on the Worker through Chromium's inspect mode. A pick holds the element's role and name, a crop,
 * and the source location that the page's framework states, which the Worker maps through the page's source map and
 * resolves in the tab's working directory. The pages are the pick fixtures of the Worker's Go tests, which the test
 * page server serves below `/pick/`. The agent is a real Claude Code process that a scripted model drives.
 */

import type { CLIConfigDir } from '../helpers/cli'
import { cpSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { browserCLI, browserPane, openBrowserTabViaUI, pickPageElement, waitForBrowserFrame } from '../helpers/browserTabs'
import { withCleanup } from '../helpers/cleanup'
import { mintCLITokenForAdmin } from '../helpers/cli'
import { lastUserText } from '../helpers/mockModelScript'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { PICK_PAGES_DIR, pickPageUrl } from '../helpers/testPages'
import { agentTabs, expectAgentTabCount, sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from '../helpers/ui'
import { CLAUDE, openBypassAgent, ownedBrowserTab } from './browserAgent'
import { CLAUDE_AGENT } from './scenarios'

/** The `data` of `leapmux browser picks --json`. */
interface PickListing {
  picks: Array<{ ref: string }>
}

/** The agent that the Browser tab `tabId` is bound to, as `leapmux browser list` states it. */
async function boundAgentOf(cli: CLIConfigDir, tabId: string): Promise<string | undefined> {
  const listed = await browserCLI(cli, ['list']) as { tabs: Array<{ tab_id: string, bound_agent_id?: string }> }
  return listed.tabs.find(tab => tab.tab_id === tabId)?.bound_agent_id
}

claudeTest.describe('the element picker', () => {
  claudeTest('picks an element with its source, and sends it to the agent that owns the tab', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const workingDir = newProviderWorkingDir(CLAUDE_AGENT)
    // The pick's source path resolves by its suffix among the files of the tab's working directory.
    cpSync(join(PICK_PAGES_DIR, 'src'), join(workingDir, 'src'), { recursive: true })
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, 'Picker', workingDir)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const opened = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${pickPageUrl(testPages, 'react19.html')} && leapmux browser snapshot -i`),
        ],
      },
      { text: 'The page is open.' },
    )
    await sendMessage(page, modelScript.prompt('Open the settings page.'))
    await modelScript.waitForSteps(opened + 2)
    await waitForAgentIdle(page)
    const tabId = await ownedBrowserTab(cli, agentId)
    await expect(tabById(page, tabId)).toHaveAttribute('aria-selected', 'false')
    await expect(tabById(page, tabId), 'the title arrives before opening the pane').toContainText('react19')
    await tabById(page, tabId).click()
    await waitForBrowserFrame(page, tabId, 0)

    const popover = await pickPageElement(page, cli, tabId, 'css=#save')
    await expect(popover.getByTestId('browser-pick-element')).toContainText('button "Save"')
    // The page's module maps line 3 of its bundle to the button's line of SaveBar.tsx through its source map.
    await expect(popover.getByTestId('browser-pick-source')).toContainText('src/SaveBar.tsx:8')
    await expect(popover.getByTestId('browser-pick-crop')).toBeVisible()

    await popover.getByTestId('browser-pick-to-trigger').click()
    const owner = page.getByTestId(`browser-pick-to-suggestion-${agentId}`)
    await expect(owner, 'To suggests the agent that owns the tab').toContainText('owner')
    await owner.click()

    // The agent reads the pick's ref from the block of the message, and clicks the picked button with it.
    const note = modelScript.prompt('Why does this button not save?')
    const answered = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'click', `leapmux browser click {{pickRef}} --tab ${tabId} 2>&1; echo "EXIT=$?"`),
        ],
        captures: { pickRef: String.raw`element: button "Save" ref=(e\d+)` },
      },
      { text: 'The button saves now.' },
    )
    // The agent is idle, so its queue delivers a pick at once: Send is the one button.
    await expect(popover.getByTestId('browser-pick-queue')).toHaveCount(0)
    await expect(popover.getByTestId('browser-pick-steer')).toHaveCount(0)
    await popover.getByTestId('browser-pick-note').fill(note)
    await popover.getByTestId('browser-pick-send').click()
    await expect(popover, 'Send closes the popover').toBeHidden()
    await expect(tabById(page, agentId), 'Send opens the receiving agent tab').toHaveAttribute('aria-selected', 'true')
    await modelScript.waitForSteps(answered + 2)

    const request = await modelScript.requestAt(answered)
    const message = lastUserText(request.protocol, request.body)
    expect(message).toContain(note)
    expect(message).toContain('```leapmux-browser-pick')
    expect(JSON.stringify(request.body), 'the message carries the crop as an image').toContain('"type":"image"')
    const clicked = nativeToolResult(await modelScript.requestAt(answered + 1), 'click')
    expect(clicked, 'the ref of the block addresses the picked button').toContain('EXIT=0')

    expect(await boundAgentOf(cli, tabId), 'the send binds the tab to the agent').toBe(agentId)
    const picks = await browserCLI(cli, ['picks', '--all', '--tab', tabId]) as PickListing
    expect(picks.picks).toHaveLength(1)
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
  })

  claudeTest('offers Queue and Steer while the agent works, and steers the pick into its turn', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const workingDir = newProviderWorkingDir(CLAUDE_AGENT)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, 'Steerer', workingDir)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const opened = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${pickPageUrl(testPages, 'plain.html')}`),
        ],
      },
      { text: 'The page is open.' },
    )
    await sendMessage(page, modelScript.prompt('Open the plain page.'))
    await modelScript.waitForSteps(opened + 2)
    await waitForAgentIdle(page)
    const tabId = await ownedBrowserTab(cli, agentId)

    // The gate holds the agent's turn open, so the agent works while the user picks.
    const gate = 'browser-pick-steer-gate'
    const note = modelScript.prompt('Is this the button that the turn should look at?')
    const lead = await modelScript.queue(
      { gate, text: 'Still reading the page.' },
      { text: 'That is the button.' },
    )
    await withCleanup(async () => {
      await sendMessage(page, modelScript.prompt('Read the plain page.'))
      await modelScript.waitForGate(gate)
      await tabById(page, tabId).click()
      await waitForBrowserFrame(page, tabId, 0)

      const popover = await pickPageElement(page, cli, tabId, 'css=#plain')
      await popover.getByTestId('browser-pick-to-trigger').click()
      await page.getByTestId(`browser-pick-to-suggestion-${agentId}`).click()
      await expect(popover.getByTestId('browser-pick-send'), 'the queue would hold a pick until the turn ends').toHaveCount(0)
      await expect(popover.getByTestId('browser-pick-queue')).toBeEnabled()
      await expect(popover.getByTestId('browser-pick-steer'), 'Claude Code takes a steer into its turn').toBeEnabled()

      await popover.getByTestId('browser-pick-note').fill(note)
      await popover.getByTestId('browser-pick-steer').click()
      await expect(popover, 'Steer closes the popover').toBeHidden()
      // The pane states it when the steer did not join the turn, before it closes the popover.
      await expect(page.locator('output[data-variant]', { hasText: 'waits in the agent' })).toHaveCount(0)

      await modelScript.releaseGate(gate)
      await modelScript.waitForSteps(lead + 2)
      const request = await modelScript.requestAt(lead + 1)
      const message = lastUserText(request.protocol, request.body)
      expect(message).toContain(note)
      expect(message).toContain('```leapmux-browser-pick')
    }, async () => {
      await modelScript.releaseGateIfHeld(gate)
    })
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
  })

  // The new agent takes a tab beside the Browser tab, and the Browser tab stays on screen with its popover, so the
  // user sends the pick to the new agent without going back to the page.
  claudeTest('opens a new agent beside the Browser tab from To:, and sends the pick to it', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript, testPages }) => {
    void authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabId = await openBrowserTabViaUI(page, pickPageUrl(testPages, 'plain.html'))
    await waitForBrowserFrame(page, tabId, 0)
    const agentsBefore = await agentTabs(page).count()

    const popover = await pickPageElement(page, cli, tabId, 'css=#plain')
    const trigger = popover.getByTestId('browser-pick-to-trigger')
    await trigger.click()
    await page.getByTestId('browser-pick-to-new-agent').click()
    await expectAgentTabCount(page, agentsBefore + 1)
    await expect(trigger, 'To chooses the new agent').toHaveText(/^To: Claude Code\b/)
    const newAgentId = await trigger.getAttribute('data-agent-id')
    if (!newAgentId)
      throw new Error('The To: menu chose no agent.')
    await expect(tabById(page, newAgentId), 'the new agent has a tab').toHaveAttribute('aria-selected', 'false')
    await expect(tabById(page, tabId), 'the Browser tab stays the tab on screen').toHaveAttribute('aria-selected', 'true')
    await expect(browserPane(page, tabId)).toBeVisible()
    await expect(popover).toBeVisible()

    const note = modelScript.prompt('What does this button do?')
    const answered = await modelScript.queue({ text: 'It saves the form.' })
    await popover.getByTestId('browser-pick-note').fill(note)
    await popover.getByTestId('browser-pick-send').click()
    await expect(popover, 'Send closes the popover').toBeHidden()
    await modelScript.waitForSteps(answered + 1)
    const request = await modelScript.requestAt(answered)
    expect(lastUserText(request.protocol, request.body)).toContain(note)
    expect(await boundAgentOf(cli, tabId), 'the send binds the tab to the new agent').toBe(newAgentId)

    await tabById(page, newAgentId).click()
    await waitForAgentIdle(page)
  })
})
