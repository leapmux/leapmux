import { museTest } from '../muse-fixtures'
import { exerciseMuseAbsentMcpInput } from './mcpInput'
import { nativeContext } from './scenarios'

museTest('proves the absent native MCP elicitation route without a browser form', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await exerciseMuseAbsentMcpInput(native, { callId: 'muse-native-elicitation' })
})
