import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { lettaTest } from '../letta-fixtures'

lettaTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
