import { diracTest } from '../dirac-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

diracTest('refuses additional directories before creating a native session', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'fresh')
})

diracTest('refuses additional directories before restoring a saved native session', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'resume')
})
