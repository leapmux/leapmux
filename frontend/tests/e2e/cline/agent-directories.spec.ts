import { clineTest } from '../cline-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

clineTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
