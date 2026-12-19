import type { McpSecretForm } from '../helpers/mcpFormServer'
import type { McpProbeServer } from '../helpers/mcpProbeServer'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { ProviderWorkingDir } from '../helpers/providerWorkingDir'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { withCleanup } from '../helpers/cleanup'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { nativeMcpRefusal, readMcpServerReceipt } from '../helpers/mcpServerReceipt'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { getGlobalState } from '../helpers/server'
import { openWorkspace } from '../helpers/ui'
import { expectMcpSecretFormAsked, expectUnsupportedMcpInput } from '../helpers/unsupportedMcpInput'
import { closeNativeAgentAndWait } from '../helpers/workerTabs'
import { openProviderAgent } from '../helpers/workspace'
import { COMMAND_CODE_AGENT } from './scenarios'

/**
 * Run `run` in a real Command Code session that loads one native MCP server:
 *
 * - Install the server before the session starts.
 * - Open the session, and run `run`.
 * - Close the session, then return the configuration to its exact earlier bytes.
 *
 * Command Code reads its MCP servers from `~/.commandcode/mcp.json`, which the isolated profile already holds.
 */
export async function withCommandCodeMcp(context: ManagedNativeScenarioContext, options: { server: McpProbeServer, workingDir: ProviderWorkingDir }, run: () => Promise<void>): Promise<void> {
  const home = context.leapmuxServer.agentEnv?.HOME
  if (!home)
    throw new Error('The native Command Code MCP proof requires a private home.')
  const runDir = getGlobalState().tmpDir
  const path = join(home, '.commandcode/mcp.json')
  // Check the configuration before the read, so a path that leaves the run is never read.
  assertPrivateNativePath(path, runDir)
  assertPrivateNativePath(options.server.script, runDir)
  // The profile must hold the configuration already: the read fails for a missing file.
  const config: unknown = JSON.parse(readFileSync(path, 'utf8'))
  if (!isObject(config) || !isObject(config.mcpServers))
    throw new Error('The private native MCP config has an invalid server table.')
  const content = JSON.stringify({
    ...config,
    mcpServers: {
      ...config.mcpServers,
      [options.server.name]: { command: options.server.command, args: options.server.args },
    },
  })
  await withNativeConfigurationFile({ path, content, runDir }, async () => {
    let agentID: string | undefined
    await withCleanup(async () => {
      const agent = await openProviderAgent(context.leapmuxServer, context.workspaceId, COMMAND_CODE_AGENT, {
        optionValues: { permissionMode: 'bypass' },
        workingDir: options.workingDir,
      })
      agentID = agent.agentId
      await openWorkspace(context.page, context.workspaceId)
      await run()
    }, async () => {
      if (!agentID)
        return
      await closeNativeAgentAndWait(context, agentID)
    })
  })
}

/**
 * Prove that Command Code refuses the input request of an MCP server without a browser form:
 *
 * - Its MCP client declares no form input.
 * - It answers the request with JSON-RPC -32601, so no form appears.
 * - The model reads the refusal in the tool result.
 *
 * With `secret`, the server asks for the secret form, and the proof also requires that form.
 */
export async function exerciseCommandCodeMcpInputRefusal(context: ManagedNativeScenarioContext, options: { callId: string, secret?: McpSecretForm }): Promise<void> {
  const workingDir = newProviderWorkingDir(COMMAND_CODE_AGENT)
  const receiptLog = join(workingDir, 'form-receipt.json')
  const server = writeMcpFormServer(workingDir, 'form-server.mjs', {
    receiptLog,
    ...(options.secret
      ? { secret: options.secret }
      : {}),
  })
  await withCommandCodeMcp(context, { server, workingDir }, async () => {
    await expectUnsupportedMcpInput(context, {
      receiptLog,
      callId: options.callId,
      additionalTestIds: ['control-banner'],
      invoke: () => invokeNativeMcpTool(context, {
        server: server.name,
        tool: 'ask',
        callId: options.callId,
        input: {},
      }),
    })
    const receipt = readMcpServerReceipt(receiptLog)
    expect(receipt.initializeCapabilities, 'the native MCP client declares no form input').not.toHaveProperty('elicitation')
    expect(nativeMcpRefusal(receipt).reply.error).toEqual({ code: -32601, message: 'Method not found: elicitation/create' })
    if (options.secret)
      expectMcpSecretFormAsked(receipt)
  })
}
