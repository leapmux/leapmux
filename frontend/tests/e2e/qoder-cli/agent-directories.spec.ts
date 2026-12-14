import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { qoderTest } from '../qoder-fixtures'

qoderTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
