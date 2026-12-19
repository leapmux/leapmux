import { devinTest } from '../devin-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

devinTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

// Devin forgets the granted directories when it loads a session, so the Worker must send them again.
devinTest('restores every directory after the workspace is unarchived', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
