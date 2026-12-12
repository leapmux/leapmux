import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { kiroTest } from '../kiro-fixtures'

kiroTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
