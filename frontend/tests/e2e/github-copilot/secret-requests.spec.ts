import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { McpProbeServer } from '../helpers/mcpProbeServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { copilotTest } from '../copilot-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { exerciseMcpSecretFormRoundTrip } from '../helpers/mcpProbeForm'
import { waitForMcpToolListed } from '../helpers/mcpServerReceipt'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { testSecret } from '../helpers/secretRequest'
import { expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { withCopilotMcpServer } from './mcpScenario'

/** Run `use` in a Copilot session whose MCP server asks for the secret form with `secret` and `marker`. */
async function withSecretFormServer(
  fixtures: NativeContextFixtures,
  secret: string,
  marker: McpSecretMarker,
  use: (context: ManagedNativeScenarioContext, server: McpProbeServer, receiptLog: string) => Promise<void>,
): Promise<void> {
  let receiptLog = ''
  await withCopilotMcpServer(fixtures, (directory) => {
    receiptLog = join(directory, 'secret-form-receipt.json')
    return writeMcpFormServer(directory, 'secret-form-server.mjs', {
      receiptLog,
      secret: { value: secret, marker },
    })
  }, async (context, server) => {
    // Copilot starts the registered MCP servers with the first turn, and it waits for them before it asks the model.
    await sendNativeAnswer(context, 'Confirm the MCP server is available.', 'The Copilot MCP server is ready.')
    await waitForMcpToolListed(receiptLog, 'ask')
    await use(context, server, receiptLog)
  })
}

// Copilot passes the form of an MCP server on to LeapMux with the `writeOnly` marker of a field, so LeapMux masks the
// field. Its MCP client refuses a field of the format `password`, a format that the MCP schema does not list.
copilotTest.describe('GitHub Copilot secret requests', () => {
  copilotTest('sends the secret of a write-only MCP form field once, and shows it nowhere', async ({ authenticatedEmptyWorkspace, leapmuxServer, modelScript, page }) => {
    const secret = testSecret()
    await withSecretFormServer({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, secret, 'write-only', async (context, server, receiptLog) => {
      await exerciseMcpSecretFormRoundTrip(context, {
        callId: 'copilot-secret-form',
        secret,
        receiptLog,
        server: server.name,
      })
    })
  })

  copilotTest('refuses the MCP form of a password field before LeapMux sees it', async ({ authenticatedEmptyWorkspace, leapmuxServer, modelScript, page }) => {
    await withSecretFormServer({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, testSecret(), 'password', async (context, server, receiptLog) => {
      const callId = 'copilot-secret-password'
      const reply = await expectMcpSecretSchemaRefused(context, {
        receiptLog,
        callId,
        additionalTestIds: ['control-banner'],
        invoke: () => invokeNativeMcpTool(context, {
          server: server.name,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
      expect(reply).toMatchObject({
        kind: 'error',
        error: { code: -32602, message: 'elicitation/create params do not match the elicitation schema' },
      })
    })
  })
})
