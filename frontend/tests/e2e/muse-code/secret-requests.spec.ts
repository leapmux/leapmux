import { testSecret } from '../helpers/secretRequest'
import { museTest } from '../muse-fixtures'
import { exerciseMuseAbsentMcpInput } from './mcpInput'
import { nativeContext } from './scenarios'

// Muse asks its questions through forms without a secret field, and its MCP client has no elicitation support. So the
// secret form of an MCP server stays unanswered, with no browser form, until the turn is interrupted.
museTest('leaves the secret form of an MCP server unanswered, without a browser form', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await exerciseMuseAbsentMcpInput(native, {
    callId: 'muse-native-secret-form',
    secret: {
      value: testSecret(),
      marker: 'password',
    },
  })
})
