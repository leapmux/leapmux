import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { browserPane, handBack, waitForBrowserFrame } from '../helpers/browserTabs'
import { mintCLITokenForAdmin } from '../helpers/cli'
import { bashToolCall } from '../helpers/providerToolCalls'
import { sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from '../helpers/ui'
import { agentLabel, CLAUDE, exitLine, openBypassAgent, ownedBrowserTab, PRINT_EXIT, toolOutput } from './browserAgent'

const AGENT_TITLE = 'Signer'
const PASSWORD_REF = { password: String.raw`textbox "Password" \[ref=(e\d+)\]` }

claudeTest('hands the tab to the user and resumes browser input after handback', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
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

  // Handing back lets the agent use the browser again.
  await modelScript.waitForSteps(start + 5)
  await tabById(page, agentId).click()
  await waitForAgentIdle(page)
  const result = await toolOutput(modelScript, start + 4, 'password')
  expect(result).toContain(exitLine(0))
})
