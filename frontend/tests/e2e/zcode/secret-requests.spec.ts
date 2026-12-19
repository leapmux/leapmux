import { expect } from '@playwright/test'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { mcpToolCall } from '../helpers/providerToolCalls'
import { testSecret } from '../helpers/secretRequest'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { zcodeTest } from '../zcode-fixtures'
import { allowZCodeMcpTool, withZCodeFormServer } from './mcpScenario'
import { nativeContext } from './scenarios'

// ZCode has a `sensitive` flag on the input requests of its own app, but none of its requests sets it, and the request
// that it sends LeapMux has no such flag. ZCode passes the form of an MCP server on to LeapMux, but its MCP client
// checks the form against the MCP schema first: it refuses a field of the format `password`, a format that the schema
// does not list, and it drops `writeOnly`. So no form that reaches LeapMux marks a secret.
zcodeTest.describe('ZCode secret requests', () => {
  zcodeTest('refuses the MCP form of a password field before LeapMux sees it', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withZCodeFormServer(context, {
      secret: {
        value: testSecret(),
        marker: 'password',
      },
    }, async ({ server, receiptLog }) => {
      const callId = 'zcode-secret-password'
      // The turn allows the permission request that ZCode raises before it runs an MCP tool.
      const reply = await expectMcpSecretSchemaRefused(context, {
        receiptLog,
        callId,
        invoke: () => invokeNativeMcpTool(context, {
          server: server.name,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
      // The MCP schema of ZCode's client lists only the formats email, uri, date and date-time.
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

  zcodeTest('passes on the MCP form of a write-only field without its marker', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withZCodeFormServer(context, {
      secret: {
        value: testSecret(),
        marker: 'write-only',
      },
    }, async ({ server, receiptLog }) => {
      const callId = 'zcode-secret-write-only'
      const toolName = mcpToolCall(context.provider, callId, { server: server.name, tool: 'ask', input: {} }).name
      await expectMcpSecretMarkDropped(context, {
        server: server.name,
        callId,
        receiptLog,
        approveTool: () => allowZCodeMcpTool(context, toolName),
      })
    })
  })
})
