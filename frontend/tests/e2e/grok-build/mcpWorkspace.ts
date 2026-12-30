import type { McpProbeServer } from '../helpers/mcpProbeServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import type { ProviderWorkingDir } from '../helpers/providerWorkingDir'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { writeMcpEchoServer } from '../helpers/mcpEchoServer'
import { assertMcpServerName, mcpServersConfig } from '../helpers/mcpProbeServer'
import { waitForMcpToolListed } from '../helpers/mcpServerReceipt'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { getGlobalState } from '../helpers/server'
import { answerControl, expectNoControlBanner, openWorkspace, waitForControlBanner } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { GROK_AGENT, nativeContext } from './scenarios'

/** Open an actual project MCP server through Grok's native trust decision. */
export async function openGrokMcpWorkspace(context: ManagedNativeScenarioContext, decision: 'allow' | 'deny'): Promise<{ workingDir: string, receiptLog: string, serverName: string }> {
  const workingDir = newProviderWorkingDir(GROK_AGENT)
  const receiptLog = join(workingDir, 'native-mcp-receipt.json')
  const mcpServer = writeMcpEchoServer(workingDir, { receiptLog })
  writeFileSync(join(workingDir, '.mcp.json'), JSON.stringify(mcpServersConfig(mcpServer)))
  const server = context.leapmuxServer
  await openProviderAgent(server, context.workspaceId, GROK_AGENT, {
    workingDir,
    optionValues: { approvalMode: 'always-approve' },
  })
  await openWorkspace(context.page, context.workspaceId)
  const banner = await waitForControlBanner(context.page)
  await expect(banner).toContainText('Trust the working folder')
  await expect(banner).toContainText('mcp')
  expect(existsSync(receiptLog)).toBe(false)
  await answerControl(context.page, decision)
  await expectNoControlBanner(context.page)
  // Grok Build 2.0.15 loads the servers of a trusted repository only in a session that opens after the trust, so the
  // agent closes the session and resumes it under the same id.
  if (decision === 'allow')
    await waitForMcpToolListed(receiptLog, 'echo')
  return { workingDir, receiptLog, serverName: mcpServer.name }
}

/**
 * Append the table of `server` to the TOML of Grok's user configuration. A TOML basic string takes the escapes of a JSON
 * string, so each value is its JSON text.
 */
export function grokUserMcpConfiguration(original: string, server: McpProbeServer): string {
  assertMcpServerName(server.name)
  if (new RegExp(`^\\[mcp_servers\\.${server.name}\\]$`, 'm').test(original))
    throw new Error(`The Grok configuration registers the MCP server ${server.name} already.`)
  const args = server.args.map(argument => JSON.stringify(argument)).join(', ')
  return `${original.replace(/\n*$/, '\n')}\n[mcp_servers.${server.name}]\ncommand = ${JSON.stringify(server.command)}\nargs = [${args}]\n`
}

/**
 * Run `use` with a Grok agent in `workingDir` whose user configuration registers `server`. A server of the user
 * configuration needs no trust of the workspace, and Grok starts it at the first call of one of its tools. The agent
 * approves every tool call, so the call raises no permission request. The configuration returns to its exact earlier
 * bytes after `use` ends.
 */
export async function withGrokUserMcpServer(
  fixtures: NativeContextFixtures,
  options: { server: McpProbeServer, workingDir: ProviderWorkingDir },
  use: (context: ManagedNativeScenarioContext) => Promise<void>,
): Promise<void> {
  const home = fixtures.leapmuxServer.agentEnv?.GROK_HOME
  if (!home)
    throw new Error('The Grok MCP scenario requires the isolated Grok home.')
  const path = join(home, 'config.toml')
  const content = grokUserMcpConfiguration(readFileSync(path, 'utf8'), options.server)
  await withNativeConfigurationFile({ path, content, runDir: getGlobalState().tmpDir }, async () => {
    await openProviderAgent(fixtures.leapmuxServer, fixtures.workspaceId, GROK_AGENT, {
      workingDir: options.workingDir,
      optionValues: { approvalMode: 'always-approve' },
    })
    await openWorkspace(fixtures.page, fixtures.workspaceId)
    await use(await nativeContext(fixtures))
  })
}
