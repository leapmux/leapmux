import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { junieTest } from '../junie-fixtures'

junieTest('allows the selected folders on a fresh native session', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'fresh')
})

junieTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})

junieTest('retains its directory grant after cold native resume', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'resume')
})

junieTest('retains the selected folders after clearing context', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'clear')
})

junieTest('requires native permission to read an additional folder', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'permission-refusal')
})
