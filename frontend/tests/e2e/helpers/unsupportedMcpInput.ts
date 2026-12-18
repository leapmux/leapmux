import type { McpElicitationReplyReceipt, McpServerReceipt } from './mcpServerReceipt'
import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { existsSync } from 'node:fs'
import { expect } from '@playwright/test'
import { withCleanup } from './cleanup'
import { holdsMcpSecretMarker, MCP_SECRET_FIELD_TITLE, MCP_SECRET_FORM_MESSAGE } from './mcpFormServer'
import { nativeMcpCancellation, nativeMcpRefusal, nativeMcpUnansweredInput, readMcpServerReceipt } from './mcpServerReceipt'
import { expectNoNativeControl } from './nativeControlObservation'
import { watchNativeControls } from './nativeControlWatch'
import { currentNativeAgent, nativeTextStep, nativeToolOutcome } from './nativeScenario'
import { mcpToolCall } from './providerToolCalls'
import { controlActions, interruptButton, sendMessage, waitForAgentIdle } from './ui'

interface McpInputProbe {
  receiptLog: string
  callId: string
  invoke: () => Promise<MockModelRequestRecord>
  /**
   * More controls that must not appear during the call, such as `control-banner` under a preset that runs every tool
   * without a request. The form of the probe is always watched.
   */
  additionalTestIds?: readonly string[]
}

/** Read the native tool result of the probe call in the model request that follows it. */
async function probeToolResult(context: ManagedNativeScenarioContext, request: MockModelRequestRecord, callId: string): Promise<string> {
  return (await nativeToolOutcome(context, request, callId)).text
}

/** Prove the actual native client refuses a form and returns that refusal to its model. */
export async function expectUnsupportedMcpInput(context: ManagedNativeScenarioContext, options: McpInputProbe): Promise<void> {
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const request = await options.invoke()
      const refusal = nativeMcpRefusal(readMcpServerReceipt(options.receiptLog))
      expect(await probeToolResult(context, request, options.callId)).toContain(refusal.toolResult.text)
    },
  })
}

/** Prove the actual native client cancels a form that it cannot show, and returns that cancel to its model. */
export async function expectCancelledMcpInput(context: ManagedNativeScenarioContext, options: McpInputProbe): Promise<void> {
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const request = await options.invoke()
      const cancellation = nativeMcpCancellation(readMcpServerReceipt(options.receiptLog))
      expect(await probeToolResult(context, request, options.callId)).toContain(cancellation.toolResult.text)
    },
  })
}

/**
 * Prove the actual native client leaves a form unanswered and returns its own failure to its model.
 *
 * For a client that sends no reply at all, neither a refusal nor a decision. Its tool call then ends
 * with the client's own error, and the tool result that the model reads must contain
 * `nativeFailureText`.
 */
export async function expectUnansweredMcpInput(context: ManagedNativeScenarioContext, options: McpInputProbe & { nativeFailureText: string }): Promise<void> {
  if (!options.nativeFailureText)
    throw new Error('The unanswered MCP input proof requires the exact native failure text.')
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const request = await options.invoke()
      nativeMcpUnansweredInput(readMcpServerReceipt(options.receiptLog))
      expect(await probeToolResult(context, request, options.callId)).toContain(options.nativeFailureText)
    },
  })
}

/** Require that the last input request of the probe server is the secret form, with the marker of its secret field. */
export function expectMcpSecretFormAsked(receipt: Pick<McpServerReceipt, 'elicitationRequests'>): void {
  const request = receipt.elicitationRequests.at(-1)
  expect(request?.params.message, 'the server asks for the secret form').toBe(MCP_SECRET_FORM_MESSAGE)
  expect(holdsMcpSecretMarker(request?.params), 'the secret form marks its field as a secret').toBe(true)
}

/** How a native client that shows no browser form ends the secret form of the probe server. */
export type McpSecretFormEnding
  /** The client refuses every input request (`expectUnsupportedMcpInput`). */
  = | { ending: 'refused' }
  /** The client cancels the form on a surface of its own (`expectCancelledMcpInput`). */
    | { ending: 'cancelled' }
  /** The client never answers the form (`expectUnansweredMcpInput`). */
    | { ending: 'unanswered', nativeFailureText: string }

/**
 * Prove that an agent whose native client takes no form from an MCP server shows no secret form either: the proof of
 * `options.ending`, with the secret form of the probe server as the request that the client ends.
 */
export async function expectNoMcpSecretForm(context: ManagedNativeScenarioContext, options: McpInputProbe & McpSecretFormEnding): Promise<void> {
  switch (options.ending) {
    case 'refused':
      await expectUnsupportedMcpInput(context, options)
      break
    case 'cancelled':
      await expectCancelledMcpInput(context, options)
      break
    case 'unanswered':
      await expectUnansweredMcpInput(context, options)
      break
  }
  expectMcpSecretFormAsked(readMcpServerReceipt(options.receiptLog))
}

/**
 * Prove that a native client that takes forms refuses the schema of the secret form before LeapMux sees it:
 *
 * - The client declares form input, and the server asks for the secret form.
 * - The client answers with an error, or with an answer that holds no content. No form appears.
 * - The model reads the outcome that the server returns.
 *
 * Return the answer of the client, whose exact words the spec states.
 */
export async function expectMcpSecretSchemaRefused(context: ManagedNativeScenarioContext, options: McpInputProbe): Promise<McpElicitationReplyReceipt> {
  let reply: McpElicitationReplyReceipt | undefined
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const request = await options.invoke()
      const receipt = readMcpServerReceipt(options.receiptLog)
      expect(receipt.initializeCapabilities, 'the client declares form input').toHaveProperty('elicitation')
      expectMcpSecretFormAsked(receipt)
      const asked = receipt.elicitationRequests.at(-1)
      reply = receipt.elicitationReplies.findLast(candidate => candidate.id === asked?.id)
      if (!reply)
        throw new Error('The native client gave no answer to the secret form.')
      if (reply.kind === 'result')
        expect(reply.result, 'the answer holds no content').not.toHaveProperty('content')
      const toolResult = receipt.toolResults.findLast(result => result.id === asked?.toolRequestId && result.tool === 'ask')
      if (!toolResult)
        throw new Error('The secret form has no tool result of the server.')
      // The first line states the outcome and the code of the error. A refusal can quote the checked schema over many
      // lines, which an agent such as Grok Build passes to its model as an escaped JSON string.
      const outcome = toolResult.text.split('\n')[0]
      if (!outcome)
        throw new Error('The tool result of the server states no outcome.')
      expect(await probeToolResult(context, request, options.callId)).toContain(outcome)
    },
  })
  if (!reply)
    throw new Error('The proof of the refused secret form ended without the answer of the client.')
  return reply
}

/**
 * Prove that a native client that takes forms fails the call of the secret form with an error of its own, before
 * LeapMux sees the form:
 *
 * - The client declares form input, and the server asks for the secret form.
 * - The client sends the server no answer, and no form appears.
 * - The tool result that the model reads holds `nativeFailureText`, the error of the client.
 */
export async function expectMcpSecretSchemaFailed(context: ManagedNativeScenarioContext, options: McpInputProbe & { nativeFailureText: string }): Promise<void> {
  if (!options.nativeFailureText)
    throw new Error('The failed secret form proof requires the exact native failure text.')
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const request = await options.invoke()
      const receipt = readMcpServerReceipt(options.receiptLog)
      expect(receipt.initializeCapabilities, 'the client declares form input').toHaveProperty('elicitation')
      expectMcpSecretFormAsked(receipt)
      expect(receipt.elicitationReplies, 'the client sends the server no answer').toEqual([])
      expect(await probeToolResult(context, request, options.callId)).toContain(options.nativeFailureText)
    },
  })
}

/**
 * Prove that the native client holds the input request of the probe server on a surface of its own and never answers
 * it, so the call waits until the reader interrupts the turn:
 *
 * - The server sends its input request, and receives no answer. No form appears.
 * - The interrupt ends the turn in LeapMux before the result of the call reaches the model. The native client can
 *   still hold the request after it.
 *
 * Return the receipt of the server. The turn ends interrupted, so its queued answer stays unconsumed on purpose.
 */
export async function expectHeldMcpInput(
  context: ManagedNativeScenarioContext,
  options: Omit<McpSecretFormCall, 'rejectedResult'> & { additionalTestIds?: readonly string[] },
): Promise<McpServerReceipt> {
  const { page, modelScript } = context
  modelScript.allowUnconsumed('the native client holds the input request until the interrupt')
  await expectNoNativeControl(context, {
    testId: 'elicitation-form',
    additionalTestIds: options.additionalTestIds ?? [],
    relatedProof: async () => {
      const start = await modelScript.queue(
        {
          toolCalls: [
            mcpToolCall(context.provider, options.callId, { server: options.server, tool: 'ask', input: {} }),
          ],
        },
        nativeTextStep(context, 'The held input request ended.'),
      )
      await sendMessage(page, modelScript.prompt(`Call the ${options.server} ask tool exactly once.`))
      await modelScript.waitForSteps(start + 1)
      await options.approveTool?.()
      // The server writes its receipt when it starts, which the call can precede.
      await expect.poll(() => existsSync(options.receiptLog) && readMcpServerReceipt(options.receiptLog).elicitationRequests.length > 0, {
        message: 'the server sends its input request',
      }).toBe(true)
      await interruptButton(page).click()
      await waitForAgentIdle(page)
      expect((await modelScript.status()).nextStep, 'the turn ends before the result of the call reaches the model').toBe(start + 1)
    },
  })
  const receipt = readMcpServerReceipt(options.receiptLog)
  expect(receipt.elicitationReplies, 'the client sends the server no answer').toEqual([])
  return receipt
}

/** One call of the `ask` tool of the probe server whose secret form the agent passes on. */
export interface McpSecretFormCall {
  /** The name under which the agent's configuration registers the probe server. */
  server: string
  callId: string
  receiptLog: string
  /** Answer the permission request of the MCP tool, for a provider that asks before the tool runs. */
  approveTool?: () => Promise<void>
  /**
   * The result of the server for the rejected form. The default is the decline. A provider whose native reply for a
   * rejection is the cancel states the cancel.
   */
  rejectedResult?: 'FORM_ROUND_TRIP_DECLINED' | 'FORM_ROUND_TRIP_CANCELLED'
}

/**
 * Prove that the native client passes on the secret form of the probe server without its secret marker, so LeapMux
 * shows the field as plain text:
 *
 * - The server asks for the secret form, with the marker of its field.
 * - The form request that the agent sends LeapMux states no marker, and the browser shows the field as plain text.
 * - The reader rejects the form, and the model reads the result of the server for the rejection.
 *
 * The reader types nothing into the plain field, because LeapMux stores a value that no marker states as a secret.
 */
export async function expectMcpSecretMarkDropped(context: ManagedNativeScenarioContext, options: McpSecretFormCall): Promise<void> {
  const { page, modelScript } = context
  const agent = await currentNativeAgent(context)
  const watch = await watchNativeControls(context.leapmuxServer, agent.id)
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          mcpToolCall(context.provider, options.callId, { server: options.server, tool: 'ask', input: {} }),
        ],
      },
      nativeTextStep(context, 'The secret form was declined.'),
    )
    await sendMessage(page, modelScript.prompt(`Call the ${options.server} ask tool exactly once.`))
    await modelScript.waitForSteps(start + 1)
    await options.approveTool?.()
    const form = page.getByTestId('elicitation-form').filter({ visible: true })
    await expect(form).toBeVisible()
    await expect(form.getByLabel(`${MCP_SECRET_FIELD_TITLE} *`), 'LeapMux shows the field as plain text').toHaveAttribute('type', 'text')
    await expect(page.locator('[data-testid^="elicitation-secret-"]'), 'LeapMux masks no field').toHaveCount(0)
    expectMcpSecretFormAsked(readMcpServerReceipt(options.receiptLog))
    await expect.poll(() => watch.controls().some(frame => frame.prompt?.kind === 'elicitation'), { message: 'the agent sends LeapMux the form' }).toBe(true)
    for (const frame of watch.controls().filter(frame => frame.prompt?.kind === 'elicitation'))
      expect(holdsMcpSecretMarker(frame.payload), 'the form that the agent sends states no secret marker').toBe(false)
    await controlActions(page).getByRole('button', { name: 'Reject', exact: true }).click()
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    expect((await nativeToolOutcome(context, await modelScript.requestAt(start + 1), options.callId)).text).toContain(options.rejectedResult ?? 'FORM_ROUND_TRIP_DECLINED')
  }, async () => watch.cancel())
}
