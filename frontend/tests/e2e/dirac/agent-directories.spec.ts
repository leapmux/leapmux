import { diracTest } from '../dirac-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

diracTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
