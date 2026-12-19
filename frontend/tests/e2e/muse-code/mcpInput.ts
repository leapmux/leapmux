/**
 * A Model Context Protocol server's elicitation request reaches no native Muse input
 * route. The binary holds no elicitation support at all: its MCP handshake requests
 * no elicitation capability, the pending tool call raises no control banner, and the
 * server's request stays unanswered until the turn is interrupted. Muse 1.5.0
 * starts no MCP server in an untrusted workspace, so the agent opens with
 * workspace trust.
 */
import type { McpSecretForm } from '../helpers/mcpFormServer'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { withNativeMcpFormAgent } from '../helpers/mcpExecution'
import { waitForAgentIdle } from '../helpers/ui'
import { expectHeldMcpInput, expectMcpSecretFormAsked } from '../helpers/unsupportedMcpInput'
import { MUSE_TRUSTED_AGENT_OVERRIDES } from './scenarios'

/** The private Muse settings of the run; a probe server registers beside the echo. */
function museSettingsPath(server: { leapmuxServer: { agentEnv?: { HOME?: string } } }): string {
  const home = server.leapmuxServer.agentEnv?.HOME
  if (!home)
    throw new Error('The Muse MCP input proof requires the isolated native home.')
  return join(home, '.config', 'muse', 'settings.json')
}

/**
 * Prove the absent native MCP elicitation route without a browser form: call the `ask` tool of a probe form server,
 * wait until the server has sent its input request, and interrupt the turn that the request holds. With `secret`, the
 * server asks for the secret form, and the proof also requires that form.
 *
 * The elicitation never resolves, so the turn ends interrupted and its queued answer stays unconsumed on purpose.
 */
export async function exerciseMuseAbsentMcpInput(native: ManagedNativeScenarioContext, options: { callId: string, secret?: McpSecretForm }): Promise<void> {
  const settingsPath = museSettingsPath(native)
  await withNativeMcpFormAgent(native, {
    directoryPrefix: 'muse-native-mcp-form-',
    configurationPath: settingsPath,
    overrides: MUSE_TRUSTED_AGENT_OVERRIDES,
    configuration: (server) => {
      const settings: unknown = JSON.parse(readFileSync(settingsPath, 'utf8'))
      if (typeof settings !== 'object' || settings === null || !('mcpServers' in settings))
        throw new Error('The private Muse settings hold no MCP server table.')
      const servers = (settings as { mcpServers: Record<string, unknown> }).mcpServers
      return {
        ...(settings as object),
        mcpServers: {
          ...servers,
          [server.name]: {
            command: server.command,
            args: [...server.args],
          },
        },
      }
    },
    ...(options.secret
      ? { secret: options.secret }
      : {}),
  }, async ({ server, receiptLog }) => {
    // The elicitation never resolves: Muse holds no route to answer it.
    const receipt = await expectHeldMcpInput(native, {
      server: server.name,
      callId: options.callId,
      receiptLog,
      additionalTestIds: ['control-banner'],
    })
    expect(receipt.initializeCapabilities, 'the native MCP handshake requests no elicitation capability').not.toHaveProperty('elicitation')
    if (options.secret)
      expectMcpSecretFormAsked(receipt)
    await native.page.reload()
    await waitForAgentIdle(native.page)
    await expect(native.page.getByTestId('elicitation-form')).toHaveCount(0)
  })
}
