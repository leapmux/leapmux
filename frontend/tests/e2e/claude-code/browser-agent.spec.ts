/**
 * A coding agent drives a Browser tab through `leapmux browser`.
 *
 * A real Claude Code process runs each command in its own Bash tool, as a
 * scripted model asks it to. The command reaches the Worker through the
 * agent's control socket, so the Worker knows the calling agent: an agent
 * owns the Browser tab that it opens, and the user can take the tab from it.
 * The spec reads each command's output from the tool result that the agent
 * returns to the model. An agent also runs `upload` and `run`, because an
 * agent gives a file of its own working directory and pipes a script, which
 * the user's CLI outside a tab does not.
 */

import type { Page } from '@playwright/test'
import { existsSync, realpathSync } from 'node:fs'
import { sep } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../agentSettings'
import { claudeTest } from '../claude-fixtures'
import { openAgentViaAPI } from '../helpers/api'
import { browserCLI, browserElementText, browserPane, handBack, takeControl } from '../helpers/browserTabs'
import { mintCLITokenForAdmin } from '../helpers/cli'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from '../helpers/ui'
import { agentBanner, CLAUDE, exitLine, openBypassAgent, ownedBrowserTab, PRINT_EXIT, toolOutput } from './browserAgent'
import { CLAUDE_AGENT } from './scenarios'

const AGENT_TITLE = 'Form filler'
const OTHER_AGENT_TITLE = 'Bystander'

/**
 * The values that a step copies from the snapshot in the tool result before it: the ref of each element of the form
 * page that the agent acts on. The mock tests each pattern against every string of the request, and the last match
 * wins, so a later snapshot replaces an earlier one. A step declares only the captures that its command uses, because
 * the mock refuses a capture that no placeholder uses.
 */
const FORM_REFS = {
  email: String.raw`textbox "Email" \[ref=(e\d+)\]`,
  save: String.raw`button "Save" \[ref=(e\d+)\]`,
  logError: String.raw`button "Log an error" \[ref=(e\d+)\]`,
}

/** The IDs of the tabs of the tab strip, in their order. */
function tabStripOrder(page: Page): Promise<string[]> {
  return page.locator('[data-testid="tab"]:visible').evaluateAll(tabs => tabs.map(tab => tab.getAttribute('data-tab-id') ?? ''))
}

claudeTest.describe('an agent that uses a Browser tab', () => {
  claudeTest('opens a Browser tab beside its own tab, and reads, fills, and inspects the page', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { agentId, workingDir } = await openBypassAgent({ hubUrl, adminToken, workerId }, workspaceId, AGENT_TITLE)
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
          bashToolCall(CLAUDE, 'snapshot', 'leapmux browser snapshot -i'),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'fill', 'leapmux browser fill {{email}} ada@example.com && leapmux browser click {{save}} && leapmux browser click {{logError}}'),
        ],
        captures: FORM_REFS,
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'console', 'leapmux browser console'),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'screenshot', 'leapmux browser screenshot'),
        ],
      },
      { text: 'I saved the form.' },
    )
    await sendMessage(page, modelScript.prompt('Fill in the test form and save it.'))
    await modelScript.waitForSteps(start + 6)
    await waitForAgentIdle(page)

    const browserTab = await ownedBrowserTab(cli, agentId)
    const order = await tabStripOrder(page)
    expect(order.indexOf(browserTab), 'the Browser tab follows the agent\'s tab').toBe(order.indexOf(agentId) + 1)
    await expect(tabById(page, agentId), 'the Browser tab opens in the background').toHaveAttribute('aria-selected', 'true')

    expect(await toolOutput(modelScript, start + 2, 'snapshot')).toMatch(/textbox "Email" \[ref=e\d+\]/)
    const actions = await toolOutput(modelScript, start + 3, 'fill')
    expect(actions, 'the click on Log an error reports the console error as an effect').toContain('console error: The test form logged an error')
    expect(await toolOutput(modelScript, start + 4, 'console')).toContain('The test form logged an error')
    const saved = /saved (\S+\.png) /.exec(await toolOutput(modelScript, start + 5, 'screenshot'))?.[1]
    expect(saved, 'the screenshot states the file that holds the image').toBeDefined()
    expect(existsSync(saved!), `the screenshot ${saved} exists`).toBe(true)
    expect(realpathSync(saved!).startsWith(`${realpathSync(workingDir)}${sep}.leapmux${sep}tmp${sep}browser${sep}`), 'the screenshot is in the agent\'s working directory').toBe(true)

    // The page is a canvas, so read the result of the agent's actions through the CLI.
    expect(await browserElementText(cli, browserTab, 'region', 'Status')).toBe('Saved')

    await tabById(page, browserTab).click()
    const banner = browserPane(page, browserTab).getByTestId('browser-control-banner')
    await expect(banner).toHaveAttribute('data-controller', 'agent')
    await expect(banner).toContainText(agentBanner(AGENT_TITLE))

    const agentBorder = await banner.evaluate(element => getComputedStyle(element).borderColor)
    await takeControl(page, browserTab)
    const userBorder = await banner.evaluate(element => getComputedStyle(element).borderColor)
    expect(agentBorder, 'both controllers use the same border on all four sides').toBe(userBorder)
  })

  claudeTest('waits while the user controls the tab, and refuses a ref of a page that changed', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, workspaceId, AGENT_TITLE)
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const opened = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${testPages.url('form.html')}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'snapshot', 'leapmux browser snapshot -i'),
        ],
      },
      { text: 'The form is open.' },
    )
    await sendMessage(page, modelScript.prompt('Open the test form.'))
    await modelScript.waitForSteps(opened + 3)
    await waitForAgentIdle(page)
    const browserTab = await ownedBrowserTab(cli, agentId)

    await tabById(page, browserTab).click()
    await takeControl(page, browserTab)

    const refused = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'refused', `leapmux browser click {{save}} 2>&1; ${PRINT_EXIT}`),
        ],
        captures: { save: FORM_REFS.save },
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'wait', `leapmux browser wait --agent-control 2>&1; ${PRINT_EXIT}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'stale', `leapmux browser goto ${testPages.url('select.html')} && leapmux browser click {{save}} 2>&1; ${PRINT_EXIT}`),
        ],
        captures: { save: FORM_REFS.save },
      },
      { text: 'The form page is gone.' },
    )
    await tabById(page, agentId).click()
    await sendMessage(page, modelScript.prompt('Save the test form.'))
    // The step after `wait` answers its result, so its request means that the wait returned. Before that request,
    // the request that consumed `wait` means that the agent runs it now.
    await modelScript.waitForSteps(refused + 2)
    const refusal = await toolOutput(modelScript, refused + 1, 'refused')
    expect(refusal).toContain(exitLine(5))
    expect(refusal).toContain('the user controls this browser tab; wait with `leapmux browser wait --agent-control`')

    await tabById(page, browserTab).click()
    await handBack(page, browserTab)
    await modelScript.waitForSteps(refused + 4)
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
    expect(await toolOutput(modelScript, refused + 2, 'wait'), 'the wait ends when the user hands the tab back').toContain(exitLine(0))
    const stale = await toolOutput(modelScript, refused + 3, 'stale')
    expect(stale).toContain(exitLine(4))
    expect(stale).toContain('run `leapmux browser snapshot` again')
  })

  claudeTest('refuses an agent that neither opened the tab nor is bound to it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const server = { hubUrl, adminToken, workerId }
    const { workspaceId } = authenticatedEmptyWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const owner = await openBypassAgent(server, workspaceId, AGENT_TITLE)
    const other = await openBypassAgent(server, workspaceId, OTHER_AGENT_TITLE)

    await tabById(page, owner.agentId).click()
    await waitForAgentStarted(page)
    const opened = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'open', `leapmux browser open ${testPages.url('form.html')}`),
        ],
      },
      { text: 'The form is open.' },
    )
    await sendMessage(page, modelScript.prompt('Open the test form.'))
    await modelScript.waitForSteps(opened + 2)
    await waitForAgentIdle(page)
    const browserTab = await ownedBrowserTab(cli, owner.agentId)

    await tabById(page, other.agentId).click()
    await waitForAgentStarted(page)
    const refused = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'other', `leapmux browser click css=button --tab ${browserTab} 2>&1; ${PRINT_EXIT}`),
        ],
      },
      { text: 'The tab belongs to another agent.' },
    )
    await sendMessage(page, modelScript.prompt('Click the first button of the form.'))
    await modelScript.waitForSteps(refused + 2)
    await waitForAgentIdle(page)
    const refusal = await toolOutput(modelScript, refused + 1, 'other')
    expect(refusal).toContain(exitLine(5))
    expect(refusal).toContain('this browser tab belongs to another agent; ask the user to bind it to you')
  })

  claudeTest('uploads files with the same name and runs a script of commands', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const agentId = await openAgentViaAPI({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, newProviderWorkingDir(CLAUDE_AGENT), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'bypassPermissions' },
      }),
      title: 'Uploader',
    })
    await tabById(page, agentId).click()
    await waitForAgentStarted(page)

    const start = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'open', `leapmux browser open ${testPages.url('controls.html')}`),
        ],
      },
      {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'upload', `
            mkdir -p before after &&
            printf data > before/report.txt &&
            printf changed > after/report.txt &&
            leapmux browser upload css=#file before/report.txt after/report.txt &&
            leapmux browser snapshot
          `),
        ],
      },
      {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'run', `printf '%s\\n' 'dblclick css=#double' 'snapshot' | leapmux browser run`),
        ],
      },
      { text: 'I attached both reports.' },
    )
    await sendMessage(page, modelScript.prompt('Attach both reports to the test page.'))
    await modelScript.waitForSteps(start + 4)
    await waitForAgentIdle(page)

    const { tabs } = await browserCLI(cli, ['list']) as { tabs: Array<{ tab_id: string, owner_tab_id?: string }> }
    expect(tabs.filter(tab => tab.owner_tab_id === agentId), 'the agent owns one Browser tab').toHaveLength(1)
    expect(nativeToolResult(await modelScript.requestAt(start + 2), 'upload'), 'the page receives both files with their original names').toContain('uploaded: report.txt (4 bytes), report.txt (7 bytes)')
    expect(nativeToolResult(await modelScript.requestAt(start + 3), 'run'), 'the script runs its lines in order').toContain('double-clicked')
  })
})
