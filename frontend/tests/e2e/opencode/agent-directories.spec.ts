import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
