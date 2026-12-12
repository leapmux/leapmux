import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { junieTest } from '../junie-fixtures'

junieTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
