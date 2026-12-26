import { expect } from '@playwright/test'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { testSecret } from '../helpers/secretRequest'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { opencodeTest } from '../opencode-fixtures'
import { withOpenCodeFormServer } from './mcpScenario'
import { nativeContext } from './scenarios'

// OpenCode 2.6.7 removed its experimental `env_secrets` / `request_secret` feature, so it has no built-in secret
// request tool. The forms of MCP servers mark no secret either: OpenCode's MCP client refuses a field of the format
// `password`, a format that the MCP schema does not list, and its form fields drop `writeOnly`.
opencodeTest.describe('OpenCode secret requests', () => {
  opencodeTest('refuses the MCP form of a password field before LeapMux sees it', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withOpenCodeFormServer(context, {
      configurationVariable: 'OPENCODE_CONFIG_CONTENT',
      secret: {
        value: testSecret(),
        marker: 'password',
      },
    }, async (privateContext, { server, receiptLog }) => {
      const callId = 'opencode-secret-password'
      const reply = await expectMcpSecretSchemaRefused(privateContext, {
        receiptLog,
        callId,
        additionalTestIds: ['control-banner'],
        invoke: () => invokeNativeMcpTool(privateContext, {
          server: server.name,
          tool: 'ask',
          callId,
          input: {},
        }),
      })
      // The MCP schema of OpenCode's client lists only the formats email, uri, date and date-time.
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

  opencodeTest('passes on the MCP form of a write-only field without its marker', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await withOpenCodeFormServer(context, {
      configurationVariable: 'OPENCODE_CONFIG_CONTENT',
      secret: {
        value: testSecret(),
        marker: 'write-only',
      },
    }, async (privateContext, { server, receiptLog }) => {
      await expectMcpSecretMarkDropped(privateContext, {
        server: server.name,
        callId: 'opencode-secret-write-only',
        receiptLog,
        // OpenCode answers a rejected form with the cancel of the form.
        rejectedResult: 'FORM_ROUND_TRIP_CANCELLED',
      })
    })
  })
})
