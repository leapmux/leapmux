import { gooseTest } from '../goose-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

gooseTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
