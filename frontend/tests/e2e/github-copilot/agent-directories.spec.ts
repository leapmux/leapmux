import { copilotTest } from '../copilot-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

copilotTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

copilotTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
