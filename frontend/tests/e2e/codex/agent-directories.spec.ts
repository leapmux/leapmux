import { codexTest } from '../codex-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

codexTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

codexTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
