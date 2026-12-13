import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
