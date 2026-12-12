import { antigravityTest } from '../antigravity-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

antigravityTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
