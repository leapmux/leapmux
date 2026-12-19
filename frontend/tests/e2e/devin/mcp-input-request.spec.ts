import type { McpFormInput } from '../helpers/mcpFormServer'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { invokeNativeMcpTool, withNativeMcpFormAgent } from '../helpers/mcpExecution'
import { exerciseMcpProbeFormRoundTrip, fillMcpProbeForm } from '../helpers/mcpProbeForm'
import { mcpServersConfig } from '../helpers/mcpProbeServer'
import { readMcpServerReceipt } from '../helpers/mcpServerReceipt'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { nativeTextStep, nativeToolOutcome } from '../helpers/nativeScenario'
import { mcpToolCall } from '../helpers/providerToolCalls'
import { controlActions, expectNoControlBanner, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { devinConfigDirectory } from './scenarios'

/**
 * Register the probe server in the configuration of the user, and run `use`. Devin starts a server for the first call of one
 * of its tools and lists no catalog before it, so nothing waits for the server.
 */
async function withFormServer(
  native: ManagedNativeScenarioContext,
  input: McpFormInput,
  use: (probe: { server: string, receiptLog: string }) => Promise<void>,
): Promise<void> {
  await withNativeMcpFormAgent(native, {
    directoryPrefix: 'devin-mcp-form-',
    configurationPath: join(devinConfigDirectory(native), 'mcp_config.json'),
    configuration: server => mcpServersConfig(server),
    input,
  }, ({ server, receiptLog }) => use({ server: server.name, receiptLog }))
}

// Devin takes the request of a server that asks through the result of the call, as revision 2026-07-28 of the protocol does.
devinTest('sends zero and false form values back to the native MCP tool', async ({ nativeWithoutAgent: native }) => {
  await withFormServer(native, 'result', async ({ receiptLog }) => {
    await exerciseMcpProbeFormRoundTrip(native, { callId: 'devin-mcp-form', reloadBeforeSubmit: true })
    expect(readMcpServerReceipt(receiptLog).elicitationReplies).toMatchObject([
      {
        kind: 'result',
        result: {
          action: 'accept',
          content: { count: 0, enabled: false, color: 'b' },
        },
      },
    ])
  })
})

devinTest('returns the refusal of the form to the native MCP tool', async ({ nativeWithoutAgent: native }) => {
  const { page, modelScript } = native
  await withFormServer(native, 'result', async ({ server }) => {
    const callId = 'devin-mcp-form-refused'
    const start = await modelScript.queue(
      {
        toolCalls: [
          mcpToolCall(native.provider, callId, { server, tool: 'ask', input: {} }),
        ],
      },
      nativeTextStep(native, 'The user refused the form.'),
    )
    await sendMessage(page, modelScript.prompt('Call the probe form once.'))
    await modelScript.waitForSteps(start + 1)
    await fillMcpProbeForm(page)
    await controlActions(page).getByRole('button', { name: 'Reject', exact: true }).click()
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    await expectNoControlBanner(page)
    expect((await nativeToolOutcome(native, await modelScript.requestAt(start + 1), callId)).text).toContain('FORM_ROUND_TRIP_DECLINED')
  })
})

// Devin declines the request of a server of an earlier revision by itself, so LeapMux never sees that form.
devinTest('declines the form of an earlier protocol revision without a browser form', async ({ nativeWithoutAgent: native }) => {
  await withFormServer(native, 'request', async ({ server, receiptLog }) => {
    const callId = 'devin-mcp-form-earlier'
    await expectNoNativeControl(native, {
      testId: 'elicitation-form',
      additionalTestIds: ['control-banner'],
      relatedProof: async () => {
        const request = await invokeNativeMcpTool(native, {
          server,
          tool: 'ask',
          callId,
          input: {},
        })
        expect((await nativeToolOutcome(native, request, callId)).text).toContain('FORM_ROUND_TRIP_DECLINED')
      },
    })
    const receipt = readMcpServerReceipt(receiptLog)
    expect(receipt.elicitationRequests).toHaveLength(1)
    expect(receipt.elicitationReplies).toMatchObject([
      {
        kind: 'result',
        result: { action: 'decline' },
      },
    ])
  })
})
