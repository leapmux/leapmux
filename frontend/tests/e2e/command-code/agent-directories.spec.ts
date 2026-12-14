import { commandCodeTest } from '../command-code-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

commandCodeTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
