import { codebuddyTest } from '../codebuddy-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

codebuddyTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
