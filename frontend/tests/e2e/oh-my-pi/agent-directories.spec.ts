import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

ohMyPiTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
