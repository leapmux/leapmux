import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { qoderTest } from '../qoder-fixtures'

qoderTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

qoderTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
