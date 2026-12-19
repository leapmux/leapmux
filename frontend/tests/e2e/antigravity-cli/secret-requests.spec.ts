import { join } from 'node:path'
import { antigravityTest } from '../antigravity-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpFormServer } from '../helpers/mcpFormServer'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { testSecret } from '../helpers/secretRequest'
import { expectNoMcpSecretForm } from '../helpers/unsupportedMcpInput'
import { withAntigravityMcp } from './mcpScenarios'

// Antigravity sends no request that marks a secret, and it answers the form of an MCP server with a cancel. So the
// secret form of a server never reaches LeapMux.
antigravityTest('cancels the secret form of an MCP server without a browser form', async ({ native }) => {
  const agent = await currentNativeAgent(native)
  const receiptLog = join(agent.workingDir, 'antigravity-secret-form-receipt.json')
  const server = writeMcpFormServer(agent.workingDir, 'antigravity-secret-form-server.mjs', {
    receiptLog,
    secret: {
      value: testSecret(),
      marker: 'write-only',
    },
  })
  await withAntigravityMcp(native, server, async () => {
    const callId = 'antigravity-secret-form'
    await expectNoMcpSecretForm(native, {
      ending: 'cancelled',
      receiptLog,
      callId,
      invoke: () => invokeNativeMcpTool(native, {
        server: server.name,
        tool: 'ask',
        callId,
        input: {},
      }),
    })
  })
})
