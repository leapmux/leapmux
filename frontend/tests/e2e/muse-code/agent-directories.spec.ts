import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { museTest } from '../muse-fixtures'

museTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

museTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
