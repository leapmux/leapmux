/**
 * The user answers an agent that uses a Browser tab: an approval under the agent policy Ask, a hand-off for a sign-in,
 * and the password guard.
 *
 * Every page of the suite comes from loopback, which is always an app origin, so an agent's action never waits for a
 * site approval here; Item 40's Go tests cover the sites and their approvals. The one exception is a data: frame,
 * whose opaque origin has no site: an action in it waits for an approval that offers no site to allow. Under the agent
 * policy Ask, an agent's first browser command of a session waits until the user allows it in the Browser tab.
 */

import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { browserPane, handBack, waitForBrowserFrame } from '../helpers/browserTabs'
import { mintCLITokenForAdmin } from '../helpers/cli'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { bashToolCall } from '../helpers/providerToolCalls'
import { openSettingsAt, sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from '../helpers/ui'
import { agentLabel, CLAUDE, exitLine, openBypassAgent, ownedBrowserTab, PRINT_EXIT, toolOutput } from './browserAgent'

const AGENT_TITLE = 'Signer'

/** The ref of the password field of the form page, which a step copies from the snapshot before it. */
const PASSWORD_REF = { password: String.raw`textbox "Password" \[ref=(e\d+)\]` }

/** Set the suite Worker's agent policy to Ask through Settings → Agents and browsers. */
async function askBeforeAgentsUseBrowsers(page: Page, workerId: string): Promise<void> {
  const dialog = await openSettingsAt(page, 'chat')
  const row = dialog.locator('[data-setting-id="chat.agentBrowsers"]')
  // The row mounts its control when it scrolls into view.
  await row.scrollIntoViewIfNeeded()
  const worker = row.locator(`[data-testid="worker-browser-policy-row"][data-worker-id="${cssAttributeValue(workerId)}"]`)
  await worker.getByRole('radio', { name: 'Ask' }).click()
  await expect(worker.getByRole('radio', { name: 'Ask' })).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
}

claudeTest.describe('the user answers an agent that uses a Browser tab', () => {
  claudeTest('denies, then allows, an agent\'s first browser command under the agent policy Ask', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await askBeforeAgentsUseBrowsers(page, workerId)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, AGENT_TITLE)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const start = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${testPages.url('form.html')}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'denied', `leapmux browser snapshot -i; ${PRINT_EXIT}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'allowed', `leapmux browser snapshot -i; ${PRINT_EXIT}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'admitted', `leapmux browser find Save; ${PRINT_EXIT}`),
        ],
      },
      { text: 'I read the form.' },
    )
    await sendMessage(page, modelScript.prompt('Read the test form.'))

    // The open creates the tab without asking; the snapshot after it waits for the user.
    await modelScript.waitForSteps(start + 2)
    const tabId = await ownedBrowserTab(cli, agentId)
    await tabById(page, tabId).click()
    const pane = browserPane(page, tabId)
    const approval = pane.getByTestId('browser-approval')
    const title = approval.getByTestId('browser-approval-title')
    await expect(approval).toHaveAttribute('data-kind', 'open')
    await expect(title).toHaveText(`${agentLabel(AGENT_TITLE)} wants to use this browser`)
    await expect(approval.getByTestId('browser-approval-allow')).toBeVisible()

    const titleLayout = () => title.evaluate((element) => {
      const icon = element.previousElementSibling
      if (!(icon instanceof SVGElement))
        throw new TypeError('The approval title has no warning icon.')
      const textBox = element.getBoundingClientRect()
      const iconBox = icon.getBoundingClientRect()
      const lineHeight = Number.parseFloat(getComputedStyle(element).lineHeight)
      return {
        lines: Math.round(textBox.height / lineHeight),
        centerOffset: Math.abs(iconBox.top + iconBox.height / 2 - (textBox.top + lineHeight / 2)),
      }
    })
    expect((await titleLayout()).lines).toBe(1)
    expect((await titleLayout()).centerOffset, 'the icon centers on the title line').toBeLessThan(0.5)
    const viewport = page.viewportSize()
    if (!viewport)
      throw new Error('The approval alignment test requires a fixed viewport.')
    await page.setViewportSize({ ...viewport, width: 360 })
    await expect.poll(async () => (await titleLayout()).lines).toBeGreaterThan(1)
    expect((await titleLayout()).centerOffset, 'the icon centers on the first line of a wrapped title').toBeLessThan(0.5)
    await page.setViewportSize(viewport)

    await approval.getByTestId('browser-approval-deny').click()
    await expect(approval).toHaveCount(0)
    const denied = await toolOutput(modelScript, start + 2, 'denied')
    expect(denied).toContain('the user denied this action')
    expect(denied).toContain(exitLine(5))

    // The next command asks again, and Allow lets it run.
    await expect(approval).toHaveAttribute('data-kind', 'open')
    await approval.getByTestId('browser-approval-allow').click()
    await expect(approval).toHaveCount(0)
    const allowed = await toolOutput(modelScript, start + 3, 'allowed')
    expect(allowed).toContain('textbox "Email"')
    expect(allowed).toContain(exitLine(0))

    // The agent was admitted for this session, so its third command asks nothing.
    await modelScript.waitForSteps(start + 5)
    await waitForAgentIdle(page)
    const admitted = await toolOutput(modelScript, start + 4, 'admitted')
    expect(admitted).toContain('button "Save"')
    expect(admitted).toContain(exitLine(0))
    await expect(approval).toHaveCount(0)
  })

  claudeTest('asks with no site to allow before an agent acts in a frame whose site is unknown', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, AGENT_TITLE)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const start = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${testPages.url('opaque-frame.html')}`),
        ],
      },
      {
        // A point inside the data: frame, which covers the top left of the page. The page's load waits for the frame:
        // a click before the frame commits its data: document finds the frame's first document, of the app's origin,
        // and the check before the click then refuses it as a frame that moved.
        toolCalls: [
          bashToolCall(CLAUDE, 'click', `leapmux browser wait --load load && leapmux browser click 150,100; ${PRINT_EXIT}`),
        ],
      },
      { text: 'I pressed the button in the frame.' },
    )
    await sendMessage(page, modelScript.prompt('Press the button in the frame.'))

    // The page is the app's, but the frame's origin is opaque: the click waits, and the approval names no site.
    await modelScript.waitForSteps(start + 2)
    const tabId = await ownedBrowserTab(cli, agentId)
    await tabById(page, tabId).click()
    const pane = browserPane(page, tabId)
    const approval = pane.getByTestId('browser-approval')
    await expect(approval).toHaveAttribute('data-kind', 'origin-write')
    await expect(approval.getByTestId('browser-approval-title')).toHaveText(`${agentLabel(AGENT_TITLE)} wants to act on a frame whose site is unknown`)
    await expect(approval.getByTestId('browser-approval-scope')).toHaveText('Allow once approves this action on a frame whose site is unknown.')
    await expect(approval.getByRole('button')).toHaveText(['Deny', 'Allow once'])
    await approval.getByTestId('browser-approval-allow-once').click()
    await expect(approval).toHaveCount(0)

    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    expect(await toolOutput(modelScript, start + 2, 'click')).toContain(exitLine(0))
  })

  claudeTest('hands the tab to the user for a sign-in, and keeps the agent out of the password field', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, AGENT_TITLE)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const message = 'Sign in, then hand back'
    const start = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${testPages.url('form.html')}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'handoff', `leapmux browser handoff "${message}" --wait --timeout 2m; ${PRINT_EXIT}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'snapshot', 'leapmux browser snapshot -i'),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'password', `leapmux browser fill {{password}} hunter2; ${PRINT_EXIT}`),
        ],
        captures: PASSWORD_REF,
      },
      { text: 'The user signed in.' },
    )
    await sendMessage(page, modelScript.prompt('Sign in to the test form.'))

    // The hand-off gives the tab to the user and shows the agent's message, while the agent's command waits.
    await modelScript.waitForSteps(start + 2)
    const tabId = await ownedBrowserTab(cli, agentId)
    await tabById(page, tabId).click()
    await waitForBrowserFrame(page, tabId, 0)
    const pane = browserPane(page, tabId)
    const banner = pane.getByTestId('browser-control-banner')
    await expect(banner).toHaveAttribute('data-controller', 'user')
    await expect(banner.getByTestId('browser-handoff')).toHaveText(`${agentLabel(AGENT_TITLE)} asks: "${message}"`)
    await handBack(page, tabId)
    const handedBack = await toolOutput(modelScript, start + 2, 'handoff')
    expect(handedBack).toContain(exitLine(0))
    await expect(banner.getByTestId('browser-handoff')).toHaveCount(0)

    // The agent may never type into a password field; the refusal tells it to hand the tab over instead.
    await modelScript.waitForSteps(start + 5)
    await waitForAgentIdle(page)
    const refused = await toolOutput(modelScript, start + 4, 'password')
    expect(refused).toContain('the agent may not type a password; ask the user with `leapmux browser handoff`')
    expect(refused).toContain(exitLine(5))
  })
})
