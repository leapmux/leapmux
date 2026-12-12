import { claudeTest } from '../claude-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

claudeTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
