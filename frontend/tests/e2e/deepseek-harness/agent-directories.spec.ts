import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

deepseekHarnessTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

deepseekHarnessTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
