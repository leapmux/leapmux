import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { devinTest } from '../devin-fixtures'
import { invokeNativeMcpTool, withNativeMcpFormAgent } from '../helpers/mcpExecution'
import { mcpServersConfig } from '../helpers/mcpProbeServer'
import { testSecret } from '../helpers/secretRequest'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaFailed } from '../helpers/unsupportedMcpInput'
import { devinConfigDirectory } from './scenarios'

/**
 * Register a probe server of revision 2026-07-28 that asks for the secret form with `marker` in the configuration of
 * the user, and run `use`. Devin starts a server for the first call of one of its tools.
 */
async function withSecretFormServer(
  native: ManagedNativeScenarioContext,
  marker: McpSecretMarker,
  use: (probe: { server: string, receiptLog: string }) => Promise<void>,
): Promise<void> {
  await withNativeMcpFormAgent(native, {
    directoryPrefix: 'devin-mcp-secret-',
    configurationPath: join(devinConfigDirectory(native), 'mcp_config.json'),
    configuration: server => mcpServersConfig(server),
    input: 'result',
    secret: {
      value: testSecret(),
      marker,
    },
  }, ({ server, receiptLog }) => use({ server: server.name, receiptLog }))
}

// Devin's local agent sends no request of its own that marks a secret: its instructions tell the model that a password
// cannot be typed into its shell, and to ask the user to paste a secret into the conversation. Devin passes the form of
// an MCP server on to LeapMux as an ACP form, but it reads the form into the typed schema of ACP first: it fails the call
// of a field of the format `password`, a format that the schema does not list, and it drops `writeOnly`. So no form that
// reaches LeapMux marks a secret.
devinTest.describe('Devin secret requests', () => {
  devinTest('fails the MCP call of a password field before LeapMux sees its form', async ({ nativeWithoutAgent: native }) => {
    await withSecretFormServer(native, 'password', async ({ server, receiptLog }) => {
      const callId = 'devin-secret-password'
      await expectMcpSecretSchemaFailed(native, {
        receiptLog,
        callId,
        additionalTestIds: ['control-banner'],
        nativeFailureText: `Failed to connect to MCP server '${server}'.`,
        invoke: () => invokeNativeMcpTool(native, {
          server,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
    })
  })

  devinTest('passes on the MCP form of a write-only field without its marker', async ({ nativeWithoutAgent: native }) => {
    await withSecretFormServer(native, 'write-only', async ({ server, receiptLog }) => {
      await expectMcpSecretMarkDropped(native, { server, callId: 'devin-secret-write-only', receiptLog })
    })
  })
})
