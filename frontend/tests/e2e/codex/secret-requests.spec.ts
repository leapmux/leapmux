import type { McpSecretMarker } from '../helpers/mcpFormServer'
import type { ManagedNativeScenarioContext, NativeContextFixtures } from '../helpers/nativeScenario'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { MCP_FORM_SERVER_NAME, withMcpFormServerVariant } from '../helpers/mcpFormServer'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { getGlobalState } from '../helpers/server'
import { answerControl, openWorkspace, waitForControlBanner } from '../helpers/ui'
import { expectMcpSecretMarkDropped, expectMcpSecretSchemaRefused } from '../helpers/unsupportedMcpInput'
import { openProviderAgent } from '../helpers/workspace'
import { CODEX_AGENT, nativeContext } from './scenarios'

/**
 * Run `use` with an agent whose form server asks for the secret form with `marker`. The Codex configuration of the run
 * starts the form server, so the test writes the secret form over its script before the agent opens, and restores the
 * script after the test.
 */
async function withSecretFormAgent(
  fixtures: NativeContextFixtures,
  marker: McpSecretMarker,
  use: (context: ManagedNativeScenarioContext, receiptLog: string) => Promise<void>,
): Promise<void> {
  const codexHome = fixtures.leapmuxServer.agentEnv?.CODEX_HOME
  if (!codexHome)
    throw new Error('The native secret form scenario requires the isolated Codex home.')
  assertPrivateNativePath(codexHome, getGlobalState().tmpDir)
  const directory = newProviderWorkingDir(CODEX_AGENT, 'codex-mcp-secret-')
  const receiptLog = join(directory, 'secret-form-receipt.json')
  await withMcpFormServerVariant(codexHome, 'form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker,
    },
  }, async () => {
    await openProviderAgent(fixtures.leapmuxServer, fixtures.workspaceId, CODEX_AGENT, { workingDir: directory })
    await openWorkspace(fixtures.page, fixtures.workspaceId)
    await use(await nativeContext(fixtures), receiptLog)
  })
}

// Codex has an `isSecret` flag on a question, but no question that Codex asks sets it, and its model's question tool
// offers no such field. Codex passes the form of an MCP server on to LeapMux, but its MCP client reads the form into a
// typed schema first: it refuses a field of the format `password`, a format that the schema does not list, and it drops
// `writeOnly`. So no form that reaches LeapMux marks a secret.
codexTest.describe('Codex secret requests', () => {
  codexTest('refuses the MCP form of a password field before LeapMux sees it', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormAgent({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'password', async (context, receiptLog) => {
      const callId = 'codex-secret-password'
      // The turn allows the permission request that Codex raises before it runs an MCP tool.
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
      expect(reply).toMatchObject({
        kind: 'error',
        error: { code: -32602, message: 'data did not match any variant of untagged enum ElicitRequestParamsWire' },
      })
    })
  })

  codexTest('passes on the MCP form of a write-only field without its marker', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    await withSecretFormAgent({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }, 'write-only', async (context, receiptLog) => {
      await expectMcpSecretMarkDropped(context, {
        server: MCP_FORM_SERVER_NAME,
        callId: 'codex-secret-write-only',
        receiptLog,
        approveTool: async () => {
          const permission = await waitForControlBanner(page)
          await expect(permission).toContainText(`Allow the ${MCP_FORM_SERVER_NAME} MCP server to run tool "ask"?`)
          await answerControl(page, 'allow')
        },
      })
    })
  })
})
