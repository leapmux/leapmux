import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { kiloTest } from '../kilo-fixtures'

kiloTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
