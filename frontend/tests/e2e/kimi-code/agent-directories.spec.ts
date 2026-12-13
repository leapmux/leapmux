import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { kimiTest } from '../kimi-fixtures'

kimiTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
