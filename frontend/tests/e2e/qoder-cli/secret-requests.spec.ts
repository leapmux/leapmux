import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { MCP_FORM_SERVER_NAME, withMcpFormServerVariant } from '../helpers/mcpFormServer'
import { mcpToolCall } from '../helpers/providerToolCalls'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { answerControl, openWorkspace, waitForControlBanner } from '../helpers/ui'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { openProviderAgent } from '../helpers/workspace'
import { qoderTest } from '../qoder-fixtures'
import { nativeContext, QODER_AGENT } from './scenarios'

/**
 * Run `use` with an agent in Default mode whose form server asks for the secret form with `marker`. The Qoder
 * configuration of the run starts the form server, so the test writes the secret form over its script before the agent
 * opens, and restores the script after the test.
 */
async function withSecretFormAgent(
  fixtures: NativeContextFixtures,
  marker: McpSecretMarker,
  use: (context: ManagedNativeScenarioContext, receiptLog: string) => Promise<void>,
): Promise<void> {
  const home = fixtures.leapmuxServer.agentEnv?.HOME
  if (!home)
    throw new Error('The native secret form scenario requires the isolated Qoder home.')
  const directory = newProviderWorkingDir(QODER_AGENT, 'qoder-mcp-secret-')
  const receiptLog = join(directory, 'secret-form-receipt.json')
  await withMcpFormServerVariant(join(home, '.qoder'), 'form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker,
    },
  }, async () => {
    await openProviderAgent(fixtures.leapmuxServer, fixtures.workspaceId, QODER_AGENT, { workingDir: directory })
    await openWorkspace(fixtures.page, fixtures.workspaceId)
    await use(await nativeContext(fixtures), receiptLog)
  })
}

// Qoder CLI sends no request of its own that marks a secret. It passes the form of an MCP server on to LeapMux, but its
// MCP client checks the form against the MCP schema first: it refuses a field of the format `password`, a format that
// the schema does not list, and it drops `writeOnly`. So no form that reaches LeapMux marks a secret.
qoderTest.describe('Qoder CLI secret requests', () => {
  qoderTest('refuses the MCP form of a password field before LeapMux sees it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormAgent({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'password', async (context, receiptLog) => {
      const callId = 'qoder-secret-password'
      // The turn allows the permission request that Qoder raises before it runs an MCP tool.
      const reply = await expectMcpSecretSchemaRefused(context, {
        receiptLog,
        callId,
        invoke: () => invokeNativeMcpTool(context, {
          server: MCP_FORM_SERVER_NAME,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
      // The MCP schema of Qoder's client lists only the formats email, uri, date and date-time.
      expect(reply).toMatchObject({
        kind: 'error',
        error: {
          code: -32602,
          message: expect.stringContaining('Invalid elicitation request'),
        },
      })
      expect(reply.kind === 'error' && reply.error.message).toMatch(/"path": \[\s*"format"\s*\]/)
    })
  })

  qoderTest('passes on the MCP form of a write-only field without its marker', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormAgent({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'write-only', async (context, receiptLog) => {
      const callId = 'qoder-secret-write-only'
      const toolName = mcpToolCall(context.provider, callId, { server: MCP_FORM_SERVER_NAME, tool: 'ask', input: {} }).name
      await expectMcpSecretMarkDropped(context, {
        server: MCP_FORM_SERVER_NAME,
        callId,
        receiptLog,
        approveTool: async () => {
          await expect(await waitForControlBanner(page)).toContainText(toolName)
          await answerControl(page, 'allow')
        },
      })
    })
  })
})
