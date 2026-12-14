import { claudeTest } from '../claude-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

claudeTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

claudeTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
