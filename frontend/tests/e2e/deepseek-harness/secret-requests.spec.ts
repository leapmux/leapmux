import { join } from 'node:path'
import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { newProviderWorkingDir } from '../helpers/providerWorkingDir'
import { testSecret } from '../helpers/secretRequest'
import { expectNoMcpSecretForm } from '../helpers/unsupportedMcpInput'
import { withDeepseekHarnessMcp } from './mcpScenarios'
import { DEEPSEEK_HARNESS_AGENT, nativeContext } from './scenarios'

// DeepSeek Harness marks no question as a secret, and its MCP client declares no form input. So the client refuses the
// secret form of an MCP server.
deepseekHarnessTest('refuses the secret form of an MCP server without a browser form', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const directory = newProviderWorkingDir(DEEPSEEK_HARNESS_AGENT, 'deepseek-mcp-secret-')
  const receiptLog = join(directory, 'receipts.json')
  const server = writeMcpFormServer(directory, 'secret-form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker: 'password',
    },
  })
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withDeepseekHarnessMcp(context, { server, workingDir: directory }, async (privateContext) => {
    await expectNoMcpSecretForm(privateContext, {
      ending: 'refused',
      receiptLog,
      callId: 'native-secret-form',
      invoke: () => invokeNativeMcpTool(privateContext, {
        server: server.name,
        tool: 'ask',
        callId: 'native-secret-form',
        input: {},
      }),
    })
  })
})
