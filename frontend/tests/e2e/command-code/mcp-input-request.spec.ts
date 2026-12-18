import { commandCodeTest } from '../command-code-fixtures'
import { exerciseCommandCodeMcpInputRefusal } from './mcpScenarios'
import { nativeContext } from './scenarios'

commandCodeTest('returns the native MCP input refusal without a browser form', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await exerciseCommandCodeMcpInputRefusal(context, { callId: 'native-command-code-form' })
})
