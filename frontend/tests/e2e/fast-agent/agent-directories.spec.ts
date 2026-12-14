import { fastAgentTest } from '../fastagent-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

fastAgentTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
