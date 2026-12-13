import { ampTest } from '../amp-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

ampTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
