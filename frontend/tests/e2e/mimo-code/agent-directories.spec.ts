import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { mimoTest } from '../mimo-fixtures'

mimoTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
