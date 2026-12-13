import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { qwenTest } from '../qwen-fixtures'

qwenTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

qwenTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
