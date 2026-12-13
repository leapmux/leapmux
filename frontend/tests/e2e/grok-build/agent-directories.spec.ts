import { grokTest } from '../grok-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

grokTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
