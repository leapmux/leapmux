import type { QuestionPageAnswer } from '../helpers/nativeQuestion'
import type { QuestionRequest } from '../helpers/providerToolCalls'
import type { PrivateWorkerNativeContext } from '../helpers/unsetEffortWorker'
import { expect } from '@playwright/test'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { chooseQuestionPages } from '../helpers/nativeQuestion'
import { nativeTextStep } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { mcpToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { assistantBubbles, controlButton, fillComposer, sendMessage, toolCallRow, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { withPrivateHermesProfile } from './privateProfile'
import { nativeContext } from './scenarios'

/** The questions that Hermes makes of the probe form: one for each field, with the text of the server before the first. */
const FORM_QUESTIONS: QuestionRequest[] = [
  { question: 'Count', header: 'Count', options: [] },
  {
    question: 'Enabled',
    header: 'Enabled',
    options: ['Yes', 'No'].map(label => ({ label, description: '' })),
  },
  {
    question: 'Color',
    header: 'Color',
    options: ['Blue', 'Red'].map(label => ({ label, description: '' })),
  },
]

/** Call the form tool of a private MCP server, answer its questions, and return the native result of the tool. */
async function callFormTool(context: PrivateWorkerNativeContext, server: string, callId: string, answerForm: () => Promise<void>): Promise<string> {
  const { page, modelScript } = context
  const answer = 'The native form ended.'
  const start = await modelScript.queue(
    {
      toolCalls: [
        mcpToolCall(context.provider, callId, { server, tool: 'ask', input: {} }),
      ],
    },
    nativeTextStep(context, answer),
  )
  await sendMessage(page, modelScript.prompt('Call the probe form tool.'))
  await modelScript.waitForSteps(start + 1)
  await answerForm()
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
  return nativeToolResult(await modelScript.requestAt(start + 1), callId)
}

/** What the server answers when it got zero, false and the value of Blue. */
const FORM_ACCEPTED = 'FORM_ROUND_TRIP_OK'

for (const { name, count } of [
  { name: 'returns zero, false and an enum value', count: '0' },
  { name: 'asks again about a value that the form refuses', count: '9' },
]) {
  hermesTest(`answers the form of an MCP server: ${name}`, async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const server = writeMcpFormServer(createTestDirectory('hermes-mcp-form-'), 'form-server.mjs')
    await withPrivateHermesProfile(native, {
      name: 'form',
      configure: configuration => ({
        ...configuration,
        mcp_servers: {
          [server.name]: {
            command: server.command,
            args: [...server.args],
          },
        },
      }),
    }, async (context) => {
      await openNativeAgent(context)
      const callId = 'native-form'
      const answers: QuestionPageAnswer[] = [
        { text: count },
        {
          labels: ['No'],
        },
        {
          labels: ['Blue'],
        },
      ]
      const result = await callFormTool(context, server.name, callId, async () => {
        const banner = await waitForControlBanner(page)
        await expect(banner).toContainText(`${server.name} asks: Choose the probe settings.`)
        await chooseQuestionPages(context, FORM_QUESTIONS, answers)(banner)
        if (count === '0')
          return
        // Hermes checks each value, and asks only about the one that the form does not accept.
        const again = page.getByTestId('control-banner').filter({ hasText: '⚠', visible: true })
        await expect(again).toContainText('Count')
        await fillComposer(page, '0')
        await controlButton(page, 'submit').click()
      })
      expect(result).toContain(FORM_ACCEPTED)
      await page.reload()
      await expect(toolCallRow(page, callId)).toContainText(FORM_ACCEPTED)
    })
  })
}
