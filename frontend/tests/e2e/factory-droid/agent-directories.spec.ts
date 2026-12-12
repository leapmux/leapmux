import { droidTest } from '../droid-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

droidTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})
