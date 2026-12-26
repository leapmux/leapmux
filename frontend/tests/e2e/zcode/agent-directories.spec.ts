import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('applies only the verified directory grants on fresh and forked native sessions', async ({ native }) => {
  await exerciseAgentDirectories(native, { phase: 'fresh-and-fork' })
})

zcodeTest('replaces and clears directory grants when resuming a native session', async ({ native }) => {
  await exerciseAgentDirectories(native, { phase: 'resume' })
})

zcodeTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, { restart: true })
})
