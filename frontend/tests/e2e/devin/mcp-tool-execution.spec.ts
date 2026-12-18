import { devinTest } from '../devin-fixtures'
import { exerciseMcpEcho } from '../helpers/mcpExecution'

devinTest('executes a disposable MCP echo tool', async ({ native }) => {
  await exerciseMcpEcho(native, 'devin')
})
