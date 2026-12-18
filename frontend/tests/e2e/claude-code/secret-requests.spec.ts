import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { McpProbeServer } from '../helpers/mcpProbeServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { mcpServersConfig } from '../helpers/mcpProbeServer'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { openWorkspace } from '../helpers/ui'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { openProviderAgent } from '../helpers/workspace'
import { CLAUDE_AGENT, nativeContext } from './scenarios'

/** Open an agent whose project registers a probe server that asks for the secret form with `marker`. */
async function openWithSecretForm(fixtures: NativeContextFixtures, marker: McpSecretMarker): Promise<{ context: ManagedNativeScenarioContext, server: McpProbeServer, receiptLog: string }> {
  const directory = newProviderWorkingDir(CLAUDE_AGENT, 'claude-mcp-secret-')
  const receiptLog = join(directory, 'secret-form-receipt.json')
  const server = writeMcpFormServer(directory, 'secret-form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker,
    },
  })
  writeFileSync(join(directory, '.mcp.json'), JSON.stringify(mcpServersConfig(server)))
  // The bypass mode runs the MCP tool without a permission request, so the form is the only request of the call.
  await openProviderAgent(fixtures.leapmuxServer, fixtures.workspaceId, CLAUDE_AGENT, {
    workingDir: directory,
    optionValues: { permissionMode: 'bypassPermissions' },
  })
  await openWorkspace(fixtures.page, fixtures.workspaceId)
  return { context: await nativeContext(fixtures), server, receiptLog }
}

// Claude Code passes the form of an MCP server on to LeapMux, but its MCP client checks the schema of the form first. It
// refuses a field of the format `password`, a format that the MCP schema does not list, and it drops `writeOnly`. So no
// form that reaches LeapMux marks a secret.
claudeTest.describe('Claude Code secret requests', () => {
  claudeTest('refuses the MCP form of a password field before LeapMux sees it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    const { context, server, receiptLog } = await openWithSecretForm({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'password')
    const callId = 'claude-secret-password'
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
    // The MCP schema of Claude Code's client lists only the formats email, uri, date and date-time.
    expect(reply).toMatchObject({
      kind: 'error',
      error: {
        code: -32602,
        message: expect.stringContaining('Invalid elicitation request'),
      },
    })
    expect(reply.kind === 'error' && reply.error.message).toMatch(/"path": \[\s*"format"\s*\]/)
  })

  claudeTest('passes on the MCP form of a write-only field without its marker', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    const { context, server, receiptLog } = await openWithSecretForm({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'write-only')
    await expectMcpSecretMarkDropped(context, { server: server.name, callId: 'claude-secret-write-only', receiptLog })
  })
})
