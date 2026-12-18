import { commandCodeTest } from '../command-code-fixtures'
import { testSecret } from '../helpers/secretRequest'
import { exerciseCommandCodeMcpInputRefusal } from './mcpScenarios'
import { nativeContext } from './scenarios'

// Command Code masks a value only on its own terminal, and its JSON-RPC mode sends its host no request for input. Its
// MCP client declares no form input and refuses the secret form of an MCP server, so no secret request reaches LeapMux.
commandCodeTest('refuses the secret form of an MCP server without a browser form', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await exerciseCommandCodeMcpInputRefusal(context, {
    callId: 'native-command-code-secret-form',
    secret: {
      value: testSecret(),
      marker: 'password',
    },
  })
})
