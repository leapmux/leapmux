import { join } from 'node:path'
import { openAgentViaAPI } from '../helpers/api'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { getGlobalState } from '../helpers/server'
import { openWorkspace } from '../helpers/ui'
import { expectNoMcpSecretForm } from '../helpers/unsupportedMcpInput'
import { piTest } from '../pi-fixtures'
import { writePiMcpConfiguration } from './mcpConfiguration'
import { nativeContext, PI_AGENT } from './scenarios'
import { withMockPiModel } from './scriptedModel'

// The input dialog that a Pi extension opens takes a title and a placeholder, with no secret option, and the MCP client
// of Pi declares no form input. So the client refuses the secret form of an MCP server.
piTest('refuses the secret form of an MCP server without a browser form', async ({ page, modelScript, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const directory = newProviderWorkingDir(PI_AGENT, 'pi-native-mcp-secret-')
  const receiptLog = join(directory, 'native-secret-form-receipt.json')
  const server = writeMcpFormServer(directory, 'secret-form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker: 'password',
    },
  })
  writePiMcpConfiguration(directory, getGlobalState().tmpDir, { [server.name]: server })
  await withMockPiModel(directory, leapmuxServer, async (settings) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openAgentViaAPI(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, directory, { agentProvider: context.provider, ...settings })
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
    const callId = 'native-pi-secret-form'
    await expectNoMcpSecretForm(context, {
      ending: 'refused',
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
  })
})
