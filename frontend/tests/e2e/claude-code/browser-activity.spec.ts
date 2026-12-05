/**
 * The activity log of a Browser tab: what each agent did in the tab, with each result, a refusal included. The user
 * reads it in the pane's Activity drawer, and an agent reads the same entries with `leapmux browser log`. The Worker
 * logs only an agent's actions, so a scripted agent acts here.
 */

import { expect } from '@playwright/test'
import { escapeRegExp } from '../../../src/lib/regexp'
import { claudeTest } from '../claude-fixtures'
import { browserPane } from '../helpers/browserTabs'
import { mintCLITokenForAdmin } from '../helpers/cli'
import { bashToolCall } from '../helpers/providerToolCalls'
import { sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from '../helpers/ui'
import { CLAUDE, exitLine, openBypassAgent, ownedBrowserTab, PRINT_EXIT, toolOutput } from './browserAgent'

/** The refs of the form page's fields and button, which a step copies from the snapshot before it. */
const FORM_REFS = {
  email: String.raw`textbox "Email" \[ref=(e\d+)\]`,
  password: String.raw`textbox "Password" \[ref=(e\d+)\]`,
  save: String.raw`button "Save" \[ref=(e\d+)\]`,
}

/** What the log states of each of the agent's three actions, oldest first. */
const EXPECTED_ENTRIES = [
  { verb: 'fill', element: 'textbox "Email"', result: 'ok' },
  { verb: 'click', element: 'button "Save"', result: 'ok' },
  { verb: 'fill', element: 'textbox "Password"', result: 'the agent may not type a password; ask the user with `leapmux browser handoff`' },
]

claudeTest.describe('the activity log of a Browser tab', () => {
  claudeTest('lists each action of an agent with its result, in the drawer and in `leapmux browser log`', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { agentId } = await openBypassAgent({ hubUrl, adminToken, workerId }, authenticatedEmptyWorkspace.workspaceId, 'Logger')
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
          bashToolCall(CLAUDE, 'act', `leapmux browser fill {{email}} ada@example.com && leapmux browser click {{save}} && leapmux browser fill {{password}} hunter2; ${PRINT_EXIT}`),
        ],
        captures: FORM_REFS,
      },
      {
        toolCalls: [
          bashToolCall(CLAUDE, 'log', 'leapmux browser log'),
        ],
      },
      { text: 'I filled the form.' },
    )
    await sendMessage(page, modelScript.prompt('Fill in the test form.'))
    await modelScript.waitForSteps(start + 5)
    await waitForAgentIdle(page)
    expect(await toolOutput(modelScript, start + 3, 'act'), 'the password guard refuses the third action').toContain(exitLine(5))

    // `leapmux browser log` prints one line for each entry, oldest first, after the header of the tab.
    const logLines = (await toolOutput(modelScript, start + 4, 'log')).split('\n').filter(line => / agent \S+ /.test(line))
    expect(logLines).toHaveLength(EXPECTED_ENTRIES.length)
    for (const [index, entry] of EXPECTED_ENTRIES.entries()) {
      expect(logLines[index]).toContain(` ${entry.verb} `)
      expect(logLines[index]).toContain(entry.element)
      expect(logLines[index]).toMatch(new RegExp(`: ${escapeRegExp(entry.result)}$`))
    }

    // The drawer lists the same entries.
    const tabId = await ownedBrowserTab(cli, agentId)
    await tabById(page, tabId).click()
    const pane = browserPane(page, tabId)
    await pane.getByTestId('browser-activity-toggle').click()
    const entries = pane.getByTestId('browser-activity-panel').getByTestId('browser-activity-entry')
    await expect(entries).toHaveCount(EXPECTED_ENTRIES.length)
    for (const [index, entry] of EXPECTED_ENTRIES.entries()) {
      const row = entries.nth(index)
      await expect(row).toContainText(entry.verb)
      await expect(row).toContainText(entry.element)
      await expect(row.getByTestId('browser-activity-result')).toHaveText(entry.result)
    }
  })
})
