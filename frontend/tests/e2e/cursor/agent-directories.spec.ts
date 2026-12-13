import { cursorTest } from '../cursor-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

cursorTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
