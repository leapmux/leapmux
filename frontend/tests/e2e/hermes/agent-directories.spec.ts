import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { hermesTest } from '../hermes-fixtures'

hermesTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
