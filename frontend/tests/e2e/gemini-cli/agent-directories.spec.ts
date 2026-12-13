import { geminiTest } from '../gemini-fixtures'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'

geminiTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

geminiTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, undefined, 'restart')
})
