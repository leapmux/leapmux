import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { McpProbeServer } from '../helpers/mcpProbeServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { grokTest } from '../grok-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { withGrokUserMcpServer } from './mcpWorkspace'
import { GROK_AGENT } from './scenarios'

/** Run `use` with an agent whose user configuration registers a probe server that asks for the secret form with `marker`. */
async function withSecretFormServer(
  fixtures: NativeContextFixtures,
  marker: McpSecretMarker,
  use: (context: ManagedNativeScenarioContext, server: McpProbeServer, receiptLog: string) => Promise<void>,
): Promise<void> {
  const workingDir = newProviderWorkingDir(GROK_AGENT, 'grok-mcp-secret-')
  const receiptLog = join(workingDir, 'secret-form-receipt.json')
  const server = writeMcpFormServer(workingDir, 'secret-form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker,
    },
  })
  await withGrokUserMcpServer(fixtures, { server, workingDir }, context => use(context, server, receiptLog))
}

// Grok Build sends no request of its own that marks a secret. It passes the form of an MCP server on to LeapMux, but its
// MCP client checks the form against the MCP schema first: it refuses a field of the format `password`, a format that
// the schema does not list, and it drops `writeOnly`. So no form that reaches LeapMux marks a secret.
grokTest.describe('Grok Build secret requests', () => {
  grokTest('refuses the MCP form of a password field before LeapMux sees it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormServer({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'password', async (context, server, receiptLog) => {
      const callId = 'grok-secret-password'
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
      // The MCP schema of Grok's client lists only the formats email, uri, date and date-time.
      expect(reply).toMatchObject({
        kind: 'error',
        error: { code: -32603 },
      })
      expect(reply.kind === 'error' && reply.error.message).toMatch(/"path": \[\s*"format"\s*\]/)
    })
  })

  grokTest('passes on the MCP form of a write-only field without its marker', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormServer({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'write-only', async (context, server, receiptLog) => {
      await expectMcpSecretMarkDropped(context, { server: server.name, callId: 'grok-secret-write-only', receiptLog })
    })
  })
})
