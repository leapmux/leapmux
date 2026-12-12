import { codexTest } from '../codex-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

codexTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
